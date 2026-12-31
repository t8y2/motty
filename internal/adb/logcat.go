package adb

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	ErrInvalidLogcatBuffer = errors.New("invalid ADB logcat buffer")
	ErrInvalidLogcatPID    = errors.New("invalid ADB logcat PID")
	ErrInvalidPackageName  = errors.New("invalid Android package or process name")
	ErrProcessNotFound     = errors.New("process not running on device")
)

const (
	logcatControlTimeout = 10 * time.Second
	logcatStderrLimit    = 4 << 10
	logcatProcessLimit   = 256 << 10
	logcatWaitDelay      = 2 * time.Second
)

// LogcatProcess describes one running process on an Android device.
type LogcatProcess struct {
	PID  int
	Name string
}

// LogcatBuffer identifies which Android log ring adb logcat reads or clears.
// Empty selects Android's default buffer set (main, system, crash on modern
// devices, and main, system on older ones).
type LogcatBuffer string

const (
	LogcatBufferDefault LogcatBuffer = ""
	LogcatBufferMain    LogcatBuffer = "main"
	LogcatBufferSystem  LogcatBuffer = "system"
	LogcatBufferCrash   LogcatBuffer = "crash"
)

// Valid reports whether buffer is a known logcat ring.
func (buffer LogcatBuffer) Valid() bool {
	switch buffer {
	case LogcatBufferDefault, LogcatBufferMain, LogcatBufferSystem, LogcatBufferCrash:
		return true
	default:
		return false
	}
}

// LogcatOptions configures one adb logcat stream.
type LogcatOptions struct {
	Buffer LogcatBuffer
	// PID restricts logcat to one device process via --pid=<pid> when > 0.
	PID int
}

// LogcatBufferUsesPIDFilter reports whether `--pid` can filter this buffer
// safely on the device. The default and crash buffers contain native crash
// tombstones written by crash_dump/debuggerd under the helper's PID, so
// server-side PID filtering would drop the entries for the target process.
func LogcatBufferUsesPIDFilter(buffer LogcatBuffer) bool {
	return buffer == LogcatBufferMain || buffer == LogcatBufferSystem
}

// LogcatArgs validates options and builds the arguments after `adb -s <serial>`.
func LogcatArgs(options LogcatOptions) ([]string, error) {
	if !options.Buffer.Valid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidLogcatBuffer, options.Buffer)
	}
	if options.PID < 0 {
		return nil, fmt.Errorf("%w: %d", ErrInvalidLogcatPID, options.PID)
	}
	args := make([]string, 0, 6)
	args = append(args, "logcat", "-v", "threadtime")
	if options.Buffer != LogcatBufferDefault {
		args = append(args, "-b", string(options.Buffer))
	}
	if options.PID > 0 && LogcatBufferUsesPIDFilter(options.Buffer) {
		args = append(args, "--pid="+strconv.Itoa(options.PID))
	}
	return args, nil
}

// ClearLogcatArgs validates buffer and builds the arguments after `adb -s <serial>`.
func ClearLogcatArgs(buffer LogcatBuffer) ([]string, error) {
	if !buffer.Valid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidLogcatBuffer, buffer)
	}
	if buffer != LogcatBufferDefault {
		return []string{"logcat", "-b", string(buffer), "-c"}, nil
	}
	return []string{"logcat", "-c"}, nil
}

// NormalizePackageName validates an Android package or process name (including
// multi-process suffixes such as com.example.app:remote) before passing it to
// pidof.
func NormalizePackageName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 256 || strings.HasPrefix(value, "-") {
		return "", false
	}
	for _, r := range value {
		if r > unicode.MaxASCII {
			return "", false
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '-' || r == ':' {
			continue
		}
		return "", false
	}
	return value, true
}

// ParsePIDs extracts positive, deduplicated process IDs from pidof output.
func ParsePIDs(output string) []int {
	fields := strings.Fields(output)
	if len(fields) == 0 {
		return nil
	}
	pids := make([]int, 0, len(fields))
	seen := make(map[int]struct{}, len(fields))
	for _, field := range fields {
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 0 {
			continue
		}
		if _, ok := seen[pid]; ok {
			continue
		}
		seen[pid] = struct{}{}
		pids = append(pids, pid)
	}
	if len(pids) == 0 {
		return nil
	}
	return pids
}

