package remotestats

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// The first reading waits for the shell to start, which a heavy login
	// script can slow; later ones are a second apart.
	firstReadingTimeout = 10 * time.Second
	readingTimeout      = 5 * time.Second
	// linuxProbeBudget is the longest one Linux sample can spend in GPU probes:
	// the script runs the NVIDIA query, its compute-process query, the ROCm
	// fallback, and the Iluvatar query (retried once when the power field name
	// differs) and process table one after another, and a host under load can
	// make each wait out its timeout and kill grace. A sample that long is
	// still a live command making progress, so the watchdog must allow for it
	// on top of the interval.
	linuxProbeBudget = time.Duration(4*(gpuQueryTimeoutSeconds+gpuKillGraceSeconds)+2*(gpuProcessTimeoutSeconds+gpuKillGraceSeconds)) * time.Second
	// Windows can block the first WMI query of a fresh shell while WMI and its
	// performance providers start; OperationTimeoutSec does not bound that
	// setup. The first reading must wait it out as well as the script's own
	// queries, and a later iteration also includes running the GPU adapter and
	// counter queries after the reading is printed.
	windowsColdStartAllowance = 30 * time.Second
	windowsGPUProbeAllowance  = 10 * time.Second
	windowsQueryBudget        = time.Duration(windowsLoopQueryCount*windowsQueryTimeoutSeconds) * time.Second
)

// linuxWatchdog returns the first-reading and per-reading watchdog deadlines
// for the Linux sampler, which sleeps interval between samples.
func linuxWatchdog(interval time.Duration) (first, next time.Duration) {
	return firstReadingTimeout + linuxProbeBudget, interval + readingTimeout + linuxProbeBudget
}

// windowsWatchdog returns the first-reading and per-reading watchdog deadlines
// for the Windows sampler. The first sample must cover a cold WMI service and
// every query before the first protocol line; later iterations additionally
// run the GPU adapter and counter queries before sleeping for interval.
func windowsWatchdog(interval time.Duration) (first, next time.Duration) {
	return firstReadingTimeout + readingTimeout + windowsColdStartAllowance + windowsQueryBudget,
		interval + readingTimeout + windowsQueryBudget + windowsGPUProbeAllowance
}

// Result is one completed sample. An error is terminal for the worker so a
// refused or unsupported command is never retried in the background.
type Result struct {
	Sample  Sample
	Details *Details
	Err     error
	Device  DeviceDiagnostics // Also present on partial readings, where Err stays nil.
}

// commandKind is which output protocol a worker's command speaks. The POSIX
// one reads Linux procfs; the other two each have their own line.
type commandKind uint8

const (
	kindPOSIX commandKind = iota
	kindWindows
	kindDarwin
	kindAndroid
	// kindDevice samples a network device's console through a command line of
	// its own: no shell command and no streamed line protocol.
	kindDevice
)

// Worker owns one goroutine and one remote command only while the user has
// monitoring enabled.
type Worker struct {
	runner  Runner
	notify  func()
	ctx     context.Context
	cancel  context.CancelFunc
	results chan Result
	done    chan struct{}
	close   sync.Once
	command string
	kind    commandKind
	metrics Metrics
	// A device console samples through a command line of its own rather than a
	// command session; opener and vendor are set only for that kind.
	opener ConsoleOpener
	vendor DeviceVendor
	// now is the receiver's clock, which times the macOS interface counters.
	now func() time.Time
}

// Start begins sampling immediately. It is intentionally the constructor:
// merely opening a connection creates no worker, timer, or remote command.
func Start(runner Runner, notify func()) *Worker {
	first, next := linuxWatchdog(time.Second)
	return start(runner, notify, first, next)
}

// posixInputCommand keeps scripts out of the SSH exec command and the login
// shell's quoting. Dropbear drops the connection for exec commands over 9 KB.
const posixInputCommand = "exec /bin/sh -s"

