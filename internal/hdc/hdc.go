// Package hdc drives the OpenHarmony Device Connector installed on the user's
// computer. It owns no UI and no file semantics: Motty saves a device selector
// as a host, opens a shell over hdc, and asks Runner for the commands and
// streams its file backend needs.
package hdc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/device"
)

var (
	ErrHDCNotFound     = errors.New("hdc executable not found")
	ErrInvalidSelector = errors.New("invalid HDC device selector")
	ErrConnectFailed   = errors.New("hdc could not connect the wireless selector")
)

const discoveryTimeout = 5 * time.Second

// commandTimeout bounds one non-interactive hdc command, as adb's does.
const commandTimeout = 2 * time.Minute

// Device is one target hdc lists. State is normalized to the values adb uses,
// such as "device", "offline" or "unauthorized".
type Device = device.Device

// Client runs the user's hdc executable. An empty path is resolved from PATH,
// the OpenHarmony SDK environment, standard install locations and (on Unix)
// the user's login shell environment.
type Client struct {
	HDC string
}

// NormalizeSelector validates an HDC USB serial or IP:port selector. A
// selector is passed as one argument, never through a shell.
func NormalizeSelector(value string) (string, bool) {
	return device.NormalizeSelector(value)
}

// IsNetworkSelector reports an IP:port selector, which hdc must connect to
// before it appears in the target list.
func IsNetworkSelector(selector string) bool {
	return device.IsNetworkSelector(selector)
}

// Devices lists the targets known to the local hdc server. `hdc list targets
// -v` reports each target's connection mode and state beside its serial; an
// older hdc without the option still answers the plain listing.
func (client Client) Devices(ctx context.Context) ([]Device, error) {
	executable, err := client.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	output, err := listTargets(ctx, executable, true)
	if err != nil || hdcFailure(output, nil) != "" {
		output, err = listTargets(ctx, executable, false)
	}
	if err != nil {
		return nil, err
	}
	if message := hdcFailure(output, nil); message != "" {
		return nil, fmt.Errorf("run hdc list targets: %s", message)
	}
	return ParseTargets(string(output)), nil
}

func listTargets(ctx context.Context, executable string, verbose bool) ([]byte, error) {
	args := []string{"list", "targets"}
	if verbose {
		args = append(args, "-v")
	}
	command := exec.CommandContext(ctx, executable, args...)
	configureCommand(command)
	output, err := command.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("run hdc list targets: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

// Connect asks hdc to connect to a network IP:port selector.
func (client Client) Connect(ctx context.Context, selector string) error {
	executable, err := client.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout*2)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "tconn", selector)
	configureCommand(command)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run hdc tconn: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if message := hdcFailure(output, nil); message != "" {
		return fmt.Errorf("run hdc tconn: %s", message)
	}
	return nil
}