// StreamLogcat runs `adb -s <serial> logcat -v threadtime ...` and delivers
// each in-limit stdout line (including its trailing newline) to onLine.
//
// Oversized lines exceeding maxLineBytes are drained without interrupting the
// stream. The slice passed to onLine is reused across reads and must not be
// retained after onLine returns. onStart, when non-nil, is called as soon as
// the adb process has started. Returning false from onLine or canceling ctx
// terminates the adb subprocess cleanly and reaps it before StreamLogcat
// returns.
func (client Client) StreamLogcat(
	ctx context.Context,
	executable, serial string,
	options LogcatOptions,
	maxLineBytes int,
	onStart func(),
	onLine func([]byte) bool,
) error {
	if maxLineBytes <= 0 {
		return errors.New("adb logcat: line limit must be positive")
	}
	if onLine == nil {
		return errors.New("adb logcat: line callback is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	selector, ok := NormalizeSelector(serial)
	if !ok {
		return ErrInvalidSelector
	}
	if _, err := LogcatArgs(options); err != nil {
		return err
	}
	if executable == "" {
		var err error
		executable, err = client.Executable()
		if err != nil {
			return err
		}
	}

	attempt := options
	for {
		detectPIDReject := options.PID > 0 && attempt.PID > 0 && LogcatBufferUsesPIDFilter(options.Buffer)
		pidRejected, err := streamLogcatAttempt(ctx, executable, selector, attempt, maxLineBytes, detectPIDReject, onStart, onLine)
		// `--pid` exists from Android 7; older logcat rejects it (over stderr
		// on shell v2, or merged into stdout with exit 0/1 on Android 5/6
		// shell v1). Reset without the device-side filter and let the panel
		// filter by PID.
		if detectPIDReject && pidRejected && ctx.Err() == nil {
			attempt.PID = 0
			continue
		}
		return err
	}
}

func streamLogcatAttempt(
	ctx context.Context,
	executable, selector string,
	options LogcatOptions,
	maxLineBytes int,
	detectPIDReject bool,
	onStart func(),
	onLine func([]byte) bool,
) (pidRejected bool, result error) {
	logcatArgs, err := LogcatArgs(options)
	if err != nil {
		return false, err
	}
	opCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	args := make([]string, 0, 2+len(logcatArgs))
	args = append(args, "-s", selector)
	args = append(args, logcatArgs...)
	cmd := exec.CommandContext(opCtx, executable, args...)
	configureCommand(cmd)
	cmd.WaitDelay = logcatWaitDelay

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, fmt.Errorf("adb logcat: %w", err)
	}
	stderr := &limitedBuffer{limit: logcatStderrLimit}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("adb logcat: %w", err)
	}
	if onStart != nil {
		onStart()
	}

	delivered := false
	reader := bufio.NewReaderSize(stdout, max(maxLineBytes, 16))
	stopped, readErr := readLinesSkippingLong(reader, maxLineBytes, func(line []byte) bool {
		if detectPIDReject && !delivered {
			trimmed := strings.TrimSpace(string(line))
			if trimmed == "" {
				return true
			}
			if logcatPIDUnsupportedText(trimmed) {
				pidRejected = true
				return false
			}
		}
		delivered = true
		return onLine(line)
	})
	if stopped {
		cancel()
	}
	waitErr := cmd.Wait()

	if err := ctx.Err(); err != nil {
		return false, err
	}
	if pidRejected {
		return true, nil
	}
	if stopped {
		return false, nil
	}
	if waitErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			if detectPIDReject && !delivered && logcatPIDUnsupportedText(msg) {
				return true, nil
			}
			return false, fmt.Errorf("adb logcat: %w: %s", waitErr, msg)
		}
		return false, fmt.Errorf("adb logcat: %w", waitErr)
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return false, fmt.Errorf("adb logcat: %w", readErr)
	}
	return false, nil
}

