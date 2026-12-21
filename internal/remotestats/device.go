package remotestats

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DeviceVendor is the command language a network device's command line
// speaks. The zero value is a device the monitor has no commands for.
type DeviceVendor uint8

const (
	DeviceVendorUnknown DeviceVendor = iota
	// DeviceVRP is Huawei's Versatile Routing Platform: display commands.
	DeviceVRP
	// DeviceIOS is Cisco IOS and its IOS-XE descendants: show commands.
	DeviceIOS
	// DeviceComware is H3C's Comware: display commands on an angle-bracket
	// prompt, with paging disabled by the current user's screen-length switch.
	DeviceComware
)

func (vendor DeviceVendor) String() string {
	switch vendor {
	case DeviceVRP:
		return "VRP"
	case DeviceIOS:
		return "IOS"
	case DeviceComware:
		return "Comware"
	}
	return "unknown device"
}

// ConsoleOpener opens one command line on a network device. The SSH
// connection implements it: the monitor types the device's own display
// commands into a channel of its own, never into the user's terminal.
type ConsoleOpener interface {
	OpenConsole(context.Context) (io.ReadWriteCloser, error)
}

// DeviceDiagnostics keeps the reason for each failed step separate from the
// worker's retry policy. Never carry console output or SSH error text here.
type DeviceDiagnostics struct {
	Console, Prompt, Paging DeviceFailure
	CPU, Memory, Interfaces DeviceFailure
}

// DeviceFailure is zero for a step that succeeded or was not attempted.
type DeviceFailure uint8

const (
	DeviceOpenFailed DeviceFailure = iota + 1
	DeviceRefused
	DeviceTimeout
	DeviceEnded
	DeviceOutputLimit
	DeviceEmpty
	DeviceUnrecognized
)

func deviceFailure(err error) DeviceFailure {
	switch {
	case errors.Is(err, ErrStalled), errors.Is(err, context.DeadlineExceeded):
		return DeviceTimeout
	case errors.Is(err, ErrEnded), errors.Is(err, io.EOF):
		return DeviceEnded
	case errors.Is(err, ErrMalformed):
		// The console reader reports ErrMalformed only at its byte limit.
		return DeviceOutputLimit
	default:
		return DeviceOpenFailed
	}
}

func deviceParseFailure(output []byte) DeviceFailure {
	if len(bytes.TrimSpace(output)) == 0 {
		return DeviceEmpty
	}
	return DeviceUnrecognized
}

// The device sampler reads three commands in a row over one CLI session. The
// limits bound a device that answers slowly or prints without end rather than
// letting one reading hang the monitor.
const (
	devicePromptTimeout  = 10 * time.Second
	deviceCommandTimeout = 8 * time.Second
	// deviceInterfaceTimeout and deviceInterfaceOutputLimit are larger than
	// the other probes': a multi-slot chassis prints a long detailed block per
	// physical port, which can take longer and run past a small byte cap while
	// still being one legitimate reading.
	deviceInterfaceTimeout     = 20 * time.Second
	deviceOutputLimit          = 512 << 10
	deviceInterfaceOutputLimit = 4 << 20
	deviceOpenAttempts         = 3
	// deviceInterfaceLimit bounds the ports one reading lists: a full chassis
	// with several line cards fits, an endless logical-interface list does not.
	deviceInterfaceLimit = 512
)

// deviceCommands is one vendor's three probes, in the order they run.
type deviceCommands struct {
	cpu, memory, interfaces string
}

func commandsFor(vendor DeviceVendor) (deviceCommands, bool) {
	switch vendor {
	case DeviceVRP:
		return deviceCommands{cpu: "display cpu-usage", memory: "display memory-usage", interfaces: "display interface"}, true
	case DeviceIOS:
		return deviceCommands{cpu: "show processes cpu", memory: "show memory statistics", interfaces: "show interfaces"}, true
	case DeviceComware:
		return deviceCommands{cpu: "display cpu-usage", memory: "display memory", interfaces: "display interface"}, true
	}
	return deviceCommands{}, false
}

