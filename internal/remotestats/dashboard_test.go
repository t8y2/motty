package remotestats

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDashboardWindowsIntervalsReachTheRemoteScript(t *testing.T) {
	for _, seconds := range []int{1, 2, 5, 10, 30, 60} {
		script := windowsMonitorScript(seconds)
		if !strings.Contains(script, "Start-Sleep -Seconds "+strconv.Itoa(seconds)) {
			t.Fatalf("interval %d fell back to another frequency", seconds)
		}
	}
}

type commandCaptureRunner struct{ commands chan string }

func (r commandCaptureRunner) StreamCommand(ctx context.Context, command string, _ int, _ func([]byte) bool) error {
	r.commands <- command
	<-ctx.Done()
	return ctx.Err()
}
func TestDashboardLongIntervalUsesOneCancellableLinuxStream(t *testing.T) {
	r := commandCaptureRunner{commands: make(chan string, 1)}
	w := StartWithInterval(r, nil, 60)
	defer w.Close()
	select {
	case cmd := <-r.commands:
		if !strings.HasSuffix(cmd, "sleep 60\ndone'") {
			t.Fatal("Linux sampler ignored requested interval")
		}
	case <-time.After(time.Second):
		t.Fatal("sampler did not start")
	}
	w.Close()
	select {
	case <-w.Done():
	case <-time.After(time.Second):
		t.Fatal("long sampling interval delayed cancellation")
	}
}

func TestDashboardGPUProbeIsAlwaysIncluded(t *testing.T) {
	r := commandCaptureRunner{commands: make(chan string, 1)}
	w := StartWithInterval(r, nil, 10)
	var script string
	select {
	case script = <-r.commands:
	case <-time.After(time.Second):
		t.Fatal("sampler did not start")
	}
	w.Close()
	select {
	case <-w.Done():
	case <-time.After(time.Second):
		t.Fatal("sampler did not stop")
	}
	if !strings.Contains(script, "sample() {\n\tgpu_probe\n") {
		t.Fatal("GPU probe call is missing")
	}
	for _, want := range []string{
		"# gpu-probe-begin",
		"/proc/stat",
		"/proc/meminfo",
		"/proc/net/dev",
		"gop-stats-v2",
		"sleep 10\ndone",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("sampling protocol lost %q", want)
		}
	}
}