func logcatPIDUnsupportedText(text string) bool {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.ToLower(strings.TrimSpace(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "--------- beginning of ") || looksLikeThreadtimePrefix(line) {
			return false
		}
		if strings.Contains(line, "--pid") ||
			strings.Contains(line, "unrecognized option") ||
			strings.Contains(line, "unknown option") ||
			strings.Contains(line, "invalid option") ||
			strings.HasPrefix(line, "usage: logcat") ||
			strings.HasPrefix(line, "usage:") {
			return true
		}
	}
	return false
}

// looksLikeThreadtimePrefix reports whether line starts with an `MM-DD ` or
// `YYYY-MM-DD ` date token so normal logcat output is never misread as a CLI
// option error.
func looksLikeThreadtimePrefix(line string) bool {
	isDigits := func(s string) bool {
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return len(s) > 0
	}
	if len(line) >= 6 && line[2] == '-' && line[5] == ' ' {
		return isDigits(line[0:2]) && isDigits(line[3:5])
	}
	if len(line) >= 11 && line[4] == '-' && line[7] == '-' && line[10] == ' ' {
		return isDigits(line[0:4]) && isDigits(line[5:7]) && isDigits(line[8:10])
	}
	return false
}

// ClearLogcat clears the device's logcat ring buffer (`adb -s <serial> logcat -c`).
func (client Client) ClearLogcat(ctx context.Context, executable, serial string, buffer LogcatBuffer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	selector, ok := NormalizeSelector(serial)
	if !ok {
		return ErrInvalidSelector
	}
	clearArgs, err := ClearLogcatArgs(buffer)
	if err != nil {
		return err
	}
	if executable == "" {
		executable, err = client.Executable()
		if err != nil {
			return err
		}
	}
	opCtx, cancel := context.WithTimeout(ctx, logcatControlTimeout)
	defer cancel()

	args := make([]string, 0, 2+len(clearArgs))
	args = append(args, "-s", selector)
	args = append(args, clearArgs...)
	cmd := exec.CommandContext(opCtx, executable, args...)
	configureCommand(cmd)
	cmd.WaitDelay = logcatWaitDelay

	out := &limitedBuffer{limit: logcatStderrLimit}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if msg := strings.TrimSpace(out.String()); msg != "" {
			return fmt.Errorf("adb logcat -c: %w: %s", err, msg)
		}
		return fmt.Errorf("adb logcat -c: %w", err)
	}
	return nil
}

// ResolvePackagePIDs resolves an Android package or process name to its active
// PID(s) on the device via `pidof`. It returns ErrProcessNotFound when pidof
// succeeds with no matches or exits 1 with no diagnostic output.
func (client Client) ResolvePackagePIDs(ctx context.Context, executable, serial, pkg string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	selector, ok := NormalizeSelector(serial)
	if !ok {
		return nil, ErrInvalidSelector
	}
	name, ok := NormalizePackageName(pkg)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrInvalidPackageName, pkg)
	}
	if executable == "" {
		var err error
		executable, err = client.Executable()
		if err != nil {
			return nil, err
		}
	}
	quoted, err := quote(name)
	if err != nil {
		return nil, err
	}

	opCtx, cancel := context.WithTimeout(ctx, logcatControlTimeout)
	defer cancel()

	cmd := exec.CommandContext(opCtx, executable, "-s", selector, "shell", "pidof "+quoted)
	configureCommand(cmd)
	cmd.WaitDelay = logcatWaitDelay

	stdout := &limitedBuffer{limit: logcatStderrLimit}
	stderr := &limitedBuffer{limit: logcatStderrLimit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	runErr := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}

	outText := strings.TrimSpace(stdout.String())
	errText := strings.TrimSpace(stderr.String())
	if runErr == nil {
		if pids := ParsePIDs(outText); len(pids) > 0 {
			return pids, nil
		}
		if outText != "" {
			return nil, fmt.Errorf("adb pidof: unexpected output: %s", outText)
		}
		return nil, ErrProcessNotFound
	}

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 && errText == "" && outText == "" {
		return nil, ErrProcessNotFound
	}
	msg := errText
	if msg == "" {
		msg = outText
	}
	if msg != "" {
		return nil, fmt.Errorf("adb pidof: %w: %s", runErr, msg)
	}
	return nil, fmt.Errorf("adb pidof: %w", runErr)
}