type posixInputRunner struct {
	input  inputRunner
	script []byte
}

func (runner posixInputRunner) StreamCommand(ctx context.Context, command string, maxLineBytes int, line func([]byte) bool) error {
	return runner.input.StreamCommandInput(ctx, command, runner.script, maxLineBytes, line)
}

func posixStreamCommand(runner Runner, script string) (Runner, string) {
	if input, ok := runner.(inputRunner); ok {
		if !strings.HasSuffix(script, "\n") {
			script += "\n"
		}
		return posixInputRunner{input: input, script: []byte(script)}, posixInputCommand
	}
	return runner, linuxShellCommand(script)
}

func start(runner Runner, notify func(), first, next time.Duration) *Worker {
	return startPOSIX(runner, notify, first, next, command)
}

// StartWithInterval changes the remote sampling interval without adding a
// second timer or SSH stream. The initial quarter-second warmup stays fast.
// Optional metrics remove disabled probes; omitted metrics keep all probes.
func StartWithInterval(runner Runner, notify func(), seconds int, selected ...Metrics) *Worker {
	if !validInterval(seconds) {
		seconds = 2
	}
	script := strings.TrimSuffix(command, "sleep 1\ndone") + "sleep " + strconv.Itoa(seconds) + "\ndone"
	if len(selected) > 0 {
		script = selectedLinux(script, selection(selected))
	}
	first, next := linuxWatchdog(time.Duration(seconds) * time.Second)
	return startPOSIX(runner, notify, first, next, script, selected...)
}

// StartSingleChannelWithInterval combines the fast metric sampler and the slow
// details summary onto a single SSH exec stream for single-channel gateways
// that tear down an auxiliary connection if a second channel is opened on it.
func StartSingleChannelWithInterval(runner Runner, notify func(), seconds, detailSeconds int, selected ...Metrics) *Worker {
	if !validInterval(seconds) {
		seconds = 2
	}
	if detailSeconds < seconds {
		detailSeconds = seconds
	}
	detailScript := detailsCommand
	if len(selected) > 0 {
		if selection(selected)&(Disks|NetworkIO) == 0 {
			return StartWithInterval(runner, notify, seconds, selected...)
		}
		detailScript = selectedDetails(detailScript, false, selection(selected))
	}
	every := max(1, (detailSeconds+seconds-1)/seconds)
	base := command
	if len(selected) > 0 {
		base = selectedLinux(base, selection(selected))
	}
	const linuxLoop = "sample || exit 1\nsleep 0.25 2>/dev/null || sleep 1\nwhile :; do\n\tsample || sleep 1\n\tsleep 1\ndone"
	combinedLoop := "sample_details() (\n" + detailScript + "\n)\n" +
		"emit_details() {\n" +
		"\tprintf '" + detailsBegin + "\\n' || exit\n" +
		"\tif sample_details </dev/null; then\n" +
		"\t\tprintf '" + detailsEnd + "\\n' || exit\n" +
		"\telse\n" +
		"\t\tprintf '" + detailsError + "\\n' || exit\n" +
		"\tfi\n" +
		"}\n" +
		"sample || exit 1\n" +
		"sleep 0.25 2>/dev/null || sleep 1\n" +
		"detail_tick=0\n" +
		"while :; do\n" +
		"\tif [ \"$detail_tick\" -eq 0 ]; then\n" +
		"\t\temit_details\n" +
		"\tfi\n" +
		"\tdetail_tick=$(((detail_tick + 1) % " + strconv.Itoa(every) + "))\n" +
		"\tsample || sleep 1\n" +
		"\tsleep " + strconv.Itoa(seconds) + "\n" +
		"done"
	script := strings.TrimSuffix(base, linuxLoop) + combinedLoop
	first, next := linuxWatchdog(time.Duration(seconds) * time.Second)
	return startPOSIX(runner, notify, first+detailsReadingTimeout, next+detailsReadingTimeout, script, selected...)
}

