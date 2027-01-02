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
	"motty/internal/i18n"
	"motty/internal/localshell"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/term"
	"motty/internal/termsize"
)

// adbConn is the Connection of an Android device tab. There is no ssh server
// and no handshake worth showing: the tab is connected once adb lists the
// device in the "device" state, its terminal runs `adb shell`, and its file
// panel runs commands and streams through the same adb executable.
type adbConn struct {
	mu       sync.Mutex
	status   sshconn.Status
	client   adb.Client
	serial   string
	messages i18n.ToolsMessages
	notify   func()
	cancel   context.CancelFunc
	ctx      context.Context
}

// newADBConn starts checking that adb knows the device and returns at once, so
// the tab shows the connection page while adb answers.
func (state *State) newADBConn(host Host, notify func()) *adbConn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &adbConn{
		client:   adb.Client{},
		serial:   host.Address,
		messages: state.messages.Tools,
		notify:   notify,
		cancel:   cancel,
		ctx:      ctx,
		status:   sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting},
	}
	go conn.run(ctx)
	return conn
}

func (conn *adbConn) run(ctx context.Context) {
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
		conn.status.Method = "adb"
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

// check finds the device adb was asked for. A wireless selector is connected
// first; the device list is the answer either way, so a connect that fails to
// add anything still reports the missing or unauthorized device.
func (conn *adbConn) check(ctx context.Context) error {
	if adb.IsNetworkSelector(conn.serial) {
		_ = conn.client.Connect(ctx, conn.serial)
	}
	devices, err := conn.client.Devices(ctx)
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
		return errors.New(fmt.Sprintf(conn.messages.ADBDeviceStateFmt, device.Serial, device.State))
	}
	return errors.New(fmt.Sprintf(conn.messages.ADBDeviceMissingFmt, conn.serial))
}

func (conn *adbConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

func (conn *adbConn) TrustHostKey(bool)          {}
func (conn *adbConn) RejectHostKey()             {}
func (conn *adbConn) SubmitPassword(string)      {}
func (conn *adbConn) SubmitAnswers([]string)     {}
func (conn *adbConn) SubmitKeyPassphrase(string) {}
func (conn *adbConn) SkipIdentity()              {}

// Cancel stops the device check. The shell is the terminal's to close.
func (conn *adbConn) Cancel() { conn.cancel() }

func (*adbConn) opensShellSlowly() bool { return true }

// OpenShell runs the device's interactive shell in a local pty.
func (conn *adbConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	executable, err := conn.client.Executable()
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
	if config.IntegrationToken != "" {
		reporterPath = adbReporterPrefix + rand.Text()
		cleanup = sync.OnceFunc(func() {
			go func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for range 2 {
					if _, err := conn.client.Output(cleanupCtx, executable, conn.serial, "rm -f "+shellQuote(reporterPath), 1024); err == nil || cleanupCtx.Err() != nil {
						return
					}
				}
			}()
		})
		installCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		integrated = conn.installDirectoryReporter(installCtx, executable, reporterPath, config.IntegrationToken)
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
		Args:        []string{"-s", conn.serial, "shell", "-t"},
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

func (conn *adbConn) installDirectoryReporter(ctx context.Context, executable, reporterPath, token string) bool {
	writer, err := (adb.Runner{ADB: executable, Serial: conn.serial}).OpenWriteContext(ctx, reporterPath, false)
	if err != nil {
		return false
	}
	_, writeErr := io.WriteString(writer, strings.Replace(adbShellReporter, "$MOTTY_ADB_TOKEN", shellQuote(token), 1))
	closeErr := writer.Close()
	return writeErr == nil && closeErr == nil
}

// OpenSFTP opens the device's files. The panel uses the same lookup as the
// terminal, so a host with adb on its PATH stays connected while the window is.
func (conn *adbConn) OpenSFTP() (sftpclient.Remote, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	return sftpclient.OpenDevice(adb.Runner{ADB: executable, Serial: conn.serial}), nil
}

// RunCommand runs one bounded command in the device shell.
func (conn *adbConn) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.client.Output(opCtx, executable, conn.serial, command, limit)
}

func (conn *adbConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *adbConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *adbConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *adbConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *adbConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *adbConn) StreamCommand(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	executable, err := conn.client.Executable()
	if err != nil {
		return err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.client.StreamShell(opCtx, executable, conn.serial, command, limit, line)
}

func (conn *adbConn) bindContext(ctx context.Context) (context.Context, func()) {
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

// StreamLogcat follows `adb -s <serial> logcat -v threadtime` on the connected
// device. Canceling either ctx or the connection terminates the adb subprocess.
func (conn *adbConn) StreamLogcat(ctx context.Context, options adb.LogcatOptions, maxLineBytes int, onStart func(), onLine func([]byte) bool) error {
	executable, err := conn.client.Executable()
	if err != nil {
		return err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.client.StreamLogcat(opCtx, executable, conn.serial, options, maxLineBytes, onStart, onLine)
}

// ClearLogcat clears the device's logcat ring buffer via `adb logcat -c`.
func (conn *adbConn) ClearLogcat(ctx context.Context, buffer adb.LogcatBuffer) error {
	executable, err := conn.client.Executable()
	if err != nil {
		return err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.client.ClearLogcat(opCtx, executable, conn.serial, buffer)
}

// ResolvePackagePIDs resolves an Android package or process name via `pidof`.
func (conn *adbConn) ResolvePackagePIDs(ctx context.Context, pkg string) ([]int, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.client.ResolvePackagePIDs(opCtx, executable, conn.serial, pkg)
}

// ListProcesses lists running processes on the connected Android device.
func (conn *adbConn) ListProcesses(ctx context.Context) ([]adb.LogcatProcess, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	opCtx, cleanup := conn.bindContext(ctx)
	defer cleanup()
	return conn.client.ListProcesses(opCtx, executable, conn.serial)
}
