// Package adb drives the Android Debug Bridge and scrcpy tools installed on the
// user's computer. It owns no UI: Motty saves a device selector as a host and
// asks Client to discover devices or open an independent scrcpy window.
package adb

import (
	"context"
	"errors"
	"fmt"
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

// Device is one row of adb devices -l. State is the state reported by adb,
// such as "device", "offline" or "unauthorized".
type Device struct {
	Serial string
	State  string
	Model  string
}

// Label names a device without hiding the serial that scrcpy selects.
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
// from PATH, the Android SDK environment and the standard desktop locations.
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

// Devices lists the devices known to the local adb server.
func (client Client) Devices(ctx context.Context) ([]Device, error) {
	executable, err := client.adbExecutable()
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
	executable, err := client.adbExecutable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "connect", selector)
	configureCommand(command)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run adb connect: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Launch opens scrcpy in its own window. The child is reaped when it exits and
// is deliberately not tied to the connection context: closing Motty must not
// kill an already independent mirror window.
func (client Client) Launch(selector string) error {
	selector, ok := NormalizeSelector(selector)
	if !ok {
		return ErrInvalidSelector
	}
	adbExecutable, err := client.adbExecutable()
	if err != nil {
		return err
	}
	executable, err := client.scrcpyExecutable()
	if err != nil {
		return err
	}
	if isNetworkSelector(selector) {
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

func scrcpyCommand(executable, selector string) *exec.Cmd {
	return exec.Command(executable, "--serial", selector)
}

// envWithADB lets scrcpy find the same adb executable Motty resolved, including
// when it came from ANDROID_HOME rather than the GUI process's PATH.
func envWithADB(executable string) []string {
	environment := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if len(entry) >= len("PATH=") && strings.EqualFold(entry[:len("PATH=")], "PATH=") {
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "PATH="+filepath.Dir(executable)+string(os.PathListSeparator)+os.Getenv("PATH"))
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

func isNetworkSelector(selector string) bool {
	host, port, err := net.SplitHostPort(selector)
	if err != nil || host == "" {
		return false
	}
	number, err := strconv.Atoi(port)
	return err == nil && number > 0 && number <= 65535
}

func (client Client) adbExecutable() (string, error) {
	if client.ADB != "" {
		return client.ADB, nil
	}
	return resolveExecutable("adb", "platform-tools")
}

func (client Client) scrcpyExecutable() (string, error) {
	if client.Scrcpy != "" {
		return client.Scrcpy, nil
	}
	executable, err := resolveExecutable("scrcpy", "")
	if err == nil {
		return executable, nil
	}
	if runtime.GOOS == "darwin" {
		for _, path := range []string{"/Applications/scrcpy.app/Contents/MacOS/scrcpy"} {
			if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	return "", ErrScrcpyNotFound
}

func resolveExecutable(name, sdkSubdirectory string) (string, error) {
	if executable, err := exec.LookPath(name); err == nil {
		return executable, nil
	}
	for _, root := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")} {
		if root == "" {
			continue
		}
		path := filepath.Join(root, sdkSubdirectory, name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	if runtime.GOOS == "darwin" && sdkSubdirectory != "" {
		for _, directory := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			path := filepath.Join(directory, name)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	if name == "adb" {
		return "", ErrADBNotFound
	}
	return "", ErrScrcpyNotFound
}
