package workbench

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"motty/internal/adb"
	"motty/internal/hdc"
	"motty/internal/localshell"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/term"
	"motty/internal/termsize"
)

// deviceTool is the local device connector a device tab runs on: Android's adb
// or OpenHarmony's hdc. The connection and the file backend speak to the
// device only through it.
type deviceTool interface {
	Name() string
	Executable() (string, error)
	Discover(ctx context.Context, selector string) ([]adb.Device, error)
	Devices(ctx context.Context) ([]adb.Device, error)
	Connect(ctx context.Context, selector string) error
	IsNetworkSelector(selector string) bool
	ShellArgs(serial string) []string
	Output(ctx context.Context, executable, serial, command string, limit int) ([]byte, error)
	StreamShell(ctx context.Context, executable, serial, command string, maxLineBytes int, onLine func([]byte) bool) error
	Runner(executable, serial string) sftpclient.DeviceRunner
	// IntegrationSupported reports whether the device shell can load the
	// directory reporter script. Android's mksh reads it; OpenHarmony's shell
	// stays a plain one.
	IntegrationSupported() bool
	ReporterPrefix() string
	InstallDirectoryReporter(ctx context.Context, executable, serial, reporterPath, token string) bool
}

// deviceLogcatTool is what an Android transport offers the logcat panel. HDC
// has no logcat.
type deviceLogcatTool interface {
	StreamLogcat(ctx context.Context, executable, serial string, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error
	ClearLogcat(ctx context.Context, executable, serial string, buffer adb.LogcatBuffer) error
	ResolvePackagePIDs(ctx context.Context, executable, serial, pkg string) ([]int, error)
	ListProcesses(ctx context.Context, executable, serial string) ([]adb.LogcatProcess, error)
}

type adbDeviceTool struct{ client adb.Client }

func (adbDeviceTool) Name() string { return "adb" }

func (tool adbDeviceTool) Executable() (string, error) {
	return tool.client.Executable()
}

func (tool adbDeviceTool) Discover(ctx context.Context, selector string) ([]adb.Device, error) {
	return tool.client.Discover(ctx, selector)
}

func (tool adbDeviceTool) Devices(ctx context.Context) ([]adb.Device, error) {
	return tool.client.Devices(ctx)
}

func (tool adbDeviceTool) Connect(ctx context.Context, selector string) error {
	return tool.client.Connect(ctx, selector)
}

func (adbDeviceTool) IsNetworkSelector(selector string) bool { return adb.IsNetworkSelector(selector) }

func (adbDeviceTool) ShellArgs(serial string) []string {
	return []string{"-s", serial, "shell", "-t"}
}

func (tool adbDeviceTool) Output(ctx context.Context, executable, serial, command string, limit int) ([]byte, error) {
	return tool.client.Output(ctx, executable, serial, command, limit)
}

func (tool adbDeviceTool) StreamShell(ctx context.Context, executable, serial, command string, maxLineBytes int, onLine func([]byte) bool) error {
	return tool.client.StreamShell(ctx, executable, serial, command, maxLineBytes, onLine)
}

func (adbDeviceTool) Runner(executable, serial string) sftpclient.DeviceRunner {
	return adb.Runner{ADB: executable, Serial: serial}
}

func (adbDeviceTool) IntegrationSupported() bool { return true }

func (adbDeviceTool) ReporterPrefix() string { return adbReporterPrefix }

func (adbDeviceTool) InstallDirectoryReporter(ctx context.Context, executable, serial, reporterPath, token string) bool {
	writer, err := (adb.Runner{ADB: executable, Serial: serial}).OpenWriteContext(ctx, reporterPath, false)
	if err != nil {
		return false
	}
	_, writeErr := io.WriteString(writer, strings.Replace(adbShellReporter, "$MOTTY_ADB_TOKEN", shellQuote(token), 1))
	closeErr := writer.Close()
	return writeErr == nil && closeErr == nil
}

func (tool adbDeviceTool) StreamLogcat(ctx context.Context, executable, serial string, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
	return tool.client.StreamLogcat(ctx, executable, serial, options, maxLineBytes, onStart, onLine)
}

func (tool adbDeviceTool) ClearLogcat(ctx context.Context, executable, serial string, buffer adb.LogcatBuffer) error {
	return tool.client.ClearLogcat(ctx, executable, serial, buffer)
}

func (tool adbDeviceTool) ResolvePackagePIDs(ctx context.Context, executable, serial, pkg string) ([]int, error) {
	return tool.client.ResolvePackagePIDs(ctx, executable, serial, pkg)
}

func (tool adbDeviceTool) ListProcesses(ctx context.Context, executable, serial string) ([]adb.LogcatProcess, error) {
	return tool.client.ListProcesses(ctx, executable, serial)
}

type hdcDeviceTool struct{}

func (hdcDeviceTool) Name() string { return "hdc" }

func (hdcDeviceTool) Executable() (string, error) {
	return (hdc.Client{}).Executable()
}

func (hdcDeviceTool) Discover(ctx context.Context, selector string) ([]adb.Device, error) {
	return (hdc.Client{}).Discover(ctx, selector)
}

func (hdcDeviceTool) Devices(ctx context.Context) ([]adb.Device, error) {
	return (hdc.Client{}).Devices(ctx)
}

func (hdcDeviceTool) Connect(ctx context.Context, selector string) error {
	return (hdc.Client{}).Connect(ctx, selector)
}

func (hdcDeviceTool) IsNetworkSelector(selector string) bool { return hdc.IsNetworkSelector(selector) }

func (hdcDeviceTool) ShellArgs(serial string) []string {
	return []string{"-t", serial, "shell"}
}

func (hdcDeviceTool) Output(ctx context.Context, executable, serial, command string, limit int) ([]byte, error) {
	return (hdc.Client{}).Output(ctx, executable, serial, command, limit)
}

func (hdcDeviceTool) StreamShell(ctx context.Context, executable, serial, command string, maxLineBytes int, onLine func([]byte) bool) error {
	return (hdc.Client{}).StreamShell(ctx, executable, serial, command, maxLineBytes, onLine)
}

func (hdcDeviceTool) Runner(executable, serial string) sftpclient.DeviceRunner {
	return hdc.Runner{HDC: executable, Serial: serial}
}

func (hdcDeviceTool) IntegrationSupported() bool { return false }

func (hdcDeviceTool) ReporterPrefix() string { return "" }

func (hdcDeviceTool) InstallDirectoryReporter(context.Context, string, string, string, string) bool {
	return false
}

// deviceConn is the Connection of a device tab. There is no ssh server and no
// handshake worth showing: the tab is connected once the device tool lists the
// device in the "device" state, its terminal runs the tool's shell, and its
// file panel runs commands and streams through the same executable.
type deviceConn struct {
	mu         sync.Mutex
	status     sshconn.Status
	tool       deviceTool
	serial     string
	missingFmt string
	stateFmt   string
	notify     func()
	cancel     context.CancelFunc
	ctx        context.Context
}

// newADBConn starts checking that adb knows the device and returns at once, so
// the tab shows the connection page while adb answers.
func (state *State) newADBConn(host Host, notify func()) *deviceConn {
	return state.newDeviceConn(host, notify, adbDeviceTool{}, state.messages.Tools.ADBDeviceMissingFmt, state.messages.Tools.ADBDeviceStateFmt)
}

// newHDCConn starts checking that hdc knows the device and returns at once.
func (state *State) newHDCConn(host Host, notify func()) *deviceConn {
	return state.newDeviceConn(host, notify, hdcDeviceTool{}, state.messages.Tools.HDCDeviceMissingFmt, state.messages.Tools.HDCDeviceStateFmt)
}

func (state *State) newDeviceConn(host Host, notify func(), tool deviceTool, missingFmt, stateFmt string) *deviceConn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &deviceConn{
		tool:       tool,
		serial:     host.Address,
		missingFmt: missingFmt,
		stateFmt:   stateFmt,
		notify:     notify,
		cancel:     cancel,
		ctx:        ctx,
		status:     sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting},
	}
	go conn.run(ctx)
	return conn
}

