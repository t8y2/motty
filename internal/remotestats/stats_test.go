package remotestats

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type streamFunc func(ctx context.Context, command string, limit int, line func([]byte) bool) error

func (run streamFunc) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	return run(ctx, command, limit, line)
}

// reading is the line a server that is 37.5% busy, uses 3 of 8 GiB and moves
// 128 KiB/s in and 64 KiB/s out would print at the given second of uptime.
func reading(second int) string {
	return "gop-stats-v2 " + itoa(375*second) + " " + itoa(1000*second) + " " + itoa(131072*second) + " " + itoa(65536*second) +
		" 8388608 5242880 " + itoa(second) + ".00\n"
}

func itoa(value int) string { return strconv.Itoa(value) }

func TestSampleIsTheDifferenceBetweenTwoReadings(t *testing.T) {
	before, err := parse([]byte(reading(10)))
	if err != nil {
		t.Fatal(err)
	}
	after, err := parse([]byte(reading(11)))
	if err != nil {
		t.Fatal(err)
	}
	want := Sample{
		CPUPercent: 37.5, MemoryUsedBytes: 3 << 30, MemoryTotalBytes: 8 << 30,
		ReceiveBytesPerSecond: 128 << 10, SendBytesPerSecond: 64 << 10,
		UptimeSeconds: 11,
	}
	if got, ok := sample(before, after); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("sample = %+v ok=%v", got, ok)
	}
	if _, ok := sample(after, before); ok {
		t.Fatal("readings in the wrong order produced a sample")
	}
	if _, ok := sample(after, after); ok {
		t.Fatal("two identical readings produced a sample")
	}
}