func startPOSIX(runner Runner, notify func(), first, next time.Duration, script string, selected ...Metrics) *Worker {
	runner, script = posixStreamCommand(runner, script)
	return startCommand(runner, notify, first, next, script, kindPOSIX, selected...)
}

func startCommand(runner Runner, notify func(), first, next time.Duration, script string, kind commandKind, selected ...Metrics) *Worker {
	worker := newWorker(runner, notify, script, kind)
	worker.metrics = selection(selected)
	go worker.run(first, next)
	return worker
}

func newWorker(runner Runner, notify func(), script string, kind commandKind) *Worker {
	ctx, cancel := context.WithCancel(context.Background())
	worker := &Worker{
		runner: runner, notify: notify, ctx: ctx, cancel: cancel, command: script, kind: kind, metrics: AllMetrics, now: time.Now,
		results: make(chan Result, 1), done: make(chan struct{}),
	}
	return worker
}

func validInterval(seconds int) bool {
	return seconds == 1 || seconds == 2 || seconds == 5 || seconds == 10 || seconds == 30 || seconds == 60
}

// Results is the completion stream drained by the window thread. It holds only
// the latest unread result: a window that is slow to draw skips readings rather
// than making the server's command wait.
func (worker *Worker) Results() <-chan Result { return worker.results }

// Done closes once all sampling work has stopped.
func (worker *Worker) Done() <-chan struct{} { return worker.done }

// Close interrupts the running command and returns immediately.
func (worker *Worker) Close() { worker.close.Do(worker.cancel) }