func (conn *deviceConn) run(ctx context.Context) {
	err := conn.check(ctx)
	conn.mu.Lock()
	conn.status.Version++
	switch {
	case ctx.Err() != nil:
		conn.status.Phase = sshconn.PhaseClosed
	case err != nil:
		conn.status.Phase = sshconn.PhaseFailed
		conn.status.Err = err
	default:
		conn.status.Phase = sshconn.PhaseConnected
		conn.status.Method = conn.tool.Name()
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

// check finds the device the tool was asked for. A network selector is
// connected first; the device list is the answer either way, so a connect that
// fails to add anything still reports the missing or unauthorized device.
func (conn *deviceConn) check(ctx context.Context) error {
	if conn.tool.IsNetworkSelector(conn.serial) {
		_ = conn.tool.Connect(ctx, conn.serial)
	}
	devices, err := conn.tool.Devices(ctx)
	if err != nil {
		return err
	}
	for _, device := range devices {
		if device.Serial != conn.serial {
			continue
		}
		if device.State == "device" {
			return nil
		}
		return errors.New(fmt.Sprintf(conn.stateFmt, device.Serial, device.State))
	}
	return errors.New(fmt.Sprintf(conn.missingFmt, conn.serial))
}

func (conn *deviceConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

func (conn *deviceConn) TrustHostKey(bool)          {}
func (conn *deviceConn) RejectHostKey()             {}
func (conn *deviceConn) SubmitPassword(string)      {}
func (conn *deviceConn) SubmitAnswers([]string)     {}
func (conn *deviceConn) SubmitKeyPassphrase(string) {}
func (conn *deviceConn) SkipIdentity()              {}

// Cancel stops the device check. The shell is the terminal's to close.
func (conn *deviceConn) Cancel() { conn.cancel() }

func (*deviceConn) opensShellSlowly() bool { return true }

// OpenShell runs the device's interactive shell in a local pty.
func (conn *deviceConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	executable, err := conn.tool.Executable()
	if err != nil {
		return nil, err
	}
	ctx := conn.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var reporterPath string
	var cleanup func()
	integrated := false
	if conn.tool.IntegrationSupported() && config.IntegrationToken != "" {
		reporterPath = conn.tool.ReporterPrefix() + rand.Text()
		cleanup = sync.OnceFunc(func() {
			go func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for range 2 {
					if _, err := conn.tool.Output(cleanupCtx, executable, conn.serial, "rm -f "+shellQuote(reporterPath), 1024); err == nil || cleanupCtx.Err() != nil {
						return
					}
				}
			}()
		})
		installCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		integrated = conn.tool.InstallDirectoryReporter(installCtx, executable, conn.serial, reporterPath, config.IntegrationToken)
		cancel()
		if !integrated {
			cleanup()
		}
	}
	if err := ctx.Err(); err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	shell, err := localshell.Start(localshell.Config{
		Shell:       executable,
		Args:        conn.tool.ShellArgs(conn.serial),
		Cols:        config.Cols,
		Rows:        config.Rows,
		PixelWidth:  config.PixelWidth,
		PixelHeight: config.PixelHeight,
	})
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	if integrated {
		startup := newADBStartupShell(shell, config.Cols, config.Rows, config.IntegrationToken, reporterPath)
		startup.cleanup = cleanup
		startup.notify = config.Notify
		go func() { <-shell.Done(); cleanup() }()
		return startup, nil
	}
	return shell, nil
}

type adbStartupShell struct {
	Shell
	mu           sync.Mutex
	ready        bool
	sent         bool
	pending      []byte
	reporterPath string
	cleanup      func()
	hintAt       time.Time
	promptAt     time.Time
	promptWake   *time.Timer
	notify       func()
	confirmed    bool
	timer        *time.Timer
	idleAt       time.Time
	idleWake     *time.Timer
	plainShell   bool
	screen       *term.Terminal
}

const adbStartupHintDelay = 5 * time.Second
const adbStartupIdle = 10 * time.Second
const adbPromptQuiet = 400 * time.Millisecond

var adbNativePrompt = regexp.MustCompile(`^(?:[0-9]+\|)?[[:alnum:]_.-]+:/[^\r\n]* [#$]$`)

func newADBStartupShell(shell Shell, cols, rows int, token, reporterPath string) *adbStartupShell {
	startup := &adbStartupShell{Shell: shell, screen: term.New(max(1, cols), max(1, rows), 0), reporterPath: reporterPath, hintAt: time.Now().Add(adbStartupHintDelay)}
	startup.screen.SetIsolatedScreenReflow(isolatedScreenReflowShell(shell))
	startup.screen.SetPromptToken(token)
	startup.screen.SetShellDirectory(func(term.Cwd, string) { startup.confirmed = true })
	startup.resetIdle()
	return startup
}

// resetIdle starts the idle fallback: a shell that produces nothing for this
// long has no recognizable prompt, so its queued input must not stay trapped.
// Any output resets the timer.
func (shell *adbStartupShell) resetIdle() {
	shell.idleAt = time.Now().Add(adbStartupIdle)
	if shell.idleWake != nil {
		shell.idleWake.Reset(adbStartupIdle)
		return
	}
	shell.idleWake = time.AfterFunc(adbStartupIdle, shell.fallbackIdle)
}

func (shell *adbStartupShell) clearIdle() {
	if shell.idleWake != nil {
		shell.idleWake.Stop()
		shell.idleWake = nil
	}
	shell.idleAt = time.Time{}
}

func (shell *adbStartupShell) fallbackIdle() {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	if shell.ready || shell.idleAt.IsZero() {
		return
	}
	if wait := time.Until(shell.idleAt); wait > 0 {
		shell.idleWake = time.AfterFunc(wait, shell.fallbackIdle)
		return
	}
	shell.fallbackLocked()
}

// fallbackLocked turns the shell into a plain one and releases the input typed
// while the terminal state was unverified. The caller holds the lock.
func (shell *adbStartupShell) fallbackLocked() {
	shell.plainShell = true
	if shell.cleanup != nil {
		shell.cleanup()
	}
	shell.release()
}

// directoryFollowing reports whether reports from this shell may move the file
// panel. A fallback shell keeps its prompt but stops following.
func (shell *adbStartupShell) directoryFollowing() bool {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return !shell.plainShell
}

func (shell *adbStartupShell) arm(delay time.Duration) {
	if shell.timer != nil {
		shell.timer.Reset(delay)
		return
	}
	shell.timer = time.AfterFunc(delay, func() {
		shell.mu.Lock()
		defer shell.mu.Unlock()
		shell.release()
	})
}

func (shell *adbStartupShell) release() {
	if shell.timer != nil {
		shell.timer.Stop()
	}
	shell.clearIdle()
	shell.ready = true
	shell.screen = nil
	shell.clearPromptCandidate()
	if shell.cleanup != nil && (!shell.sent || shell.confirmed) {
		shell.cleanup()
	}
	select {
	case <-shell.Shell.Done():
		shell.pending = nil
		return
	default:
	}
	for len(shell.pending) > 0 {
		n := min(len(shell.pending), 32<<10)
		if !shell.Shell.Write(shell.pending[:n]) {
			shell.arm(10 * time.Millisecond)
			return
		}
		shell.pending = shell.pending[n:]
	}
	shell.pending = nil
	if shell.notify != nil {
		shell.notify()
	}
}

func (shell *adbStartupShell) Write(p []byte) bool {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	if shell.ready && len(shell.pending) == 0 {
		return shell.Shell.Write(p)
	}
	if len(p) > (4<<20)-len(shell.pending) {
		return false
	}
	shell.pending = append(shell.pending, p...)
	if shell.ready {
		shell.release()
	}
	return true
}

func (shell *adbStartupShell) Resize(size termsize.Size) {
	isolated := isolatedScreenReflowShell(shell.Shell)
	shell.mu.Lock()
	if shell.screen != nil && size.Cols > 0 && size.Rows > 0 {
		shell.screen.SetIsolatedScreenReflow(isolated)
		shell.screen.Resize(size.Cols, size.Rows)
	}
	shell.mu.Unlock()
	shell.Shell.Resize(size)
}

func (shell *adbStartupShell) WriteProtocol(p []byte) bool { return shell.Shell.Write(p) }

func (shell *adbStartupShell) clearPromptCandidate() {
	shell.promptAt = time.Time{}
	if shell.promptWake != nil {
		shell.promptWake.Stop()
		shell.promptWake = nil
	}
}

func (shell *adbStartupShell) Drain(dst []byte) []byte {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	before := len(dst)
	out := shell.Shell.Drain(dst)
	if shell.ready {
		return out
	}
	select {
	case <-shell.Shell.Done():
		shell.clearPromptCandidate()
		return out
	default:
	}
	if len(out) > before {
		shell.screen.Write(out[before:])
		if !shell.sent {
			shell.resetIdle()
			shell.clearPromptCandidate()
			cursor := shell.screen.Cursor()
			if cursor.X != 0 && adbNativePrompt.MatchString(strings.TrimSpace(shell.screen.RowText(cursor.Y))) {
				shell.promptAt = time.Now().Add(adbPromptQuiet)
				if shell.notify != nil {
					shell.promptWake = time.AfterFunc(adbPromptQuiet, shell.notify)
				}
			}
		}
	}
	if shell.sent && shell.confirmed {
		shell.release()
	} else if !shell.sent && !shell.promptAt.IsZero() && !time.Now().Before(shell.promptAt) {
		shell.clearPromptCandidate()
		shell.sent = shell.Shell.Write([]byte(adbStartup(shell.reporterPath)))
		if shell.sent {
			shell.resetIdle()
			shell.hintAt = time.Now().Add(adbStartupHintDelay)
		}
	} else if !shell.idleAt.IsZero() && !time.Now().Before(shell.idleAt) {
		shell.fallbackLocked()
	}
	return out
}

func (shell *adbStartupShell) Close() {
	shell.mu.Lock()
	shell.clearPromptCandidate()
	shell.clearIdle()
	if shell.timer != nil {
		shell.timer.Stop()
	}
	shell.pending = nil
	shell.ready = true
	shell.mu.Unlock()
	shell.Shell.Close()
}

// Erase the startup command echoed on the previous line.
const adbShellReporter = `printf '\033[1A\r\033[2K'
[ -r /system/etc/mkshrc ] && . /system/etc/mkshrc 2>/dev/null
unset ENV
_motty_adb_token=$MOTTY_ADB_TOKEN _motty_adb_pid=$$
unset MOTTY_ADB_TOKEN
case "$PS1" in
?$'\r'*) d=${PS1%${PS1#?}}; PS1=${PS1#??} ;;
*) d=$'\001' ;;
esac
PS1="$d"$'\r'"$d"'$(if [ "$$" = "$_motty_adb_pid" ] && [ -n "$_motty_adb_token" ]; then p=${PWD//%/\%25}; p=${p//#/\%23}; p=${p//\?/\%3F}; printf "\033]777;motty-cwd;%s;%s;file://localhost%s\a" "$_motty_adb_token" "$RANDOM.$RANDOM.$RANDOM" "$p"; fi)'"$d${PS1:-$ }"`

const adbReporterPrefix = "/data/local/tmp/.motty-adb-shell-env."

func adbStartup(reporterPath string) string {
	return "ENV=" + shellQuote(reporterPath) + " exec sh\n"
}

// OpenSFTP opens the device's files. The panel uses the same lookup as the
// terminal, so a host with the tool on its PATH stays connected while the
// window is.
func (conn *deviceConn) OpenSFTP() (sftpclient.Remote, error) {
	executable, err := conn.tool.Executable()
	if err != nil {
		return nil, err
	}
	return sftpclient.OpenDevice(conn.tool.Runner(executable, conn.serial)), nil
}

// RunCommand runs one bounded command in the device shell.
func (conn *deviceConn) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	executable, err := conn.tool.Executable()
	if err != nil {
		return nil, err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.tool.Output(opCtx, executable, conn.serial, command, limit)
}

func (conn *deviceConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *deviceConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *deviceConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *deviceConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *deviceConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *deviceConn) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	executable, err := conn.tool.Executable()
	if err != nil {
		return err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.tool.StreamShell(opCtx, executable, conn.serial, command, limit, line)
}

func (conn *deviceConn) bindContext(ctx context.Context) (context.Context, func()) {
	opCtx, cancel := context.WithCancel(ctx)
	if conn.ctx == nil {
		return opCtx, cancel
	}
	if conn.ctx.Err() != nil {
		cancel()
		return opCtx, cancel
	}
	stop := context.AfterFunc(conn.ctx, cancel)
	return opCtx, func() {
		stop()
		cancel()
	}
}

func (conn *deviceConn) logcatTool() (deviceLogcatTool, string, error) {
	tool, ok := conn.tool.(deviceLogcatTool)
	if !ok {
		return nil, "", errors.New("workbench: logcat is not available for this device")
	}
	executable, err := conn.tool.Executable()
	if err != nil {
		return nil, "", err
	}
	return tool, executable, nil
}

// StreamLogcat follows `adb -s <serial> logcat -v threadtime` on the connected
// device. Canceling either ctx or the connection terminates the adb subprocess.
func (conn *deviceConn) StreamLogcat(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
	tool, executable, err := conn.logcatTool()
	if err != nil {
		return err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return tool.StreamLogcat(opCtx, executable, conn.serial, options, maxLineBytes, onStart, onLine)
}

// ClearLogcat clears the device's logcat ring buffer via `adb logcat -c`.
func (conn *deviceConn) ClearLogcat(ctx context.Context, buffer adb.LogcatBuffer) error {
	tool, executable, err := conn.logcatTool()
	if err != nil {
		return err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return tool.ClearLogcat(opCtx, executable, conn.serial, buffer)
}

// ResolvePackagePIDs resolves an Android package or process name via `pidof`.
func (conn *deviceConn) ResolvePackagePIDs(ctx context.Context, pkg string) ([]int, error) {
	tool, executable, err := conn.logcatTool()
	if err != nil {
		return nil, err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return tool.ResolvePackagePIDs(opCtx, executable, conn.serial, pkg)
}

// ListProcesses lists running processes on the connected Android device.
func (conn *deviceConn) ListProcesses(ctx context.Context) ([]adb.LogcatProcess, error) {
	tool, executable, err := conn.logcatTool()
	if err != nil {
		return nil, err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return tool.ListProcesses(opCtx, executable, conn.serial)
}