func TestParseRejectsUnsupportedAndMalformedReadings(t *testing.T) {
	for _, test := range []struct {
		name string
		data string
		want error
	}{
		{"unsupported", "gop-stats-unsupported Darwin\n", ErrUnsupported},
		{"wrong version", "gop-stats-v1 1 2 3 4 5 6 7\n", ErrMalformed},
		{"short", "gop-stats-v2 1 2 3\n", ErrMalformed},
		{"not a number", "gop-stats-v2 1 2 nope 4 5 4 7.0\n", ErrMalformed},
		{"bad uptime", "gop-stats-v2 1 2 3 4 5 4 NaN\n", ErrMalformed},
		{"available exceeds total", "gop-stats-v2 1 2 3 4 5 6 7.0\n", ErrMalformed},
		{"zero memory", "gop-stats-v2 1 2 3 4 0 0 7.0\n", ErrMalformed},
		{"trailing data", "gop-stats-v2 1 2 3 4 5 4 7.0 surprise\n", ErrMalformed},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parse([]byte(test.data)); !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func FuzzParseReading(f *testing.F) {
	for _, seed := range [][]byte{
		[]byte(reading(3)),
		[]byte("gop-stats-unsupported Darwin\n"),
		{},
		{0, 1, 2, 3},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := parse(data)
		if err == nil && (got.memTotalKiB == 0 || got.memAvailKiB > got.memTotalKiB || got.uptime < 0) {
			t.Fatalf("invalid accepted reading: %+v", got)
		}
	})
}

// feed returns a runner that hands the worker the given lines at once and then,
// like a live server, keeps the command open until it is stopped.
func feed(lines ...string) streamFunc {
	return func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
		for _, text := range lines {
			if !line([]byte(text)) {
				return nil
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

// statsWait is how long a test waits for the worker goroutine to publish a
// result or stop. It reports a program the test cannot see, never a performance
// budget, so a slow machine must not turn it into a failure. Windows is the
// slow case: a hosted runner can take seconds to schedule the goroutine after
// the process starts.
func statsWait() time.Duration {
	if runtime.GOOS == "windows" {
		return 30 * time.Second
	}
	return 5 * time.Second
}

func nextResult(t *testing.T, worker *Worker) Result {
	t.Helper()
	select {
	case result := <-worker.Results():
		return result
	case <-time.After(statsWait()):
		t.Fatal("worker produced no result")
		return Result{}
	}
}

func TestWorkerRunsOneFixedCommandAndSamplesFromTheSecondReading(t *testing.T) {
	var commands atomic.Int32
	firstSampleRead := make(chan struct{})
	worker := start(streamFunc(func(ctx context.Context, got string, limit int, line func([]byte) bool) error {
		commands.Add(1)
		if !strings.Contains(got, "# motty-stats-v2") || limit != maxLineBytes {
			t.Errorf("command marker=%v limit=%d", strings.Contains(got, "# motty-stats-v2"), limit)
		}
		if !line([]byte(reading(1))) || !line([]byte(reading(2))) {
			return nil
		}
		// Unread samples are coalesced, so let the test consume the first one
		// before feeding the reading that produces the second.
		select {
		case <-firstSampleRead:
			return feed(reading(3))(ctx, got, limit, line)
		case <-ctx.Done():
			return ctx.Err()
		}
	}), nil, statsWait(), statsWait())
	defer worker.Close()

	// Three readings make two samples: the first only sets the baseline.
	for index := range 2 {
		result := nextResult(t, worker)
		if result.Err != nil || result.Sample.CPUPercent != 37.5 {
			t.Fatalf("result = %+v", result)
		}
		if index == 0 {
			close(firstSampleRead)
		}
	}
	if commands.Load() != 1 {
		t.Fatalf("the monitor started %d commands", commands.Load())
	}
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(statsWait()):
		t.Fatal("worker did not stop")
	}
}

func TestWorkerKeepsOnlyTheLatestUnreadSample(t *testing.T) {
	lines := []string{reading(1)}
	for second := 2; second <= 6; second++ {
		lines = append(lines, reading(second))
	}
	worker := start(feed(lines...), nil, time.Second, time.Second)
	defer worker.Close()
	time.Sleep(20 * time.Millisecond)
	if result := nextResult(t, worker); result.Err != nil || result.Sample.CPUPercent != 37.5 {
		t.Fatalf("result = %+v", result)
	}
	select {
	case result := <-worker.Results():
		t.Fatalf("a second unread result was kept: %+v", result)
	default:
	}
}

func TestWorkerStopsAfterAnError(t *testing.T) {
	for _, test := range []struct {
		name   string
		runner streamFunc
		want   error
	}{
		{"refused", func(context.Context, string, int, func([]byte) bool) error { return errors.New("refused") }, nil},
		{"unsupported", feed("gop-stats-unsupported Darwin\n"), ErrUnsupported},
		{"malformed", feed("hello\n"), ErrMalformed},
		{"ended", func(context.Context, string, int, func([]byte) bool) error { return nil }, ErrEnded},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			worker := start(streamFunc(func(ctx context.Context, command string, limit int, line func([]byte) bool) error {
				calls.Add(1)
				return test.runner(ctx, command, limit, line)
			}), nil, time.Second, time.Second)
			result := nextResult(t, worker)
			if result.Err == nil || test.want != nil && !errors.Is(result.Err, test.want) {
				t.Fatalf("error = %v, want %v", result.Err, test.want)
			}
			<-worker.Done()
			if calls.Load() != 1 {
				t.Fatalf("a failed monitor ran %d commands", calls.Load())
			}
		})
	}
}

func TestWorkerReportsAMonitorThatGoesSilent(t *testing.T) {
	worker := start(feed(reading(1), reading(2)), nil, time.Second, 20*time.Millisecond)
	defer worker.Close()
	if result := nextResult(t, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	if result := nextResult(t, worker); !errors.Is(result.Err, ErrStalled) {
		t.Fatalf("error = %v, want a stall", result.Err)
	}
	<-worker.Done()
}

func TestClosingWorkerCancelsTheRunningCommand(t *testing.T) {
	started := make(chan struct{})
	worker := start(streamFunc(func(ctx context.Context, _ string, _ int, _ func([]byte) bool) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}), nil, time.Hour, time.Hour)
	<-started
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
	if result, ok := <-worker.Results(); ok {
		t.Fatalf("a closed worker reported %+v", result)
	}
}

func BenchmarkParseReading(b *testing.B) {
	data := []byte(reading(7))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := parse(data); err != nil {
			b.Fatal(err)
		}
	}
}