func TestDashboardWindowsRatesDoNotInventByteTotals(t *testing.T) {
	r, err := parseWindows([]byte(`gop-stats-win-v1 {"cpu":1,"total":1000,"free":500,"uptime":1,"networkAvailable":true,"net":[{"name":"Ethernet","rx":1234,"tx":5678}],"meta":{"count":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Details == nil || len(r.Details.Networks) != 1 || !r.Details.Networks[0].TotalsUnavailable || r.Sample.ReceiveBytesPerSecond != 1234 {
		t.Fatal("missing totals were exposed as real zeros or rates were lost")
	}
}

type posixInputCaptureRunner struct {
	streamCmds chan capturedInput
	lines      chan string
}

type capturedInput struct {
	command string
	input   string
}

func (r posixInputCaptureRunner) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	return r.StreamCommandInput(ctx, command, nil, limit, line)
}

func (r posixInputCaptureRunner) StreamCommandInput(ctx context.Context, command string, input []byte, _ int, line func([]byte) bool) error {
	r.streamCmds <- capturedInput{command: command, input: string(input)}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case data := <-r.lines:
			if !line([]byte(data)) {
				return nil
			}
		}
	}
}

func TestDetailsUsesOneStdinStream(t *testing.T) {
	for _, tt := range []struct {
		name   string
		start  func(Runner, func(), int, ...Metrics) *DetailsWorker
		script string
	}{
		{"Linux", StartDetailsWithInterval, detailsCommand},
		{"Darwin", StartDetailsDarwin, detailsCommandDarwin},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := posixInputCaptureRunner{streamCmds: make(chan capturedInput, 2), lines: make(chan string, 10)}
			w := tt.start(r, nil, 5)
			defer w.Close()
			select {
			case got := <-r.streamCmds:
				if got.command != posixInputCommand || !strings.Contains(got.input, tt.script) ||
					!strings.HasSuffix(got.input, "sleep 5\ndone\n") {
					t.Fatalf("unexpected details stream: command = %q, script length = %d", got.command, len(got.input))
				}
			case <-time.After(time.Second):
				t.Fatal("details stream did not start")
			}

			r.lines <- "info\t13\t0\t0\t0\t0\tbanner\n"
			r.lines <- detailsBegin + "\r\n"
			r.lines <- "info\t2\t0.1\t0.2\t0.3\t10\tkernel\t2\n"
			r.lines <- "net\teth0\t100\t200"
			r.lines <- detailsEnd
			first := readDetailResult(t, w)
			if first.Err != nil || first.Details.CPUCount != 2 || len(first.Details.Networks) != 1 || first.Details.Networks[0].HasRate {
				t.Fatalf("first details = %+v", first)
			}

			// A failed probe must neither reopen the channel nor reset the
			// counters used to compute the next successful rate.
			r.lines <- detailsBegin
			r.lines <- detailsError
			if got := readDetailResult(t, w); got.Err == nil {
				t.Fatal("failed sample was treated as valid")
			}

			r.lines <- detailsBegin
			r.lines <- "info\t2\t0.1\t0.2\t0.3\t15\tkernel\t2"
			r.lines <- "net\teth0\t200\t400"
			r.lines <- detailsEnd
			second := readDetailResult(t, w)
			if second.Err != nil || second.Details.Uptime != 15 || len(second.Details.Networks) != 1 ||
				!second.Details.Networks[0].HasRate || second.Details.Networks[0].Received != 200 {
				t.Fatalf("second details = %+v", second)
			}

			w.Close()
			select {
			case <-w.Done():
			case <-time.After(time.Second):
				t.Fatal("closing the worker did not cancel the details stream")
			}
			select {
			case got := <-r.streamCmds:
				t.Fatalf("details opened another stream: %q", got.command)
			default:
			}
			if res, ok := <-w.Results(); ok {
				t.Fatalf("close published an extra result: %+v", res)
			}
		})
	}
}

func readDetailResult(t *testing.T, w *DetailsWorker) DetailResult {
	t.Helper()
	select {
	case res, ok := <-w.Results():
		if !ok {
			t.Fatal("details stream ended without a result")
		}
		return res
	case <-time.After(time.Second):
		t.Fatal("details worker did not publish a result")
		return DetailResult{}
	}
}

func TestLinuxDetailsFallsBackToShellCommand(t *testing.T) {
	r := commandCaptureRunner{commands: make(chan string, 1)}
	w := StartDetailsWithInterval(r, nil, 5)
	defer w.Close()
	select {
	case cmd := <-r.commands:
		want := linuxShellCommand(detailsStreamScript(detailsCommand, 5))
		if cmd != want {
			t.Fatalf("fallback command length = %d, want %d", len(cmd), len(want))
		}
	case <-time.After(time.Second):
		t.Fatal("details worker did not start")
	}
}

func TestLinuxSamplerUsesStdinWhenRunnerSupportsInput(t *testing.T) {
	for name, start := range map[string]func(Runner) *Worker{
		"Start":             func(r Runner) *Worker { return Start(r, nil) },
		"StartWithInterval": func(r Runner) *Worker { return StartWithInterval(r, nil, 60) },
	} {
		t.Run(name, func(t *testing.T) {
			r := posixInputCaptureRunner{streamCmds: make(chan capturedInput, 1)}
			w := start(r)
			defer w.Close()
			select {
			case got := <-r.streamCmds:
				if got.command != posixInputCommand {
					t.Fatalf("command = %q, want %q", got.command, posixInputCommand)
				}
				if !strings.HasPrefix(got.input, "# motty-stats-v2\n") {
					t.Fatalf("unexpected sampler script prefix: %q", got.input[:min(len(got.input), 40)])
				}
				wantSuffix := "sleep 1\ndone\n"
				if name == "StartWithInterval" {
					wantSuffix = "sleep 60\ndone\n"
				}
				if !strings.HasSuffix(got.input, wantSuffix) {
					t.Fatalf("sampler stdin script suffix mismatch, want %q", wantSuffix)
				}
			case <-time.After(time.Second):
				t.Fatal("sampler did not start")
			}
		})
	}
}
