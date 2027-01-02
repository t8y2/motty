// Package adb drives the Android Debug Bridge installed on the user's
// computer. It owns no UI and no file semantics: Motty saves a device selector
// as a host, opens a shell over adb, and asks Runner for the commands and
// streams its file backend needs.
package adb

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"motty/internal/device"
)

var (
	ErrADBNotFound     = errors.New("adb executable not found")
	ErrScrcpyNotFound  = errors.New("scrcpy executable not found")
	ErrInvalidSelector = errors.New("invalid ADB device selector")
	ErrConnectFailed   = errors.New("adb could not connect the wireless selector")
)

const discoveryTimeout = 5 * time.Second

// commandTimeout bounds one non-interactive adb command. A listing of a very
// large directory is still one shell command, and adb gives up at nothing.
const commandTimeout = 2 * time.Minute

// Device is one row of adb devices -l. State is the state reported by adb,
// such as "device", "offline" or "unauthorized".
type Device = device.Device

// Client runs the user's adb and scrcpy executables. Empty paths are resolved
// from PATH, the Android SDK environment, standard platform install locations,
// and (on Unix) the user's login shell environment.
type Client struct {
	ADB    string
	Scrcpy string
}

// NormalizeSelector validates an ADB USB serial, mDNS name or host:port
// selector. A selector is passed as one argument, never through a shell.
func NormalizeSelector(value string) (string, bool) {
	return device.NormalizeSelector(value)
}

// Launch opens scrcpy in its own window for selector. The child is reaped when
// it exits and is deliberately not tied to a connection: closing Motty must not
// kill a mirror window already open.
func (client Client) Launch(selector string) error {
	selector, ok := NormalizeSelector(selector)
	if !ok {
		return ErrInvalidSelector
	}
	adbExecutable, err := client.Executable()
	if err != nil {
		return err
	}
	executable, err := client.ScrcpyExecutable()
	if err != nil {
		return err
	}
	if IsNetworkSelector(selector) {
		if err := client.Connect(context.Background(), selector); err != nil {
			return err
		}
	}
	command := scrcpyCommand(executable, selector)
	command.Env = envWithADB(adbExecutable)
	configureCommand(command)
	if err := command.Start(); err != nil {
		return fmt.Errorf("start scrcpy: %w", err)
	}
	go func() { _ = command.Wait() }()
	return nil
}

// ScrcpyExecutable resolves the scrcpy program this computer has.
func (client Client) ScrcpyExecutable() (string, error) {
	if client.Scrcpy != "" {
		return client.Scrcpy, nil
	}
	if executable, err := exec.LookPath("scrcpy"); err == nil {
		return executable, nil
	}
	home, _ := os.UserHomeDir()
	for _, path := range scrcpyFallbackPaths(runtime.GOOS, home) {
		if isExecutableFile(path, runtime.GOOS) {
			return path, nil
		}
	}
	if env := readLoginShellEnv(); env.path != "" {
		if path := findInPathList(env.path, executableName("scrcpy", runtime.GOOS), runtime.GOOS); path != "" {
			return path, nil
		}
	}
	return "", ErrScrcpyNotFound
}

func scrcpyCommand(executable, selector string) *exec.Cmd {
	return exec.Command(executable, "--serial", selector)
}