// StartDeviceConsole samples a network device's command line at the given
// interval. The opener is the connection's extra console channel; the worker
// owns it for as long as sampling runs and closes it when it stops.
func StartDeviceConsole(opener ConsoleOpener, notify func(), vendor DeviceVendor, seconds int, selected ...Metrics) *Worker {
	if opener == nil {
		return nil
	}
	if _, ok := commandsFor(vendor); !ok {
		return nil
	}
	if !validInterval(seconds) {
		seconds = 5
	}
	worker := newWorker(nil, notify, "", kindDevice)
	worker.opener, worker.vendor = opener, vendor
	worker.metrics = selection(selected)
	go worker.runDevice(time.Duration(seconds) * time.Second)
	return worker
}

// runDevice is the device console's sampling loop. A command that does not
// return closes the console and the next reading opens a clean one: a device
// whose pager or prompt state is out of step cannot be trusted with the next
// command on the same channel.
func (worker *Worker) runDevice(interval time.Duration) {
	defer close(worker.done)
	defer close(worker.results)

	var console *consoleSession
	defer func() {
		if console != nil {
			console.Close()
		}
	}()
	failures := 0
	for {
		if worker.ctx.Err() != nil {
			return
		}
		if console == nil {
			opened, diagnostics, err := openDeviceConsole(worker.ctx, worker.opener, worker.vendor)
			if err != nil {
				if worker.ctx.Err() != nil {
					return
				}
				failures++
				if failures >= deviceOpenAttempts {
					worker.publish(Result{Err: deviceOpenFailure(err), Device: diagnostics})
					return
				}
				if !waitDeviceInterval(worker.ctx, interval) {
					return
				}
				continue
			}
			console = opened
		}
		result, parsed, err := readDevice(worker.ctx, console, worker.vendor, worker.metrics)
		if err != nil || parsed == 0 {
			console.Close()
			console = nil
			if worker.ctx.Err() != nil {
				return
			}
		}
		if parsed == 0 {
			failures++
			if failures >= deviceOpenAttempts {
				if err == nil {
					err = ErrUnsupported
				}
				worker.publish(Result{Err: err, Device: result.Device})
				return
			}
			if !waitDeviceInterval(worker.ctx, interval) {
				return
			}
			continue
		}
		// A failed command invalidates the console, not earlier readings.
		// Keep the failure beside those readings without terminating the worker.
		failures = 0
		worker.publish(result)
		if !waitDeviceInterval(worker.ctx, interval) {
			return
		}
	}
}

// deviceOpenFailure names a console that opened but never showed a prompt the
// vendor would print: that is a device the monitor cannot read, not a network
// fault to retry forever.
func deviceOpenFailure(err error) error {
	if errors.Is(err, ErrStalled) || errors.Is(err, ErrMalformed) {
		return ErrUnsupported
	}
	return err
}