// ParseProcessList parses `ps -A -o PID,NAME` or legacy Android `ps` output
// into deduplicated processes sorted with Android package names first.
func ParseProcessList(output string) []LogcatProcess {
	lines := strings.Split(output, "\n")
	seen := make(map[int]struct{}, len(lines))
	procs := make([]LogcatProcess, 0, len(lines))
	for _, raw := range lines {
		fields := strings.Fields(raw)
		if len(fields) < 2 {
			continue
		}
		var pid int
		var name string
		if v, err := strconv.Atoi(fields[0]); err == nil && v > 0 {
			// `ps -A -o PID,NAME` format: "<pid> <name>"
			pid = v
			name = fields[len(fields)-1]
		} else if len(fields) >= 9 {
			// Legacy Android `ps` format: "USER PID PPID VSIZE RSS WCHAN PC S NAME"
			if v, err := strconv.Atoi(fields[1]); err == nil && v > 0 {
				pid = v
				name = fields[len(fields)-1]
			}
		}
		if pid <= 0 || name == "" || strings.HasPrefix(name, "[") {
			continue
		}
		if name == "ps" || name == "sh" || name == "/system/bin/sh" {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		procs = append(procs, LogcatProcess{PID: pid, Name: name})
	}
	sort.Slice(procs, func(i, j int) bool {
		iPkg := strings.ContainsRune(procs[i].Name, '.')
		jPkg := strings.ContainsRune(procs[j].Name, '.')
		if iPkg != jPkg {
			return iPkg
		}
		if procs[i].Name != procs[j].Name {
			return procs[i].Name < procs[j].Name
		}
		return procs[i].PID < procs[j].PID
	})
	return procs
}

// ListProcesses lists running processes on the device via `ps`.
func (client Client) ListProcesses(ctx context.Context, executable, serial string) ([]LogcatProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	selector, ok := NormalizeSelector(serial)
	if !ok {
		return nil, ErrInvalidSelector
	}
	if executable == "" {
		var err error
		executable, err = client.Executable()
		if err != nil {
			return nil, err
		}
	}

	opCtx, cancel := context.WithTimeout(ctx, logcatControlTimeout)
	defer cancel()

	run := func(command string) ([]LogcatProcess, error) {
		cmd := exec.CommandContext(opCtx, executable, "-s", selector, "shell", command)
		configureCommand(cmd)
		cmd.WaitDelay = logcatWaitDelay

		stdout := &limitedBuffer{limit: logcatProcessLimit}
		stderr := &limitedBuffer{limit: logcatStderrLimit}
		cmd.Stdout = stdout
		cmd.Stderr = stderr

		err := cmd.Run()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		procs := ParseProcessList(stdout.String())
		if err == nil || len(procs) > 0 {
			return procs, nil
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("adb ps: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("adb ps: %w", err)
	}

	// Older toolbox `ps` treats unknown options as process-name filters and
	// exits 0 with no rows, so decide by parsing the output instead of using
	// shell `||`.
	procs, err := run("ps -A -o PID,NAME")
	if err == nil && len(procs) > 0 {
		return procs, nil
	}
	legacy, legacyErr := run("ps")
	if legacyErr == nil {
		return legacy, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, legacyErr
}

// readLinesSkippingLong mirrors sshconn's oversized-line tolerance: complete
// lines up to maxLineBytes (and any final non-empty partial line within limit)
// are handed to onLine; lines exceeding maxLineBytes are discarded without
// interrupting the stream.
func readLinesSkippingLong(reader *bufio.Reader, maxLineBytes int, onLine func([]byte) bool) (stopped bool, err error) {
	discarding := false
	for {
		data, readErr := reader.ReadSlice('\n')
		full := errors.Is(readErr, bufio.ErrBufferFull)
		if full || len(data) > maxLineBytes {
			discarding = true
		}
		if full {
			continue
		}
		if !discarding && len(data) != 0 && !onLine(data) {
			return true, nil
		}
		discarding = false
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return false, nil
			}
			return false, readErr
		}
	}
}

// limitedBuffer captures at most limit bytes so a long-lived child process
// writing diagnostics to stderr cannot grow memory without bound.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