func (worker *Worker) run(first, next time.Duration) {
	defer close(worker.done)
	defer close(worker.results)

	ctx, cancel := context.WithCancel(worker.ctx)
	defer cancel()
	stalled := make(chan struct{})
	var stall sync.Once
	watchdog := time.AfterFunc(first, func() { stall.Do(func() { close(stalled) }); cancel() })
	defer watchdog.Stop()

	var (
		previous             counters
		have                 bool
		fault                error
		pending              []GPU // the GPU lines that came before the counters line they belong to
		pendingGPUProcesses  []GPUProcess
		processProbeOK       bool
		iluvatarProcsOK      bool
		primary              string
		previousPrimary      string
		cores, previousCores []coreCounters
		windowsRead          bool
		startupLines         int
		darwinPrevious       darwinReading
		darwinAt             time.Time
		darwinHave           bool
		darwinGPUs           []GPU
		androidPrevious      androidReading
		androidAt            time.Time
		androidHave          bool
		androidCPUAvailable  bool
		androidCPUBusy       uint64
		androidCPUTotal      uint64
		androidNetAvailable  bool
		androidNetReceive    uint64
		androidNetSend       uint64
		androidNetPrimary    string
		androidNetBest       uint64
		detailsFrame         []byte
		inDetailsFrame       bool
		detailsTooLarge      bool
		previousDetails      Details
		previousDetailsAt    time.Time
		pendingDetails       *Details
	)
	limit := maxLineBytes
	if worker.kind == kindWindows {
		limit = maxWindowsLineBytes
	}
	err := worker.runner.StreamCommand(ctx, worker.command, limit, func(line []byte) bool {
		row := bytes.TrimRight(line, "\r\n")
		switch string(row) {
		case detailsBegin:
			detailsFrame, inDetailsFrame, detailsTooLarge = detailsFrame[:0], true, false
			watchdog.Reset(next + detailsReadingTimeout)
			return true
		case detailsEnd, detailsError:
			if inDetailsFrame {
				inDetailsFrame = false
				watchdog.Reset(next)
				if !detailsTooLarge && string(row) == detailsEnd {
					if current, err := parseDetails(detailsFrame); err == nil {
						current = worker.metrics.FilterDetails(current)
						at := worker.now()
						if !previousDetailsAt.IsZero() {
							elapsed := at.Sub(previousDetailsAt).Seconds()
							networkRates(&current, previousDetails, elapsed)
							diskRates(&current, previousDetails, elapsed)
						}
						previousDetails, previousDetailsAt = current, at
						copied := current
						pendingDetails = &copied
					}
				}
				return true
			}
		default:
			if inDetailsFrame {
				if !detailsTooLarge {
					if len(row) >= maxDetailsOutput-len(detailsFrame) {
						detailsTooLarge = true
					} else {
						detailsFrame = append(detailsFrame, row...)
						detailsFrame = append(detailsFrame, '\n')
					}
				}
				return true
			}
		}
		if strings.HasPrefix(string(line), "gop-stats-win-v1 ") {
			result, err := parseWindows(line)
			if err != nil {
				fault = err
				return false
			}
			watchdog.Reset(next)
			worker.publish(result)
			windowsRead = true
			return true
		}
		if strings.HasPrefix(string(line), darwinPrefix) {
			reading, err := parseDarwin(line)
			if err != nil {
				fault = err
				return false
			}
			at := worker.now()
			watchdog.Reset(next)
			if darwinHave && !reading.warm {
				sample := darwinSample(darwinPrevious, reading, at.Sub(darwinAt))
				sample.GPUs = darwinGPUs
				worker.publish(Result{Sample: sample, Details: pendingDetails})
				pendingDetails = nil
			}
			darwinPrevious, darwinAt, darwinHave = reading, at, true
			return true
		}
		if strings.HasPrefix(string(line), androidCPURawPrefix) {
			busy, total, err := parseAndroidCPURaw(line)
			if err != nil {
				fault = err
				return false
			}
			androidCPUAvailable = true
			androidCPUBusy, androidCPUTotal = busy, total
			return true
		}
		if strings.HasPrefix(string(line), androidCoreRawPrefix) {
			core, err := parseAndroidCoreRaw(line)
			if err != nil || len(cores) >= 256 {
				fault = ErrMalformed
				return false
			}
			cores = append(cores, core)
			return true
		}
		if strings.HasPrefix(string(line), androidNetRawPrefix) {
			name, receive, send, err := parseAndroidNetRaw(line)
			if err != nil {
				fault = err
				return false
			}
			androidNetAvailable = true
			var ok bool
			if androidNetReceive, ok = addUint64(androidNetReceive, receive); !ok {
				fault = ErrMalformed
				return false
			}
			if androidNetSend, ok = addUint64(androidNetSend, send); !ok {
				fault = ErrMalformed
				return false
			}
			total, ok := addUint64(receive, send)
			if !ok {
				fault = ErrMalformed
				return false
			}
			if androidNetPrimary == "" || total > androidNetBest {
				androidNetPrimary = name
				androidNetBest = total
			}
			return true
		}
		if strings.HasPrefix(string(line), androidPrefix) {
			reading, err := parseAndroid(line)
			if err != nil {
				fault = err
				return false
			}
			if androidCPUAvailable {
				reading.cpuAvailable = true
				reading.cpuBusy, reading.cpuTotal = androidCPUBusy, androidCPUTotal
			}
			if androidNetAvailable {
				reading.netAvailable = true
				reading.receive, reading.send = androidNetReceive, androidNetSend
				reading.primary = androidNetPrimary
			}
			androidCPUAvailable = false
			androidCPUBusy, androidCPUTotal = 0, 0
			androidNetAvailable = false
			androidNetReceive, androidNetSend = 0, 0
			androidNetPrimary, androidNetBest = "", 0
			at := worker.now()
			watchdog.Reset(next)
			if androidHave {
				sample := androidSample(androidPrevious, reading, at.Sub(androidAt))
				if reading.cpuAvailable {
					sample.Cores = coreUsage(previousCores, cores)
				}
				worker.publish(Result{Sample: sample})
			}
			androidPrevious, androidAt, androidHave = reading, at, true
			previousCores = cores
			cores = nil
			return true
		}
		if worker.kind == kindWindows && !strings.HasPrefix(string(line), "gop-stats-unsupported") {
			// Some Windows SSH shells print a bounded login banner even for
			// command sessions. Never let it reset the first-reading timeout.
			if !windowsRead && startupLines < 8 && len(line) < 1024 {
				startupLines++
				return true
			}
			fault = ErrMalformed
			return false
		}
		if strings.HasPrefix(string(line), "gop-core ") {
			core, err := parseCore(line)
			if err != nil || len(cores) >= 256 {
				fault = ErrMalformed
				return false
			}
			cores = append(cores, core)
			return true
		}
		if strings.HasPrefix(string(line), "gop-net-primary ") {
			primary = strings.TrimSpace(strings.TrimPrefix(string(line), "gop-net-primary "))
			if primary == "-" {
				primary = ""
			}
			if len(primary) > 64 || strings.ContainsAny(primary, "\r\n\t") {
				fault = ErrMalformed
				return false
			}
			return true
		}
		if isGPULine(line) {
			text := strings.TrimSpace(string(line))
			if text == gpuNvidiaProcessOK {
				processProbeOK = true
			} else if text == gpuIluvatarProcessOK {
				iluvatarProcsOK = true
			} else if strings.HasPrefix(text, gpuDarwinPrefix) {
				darwinGPUs = parseGPULine(darwinGPUs, line)
			} else if strings.HasPrefix(text, gpuNvidiaProcessPrefix) {
				if process, ok := parseNvidiaProcess(text[len(gpuNvidiaProcessPrefix):]); ok && len(pendingGPUProcesses) < MaxGPUs*MaxGPUProcesses {
					pendingGPUProcesses = append(pendingGPUProcesses, process)
				}
			} else if strings.HasPrefix(text, gpuIluvatarProcessPrefix) {
				if process, ok := parseIluvatarProcess(text[len(gpuIluvatarProcessPrefix):]); ok {
					addIluvatarProcess(pending, process)
				}
			} else {
				pending = parseGPULine(pending, line)
			}
			return true
		}
		current, err := parse(line)
		if err != nil {
			fault = err
			return false
		}
		watchdog.Reset(next)
		if have {
			if reading, ok := sample(previous, current); ok {
				reading.GPUs = attachNvidiaProcesses(pending, pendingGPUProcesses, processProbeOK)
				finishIluvatarProcesses(reading.GPUs, iluvatarProcsOK)
				reading.Cores = coreUsage(previousCores, cores)
				reading.NetworkInterface = primary
				if primary != previousPrimary {
					reading.ReceiveBytesPerSecond = 0
					reading.SendBytesPerSecond = 0
				}
				worker.publish(Result{Sample: reading, Details: pendingDetails})
				pendingDetails = nil
			}
		}
		previous, have = current, true
		previousPrimary = primary
		previousCores = cores
		cores = nil
		pending = nil
		pendingGPUProcesses = nil
		processProbeOK = false
		iluvatarProcsOK = false
		primary = ""
		return true
	})
	if worker.ctx.Err() != nil {
		return
	}
	switch {
	case fault != nil:
		err = fault
	case isClosed(stalled):
		err = ErrStalled
	case err == nil:
		err = ErrEnded
	}
	worker.publish(Result{Err: err})
}

func isClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// publish keeps the newest result in the one-slot channel. The worker is its
// only sender, so after dropping an unread result the send cannot block.
func (worker *Worker) publish(result Result) {
	result.Sample = worker.metrics.FilterSample(result.Sample)
	if result.Details != nil {
		d := worker.metrics.FilterDetails(*result.Details)
		result.Details = &d
	}
	for {
		select {
		case worker.results <- result:
			if worker.notify != nil {
				worker.notify()
			}
			return
		default:
		}
		select {
		case <-worker.results:
		default:
		}
	}
}
