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

type detailCaptureRunner struct {
	commands chan string
}

func (r detailCaptureRunner) RunCommand(ctx context.Context, command string, _ int) ([]byte, error) {
	r.commands <- command
	return []byte("info\t2\t0.1\t0.2\t0.3\t10\tlinux\t2\n"), nil
}

type posixInputCaptureRunner struct {
	runCmds    chan capturedInput
	streamCmds chan capturedInput
}

type capturedInput struct {
	command string
	input   string
}

func (r posixInputCaptureRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	return r.RunCommandInput(ctx, command, nil, limit)
}

func (r posixInputCaptureRunner) RunCommandInput(_ context.Context, command string, input []byte, _ int) ([]byte, error) {
	r.runCmds <- capturedInput{command: command, input: string(input)}
	return []byte("info\t2\t0.1\t0.2\t0.3\t10\tlinux\t2\n"), nil
}

func (r posixInputCaptureRunner) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	return r.StreamCommandInput(ctx, command, nil, limit, line)
}

func (r posixInputCaptureRunner) StreamCommandInput(ctx context.Context, command string, input []byte, _ int, _ func([]byte) bool) error {
	r.streamCmds <- capturedInput{command: command, input: string(input)}
	<-ctx.Done()
	return ctx.Err()
}

func TestLinuxDetailsUsesStdinWhenRunnerSupportsInput(t *testing.T) {
	r := posixInputCaptureRunner{runCmds: make(chan capturedInput, 1)}
	w := StartDetailsWithInterval(r, nil, 5)
	defer w.Close()
	select {
	case got := <-r.runCmds:
		if got.command != linuxInputCommand {
			t.Fatalf("command = %q, want %q", got.command, linuxInputCommand)
		}
		if got.input != detailsCommand {
			t.Fatalf("input length = %d, want detailsCommand (%d)", len(got.input), len(detailsCommand))
		}
		if !strings.HasSuffix(got.input, "\n") {
			t.Fatal("details stdin script does not end with a newline")
		}
	case <-time.After(time.Second):
		t.Fatal("details worker did not run")
	}
	select {
	case res := <-w.Results():
		if res.Err != nil || res.Details.CPUCount != 2 {
			t.Fatalf("details result = %+v, err = %v", res.Details, res.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("details worker did not publish result")
	}
}

func TestLinuxDetailsFallsBackToShellCommand(t *testing.T) {
	r := detailCaptureRunner{commands: make(chan string, 1)}
	w := StartDetailsWithInterval(r, nil, 5)
	defer w.Close()
	select {
	case cmd := <-r.commands:
		if cmd != linuxShellCommand(detailsCommand) {
			t.Fatalf("fallback command length = %d, want linuxShellCommand(detailsCommand) (%d)", len(cmd), len(linuxShellCommand(detailsCommand)))
		}
	case <-time.After(time.Second):
		t.Fatal("details worker did not run")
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
				if got.command != linuxInputCommand {
					t.Fatalf("command = %q, want %q", got.command, linuxInputCommand)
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