// The monitor is a raw Go string handed to a remote shell: a doubled backslash
// would reach printf as a literal "\n" and every reading would fail to parse.
func TestCommandEscapesReachTheShellOnce(t *testing.T) {
	if strings.Contains(command, `\\`) {
		t.Fatalf("monitor command contains a doubled backslash")
	}
}

// A slow GPU tool under load makes each probe wait out its timeout and kill
// grace before the sample finishes. The watchdog must outlast the longest such
// sample, or a working command is declared stalled on every reading. Each
// probe must also escalate to KILL, or one that ignores TERM holds the loop.
func TestLinuxWatchdogOutlastsSlowGPUProbes(t *testing.T) {
	query := regexp.MustCompile(`gpu_timeout='timeout -k ([0-9]+) ([0-9]+)'`).FindStringSubmatch(command)
	process := regexp.MustCompile(`gpu_proc_timeout='timeout -k ([0-9]+) ([0-9]+)'`).FindStringSubmatch(command)
	if query == nil || process == nil {
		t.Fatal("the sampler script does not set GPU probe timeouts with a kill grace")
	}
	graceSeconds, querySeconds, processSeconds := atoi3(t, query[1], query[2], process[2])
	if graceSeconds <= 0 {
		t.Fatal("the GPU probe timeout has no kill grace")
	}
	// One sample runs the NVIDIA, ROCm and Iluvatar queries (the Iluvatar query
	// is retried when its power field name does not match) under gpu_timeout
	// and the NVIDIA and Iluvatar process queries under gpu_proc_timeout, in
	// sequence, each waiting out its timeout and then its kill grace.
	probes := time.Duration(4*(querySeconds+graceSeconds)+2*(processSeconds+graceSeconds)) * time.Second
	for _, seconds := range []int{1, 2, 5, 10, 30, 60} {
		interval := time.Duration(seconds) * time.Second
		first, next := linuxWatchdog(interval)
		if next <= interval+probes {
			t.Fatalf("interval %ds: watchdog %v does not outlast %v of sleep and probes", seconds, next, interval+probes)
		}
		if first <= probes {
			t.Fatalf("interval %ds: first watchdog %v does not outlast %v of probes", seconds, first, probes)
		}
	}
}

// A slow WMI service can make every query in a Windows sample wait out its
// timeout, and the first query of a fresh shell can also wait for WMI itself
// to start. The watchdog must outlast a full loop of timed queries plus the
// cold-start allowance, and the script's timeout must come from the same
// constant the budget uses.
func TestWindowsWatchdogOutlastsWMIQueries(t *testing.T) {
	script := windowsMonitorScript(2)
	timeouts := regexp.MustCompile(`-OperationTimeoutSec ([0-9]+)`).FindAllStringSubmatch(script, -1)
	if len(timeouts) != 1 || strings.Count(script, "Get-CimInstance") != 1 {
		t.Fatal("the sampler must route every Get-CimInstance through Query's timeout")
	}
	seconds, err := strconv.Atoi(timeouts[0][1])
	if err != nil || seconds != windowsQueryTimeoutSeconds {
		t.Fatalf("script timeout %q does not match windowsQueryTimeoutSeconds=%d", timeouts[0][1], windowsQueryTimeoutSeconds)
	}
	queryCount := len(regexp.MustCompile(`Query '[^']+'`).FindAllString(script, -1))
	if queryCount == 0 || queryCount > windowsLoopQueryCount {
		t.Fatalf("script has %d query sites; update windowsLoopQueryCount=%d", queryCount, windowsLoopQueryCount)
	}
	queries := time.Duration(queryCount*seconds) * time.Second
	for _, intervalSeconds := range []int{1, 2, 5, 10, 30, 60} {
		interval := time.Duration(intervalSeconds) * time.Second
		first, next := windowsWatchdog(interval)
		if first <= firstReadingTimeout+windowsColdStartAllowance+queries {
			t.Fatalf("interval %ds: first watchdog %v does not outlast startup and %v of queries", intervalSeconds, first, queries)
		}
		if next <= interval+readingTimeout+queries {
			t.Fatalf("interval %ds: watchdog %v does not outlast %v of sleep and queries", intervalSeconds, next, interval+queries)
		}
	}
}