// envWithADB lets scrcpy find the same adb executable Motty resolved, including
// when it came from ANDROID_HOME rather than the GUI process's PATH.
func envWithADB(executable string) []string {
	directory := filepath.Dir(executable)
	environment := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if len(entry) >= len("PATH=") && strings.EqualFold(entry[:len("PATH=")], "PATH=") {
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "PATH="+directory+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// IsNetworkSelector reports a host:port selector, which adb must connect to
// before it appears in the device list.
func IsNetworkSelector(selector string) bool {
	return device.IsNetworkSelector(selector)
}

// Devices lists the devices known to the local adb server.
func (client Client) Devices(ctx context.Context) ([]Device, error) {
	executable, err := client.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "devices", "-l")
	configureCommand(command)
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("run adb devices: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return ParseDevices(string(output)), nil
}

// Connect asks adb to connect to a wireless host:port selector.
func (client Client) Connect(ctx context.Context, selector string) error {
	executable, err := client.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout*2)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "connect", selector)
	configureCommand(command)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run adb connect: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Discover lists the devices the local adb server knows, after asking it to
// connect selector when that is a wireless host:port: adb only lists a
// wireless device once it is connected, while a USB serial, an mDNS name and
// an empty selector are already there or need no connection.
//
// The list is the answer, not adb's exit status: some adb versions print a
// refused connection and still exit 0. A wireless selector that is missing
// from the list afterwards is reported as ErrConnectFailed together with the
// devices adb does know, so the caller can still offer them.
func (client Client) Discover(ctx context.Context, selector string) ([]Device, error) {
	normalized, ok := NormalizeSelector(selector)
	wireless := ok && IsNetworkSelector(normalized)
	if wireless {
		// A missing adb is the one failure a listing cannot explain better.
		if err := client.Connect(ctx, normalized); err != nil && errors.Is(err, ErrADBNotFound) {
			return nil, err
		}
	}
	devices, err := client.Devices(ctx)
	if err != nil {
		return nil, err
	}
	if wireless && !slices.ContainsFunc(devices, func(device Device) bool { return device.Serial == normalized }) {
		return devices, fmt.Errorf("%w: %s", ErrConnectFailed, normalized)
	}
	return devices, nil
}

// Executable resolves the adb program this computer has.
func (client Client) Executable() (string, error) {
	if client.ADB != "" {
		return client.ADB, nil
	}
	if executable, err := exec.LookPath("adb"); err == nil {
		return executable, nil
	}
	name := executableName("adb", runtime.GOOS)
	for _, root := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")} {
		if path := adbSDKPath(root, runtime.GOOS); path != "" && isExecutableFile(path, runtime.GOOS) {
			return path, nil
		}
	}
	home, _ := os.UserHomeDir()
	for _, dir := range adbFallbackDirs(runtime.GOOS, home, os.Getenv("LOCALAPPDATA")) {
		path := filepath.Join(dir, name)
		if isExecutableFile(path, runtime.GOOS) {
			return path, nil
		}
	}
	if env := readLoginShellEnv(); env.path != "" || env.androidHome != "" || env.androidSDKRoot != "" {
		if path := findInPathList(env.path, name, runtime.GOOS); path != "" {
			return path, nil
		}
		for _, root := range []string{env.androidHome, env.androidSDKRoot} {
			if path := adbSDKPath(root, runtime.GOOS); path != "" && isExecutableFile(path, runtime.GOOS) {
				return path, nil
			}
		}
	}
	return "", ErrADBNotFound
}

type shellEnv struct {
	path           string
	androidHome    string
	androidSDKRoot string
}

var (
	adbFallbackDirs     = adbCandidateDirs
	scrcpyFallbackPaths = scrcpyCandidatePaths
	readLoginShellEnv   = func() shellEnv { return loginShellEnv() }
)

func parseShellEnv(output string) shellEnv {
	var env shellEnv
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if value, ok := strings.CutPrefix(line, "PATH="); ok {
			env.path = value
		} else if value, ok := strings.CutPrefix(line, "ANDROID_HOME="); ok {
			env.androidHome = value
		} else if value, ok := strings.CutPrefix(line, "ANDROID_SDK_ROOT="); ok {
			env.androidSDKRoot = value
		}
	}
	return env
}

func executableName(base, goos string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

func adbSDKPath(root, goos string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "platform-tools", executableName("adb", goos))
}