// Discover lists the targets the local hdc server knows, after asking it to
// connect selector when that is a network IP:port. The list is the answer, not
// hdc's exit status: a wireless selector that is missing from the list
// afterwards is reported as ErrConnectFailed together with the devices hdc
// does know, so the caller can still offer them.
func (client Client) Discover(ctx context.Context, selector string) ([]Device, error) {
	normalized, ok := NormalizeSelector(selector)
	wireless := ok && IsNetworkSelector(normalized)
	if wireless {
		if err := client.Connect(ctx, normalized); err != nil && errors.Is(err, ErrHDCNotFound) {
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

// Executable resolves the hdc program this computer has.
func (client Client) Executable() (string, error) {
	if client.HDC != "" {
		return client.HDC, nil
	}
	if executable, err := exec.LookPath("hdc"); err == nil {
		return executable, nil
	}
	name := executableName("hdc", runtime.GOOS)
	for _, root := range []string{
		os.Getenv("OHOS_SDK_HOME"),
		os.Getenv("OHOS_BASE_SDK_HOME"),
		os.Getenv("DEVECO_SDK_HOME"),
		os.Getenv("HDC_HOME"),
	} {
		if path := hdcSDKPath(root, runtime.GOOS); path != "" {
			return path, nil
		}
	}
	home, _ := os.UserHomeDir()
	for _, path := range hdcFallbackPaths(runtime.GOOS, home, os.Getenv("LOCALAPPDATA")) {
		if isExecutableFile(path, runtime.GOOS) {
			return path, nil
		}
	}
	if env := readLoginShellEnv(); env.path != "" || env.ohosSDKHome != "" || env.ohosBaseSDKHome != "" || env.devecoSDKHome != "" || env.hdcHome != "" {
		if path := findInPathList(env.path, name, runtime.GOOS); path != "" {
			return path, nil
		}
		for _, root := range []string{env.ohosSDKHome, env.ohosBaseSDKHome, env.devecoSDKHome, env.hdcHome} {
			if path := hdcSDKPath(root, runtime.GOOS); path != "" {
				return path, nil
			}
		}
	}
	return "", ErrHDCNotFound
}

type shellEnv struct {
	path            string
	ohosSDKHome     string
	ohosBaseSDKHome string
	devecoSDKHome   string
	hdcHome         string
}

var (
	hdcFallbackPaths  = hdcCandidatePaths
	readLoginShellEnv = func() shellEnv { return loginShellEnv() }
)

func parseShellEnv(output string) shellEnv {
	var env shellEnv
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "PATH":
			env.path = value
		case "OHOS_SDK_HOME":
			env.ohosSDKHome = value
		case "OHOS_BASE_SDK_HOME":
			env.ohosBaseSDKHome = value
		case "DEVECO_SDK_HOME":
			env.devecoSDKHome = value
		case "HDC_HOME":
			env.hdcHome = value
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

// hdcSDKPaths names the hdc locations under an SDK root. The same variable
// points at the SDK root, the OpenHarmony directory, the toolchains directory
// or the sdk directory depending on how the tool was installed.
func hdcSDKPaths(root, goos string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	name := executableName("hdc", goos)
	return []string{
		filepath.Join(root, name),
		filepath.Join(root, "toolchains", name),
		filepath.Join(root, "openharmony", "toolchains", name),
		filepath.Join(root, "default", "openharmony", "toolchains", name),
		filepath.Join(root, "sdk", "default", "openharmony", "toolchains", name),
	}
}

func hdcSDKPath(root, goos string) string {
	for _, path := range hdcSDKPaths(root, goos) {
		if isExecutableFile(path, goos) {
			return path
		}
	}
	return ""
}

func hdcCandidatePaths(goos, home, localAppData string) []string {
	name := executableName("hdc", goos)
	var paths []string
	switch goos {
	case "darwin":
		paths = append(paths,
			"/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/"+name,
			"/opt/homebrew/bin/"+name,
			"/usr/local/bin/"+name,
			"/opt/local/bin/"+name,
		)
		if home != "" {
			paths = append(paths, globPaths([]string{
				filepath.Join(home, "Library", "OpenHarmony", "Sdk", "*", "toolchains", name),
				filepath.Join(home, "Library", "Huawei", "Sdk", "*", "openharmony", "toolchains", name),
			})...)
			paths = append(paths,
				filepath.Join(home, "Library", "OpenHarmony", "Sdk", "default", "toolchains", name),
				filepath.Join(home, "command-line-tools", "sdk", "default", "openharmony", "toolchains", name),
				filepath.Join(home, ".local", "bin", name),
				filepath.Join(home, "bin", name),
			)
		}
	case "windows":
		paths = append(paths, `C:\Program Files\Huawei\DevEco Studio\sdk\default\openharmony\toolchains\`+name)
		if localAppData != "" {
			paths = append(paths, globPaths([]string{
				filepath.Join(localAppData, "Huawei", "Sdk", "*", "openharmony", "toolchains", name),
			})...)
		}
		if home != "" {
			paths = append(paths, globPaths([]string{
				filepath.Join(home, "AppData", "Local", "Huawei", "Sdk", "*", "openharmony", "toolchains", name),
			})...)
			paths = append(paths, filepath.Join(home, "scoop", "shims", name))
		}
	default:
		if home != "" {
			paths = append(paths, globPaths([]string{
				filepath.Join(home, "OpenHarmony", "Sdk", "*", "toolchains", name),
				filepath.Join(home, "Huawei", "Sdk", "*", "openharmony", "toolchains", name),
			})...)
			paths = append(paths,
				filepath.Join(home, "command-line-tools", "sdk", "default", "openharmony", "toolchains", name),
				filepath.Join(home, ".local", "bin", name),
				filepath.Join(home, "bin", name),
				filepath.Join(home, ".nix-profile", "bin", name),
			)
		}
		paths = append(paths, "/usr/local/bin/"+name, "/home/linuxbrew/.linuxbrew/bin/"+name, "/snap/bin/"+name)
	}
	return paths
}

func globPaths(patterns []string) []string {
	var paths []string
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		paths = append(paths, matches...)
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
	HDC    string
	Serial string
}

func (runner Runner) executable() (string, error) {
	return Client{HDC: runner.HDC}.Executable()
}

// The device shell reports its exit status through this marker: hdc itself
// does not pass the shell's status back to the host.
const (
	exitMarkerPrefix = "\x1eMOTTY_HDC_EXIT:"
	exitMarkerSuffix = "\x1f"
)

func wrapShellCommand(command string) string {
	return "( " + command + "\n); __motty_hdc_status=$?; printf '\\n\\036MOTTY_HDC_EXIT:%d\\037\\n' $__motty_hdc_status"
}

// splitExitMarker removes the exit status marker the wrapped shell command
// prints last. It reports false when hdc never reached the device shell.
func splitExitMarker(output []byte) ([]byte, int, bool) {
	index := bytes.LastIndex(output, []byte(exitMarkerPrefix))
	if index < 0 {
		return output, 0, false
	}
	rest := output[index+len(exitMarkerPrefix):]
	end := bytes.Index(rest, []byte(exitMarkerSuffix))
	if end < 0 {
		return output, 0, false
	}
	status, err := strconv.Atoi(string(rest[:end]))
	if err != nil {
		return output, 0, false
	}
	data := output[:index]
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
	}
	return data, status, true
}

// hdcFailure returns the message of an hdc-level failure. hdc prints these on
// standard output, sometimes with a zero exit status.
func hdcFailure(output, stderr []byte) string {
	for _, raw := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[Fail]") || strings.HasPrefix(line, "Unknown operation command") || strings.HasPrefix(line, "Connect server failed") {
			return line
		}
	}
	if message := strings.TrimSpace(string(stderr)); message != "" {
		return message
	}
	return ""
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
	return runShell(ctx, executable, runner.Serial, command)
}

func runShell(ctx context.Context, executable, serial, command string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, executable, "-t", serial, "shell", wrapShellCommand(command))
	configureCommand(cmd)
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	output := stdout.Bytes()
	data, status, found := splitExitMarker(output)
	if !found {
		if runErr != nil {
			message := strings.TrimSpace(stderr.String())
			if message == "" {
				message = strings.TrimSpace(string(output))
			}
			return output, fmt.Errorf("hdc shell: %w: %s", runErr, message)
		}
		if message := hdcFailure(output, stderr.Bytes()); message != "" {
			return output, fmt.Errorf("hdc shell: %s", message)
		}
		return output, nil
	}
	if status != 0 {
		message := strings.TrimSpace(string(data))
		if message == "" {
			message = strings.TrimSpace(stderr.String())
		}
		return data, fmt.Errorf("hdc shell: exit status %d: %s", status, message)
	}
	if runErr != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(string(data))
		}
		return data, fmt.Errorf("hdc shell: %w: %s", runErr, message)
	}
	return data, nil
}

// Output runs one command in the device shell and returns at most limit bytes
// of its standard output.
func (client Client) Output(ctx context.Context, executable, serial, command string, limit int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, executable, "-t", serial, "shell", wrapShellCommand(command))
	configureCommand(cmd)
	// A killed hdc can leave a descendant holding the pipes; WaitDelay closes
	// them instead of waiting for that process to finish on its own.
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("hdc shell: %w", err)
	}
	maxRaw := int64(limit) + int64(len(exitMarkerPrefix)+len(exitMarkerSuffix)+24)
	if limit < 0 {
		maxRaw = 24
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxRaw))
	parsed, status, found := splitExitMarker(data)
	overLimit := len(data) > limit
	if found {
		overLimit = len(parsed) > limit
	}
	if readErr != nil || overLimit {
		cmd.Cancel()
	}
	waitErr := cmd.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if readErr != nil {
		return nil, readErr
	}
	if !found {
		if overLimit {
			return nil, fmt.Errorf("hdc shell: output exceeds %d bytes", limit)
		}
		if waitErr != nil {
			return nil, fmt.Errorf("hdc shell: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
		}
		if message := hdcFailure(data, stderr.Bytes()); message != "" {
			return nil, fmt.Errorf("hdc shell: %s", message)
		}
		return data, nil
	}
	if overLimit {
		return nil, fmt.Errorf("hdc shell: output exceeds %d bytes", limit)
	}
	if status != 0 {
		message := strings.TrimSpace(string(parsed))
		if message == "" {
			message = strings.TrimSpace(stderr.String())
		}
		return parsed, fmt.Errorf("hdc shell: exit status %d: %s", status, message)
	}
	if waitErr != nil {
		return nil, fmt.Errorf("hdc shell: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return parsed, nil
}

// StreamShell runs a long-lived command in the device shell and hands each
// complete line of stdout to onLine until EOF, cancellation, or onLine
// returning false. The raw shell command is used: the exit-status wrapper
// would add a line of its own to a stream the caller is parsing.
func (client Client) StreamShell(ctx context.Context, executable, serial, command string, maxLineBytes int, onLine func([]byte) bool) error {
	if maxLineBytes <= 0 {
		maxLineBytes = 16384
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, executable, "-t", serial, "shell", command)
	configureCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error {
		_ = stdout.Close()
		return cmd.Process.Kill()
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hdc shell: %w", err)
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
			return fmt.Errorf("hdc shell: %w: %s", waitErr, msg)
		}
		return fmt.Errorf("hdc shell: %w", waitErr)
	}
	return nil
}

// OpenRead downloads one file through `hdc file recv` into a temporary file
// and streams it. `hdc shell cat` cannot carry binary files: hdc prints shell
// output as C strings, which stop at the first NUL byte.
func (runner Runner) OpenRead(remotePath string) (io.ReadCloser, error) {
	return runner.OpenReadContext(context.Background(), remotePath)
}

// OpenReadContext is OpenRead with the transfer's context, so cancelling the
// transfer ends the hdc file recv process waiting on the device.
func (runner Runner) OpenReadContext(ctx context.Context, remotePath string) (io.ReadCloser, error) {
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
	dir, err := os.MkdirTemp("", "motty-hdc-recv-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	base := path.Base(remotePath)
	if strings.HasSuffix(remotePath, "/") || base == "." || base == ".." || base == "/" || base == "" {
		base = "file"
	}
	// The remote name is only a local temporary name here; a character that is
	// a path separator or reserved on this computer must not change its folder.
	base = strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(base)
	local := filepath.Join(dir, base)
	cmd := exec.CommandContext(ctx, executable, "-t", runner.Serial, "file", "recv", remotePath, local)
	configureCommand(cmd)
	// Cancelling the transfer kills hdc; a descendant that inherited the pipe
	// must not keep the receive waiting after that.
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		cleanup()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		message := strings.TrimSpace(string(output))
		if hdcMissingMessage(message) {
			return nil, fmt.Errorf("hdc file recv: %w: %s", os.ErrNotExist, message)
		}
		return nil, fmt.Errorf("hdc file recv: %w: %s", err, message)
	}
	if message := hdcFailure(output, nil); message != "" {
		cleanup()
		if hdcMissingMessage(message) {
			return nil, fmt.Errorf("hdc file recv: %w: %s", os.ErrNotExist, message)
		}
		return nil, fmt.Errorf("hdc file recv: %s", message)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		cleanup()
		return nil, ctxErr
	}
	info, err := os.Stat(local)
	if err != nil || info.IsDir() {
		cleanup()
		if err == nil {
			err = fmt.Errorf("received a directory instead of a file")
		}
		return nil, fmt.Errorf("hdc file recv: %w", err)
	}
	file, err := os.Open(local)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("hdc file recv: %w", err)
	}
	return &tempReadStream{file: file, cleanup: cleanup}, nil
}

// hdcMissingMessage reports the hdc/device message for a path that is not
// there, so an append can create it while genuine failures still fail.
func hdcMissingMessage(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "no such file") || strings.Contains(lower, "does not exist") || strings.Contains(lower, "not found")
}

func hdcExistsMessage(text string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "no such file") || strings.Contains(lower, "does not exist") || strings.Contains(lower, "not found") {
		return false
	}
	return strings.Contains(lower, "exist")
}

type tempReadStream struct {
	file      *os.File
	cleanup   func()
	closeOnce sync.Once
}

func (stream *tempReadStream) Read(p []byte) (int, error) { return stream.file.Read(p) }

func (stream *tempReadStream) Close() error {
	var err error
	stream.closeOnce.Do(func() {
		err = stream.file.Close()
		stream.cleanup()
	})
	return err
}

// OpenWrite buffers writes in a temporary file and sends it to path when Close
// runs. hdc's non-interactive shell does not forward stdin, so `hdc file send`
// is the only binary-safe way to write. Close waits for the transfer and
// reports what hdc said when it failed.
func (runner Runner) OpenWrite(remotePath string, append bool) (io.WriteCloser, error) {
	return runner.OpenWriteContext(context.Background(), remotePath, append)
}

// OpenWriteContext cancels the send when ctx ends.
func (runner Runner) OpenWriteContext(ctx context.Context, remotePath string, append bool) (io.WriteCloser, error) {
	mode := device.WriteTruncate
	if append {
		mode = device.WriteAppend
	}
	return runner.OpenWriteMode(ctx, remotePath, mode)
}

// OpenWriteMode opens a write stream that creates or replaces, exclusively
// creates, or appends to the destination. Close sends the result to the device
// and waits for it, with the transfer context ending the process if cancelled.
func (runner Runner) OpenWriteMode(ctx context.Context, remotePath string, mode device.WriteMode) (io.WriteCloser, error) {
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
	if mode == device.WriteExclusive {
		// Reserve the name in the device shell with noclobber so an existing
		// file is refused atomically rather than replaced by hdc file send.
		quoted, err := quotePath(remotePath)
		if err != nil {
			return nil, err
		}
		if _, err := runShell(ctx, executable, runner.Serial, "set -C; : > "+quoted); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if hdcExistsMessage(err.Error()) {
				return nil, fmt.Errorf("hdc exclusive create: %w: %s", os.ErrExist, err)
			}
			return nil, fmt.Errorf("hdc exclusive create: %w", err)
		}
	}
	dir, err := os.MkdirTemp("", "motty-hdc-send-")
	if err != nil {
		return nil, err
	}
	local := filepath.Join(dir, "file")
	file, err := os.OpenFile(local, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	stream := &writeStream{runner: runner, executable: executable, ctx: ctx, remote: remotePath, dir: dir, file: file}
	if mode == device.WriteAppend {
		// hdc file send replaces the destination, so an append starts from the
		// bytes already on the device (or nothing for a file not there yet)
		// and sends the whole file back.
		existing, err := runner.OpenReadContext(ctx, remotePath)
		switch {
		case err == nil:
			_, copyErr := io.Copy(file, existing)
			closeErr := existing.Close()
			if copyErr != nil {
				_ = file.Close()
				_ = os.RemoveAll(dir)
				return nil, copyErr
			}
			if closeErr != nil {
				_ = file.Close()
				_ = os.RemoveAll(dir)
				return nil, closeErr
			}
		case errors.Is(err, os.ErrNotExist):
			// Appending to a missing path creates it, matching cat >>.
		default:
			_ = file.Close()
			_ = os.RemoveAll(dir)
			return nil, err
		}
	} else if mode != device.WriteTruncate && mode != device.WriteExclusive {
		_ = file.Close()
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("hdc: invalid write mode %d", mode)
	}
	return stream, nil
}

func quotePath(value string) (string, error) {
	if strings.ContainsRune(value, 0) || strings.ContainsAny(value, "\n\r") {
		return "", fmt.Errorf("hdc: cannot pass a path with a line break")
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'", nil
}

type writeStream struct {
	runner     Runner
	executable string
	ctx        context.Context
	remote     string
	dir        string
	file       *os.File
	err        error
	closed     bool
}

func (stream *writeStream) Write(p []byte) (int, error) {
	if stream.err != nil {
		return 0, stream.err
	}
	return stream.file.Write(p)
}

func (stream *writeStream) Close() error {
	if stream.closed {
		return stream.err
	}
	stream.closed = true
	defer os.RemoveAll(stream.dir)
	closeErr := stream.file.Close()
	if stream.err != nil {
		return stream.err
	}
	if closeErr != nil {
		return closeErr
	}
	ctx := stream.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		stream.err = err
		return err
	}
	cmd := exec.CommandContext(ctx, stream.executable, "-t", stream.runner.Serial, "file", "send", stream.file.Name(), stream.remote)
	configureCommand(cmd)
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			stream.err = ctxErr
			return stream.err
		}
		stream.err = fmt.Errorf("hdc file send: %w: %s", err, strings.TrimSpace(string(output)))
		return stream.err
	}
	if message := hdcFailure(output, nil); message != "" {
		stream.err = fmt.Errorf("hdc file send: %s", message)
		return stream.err
	}
	return nil
}

// ParseTargets reads `hdc list targets` or `hdc list targets -v` output. Each
// line names one target; "[Empty]" and blank lines are not targets. The verbose
// form adds the connection mode, state, device name and hdc identifier.
func ParseTargets(output string) []Device {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	devices := make([]Device, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.EqualFold(trimmed, "[Empty]") || hdcStatusLine(trimmed) || strings.HasPrefix(trimmed, "List of") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		serial := fields[0]
		if hdcStatusLine(serial) || seen[serial] {
			continue
		}
		device := Device{Serial: serial, State: "device"}
		switch {
		case len(fields) >= 3 && isConnectionMode(fields[1]):
			device.State = normalizeState(fields[2])
			if len(fields) >= 4 {
				device.Model = fields[3]
			}
		case len(fields) >= 2 && isConnectionMode(fields[1]):
			// A verbose row cut off before the state column is still connected.
			device.State = "device"
		case len(fields) == 2 && isState(fields[1]):
			device.State = normalizeState(fields[1])
		}
		seen[serial] = true
		devices = append(devices, device)
	}
	return devices
}

// hdcStatusLine reports a line hdc printed about the command rather than a
// target. An IPv6 connect key also starts with "[", so a bracket alone is not
// a status line.
func hdcStatusLine(line string) bool {
	for _, prefix := range []string{"[Fail]", "[Info]", "[Error]", "[Warning]"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func isConnectionMode(value string) bool {
	switch strings.ToUpper(value) {
	case "USB", "TCP", "UART", "WIFI":
		return true
	}
	return false
}

func isState(value string) bool {
	switch strings.ToLower(value) {
	case "connected", "ready", "device", "offline", "unauthorized", "unknown":
		return true
	}
	return false
}

func normalizeState(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "connected", "ready", "device":
		return "device"
	case "offline", "unauthorized", "unknown":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		if strings.TrimSpace(value) == "" {
			return "device"
		}
		return strings.ToLower(strings.TrimSpace(value))
	}
}