func atoi3(t *testing.T, a, b, c string) (int, int, int) {
	t.Helper()
	values := [3]int{}
	for index, text := range []string{a, b, c} {
		value, err := strconv.Atoi(text)
		if err != nil {
			t.Fatalf("probe timeout %q: %v", text, err)
		}
		values[index] = value
	}
	return values[0], values[1], values[2]
}

// A probe that ignores TERM must not hold the sampler: timeout's kill grace
// ends it and the reading still arrives.
func TestLinuxProbeThatIgnoresTermIsKilled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX sh")
	}
	timeoutPath, err := exec.LookPath("timeout")
	if err != nil {
		t.Skipf("timeout unavailable: %v", err)
	}
	if err := exec.Command(timeoutPath, "-k", "1", "1", "true").Run(); err != nil {
		t.Skipf("timeout has no -k support: %v", err)
	}
	dir := t.TempDir()
	for path, contents := range map[string]string{
		"proc/stat":    "cpu 10 0 0 90 0 0 0 0\n",
		"proc/meminfo": "MemTotal: 1024 kB\nMemAvailable: 512 kB\n",
		"proc/uptime":  "100 0\n",
		"proc/net/dev": "",
		// The probe ignores TERM and keeps running, so timeout has to wait out
		// its kill grace and then KILL it before the sample can finish.
		"nvidia-smi": `#!/bin/sh
trap '' TERM
while :; do sleep 0.1; done
`,
		"rocm-smi": "#!/bin/sh\nexit 1\n",
	} {
		file := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.NewReplacer(
		"@GPU_QUERY_TIMEOUT@", "1",
		"@GPU_PROCESS_TIMEOUT@", "1",
		"@GPU_KILL_GRACE@", "1",
	).Replace(commandTemplate)
	script = strings.NewReplacer(
		"/proc/", "proc/",
		"/sys/", "sys/",
		"sleep 0.25 2>/dev/null || sleep 1", ":",
		"while :; do\n\tsample || sleep 1\n\tsleep 1\ndone", ":",
	).Replace(linuxShellCommand(script))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	process.Dir = dir
	// The fake GPU tools shadow any installed ones; the system PATH is kept
	// so the real timeout and text tools run.
	process.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The monitor reads the command's stdout; the shell's own job message
	// ("Killed") goes to stderr and is not part of the protocol.
	var stdout, stderr bytes.Buffer
	process.Stdout, process.Stderr = &stdout, &stderr
	started := time.Now()
	if err := process.Run(); err != nil {
		t.Fatalf("sampler exited with %v: %s", err, stderr.String())
	}
	output := stdout.Bytes()
	if elapsed := time.Since(started); elapsed < 3*time.Second {
		t.Fatalf("sampler returned after %v without waiting out the probe and kill grace", elapsed)
	}
	var readings int
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if strings.HasPrefix(line, "gop-gpu-") || strings.HasPrefix(line, "gop-net-primary ") {
			continue
		}
		if _, err := parse([]byte(line + "\n")); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		readings++
	}
	if readings != 1 {
		t.Fatalf("got %d readings, want one: %s", readings, output)
	}
}

func TestLinuxMonitorSamplesThroughZshWithoutGPUFiles(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skipf("zsh unavailable: %v", err)
	}
	checkLinuxMonitorSamples(t, zsh, "-f", "-o", "nomatch")
}

func TestLinuxMonitorSamplesWithoutShOnPath(t *testing.T) {
	checkLinuxMonitorSamples(t, "/bin/sh")
}