func waitDeviceInterval(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// readDevice runs the vendor's probes and turns their output into one reading.
// parsed counts the probes that produced a figure; a device that produced none
// is not sampled as an empty host.
func readDevice(ctx context.Context, console *consoleSession, vendor DeviceVendor, metrics Metrics) (Result, int, error) {
	commands, ok := commandsFor(vendor)
	if !ok {
		return Result{}, 0, ErrUnsupported
	}
	result := Result{Sample: Sample{CPUUnavailable: true, NetworkUnavailable: true}, Details: &Details{LoadUnavailable: true}}
	sample := &result.Sample
	parsed := 0
	if metrics&CPU != 0 {
		output, err := console.command(ctx, commands.cpu, deviceCommandTimeout, deviceOutputLimit)
		if err != nil {
			result.Device.CPU = deviceFailure(err)
			return result, parsed, err
		}
		if percent, ok := parseDeviceCPU(vendor, output); ok {
			sample.CPUPercent, sample.CPUUnavailable = percent, false
			parsed++
		} else {
			result.Device.CPU = deviceParseFailure(output)
		}
	}
	if metrics&Memory != 0 {
		output, err := console.command(ctx, commands.memory, deviceCommandTimeout, deviceOutputLimit)
		if err != nil {
			result.Device.Memory = deviceFailure(err)
			return result, parsed, err
		}
		if used, total, ok := parseDeviceMemory(vendor, output); ok {
			sample.MemoryUsedBytes, sample.MemoryTotalBytes = used, total
			parsed++
		} else {
			result.Device.Memory = deviceParseFailure(output)
		}
	}
	if metrics&NetworkIO != 0 {
		output, err := console.command(ctx, commands.interfaces, deviceInterfaceTimeout, deviceInterfaceOutputLimit)
		if err != nil {
			result.Device.Interfaces = deviceFailure(err)
			return result, parsed, err
		}
		networks := parseDeviceInterfaces(vendor, output)
		if len(networks) > 0 {
			result.Details.Networks = networks
			var receive, send uint64
			for _, network := range networks {
				receive += network.ReceivePerSecond
				send += network.SendPerSecond
			}
			sample.ReceiveBytesPerSecond, sample.SendBytesPerSecond = receive, send
			sample.NetworkUnavailable = false
			parsed++
		} else {
			result.Device.Interfaces = deviceParseFailure(output)
		}
	}
	return result, parsed, nil
}

// consoleSession is one device CLI session and the bytes it has told us since
// the last command. A device prints its prompt whenever it is ready, so the
// prompt seen at the start is the completion signal for every later command.
type consoleSession struct {
	conn   io.ReadWriteCloser
	ctx    context.Context
	chunks chan []byte
	prompt string
}

func openDeviceConsole(ctx context.Context, opener ConsoleOpener, vendor DeviceVendor) (*consoleSession, DeviceDiagnostics, error) {
	conn, err := opener.OpenConsole(ctx)
	if err != nil {
		return nil, DeviceDiagnostics{Console: deviceFailure(err)}, err
	}
	console := &consoleSession{conn: conn, ctx: ctx, chunks: make(chan []byte, 64)}
	go console.read()
	prompt, err := console.waitPrompt(vendor)
	if err != nil {
		_ = conn.Close()
		return nil, DeviceDiagnostics{Prompt: deviceFailure(err)}, err
	}
	console.prompt = prompt
	// Paging would stop a long interface list at a More prompt in the middle of
	// a reading. The vendors' per-session switches are not available in every
	// view, so a refusal is harmless: the pager itself is answered below.
	if _, err := console.command(ctx, pagingCommand(vendor), deviceCommandTimeout, deviceOutputLimit); err != nil {
		_ = conn.Close()
		return nil, DeviceDiagnostics{Paging: deviceFailure(err)}, err
	}
	return console, DeviceDiagnostics{}, nil
}

// pagingCommand disables paging for this console's session only; none of these
// commands changes the device's saved configuration.
func pagingCommand(vendor DeviceVendor) string {
	switch vendor {
	case DeviceIOS:
		return "terminal length 0"
	case DeviceComware:
		return "screen-length disable"
	}
	return "screen-length 0 temporary"
}

func (console *consoleSession) read() {
	defer close(console.chunks)
	buffer := make([]byte, 4096)
	for {
		n, err := console.conn.Read(buffer)
		if n > 0 {
			chunk := append([]byte(nil), buffer[:n]...)
			select {
			case console.chunks <- chunk:
			case <-console.ctx.Done():
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// waitPrompt reads the login banner until the device draws its prompt.
func (console *consoleSession) waitPrompt(vendor DeviceVendor) (string, error) {
	timer := time.NewTimer(devicePromptTimeout)
	defer timer.Stop()
	var raw []byte
	for {
		select {
		case chunk, ok := <-console.chunks:
			if !ok {
				if console.ctx.Err() != nil {
					return "", console.ctx.Err()
				}
				return "", ErrEnded
			}
			raw = append(raw, chunk...)
			if len(raw) > deviceOutputLimit {
				return "", ErrMalformed
			}
			if prompt, ok := findDevicePrompt(raw, vendor); ok {
				return prompt, nil
			}
		case <-timer.C:
			return "", ErrStalled
		case <-console.ctx.Done():
			return "", console.ctx.Err()
		}
	}
}

// command types one command line and returns what the device printed before
// its prompt came back. Anything after the prompt is asynchronous device
// output and is dropped with the rest of the read.
func (console *consoleSession) command(ctx context.Context, command string, timeout time.Duration, limit int) ([]byte, error) {
	console.drain()
	if _, err := io.WriteString(console.conn, command+"\r"); err != nil {
		return nil, ErrEnded
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	raw := make([]byte, 0, 4096)
	answered := 0
	for {
		select {
		case chunk, ok := <-console.chunks:
			if !ok {
				return nil, ErrEnded
			}
			raw = append(raw, chunk...)
			if len(raw) > limit {
				return nil, ErrMalformed
			}
			if markers := len(pagerMarkers.FindAll(raw, -1)); markers > answered {
				for ; answered < markers; answered++ {
					if _, err := io.WriteString(console.conn, " "); err != nil {
						return nil, ErrEnded
					}
				}
			}
			if at := promptAtLineStart(raw, console.prompt); at >= 0 {
				return cleanConsoleOutput(raw[:at], command), nil
			}
		case <-timer.C:
			return nil, ErrStalled
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// drain drops what the device printed while no command was running: its log
// records and the prompt line the previous command ended on.
func (console *consoleSession) drain() {
	for {
		select {
		case _, ok := <-console.chunks:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

func (console *consoleSession) Close() {
	if console == nil {
		return
	}
	_ = console.conn.Close()
}

// Prompt shapes. A device draws its hostname in one of these at the start of a
// line; a log record, which may be printed on the prompt's own line, does not
// have one of these shapes.
var (
	deviceVRPUserPrompt   = regexp.MustCompile(`(?m)^<[^<>\s]{1,64}>`)
	deviceVRPSystemPrompt = regexp.MustCompile(`(?m)^\[[^\[\]\s]{1,64}\]`)
	deviceIOSPrompt       = regexp.MustCompile(`(?m)^[A-Za-z0-9_.:-]{1,64}[#>]`)
)

// findDevicePrompt returns the last prompt the banner drew. The prompt is the
// last thing a device prints before it waits, so the last match is the one the
// next command will end at. VRP's user view is preferred: a fresh command line
// starts there, and its angle brackets cannot be confused with a kernel
// record's square ones.
func findDevicePrompt(raw []byte, vendor DeviceVendor) (string, bool) {
	switch vendor {
	case DeviceVRP, DeviceComware:
		if matches := deviceVRPUserPrompt.FindAll(raw, -1); len(matches) > 0 {
			return string(matches[len(matches)-1]), true
		}
		if matches := deviceVRPSystemPrompt.FindAll(raw, -1); len(matches) > 0 {
			return string(matches[len(matches)-1]), true
		}
	case DeviceIOS:
		if matches := deviceIOSPrompt.FindAll(raw, -1); len(matches) > 0 {
			return string(matches[len(matches)-1]), true
		}
	}
	return "", false
}

// promptAtLineStart finds the prompt when it is the first text on its line:
// the device's echo and output precede it, and a log record printed after it
// starts on the same line and must not hide it.
func promptAtLineStart(raw []byte, prompt string) int {
	if prompt == "" {
		return -1
	}
	for offset := 0; offset < len(raw); {
		index := bytes.Index(raw[offset:], []byte(prompt))
		if index < 0 {
			return -1
		}
		at := offset + index
		if onlyControlsBefore(raw, at) {
			return at
		}
		offset = at + len(prompt)
	}
	return -1
}

// onlyControlsBefore reports whether the bytes between the start of the line
// and at hold nothing but control sequences and spaces.
func onlyControlsBefore(raw []byte, at int) bool {
	start := bytes.LastIndexAny(raw[:at], "\r\n") + 1
	prefix := consoleControls.ReplaceAll(raw[start:at], nil)
	return len(bytes.TrimSpace(prefix)) == 0
}

var (
	consoleControls = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	pagerMarkers    = regexp.MustCompile(`(?i)--+[ \t]*more[ \t]*--+`)
)

// cleanConsoleOutput turns one command's raw output into the lines a parser
// reads: the echo of the command and the terminal's control sequences removed.
func cleanConsoleOutput(raw []byte, command string) []byte {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = consoleControls.ReplaceAllString(text, "")
	text = strings.ReplaceAll(text, "\b", "")
	text = strings.ReplaceAll(text, "\x00", "")
	text = pagerMarkers.ReplaceAllString(text, "")
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.TrimSpace(line) == strings.TrimSpace(command) {
			lines = append(lines[:index], lines[index+1:]...)
		}
		break
	}
	return []byte(strings.Join(lines, "\n"))
}

// The parsers below read the vendors' own output. Each returns false when the
// output does not carry the figure, so a command the device rejected leaves
// that metric unavailable instead of inventing a value.

var (
	vrpCPU              = regexp.MustCompile(`(?im)^[ \t]*CPU[ \t]+usage\b[^:\r\n]*:[ \t]*([0-9]+(?:\.[0-9]+)?)[ \t]*%`)
	iosCPU              = regexp.MustCompile(`(?im)^CPU utilization for five seconds:[ \t]*([0-9]+(?:\.[0-9]+)?)%`)
	comwareCPUInline    = regexp.MustCompile(`(?im)^[^\r\n]*CPU(?:[ \t]+[0-9]+)?[ \t]+usage[ \t]*:[ \t]*([0-9]+(?:\.[0-9]+)?)%[ \t]+in[ \t]+last[ \t]+5[ \t]+seconds`)
	comwareCPUContinued = regexp.MustCompile(`(?im)^[^\r\n]*CPU(?:[ \t]+[0-9]+)?[ \t]+usage[ \t]*:[ \t]*\r?\n[ \t]*([0-9]+(?:\.[0-9]+)?)%[ \t]+in[ \t]+last[ \t]+5[ \t]+seconds`)
	comwareMemorySlot   = regexp.MustCompile(`(?im)^[ \t]*Mem[ \t]*:[ \t]*([0-9]+)[ \t]+([0-9]+)(?:[ \t]|$)`)
	comwareMemoryTotal  = regexp.MustCompile(`(?im)^[ \t]*System[ \t]+Total[ \t]+Memory\(bytes\)[ \t]*:[ \t]*([0-9]+)`)
	comwareMemoryUsed   = regexp.MustCompile(`(?im)^[ \t]*Total[ \t]+Used[ \t]+Memory\(bytes\)[ \t]*:[ \t]*([0-9]+)`)
)

func parseDeviceCPU(vendor DeviceVendor, output []byte) (float64, bool) {
	if vendor == DeviceComware {
		return parseComwareCPU(output)
	}
	pattern := vrpCPU
	if vendor == DeviceIOS {
		pattern = iosCPU
	}
	match := pattern.FindSubmatch(output)
	if match == nil {
		return 0, false
	}
	percent, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil || percent < 0 || percent > 100 {
		return 0, false
	}
	return percent, true
}

// parseComwareCPU keeps the busiest card's latest five-second rate. A chassis
// reports one figure per slot (and sometimes per CPU), so averaging would hide
// a hot line card behind idle supervisors or an empty slot.
func parseComwareCPU(output []byte) (float64, bool) {
	var busiest float64
	found := false
	for _, pattern := range []*regexp.Regexp{comwareCPUInline, comwareCPUContinued} {
		for _, match := range pattern.FindAllSubmatch(output, -1) {
			percent, err := strconv.ParseFloat(string(match[1]), 64)
			if err != nil || percent < 0 || percent > 100 {
				continue
			}
			if !found || percent > busiest {
				busiest, found = percent, true
			}
		}
	}
	return busiest, found
}

var (
	vrpMemoryTotal = regexp.MustCompile(`(?im)^[ \t]*System[ \t]+Total[ \t]+Memory[ \t]+Is[ \t]*:[ \t]*([0-9]+)[ \t]*([A-Za-z]*)`)
	vrpMemoryUsed  = regexp.MustCompile(`(?im)^[ \t]*Total[ \t]+(?:Memory[ \t]+Used|Used[ \t]+Memory)[ \t]+Is[ \t]*:[ \t]*([0-9]+)[ \t]*([A-Za-z]*)`)
	iosMemoryPool  = regexp.MustCompile(`(?im)^[ \t]*(?:Processor|I/O)[ \t]+[0-9A-Fa-f]+[ \t]+([0-9]+)[ \t]+([0-9]+)(?:[ \t]|$)`)
)

func parseDeviceMemory(vendor DeviceVendor, output []byte) (used, total uint64, ok bool) {
	if vendor == DeviceIOS {
		matches := iosMemoryPool.FindAllSubmatch(output, -1)
		for _, match := range matches {
			poolTotal, err := strconv.ParseUint(string(match[1]), 10, 64)
			if err != nil {
				continue
			}
			poolUsed, err := strconv.ParseUint(string(match[2]), 10, 64)
			if err != nil {
				continue
			}
			total += poolTotal
			used += poolUsed
		}
		return used, total, total > 0
	}
	if vendor == DeviceComware {
		return parseComwareMemory(output)
	}
	totalMatch := vrpMemoryTotal.FindSubmatch(output)
	usedMatch := vrpMemoryUsed.FindSubmatch(output)
	if totalMatch == nil || usedMatch == nil {
		return 0, 0, false
	}
	totalValue, err := strconv.ParseUint(string(totalMatch[1]), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	usedValue, err := strconv.ParseUint(string(usedMatch[1]), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	totalValue *= memoryUnitScale(string(totalMatch[2]))
	usedValue *= memoryUnitScale(string(usedMatch[2]))
	if totalValue == 0 || usedValue > totalValue {
		return 0, 0, false
	}
	return usedValue, totalValue, true
}

// parseComwareMemory supports the V7 per-slot table and the V5 summary seen on
// S7500/S7506 chassis. Each Mem row is one card, so summing the rows describes
// the whole chassis while leaving LowMem and HighMem out to avoid counting the
// same physical memory twice.
func parseComwareMemory(output []byte) (used, total uint64, ok bool) {
	for _, match := range comwareMemorySlot.FindAllSubmatch(output, -1) {
		slotTotal, err := strconv.ParseUint(string(match[1]), 10, 64)
		if err != nil {
			continue
		}
		slotUsed, err := strconv.ParseUint(string(match[2]), 10, 64)
		if err != nil {
			continue
		}
		total += slotTotal << 10
		used += slotUsed << 10
	}
	if total == 0 || used > total {
		total, used = 0, 0
	}
	if total > 0 {
		return used, total, true
	}

	totalMatch := comwareMemoryTotal.FindSubmatch(output)
	usedMatch := comwareMemoryUsed.FindSubmatch(output)
	if totalMatch == nil || usedMatch == nil {
		return 0, 0, false
	}
	total, err := strconv.ParseUint(string(totalMatch[1]), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	used, err = strconv.ParseUint(string(usedMatch[1]), 10, 64)
	if err != nil || total == 0 || used > total {
		return 0, 0, false
	}
	return used, total, true
}

func memoryUnitScale(unit string) uint64 {
	switch strings.ToLower(unit) {
	case "", "b", "byte", "bytes":
		return 1
	case "k", "kb", "kbyte", "kbytes", "kib":
		return 1 << 10
	case "m", "mb", "mbyte", "mbytes", "mib":
		return 1 << 20
	case "g", "gb", "gbyte", "gbytes", "gib":
		return 1 << 30
	}
	return 1
}

// A port is an interface the device forwards frames on. Logical interfaces
// (VLANs, loopbacks, trunks and tunnels) are left out of both the list and the
// total: a VLAN interface carries the same frames as its member ports, so
// adding it would count them twice.
var (
	vrpPortPrefixes = []string{"gigabitethernet", "xgigabitethernet", "multige", "fastethernet", "ethernet", "10ge", "25ge", "40ge", "100ge", "5ge", "2.5ge", "xge", "ge"}
	iosPortPrefixes = []string{"gigabitethernet", "tengigabitethernet", "twentynetgygige", "twentyfivegige", "fortygigabitethernet", "hundredgige", "twogigabitethernet", "fivegigabitethernet", "appgigabitethernet", "fastethernet", "ethernet", "serial", "gi", "te", "fo", "tw", "fi", "hu", "fa", "et", "se"}
	// Comware exposes full and abbreviated physical port names. Link aggregation
	// and VLAN interfaces are deliberately absent: their traffic duplicates the
	// member ports' counters.
	comwarePortPrefixes = []string{"gigabitethernet", "ten-gigabitethernet", "twenty-fivegige", "twentyfivegige", "fortygige", "hundredgige", "m-gigabitethernet", "m-ge", "ge", "xge", "fge", "hge"}
)

func isDevicePort(name string, prefixes []string) bool {
	lower := strings.ToLower(name)
	if strings.ContainsRune(lower, ':') {
		return false
	}
	// A subinterface's dot follows the port number (`GigabitEthernet0/0/1.100`),
	// while a rate interface's dot is part of its type (`2.5GE0/0/1`).
	tail := lower
	if slash := strings.LastIndex(tail, "/"); slash >= 0 {
		tail = tail[slash+1:]
	}
	if strings.ContainsRune(tail, '.') {
		return false
	}
	for _, prefix := range prefixes {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := lower[len(prefix):]
		return rest != "" && rest[0] >= '0' && rest[0] <= '9'
	}
	return false
}

var (
	vrpInterfaceHeader = regexp.MustCompile(`(?im)^[ \t]*([A-Za-z0-9][A-Za-z0-9/.-]*)[ \t]+current state[ \t]*:[ \t]*(?:UP|DOWN)\b`)
	vrpInputRate       = regexp.MustCompile(`(?im)^[ \t]*Last 300 seconds input rate[ \t]+([0-9]+)[ \t]+bits/sec`)
	vrpOutputRate      = regexp.MustCompile(`(?im)^[ \t]*Last 300 seconds output rate[ \t]+([0-9]+)[ \t]+bits/sec`)
	vrpInputBytes      = regexp.MustCompile(`(?im)^[ \t]*Input:[ \t]*[0-9]+[ \t]+packets,[ \t]*([0-9]+)[ \t]+bytes`)
	vrpOutputBytes     = regexp.MustCompile(`(?im)^[ \t]*Output:[ \t]*[0-9]+[ \t]+packets,[ \t]*([0-9]+)[ \t]+bytes`)

	iosInterfaceHeader = regexp.MustCompile(`(?im)^([A-Za-z0-9][A-Za-z0-9/.-]*)[ \t]+is[ \t]+(?:administratively[ \t]+down|up|down|deleted),[ \t]*line[ \t]+protocol[ \t]+is[ \t]+(?:up|down)`)
	iosInputRate       = regexp.MustCompile(`(?im)^[ \t]*[0-9]+[ \t]+(?:minute|second)[ \t]+input[ \t]+rate[ \t]+([0-9]+)[ \t]+bits/sec`)
	iosOutputRate      = regexp.MustCompile(`(?im)^[ \t]*[0-9]+[ \t]+(?:minute|second)[ \t]+output[ \t]+rate[ \t]+([0-9]+)[ \t]+bits/sec`)
	iosInputBytes      = regexp.MustCompile(`(?im)^[ \t]*[0-9]+[ \t]+packets[ \t]+input,[ \t]*([0-9]+)[ \t]+bytes`)
	iosOutputBytes     = regexp.MustCompile(`(?im)^[ \t]*[0-9]+[ \t]+packets[ \t]+output,[ \t]*([0-9]+)[ \t]+bytes`)

	// Comware V5 prints the name and current state on one line; Comware V7
	// prints the name on its own line and "Current state:" below it. Earlier
	// V7 releases put the state in the V5 layout too, so both forms are read.
	comwareInterfaceHeader = regexp.MustCompile(`(?im)^[ \t]*([A-Za-z][A-Za-z0-9/.-]*)(?:[ \t]*\r?\n[ \t]*Current|[ \t]+current)[ \t]+state[ \t]*:[^\r\n]*`)
	comwareInputRate       = regexp.MustCompile(`(?im)^[ \t]*Last[ \t]+[0-9]+[ \t]+seconds?[ \t]+input(?:[ \t]+rate)?[ \t]*:?[ \t]*[^\r\n]*?([0-9]+)[ \t]+bytes/sec`)
	comwareOutputRate      = regexp.MustCompile(`(?im)^[ \t]*Last[ \t]+[0-9]+[ \t]+seconds?[ \t]+output(?:[ \t]+rate)?[ \t]*:?[ \t]*[^\r\n]*?([0-9]+)[ \t]+bytes/sec`)
	comwareInputBytes      = regexp.MustCompile(`(?im)^[ \t]*(?:Input(?:[ \t]*\(total\))?[ \t]*:[ \t]*[0-9]+[ \t]+packets|[0-9]+[ \t]+packets[ \t]+input)[ \t]*,[ \t]*([0-9]+)[ \t]+bytes`)
	comwareOutputBytes     = regexp.MustCompile(`(?im)^[ \t]*(?:Output(?:[ \t]*\(total\))?[ \t]*:[ \t]*[0-9]+[ \t]+packets|[0-9]+[ \t]+packets[ \t]+output)[ \t]*,[ \t]*([0-9]+)[ \t]+bytes`)
)

type deviceInterfaceBlock struct {
	name     string
	input    uint64
	output   uint64
	inBytes  uint64
	outBytes uint64
	hasRate  bool
	hasBytes bool
}

// parseDeviceInterfaces lists the physical ports and the rates their vendor
// reports for them. The vendors already compute the rates over a fixed
// interval, so no second reading is needed here.
func parseDeviceInterfaces(vendor DeviceVendor, output []byte) []Network {
	var blocks []deviceInterfaceBlock
	header, inputRate, outputRate, inputBytes, outputBytes := vrpInterfaceHeader, vrpInputRate, vrpOutputRate, vrpInputBytes, vrpOutputBytes
	prefixes := vrpPortPrefixes
	switch vendor {
	case DeviceIOS:
		header, inputRate, outputRate, inputBytes, outputBytes = iosInterfaceHeader, iosInputRate, iosOutputRate, iosInputBytes, iosOutputBytes
		prefixes = iosPortPrefixes
	case DeviceComware:
		header, inputRate, outputRate, inputBytes, outputBytes = comwareInterfaceHeader, comwareInputRate, comwareOutputRate, comwareInputBytes, comwareOutputBytes
		prefixes = comwarePortPrefixes
	}

	// One pass over the lines keeps each rate with the interface header it
	// followed, whichever order the vendor prints its fields in.
	headers := header.FindAllSubmatchIndex(output, -1)
	for index, match := range headers {
		name := string(output[match[2]:match[3]])
		if !isDevicePort(name, prefixes) {
			continue
		}
		start, end := match[1], len(output)
		if index+1 < len(headers) {
			end = headers[index+1][0]
		}
		block := deviceInterfaceBlock{name: name}
		section := output[start:end]
		if rate := inputRate.FindSubmatch(section); rate != nil {
			block.input, _ = strconv.ParseUint(string(rate[1]), 10, 64)
			block.hasRate = true
		}
		if rate := outputRate.FindSubmatch(section); rate != nil {
			block.output, _ = strconv.ParseUint(string(rate[1]), 10, 64)
			block.hasRate = true
		}
		if match := inputBytes.FindSubmatch(section); match != nil {
			block.inBytes, _ = strconv.ParseUint(string(match[1]), 10, 64)
			block.hasBytes = true
		}
		if match := outputBytes.FindSubmatch(section); match != nil {
			block.outBytes, _ = strconv.ParseUint(string(match[1]), 10, 64)
			block.hasBytes = true
		}
		if !block.hasRate && !block.hasBytes {
			continue
		}
		if len(blocks) == deviceInterfaceLimit {
			break
		}
		blocks = append(blocks, block)
	}

	networks := make([]Network, 0, len(blocks))
	for _, block := range blocks {
		network := Network{Name: block.name}
		network.Received, network.Sent = block.inBytes, block.outBytes
		network.TotalsUnavailable = !block.hasBytes
		if block.hasRate {
			network.ReceivePerSecond, network.SendPerSecond = block.input/8, block.output/8
			if vendor == DeviceComware {
				network.ReceivePerSecond, network.SendPerSecond = block.input, block.output
			}
			network.HasRate = true
		}
		networks = append(networks, network)
	}
	return networks
}
