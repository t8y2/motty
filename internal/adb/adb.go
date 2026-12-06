// Package adb drives the Android Debug Bridge installed on the user's
// computer. It owns no UI and no file semantics: Motty saves a device selector
// as a host, opens a shell over adb, and asks Runner for the commands and
// streams its file backend needs.
package adb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	ErrADBNotFound     = errors.New("adb executable not found")
	ErrScrcpyNotFound  = errors.New("scrcpy executable not found")
	ErrInvalidSelector = errors.New("invalid ADB device selector")
)

const discoveryTimeout = 5 * time.Second

// commandTimeout bounds one non-interactive adb command. A listing of a very
// large directory is still one shell command, and adb gives up at nothing.
const commandTimeout = 2 * time.Minute

// Device is one row of adb devices -l. State is the state reported by adb,
// such as "device", "offline" or "unauthorized".
type Device struct {
	Serial string
	State  string
	Model  string
}

// Label names a device without hiding the serial that a host stores.
func (device Device) Label() string {
	label := device.Serial
	if device.Model != "" {
		label += " · " + strings.ReplaceAll(device.Model, "_", " ")
	}
	if device.State != "" && device.State != "device" {
		label += " (" + device.State + ")"
	}
	return label
}

// Client runs the user's adb and scrcpy executables. Empty paths are resolved
// from PATH, the Android SDK environment and the standard macOS location.
type Client struct {
	ADB    string
	Scrcpy string
}

// NormalizeSelector validates an ADB USB serial, mDNS name or host:port
// selector. A selector is passed as one argument, never through a shell.
func NormalizeSelector(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 256 || strings.HasPrefix(value, "-") {
		return "", false
	}
	for _, char := range value {
		if unicode.IsControl(char) || unicode.IsSpace(char) {
			return "", false
		}
	}
	return value, true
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
	if runtime.GOOS == "darwin" {
		for _, path := range []string{"/Applications/scrcpy.app/Contents/MacOS/scrcpy"} {
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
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
	host, port, err := net.SplitHostPort(selector)
	if err != nil || host == "" {
		return false
	}
	number, err := strconv.Atoi(port)
	return err == nil && number > 0 && number <= 65535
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

// Executable resolves the adb program this computer has.
func (client Client) Executable() (string, error) {
	if client.ADB != "" {
		return client.ADB, nil
	}
	if executable, err := exec.LookPath("adb"); err == nil {
		return executable, nil
	}
	for _, root := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")} {
		if root == "" {
			continue
		}
		path := filepath.Join(root, "platform-tools", "adb")
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", ErrADBNotFound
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
		return nil, fmt.Errorf("adb shell: %w: %s", err, message)
	}
	return stdout.Bytes(), nil
}

// Output runs one command in the device shell and returns at most limit bytes
// of its standard output.
func (client Client) Output(ctx context.Context, executable, serial, command string, limit int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, executable, "-s", serial, "shell", command)
	configureCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("adb shell: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	waitErr := cmd.Wait()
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

// OpenRead streams one file from the device. Closing the reader ends the
// transfer; a command that failed reports the device's message from Close.
func (runner Runner) OpenRead(path string) (io.ReadCloser, error) {
	executable, err := runner.executable()
	if err != nil {
		return nil, err
	}
	quoted, err := quote(path)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(executable, "-s", runner.Serial, "exec-out", "cat -- "+quoted)
	configureCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stream := &readStream{cmd: cmd, stdout: stdout}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("adb exec-out: %w", err)
	}
	return stream, nil
}

// OpenWrite streams writes into path, truncating it unless append is set.
// Close waits for the device shell to finish and reports what it said when the
// write failed.
func (runner Runner) OpenWrite(path string, append bool) (io.WriteCloser, error) {
	executable, err := runner.executable()
	if err != nil {
		return nil, err
	}
	quoted, err := quote(path)
	if err != nil {
		return nil, err
	}
	redirect := "cat > "
	if append {
		redirect = "cat >> "
	}
	cmd := exec.Command(executable, "-s", runner.Serial, "shell", redirect+quoted)
	configureCommand(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stream := &writeStream{cmd: cmd, stdin: stdin}
	cmd.Stderr = &stream.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("adb shell: %w", err)
	}
	return stream, nil
}

type readStream struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	err    error
}

func (stream *readStream) Read(p []byte) (int, error) { return stream.stdout.Read(p) }

func (stream *readStream) Close() error {
	if stream.err != nil {
		return stream.err
	}
	_ = stream.stdout.Close()
	if err := stream.cmd.Wait(); err != nil {
		stream.err = fmt.Errorf("adb exec-out: %w", err)
	}
	return stream.err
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