func checkLinuxMonitorSamples(t *testing.T, shell string, args ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX sh")
	}
	dir := t.TempDir()
	for path, contents := range map[string]string{
		"proc/stat":    "cpu 10 0 0 90 0 0 0 0\n",
		"proc/meminfo": "MemTotal: 1024 kB\nMemAvailable: 512 kB\n",
		"proc/uptime":  "100 0\n",
		"proc/net/dev": "",
		// Advance the counters each time the sampler waits.
		"sleep": `#!/bin/sh
read -r uptime _ <proc/uptime
next=$((uptime + 1))
printf '%s 0\n' "$next" >proc/uptime
printf 'cpu %s 0 0 90 0 0 0 0\n' "$next" >proc/stat
`,
	} {
		file := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	runner := commandCaptureRunner{commands: make(chan string, 1)}
	worker := StartWithInterval(runner, nil, 1)
	defer worker.Close()
	var script string
	select {
	case script = <-runner.commands:
	case <-time.After(statsWait()):
		t.Fatal("the sampler did not start")
	}
	// Exercise the generated SSH command against isolated files, with three
	// readings so there are two samples after the baseline.
	script = strings.NewReplacer(
		"/proc/", "proc/",
		"/sys/class/drm/", "drm/",
		"while :; do\n\tsample || sleep 1\n\tsleep 1\ndone", "sample || exit 1\nsleep 1\nsample || exit 1",
	).Replace(script)
	ctx, cancel := context.WithTimeout(context.Background(), statsWait())
	defer cancel()
	process := exec.CommandContext(ctx, shell, append(args, "-c", script)...)
	process.Dir = dir
	// Only the fixture's sleep is on PATH. The command must use the system sh
	// by absolute path, and the test cannot pick up installed GPU utilities.
	process.Env = append(os.Environ(), "ZDOTDIR="+dir, "PATH="+dir)
	output, err := process.CombinedOutput()
	if err != nil {
		t.Fatalf("sampler exited with %v: %s", err, output)
	}
	var readings []counters
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if strings.HasPrefix(line, "gop-net-primary ") {
			continue
		}
		reading, err := parse([]byte(line))
		if err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		readings = append(readings, reading)
	}
	if len(readings) != 3 {
		t.Fatalf("got %d readings, want three", len(readings))
	}
	for index := 1; index < len(readings); index++ {
		if got, ok := sample(readings[index-1], readings[index]); !ok || got.MemoryUsedBytes != 512<<10 {
			t.Fatalf("sample %d = %+v, valid=%v", index, got, ok)
		}
	}
}

// One unreadable sample must not end the sampler or emit a malformed reading:
// the loop skips it and the next sample keeps the command alive.
func TestLinuxSamplerSkipsAFailedSample(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX sh")
	}
	dir := t.TempDir()
	for path, contents := range map[string]string{
		"proc/stat":    "cpu 10 0 0 90 0 0 0 0\n",
		"proc/meminfo": "MemTotal: 1024 kB\nMemAvailable: 512 kB\n",
		"proc/uptime":  "100 0\n",
		"proc/net/dev": "",
		// The first wait hides the uptime file; the next two restore and
		// advance the counters.
		"sleep": `#!/bin/sh
n=0
[ -f count ] && read -r n <count
n=$((n + 1))
printf '%s\n' "$n" >count
case $n in
1) : >proc/uptime ;;
2) printf '102 0\n' >proc/uptime; printf 'cpu 102 0 0 90 0 0 0 0\n' >proc/stat ;;
*) printf '103 0\n' >proc/uptime; printf 'cpu 103 0 0 90 0 0 0 0\n' >proc/stat ;;
esac
`,
	} {
		file := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script := linuxShellCommand(command)
	script = strings.NewReplacer(
		"/proc/", "proc/",
		"/sys/", "sys/",
		"while :; do\n\tsample || sleep 1\n\tsleep 1\ndone", "sample || sleep 1\nsleep 1\nsample || exit 1",
	).Replace(script)
	ctx, cancel := context.WithTimeout(context.Background(), statsWait())
	defer cancel()
	process := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	process.Dir = dir
	process.Env = append(os.Environ(), "PATH="+dir)
	output, err := process.CombinedOutput()
	if err != nil {
		t.Fatalf("sampler exited with %v: %s", err, output)
	}
	var readings int
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if strings.HasPrefix(line, "gop-gpu-") || strings.HasPrefix(line, "gop-net-primary ") {
			continue
		}
		if _, err := parse([]byte(line + "\n")); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		readings++
	}
	if readings != 2 {
		t.Fatalf("got %d readings, want the baseline and the resumed one: %s", readings, output)
	}
}