func adbCandidateDirs(goos, home, localAppData string) []string {
	var dirs []string
	switch goos {
	case "darwin":
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, "Library", "Android", "sdk", "platform-tools"),
				filepath.Join(home, "Library", "Android", "Sdk", "platform-tools"),
			)
		}
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin")
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"))
		}
	case "windows":
		if localAppData != "" {
			dirs = append(dirs, filepath.Join(localAppData, "Android", "Sdk", "platform-tools"))
		}
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, "AppData", "Local", "Android", "Sdk", "platform-tools"),
				filepath.Join(home, "scoop", "shims"),
			)
		}
		dirs = append(dirs, filepath.Join(`C:\`, "Android", "platform-tools"))
	default:
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, "Android", "Sdk", "platform-tools"),
				filepath.Join(home, "Android", "sdk", "platform-tools"),
			)
		}
		dirs = append(dirs, "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", "/snap/bin")
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, "bin"),
				filepath.Join(home, ".nix-profile", "bin"),
			)
		}
	}
	return dirs
}

func scrcpyCandidatePaths(goos, home string) []string {
	var paths []string
	switch goos {
	case "darwin":
		paths = append(paths,
			"/Applications/scrcpy.app/Contents/MacOS/scrcpy",
			"/opt/homebrew/bin/scrcpy",
			"/usr/local/bin/scrcpy",
			"/opt/local/bin/scrcpy",
		)
		if home != "" {
			paths = append(paths,
				filepath.Join(home, ".local", "bin", "scrcpy"),
				filepath.Join(home, "bin", "scrcpy"),
			)
		}
	case "windows":
		if home != "" {
			paths = append(paths, filepath.Join(home, "scoop", "shims", "scrcpy.exe"))
		}
	default:
		paths = append(paths,
			"/usr/local/bin/scrcpy",
			"/home/linuxbrew/.linuxbrew/bin/scrcpy",
			"/snap/bin/scrcpy",
		)
		if home != "" {
			paths = append(paths,
				filepath.Join(home, ".local", "bin", "scrcpy"),
				filepath.Join(home, "bin", "scrcpy"),
				filepath.Join(home, ".nix-profile", "bin", "scrcpy"),
			)
		}
	}
	return paths
}

func findInPathList(pathList, name, goos string) string {
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if isExecutableFile(candidate, goos) {
			return candidate
		}
	}
	return ""
}

func isExecutableFile(path, goos string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if goos != "windows" && info.Mode()&0o111 == 0 {
		return false
	}
	return true
}

// Runner runs non-interactive commands and file streams on one device. Its
// methods are what the file backend in sftpclient needs; the CLI stays here.
type Runner struct {
	ADB    string
	Serial string
}

func (runner Runner) executable() (string, error) {
	return Client{ADB: runner.ADB}.Executable()
}

// Run executes one command in the device shell and returns its standard
// output. A non-zero exit status is an error that keeps the device's message.
func (runner Runner) Run(command string) ([]byte, error) {
	executable, err := runner.executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-s", runner.Serial, "shell", command)
	configureCommand(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(stdout.String())
		}
		return stdout.Bytes(), fmt.Errorf("adb shell: %w: %s", err, message)
	}
	return stdout.Bytes(), nil
}

func startShellCommand(ctx context.Context, executable, serial, command string) (*exec.Cmd, io.ReadCloser, *limitedBuffer, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	cmd := exec.CommandContext(ctx, executable, "-s", serial, "shell", command)
	configureCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	// A wrapper may leave descendants holding either pipe after adb exits.
	// WaitDelay bounds stderr copying, but stdout is read before Wait.
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error {
		stdout.Close()
		return cmd.Process.Kill()
	}
	stderr := &limitedBuffer{limit: 4096}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, fmt.Errorf("adb shell: %w", err)
	}
	return cmd, stdout, stderr, nil
}

// Output runs one command in the device shell and returns at most limit bytes
// of its standard output.
func (client Client) Output(ctx context.Context, executable, serial, command string, limit int) ([]byte, error) {
	cmd, stdout, stderr, err := startShellCommand(ctx, executable, serial, command)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	if readErr != nil || len(data) > limit {
		cmd.Cancel()
	}
	waitErr := cmd.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if readErr != nil {
		return nil, readErr
	}
	if len(data) > limit {
		return nil, fmt.Errorf("adb shell: output exceeds %d bytes", limit)
	}
	if waitErr != nil {
		return nil, fmt.Errorf("adb shell: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return data, nil
}

// StreamShell runs a long-lived command in the device shell and hands each
// complete line of stdout to onLine until EOF, cancellation, or onLine
// returning false.
func (client Client) StreamShell(ctx context.Context, executable, serial, command string, maxLineBytes int, onLine func([]byte) bool) error {
	if maxLineBytes <= 0 {
		maxLineBytes = 16384
	}
	cmd, stdout, stderr, err := startShellCommand(ctx, executable, serial, command)
	if err != nil {
		return err
	}

	scanner := bufio.NewScanner(stdout)
	buf := make([]byte, min(4096, maxLineBytes))
	scanner.Buffer(buf, maxLineBytes)
	stopped := false
	for scanner.Scan() {
		line := bytes.TrimSuffix(scanner.Bytes(), []byte{'\r'})
		if !onLine(line) {
			stopped = true
			break
		}
	}
	scanErr := scanner.Err()
	if stopped || scanErr != nil {
		cmd.Cancel()
	}
	waitErr := cmd.Wait()
	if stopped || ctx.Err() != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if scanErr != nil {
		return scanErr
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("adb shell: %w: %s", waitErr, msg)
		}
		return fmt.Errorf("adb shell: %w", waitErr)
	}
	return nil
}

// OpenRead streams one file from the device. The final read waits for adb to
// finish, so a command failure cannot look like a clean end of the file.
func (runner Runner) OpenRead(path string) (io.ReadCloser, error) {
	return runner.OpenReadContext(context.Background(), path)
}

// OpenReadContext is OpenRead with a context that ends the device process.
func (runner Runner) OpenReadContext(ctx context.Context, path string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	executable, err := runner.executable()
	if err != nil {
		return nil, err
	}
	quoted, err := quote(path)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, executable, "-s", runner.Serial, "exec-out", "cat -- "+quoted)
	configureCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stream := &readStream{cmd: cmd, stdout: stdout}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("adb exec-out: %w", err)
	}
	return stream, nil
}

// OpenWrite streams writes into path, truncating it unless append is set.
// Close waits for the device shell to finish and reports what it said when the
// write failed.
func (runner Runner) OpenWrite(path string, append bool) (io.WriteCloser, error) {
	return runner.OpenWriteContext(context.Background(), path, append)
}

// OpenWriteContext cancels the device process when ctx ends.
func (runner Runner) OpenWriteContext(ctx context.Context, path string, append bool) (io.WriteCloser, error) {
	mode := device.WriteTruncate
	if append {
		mode = device.WriteAppend
	}
	return runner.OpenWriteMode(ctx, path, mode)
}

// OpenWriteMode opens a write stream that creates, exclusively creates or
// appends according to mode. Exclusive creation uses the device shell's own
// noclobber redirection so an existing file is refused atomically.
func (runner Runner) OpenWriteMode(ctx context.Context, path string, mode device.WriteMode) (io.WriteCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	executable, err := runner.executable()
	if err != nil {
		return nil, err
	}
	quoted, err := quote(path)
	if err != nil {
		return nil, err
	}
	var redirect string
	switch mode {
	case device.WriteTruncate:
		redirect = "cat > "
	case device.WriteAppend:
		redirect = "cat >> "
	case device.WriteExclusive:
		redirect = "set -C; cat > "
	default:
		return nil, fmt.Errorf("adb: invalid write mode %d", mode)
	}
	cmd := exec.CommandContext(ctx, executable, "-s", runner.Serial, "shell", redirect+quoted)
	configureCommand(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stream := &writeStream{cmd: cmd, stdin: stdin}
	cmd.Stderr = &stream.stderr
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("adb shell: %w", err)
	}
	return stream, nil
}

type readStream struct {
	cmd       *exec.Cmd
	stdout    io.ReadCloser
	closeOnce sync.Once
	readEnd   error // terminal result already returned by Read
}

func (stream *readStream) Read(p []byte) (int, error) {
	if stream.readEnd != nil {
		return 0, stream.readEnd
	}
	count, err := stream.stdout.Read(p)
	if errors.Is(err, io.EOF) {
		if closeErr := stream.Close(); closeErr != nil {
			err = closeErr
		}
		stream.readEnd = err
	}
	return count, err
}

// Close ends the stream early or collects its exit status after stdout ended.
// Whichever finishes it first reports the command error.
func (stream *readStream) Close() (err error) {
	stream.closeOnce.Do(func() {
		_ = stream.stdout.Close()
		if waitErr := stream.cmd.Wait(); waitErr != nil {
			err = fmt.Errorf("adb exec-out: %w", waitErr)
		}
	})
	return err
}

type writeStream struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr bytes.Buffer
	err    error
}

func (stream *writeStream) Write(p []byte) (int, error) { return stream.stdin.Write(p) }

func (stream *writeStream) Close() error {
	if stream.err != nil {
		return stream.err
	}
	closeErr := stream.stdin.Close()
	if err := stream.cmd.Wait(); err != nil {
		stream.err = fmt.Errorf("adb shell: %w: %s", err, strings.TrimSpace(stream.stderr.String()))
		return stream.err
	}
	return closeErr
}

// quote turns a path into one shell word for the device's sh. Names that even
// single quotes cannot carry safely are refused rather than mangled.
func quote(value string) (string, error) {
	if strings.ContainsRune(value, 0) || strings.ContainsAny(value, "\n\r") {
		return "", fmt.Errorf("adb: cannot pass a path with a line break")
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'", nil
}

// ParseDevices reads adb devices -l output. Daemon startup lines, the header,
// blank lines and malformed rows are not devices.
func ParseDevices(output string) []Device {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	devices := make([]Device, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "* daemon") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 || fields[0] == "List" || strings.HasPrefix(fields[0], "adb:") || seen[fields[0]] {
			continue
		}
		device := Device{Serial: fields[0], State: fields[1]}
		if device.State == "no" && len(fields) > 2 && fields[2] == "permissions" {
			device.State = "no permissions"
		}
		for _, field := range fields[2:] {
			if model, ok := strings.CutPrefix(field, "model:"); ok {
				device.Model = model
			}
		}
		seen[device.Serial] = true
		devices = append(devices, device)
	}
	return devices
}