// On a Linux host the real script runs under the system shell: it must print
// readings that parse and make sense, the first at once.
func TestCommandPrintsReadingsOnThisHost(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the monitor reads Linux procfs")
	}
	if _, err := os.Stat("/proc/net/dev"); err != nil {
		t.Skip("no procfs")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, "/bin/sh", "-c", linuxShellCommand(command))
	stdout, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = process.Wait() }()
	lines := bufio.NewScanner(stdout)
	var readings []counters
	started := time.Now()
	for len(readings) < 3 && lines.Scan() {
		if isGPULine(lines.Bytes()) || strings.HasPrefix(lines.Text(), "gop-net-primary ") || strings.HasPrefix(lines.Text(), "gop-core ") {
			continue
		}
		got, err := parse(append(lines.Bytes(), '\n'))
		if err != nil {
			t.Fatalf("line %q: %v", lines.Text(), err)
		}
		readings = append(readings, got)
		if len(readings) == 1 && time.Since(started) > time.Second {
			t.Fatalf("the first reading took %v", time.Since(started))
		}
	}
	if len(readings) != 3 {
		t.Fatalf("got %d readings: %v", len(readings), lines.Err())
	}
	for index := 1; index < len(readings); index++ {
		got, ok := sample(readings[index-1], readings[index])
		if !ok || got.MemoryTotalBytes == 0 || got.MemoryUsedBytes > got.MemoryTotalBytes {
			t.Fatalf("sample %d = %+v ok=%v", index, got, ok)
		}
	}
}

// ps counts each core as 100%, so a busy threaded process exceeds it.
func TestDetailsKeepProcessCPUAboveOneCore(t *testing.T) {
	details, err := parseDetails([]byte("info\t8\t0\t0\t0\t1\ttest\n" +
		"proc\t700\t780.5\t12.0\t4096\tffmpeg\n" +
		"proc\t100\t101.0\t1.0\t1024\tnode\n"))
	if err != nil || len(details.Processes) != 2 {
		t.Fatalf("processes = %+v, %v", details.Processes, err)
	}
	if first := details.Processes[0]; first.Name != "ffmpeg" || first.CPUPercent != 780.5 {
		t.Errorf("first process = %+v, want ffmpeg at 780.5%%", first)
	}
}

func TestSingleChannelStreamCombinesMetricsAndDetails(t *testing.T) {
	var streams atomic.Int32
	runner := streamFunc(func(ctx context.Context, cmd string, _ int, line func([]byte) bool) error {
		streams.Add(1)
		if !strings.Contains(cmd, detailsBegin) || !strings.Contains(cmd, "gop-stats-v2") {
			t.Errorf("combined stream command missing details or stats framing")
		}
		lines := []string{
			reading(10),
			detailsBegin + "\n",
			"info\t4\t0.50\t0.30\t0.10\t11\t6.8.0\n",
			"disk\t1048576\t524288\t524288\t50%\t0\t/\t100\t200\t1\n",
			"net\teth0\t1000\t2000\n",
			"proc\t42\t12.5\t3.0\t4096\tnginx\n",
			detailsEnd + "\n",
			reading(11),
		}
		for _, text := range lines {
			if !line([]byte(text)) {
				return nil
			}
		}
		<-ctx.Done()
		return ctx.Err()
	})
	worker := StartSingleChannelWithInterval(runner, nil, 2, 5)
	defer worker.Close()

	select {
	case res := <-worker.Results():
		if res.Err != nil {
			t.Fatalf("unexpected error: %v", res.Err)
		}
		if res.Sample.CPUPercent != 37.5 {
			t.Fatalf("CPUPercent = %.1f, want 37.5", res.Sample.CPUPercent)
		}
		if res.Details == nil {
			t.Fatal("expected combined Details alongside Sample")
		}
		if res.Details.CPUCount != 4 || len(res.Details.Disks) != 1 || res.Details.Disks[0].Path != "/" {
			t.Fatalf("unexpected combined Details: %+v", *res.Details)
		}
		if len(res.Details.Processes) != 1 || res.Details.Processes[0].Name != "nginx" {
			t.Fatalf("unexpected processes in combined Details: %+v", res.Details.Processes)
		}
	case <-time.After(statsWait()):
		t.Fatal("timed out waiting for combined single-channel reading")
	}
	if streams.Load() != 1 {
		t.Fatalf("opened %d streams, want 1", streams.Load())
	}
}
