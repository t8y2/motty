package sshconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"

	"motty/internal/buildinfo"
	"motty/internal/shellkind"
	"motty/internal/termoutput"
	"motty/internal/termsize"
	"motty/internal/x11fwd"
)

// Limits that keep a runaway program or a huge paste from claiming memory.
const (
	// maxPendingOutput is how much output may wait for the window thread before
	// the SSH reader blocks, which pushes back on the server through TCP.
	maxPendingOutput = 1 << 20
	// maxPendingInput is how much typed or pasted input may wait to be sent.
	maxPendingInput = 4 << 20
)

// ShellConfig describes an interactive shell with a pseudo-terminal.
type ShellConfig struct {
	// Cols and Rows are the terminal size in cells.
	Cols, Rows int
	// PixelWidth and PixelHeight are the text area in device pixels, the pty
	// window size's own pixel fields. Zero means the terminal has not measured
	// its font: the server is then told no pixel size rather than a guess.
	PixelWidth, PixelHeight int
	// SetEnv holds the literal environment assignments requested for this host.
	SetEnv map[string]string
	// Term is the TERM value. Empty means xterm-256color.
	Term string
	// Command starts in this PTY instead of the remote login shell when nonempty.
	Command string
	// CommandArgv, when nonempty, starts Command directly by executable path and
	// argument vector on native Windows local terminals instead of routing
	// Command through a host shell.
	CommandArgv []string
	// Sudo starts Command under sudo, for a command that needs a privilege the
	// login user lacks, such as a container engine's socket. Command must be
	// nonempty: a login shell is never started this way.
	Sudo bool
	// SudoPassword answers sudo's prompt for Sudo; empty is a sudo that asks
	// for none. Echo is off while it is sent, so it never reaches the host's
	// shell command line or the terminal, and it is not kept after the command
	// starts.
	SudoPassword string
	// IntegrateShell asks the caller to install folder and prompt reporting in
	// this shell. A local shell receives a startup wrapper; an SSH shell starts
	// as a plain login session and the caller injects the hooks afterwards
	// (UploadIntegration), because a wrapped shell would lose the server's login
	// message (ADR 0025).
	IntegrateShell bool
	// IntegrationToken binds prompt readiness to this shell, not nested logins.
	IntegrationToken string
	// StartDirectory is the absolute directory an integrated shell starts in. A
	// shell that cannot be integrated, or a directory the server does not have,
	// starts where it always does.
	StartDirectory string
	// Notify is called after output arrives and when the shell ends. It may be
	// called from any goroutine and must not block; the owner then calls Drain
	// on its own thread.
	Notify func()
	// X11Builtin, when set, is the in-app X11 display server that receives
	// forwarded X11 connections when no local DISPLAY was chosen explicitly.
	X11Builtin x11fwd.Builtin
	// X11, when set, asks the server to forward X11 connections of this
	// session to the display it describes. Forwarding that cannot be set up
	// never stops the shell; see Shell.X11Note.
	X11 *x11fwd.Environ
	// AgentForward, when set, asks the server to let programs in this shell
	// reach the local ssh-agent. Forwarding that cannot be set up never stops
	// the shell; see Shell.AgentForwardNote.
	AgentForward bool
	// SkipUTF8Locale keeps the client from asking the server for a UTF-8 LANG.
	// A host whose remote charset is configured (e.g. GB18030) wants the server
	// to keep its own locale; the client decodes that stream instead.
	SkipUTF8Locale bool
	// Erase is the byte the Backspace key sends, which the pty names as its
	// erase character so that the server's line editor deletes what the key
	// deletes: DEL (0x7f) or Ctrl+H (0x08). Zero means DEL.
	Erase byte
}

// Size is the terminal size the config describes: the grid in cells and the
// text area in device pixels.
func (config ShellConfig) Size() termsize.Size {
	return termsize.Size{Cols: config.Cols, Rows: config.Rows, PixelWidth: config.PixelWidth, PixelHeight: config.PixelHeight}
}

// Shell is a remote shell on a pty. Reading is done by Drain from one thread;
// Write and Resize never block on the network, so a window thread may call
// them.
type Shell struct {
	session   *ssh.Session
	transport *Conn
	notify    func()
	done      chan struct{}

	output outputBuffer
	input  inputQueue
	// watch, while set, receives output wakes instead of notify.
	watch atomic.Pointer[func()]

	mu      sync.Mutex
	exitErr error

	x11    *x11fwd.Grant
	x11Err error

	agentForwardErr error

	kind shellkind.Kind
}

// OpenShell starts the user's login shell on a pty. The connection must be
// connected (see Status). It returns once the shell is running.
//
// The shell is always started with a shell request, never as a command
// wrapped in a startup script: OpenSSH prints the connection's login message
// (PAM's MOTD, last login) only to a session that is not a command, and only
// on the first session of the connection. Shell integration is installed
// afterwards, into the running shell; see UploadIntegration.
func (conn *Conn) OpenShell(config ShellConfig) (*Shell, error) {
	return conn.OpenShellContext(context.Background(), config)
}

// OpenShellContext bounds the SSH channel and PTY handshake. Once open the
// caller owns the shell and closes it independently of the request context.
func (conn *Conn) OpenShellContext(ctx context.Context, config ShellConfig) (*Shell, error) {
	client := conn.Client()
	if client == nil {
		return nil, errors.New("sshconn: not connected")
	}
	// The optional probes wait for this: the login message belongs to the
	// interactive session, not to a command session that sshd prints nothing
	// for (ADR 0025).
	conn.transport().hasShell.Store(true)
	defer conn.releasePrimaryShell()
	command := config.Command
	if config.Sudo && command == "" {
		return nil, errors.New("sshconn: a command started under sudo needs a command")
	}
	if config.Sudo && hasTerminalControl(config.SudoPassword) {
		// The password goes through a pty's line discipline: its signal, erase
		// and kill characters would act on the line instead of reaching sudo.
		return nil, errors.New("sshconn: the sudo password contains a terminal control character")
	}
	// What the shell is decides how a command can be typed into it. A command
	// of the user's own starts something nobody can name from here. A network
	// device's CLI is known before it starts, from the host's setting or from
	// the vendor's own server; otherwise the family is learned after the shell
	// starts, by ProbeShell.
	kind := shellkind.Unknown
	if command == "" && (conn.config.DeviceConsole || DeviceBanner(conn.Status().ServerVersion)) {
		kind = shellkind.Console
	}
	var session *ssh.Session
	var err error
	if ctx.Done() == nil {
		session, err = client.NewSession()
	} else {
		session, err = openCommandSession(ctx, client)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { _ = session.Close() })
			defer stop()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("open session: %w", err)
	}
	// A gateway with its own menu may end the connection on an env request it
	// does not implement, before the shell ever starts, so only a standard
	// implementation is asked, and only when the host has not been confined to
	// the interactive session. When the local environment names a UTF-8 locale
	// it is forwarded via LANG. Otherwise LANG is omitted so the server keeps
	// its own configured locale (avoiding an uninstalled en_US.UTF-8 that makes
	// programs such as Java drop to ASCII), and LC_CTYPE=C.UTF-8 is sent only
	// when the cached remote system probe confirmed cutf8=1 or the banner names
	// Ubuntu/Debian (never issuing an exec before the primary shell, per
	// ADR 0025), unless the host explicitly configures a locale variable. A
	// refusal is harmless.
	// COLORTERM is how a program learns this terminal draws 24-bit color:
	// xterm-256color's terminfo still advertises 256 entries. A host that keeps
	// its own remote charset keeps its locale too, but the charset says nothing
	// about the color depth, so COLORTERM is asked for either way. TERM_PROGRAM
	// says which terminal this is: a program that reaches the desktop only
	// through the terminal, such as a multiplexer forwarding a notification,
	// has to tell one terminal from another.
	if !conn.commandSessionsDisabled() && StandardImplementation(conn.Status().ServerVersion) {
		setDefault := func(name, value string) {
			if _, configured := config.SetEnv[name]; !configured {
				_ = session.Setenv(name, value)
			}
		}
		if !config.SkipUTF8Locale {
			if locale := utf8Locale(); locale != "" {
				setDefault("LANG", locale)
			} else if !hasLocaleOverride(config.SetEnv) && allowsFallbackCUTF8(conn.probeState(), conn.Status().ServerVersion) {
				setDefault("LC_CTYPE", "C.UTF-8")
			}
		}
		setDefault("COLORTERM", "truecolor")
		setDefault("TERM_PROGRAM", buildinfo.TerminalProgram)
		setDefault("TERM_PROGRAM_VERSION", buildinfo.Version)
		// FORCE_HYPERLINK is how a program that does not know this terminal
		// yet, such as a coding agent using supports-hyperlinks, learns that
		// it writes OSC 8 links the terminal can open.
		setDefault("FORCE_HYPERLINK", "1")
	}
	// Explicit assignments also apply to gateways. A server may decline an
	// individual name through AcceptEnv and still offer a usable shell.
	for name, value := range config.SetEnv {
		_ = session.Setenv(name, value)
	}
	// OpenSSH sets TERM from the PTY request, even when it accepts an env request.
	term := config.SetEnv["TERM"]
	if term == "" {
		term = config.Term
	}
	if term == "" {
		term = "xterm-256color"
	}
	size := config.Size()
	if err := requestPty(session, term, size, ptyModes(config.Erase, !config.SkipUTF8Locale)); err != nil {
		session.Close()
		return nil, fmt.Errorf("request pty: %w", err)
	}
	shell := &Shell{session: session, transport: conn.transport(), notify: config.Notify, done: make(chan struct{}), kind: kind}
	if config.X11 != nil {
		shell.x11, shell.x11Err = conn.requestX11(session, *config.X11, config.X11Builtin)
	}
	if config.AgentForward {
		// The session request names this shell only; the channel handler on
		// the client is shared by every forwarding session on the connection.
		if err := conn.requestAgentForward(session); err != nil {
			shell.agentForwardErr = err
		}
	}
	shell.output.init(shell.wake)
	shell.input.init(shell.wake)
	stdin, err := session.StdinPipe()
	if err != nil {
		shell.releaseX11()
		session.Close()
		return nil, fmt.Errorf("open stdin: %w", err)
	}
	var startup *sudoShellStartup
	if config.Sudo {
		startup = &sudoShellStartup{
			stdin: stdin, password: config.SudoPassword, forward: outputWriter{shell},
			ready: make(chan struct{}), failed: make(chan struct{}),
		}
		session.Stdout, session.Stderr = startup, startup
	} else {
		session.Stdout = outputWriter{shell}
		session.Stderr = outputWriter{shell}
	}
	var startErr error
	switch {
	case command == "":
		startErr = session.Shell()
	case config.Sudo:
		startErr = session.Start(sudoShellCommand(command))
	default:
		startErr = session.Start(command)
	}
	if startErr != nil {
		shell.releaseX11()
		session.Close()
		if command == "" {
			return nil, fmt.Errorf("start shell: %w", startErr)
		}
		return nil, fmt.Errorf("start command: %w", startErr)
	}
	go func() {
		err := session.Wait()
		shell.releaseX11()
		shell.input.close()
		shell.output.finish()
		shell.mu.Lock()
		shell.exitErr = err
		shell.mu.Unlock()
		close(shell.done)
		shell.wake()
	}()
	if startup != nil {
		if err := startup.handshake(shell.done, sudoShellStartupTimeout); err != nil {
			session.Close()
			return nil, err
		}
	}
	go shell.sendLoop(stdin)
	return shell, nil
}

// allowsFallbackCUTF8 reports whether LC_CTYPE=C.UTF-8 may be sent when no
// local UTF-8 locale is set. It prefers the verdict cached by
// detectRemoteSystem on the transport without issuing an extra exec before the
// primary shell starts (ADR 0025). When no cached verdict is available yet,
// only banners known to ship C.UTF-8 (Ubuntu and Debian) allow the fallback,
// so generic banners for hosts without C.UTF-8 (RHEL/CentOS 7, Amazon Linux 2,
// macOS) keep their own LANG undisturbed.
func allowsFallbackCUTF8(probes *auxiliaryProbes, banner string) bool {
	if probes != nil {
		probes.mu.Lock()
		known, supported := probes.cUTF8Known, probes.cUTF8Supported
		probes.mu.Unlock()
		if known {
			return supported
		}
	}
	switch classifyBanner(banner) {
	case SystemUbuntu, SystemDebian:
		return true
	default:
		return false
	}
}

func hasLocaleOverride(env map[string]string) bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if _, ok := env[name]; ok {
			return true
		}
	}
	return false
}

func utf8Locale() string {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if value := os.Getenv(name); strings.Contains(strings.ToLower(value), "utf-8") || strings.Contains(strings.ToLower(value), "utf8") {
			return value
		}
	}
	return ""
}

func (shell *Shell) wake() {
	if watch := shell.watch.Load(); watch != nil && *watch != nil {
		(*watch)()
		return
	}
	if shell.notify != nil {
		shell.notify()
	}
}

// WatchOutput hands shell wakes to fn until it is called with nil. fn may run
// on the reader or writer goroutine and must not block. Bytes already waiting are
// reported before it returns.
func (shell *Shell) WatchOutput(fn func()) {
	if fn == nil {
		shell.watch.Store(nil)
		if shell.Pending() > 0 && shell.notify != nil {
			shell.notify()
		}
		return
	}
	shell.watch.Store(&fn)
	if shell.Pending() > 0 {
		fn()
		return
	}
	select {
	case <-shell.done:
		fn()
	default:
	}
}

// Kind is the family of the shell the session runs, Unknown when it could not be
// learned. A shell started over SSH is classified after it starts (ProbeShell);
// the caller records the answer with SetKind.
func (shell *Shell) Kind() shellkind.Kind { return shell.kind }

// SetKind records what ProbeShell learned about this shell. It is safe to call
// from the goroutine that owns the shell.
func (shell *Shell) SetKind(kind shellkind.Kind) { shell.kind = kind }

// Done is closed once the remote shell has ended and its output is complete in
// the buffer Drain reads from.
func (shell *Shell) Done() <-chan struct{} { return shell.done }

// Err is why the shell ended: nil for a clean exit, an *ssh.ExitError for a
// nonzero status, another error if the channel broke. It is only meaningful
// after Done is closed.
func (shell *Shell) Err() error {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return shell.exitErr
}

// Drain appends the output received since the last call to dst and returns it.
// It never blocks.
func (shell *Shell) Drain(dst []byte) []byte { return shell.output.drain(dst) }

// Pending reports how many bytes of output wait to be drained.
func (shell *Shell) Pending() int { return shell.output.size() }

// Write queues input for the shell. It reports false when the shell has ended
// or the input backlog is full (the data was not queued).
func (shell *Shell) Write(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	ok := shell.input.put(inputItem{data: append([]byte(nil), p...)})
	if ok && shell.transport != nil && bytes.ContainsAny(p, "\r\n") {
		shell.transport.shellInputGen.Add(1)
	}
	return ok
}

// Resize tells the remote pty the new terminal size: the grid in cells and the
// text area in device pixels. Resizes queued behind each other collapse into
// the last one.
func (shell *Shell) Resize(size termsize.Size) {
	if size.Cols < 1 || size.Rows < 1 {
		return
	}
	shell.input.putResize(size)
}

// Close ends the session and releases its goroutines. It does not wait for the
// remote side.
func (shell *Shell) Close() {
	shell.releaseX11()
	shell.input.close()
	shell.output.finish() // a reader blocked on a full buffer must not outlive the shell
	shell.session.Close()
}

// sendLoop writes queued input and window changes to the server, in order.
func (shell *Shell) sendLoop(stdin io.WriteCloser) {
	defer stdin.Close()
	for {
		items, ok := shell.input.take()
		for _, item := range items {
			if item.data != nil {
				if _, err := stdin.Write(item.data); err != nil {
					shell.input.close()
					return
				}
				continue
			}
			if err := windowChange(shell.session, item.size); err != nil {
				shell.input.close()
				return
			}
		}
		if !ok {
			return
		}
	}
}

// outputWriter feeds the session's stdout and stderr into the output buffer.
type outputWriter struct{ shell *Shell }

func (writer outputWriter) Write(p []byte) (int, error) {
	writer.shell.output.put(p)
	return len(p), nil
}

// outputBuffer holds output between the SSH reader goroutine and the window
// thread. The reader blocks while the buffer is full.
type outputBuffer struct {
	mu       sync.Mutex
	space    *sync.Cond
	data     []byte
	finished bool
	wake     func()
}

func (buffer *outputBuffer) init(wake func()) {
	buffer.space = sync.NewCond(&buffer.mu)
	buffer.wake = wake
}

func (buffer *outputBuffer) put(p []byte) {
	buffer.mu.Lock()
	for len(buffer.data) >= maxPendingOutput && !buffer.finished {
		buffer.space.Wait()
	}
	first := len(buffer.data) == 0
	buffer.data = append(buffer.data, p...)
	buffer.mu.Unlock()
	if first {
		buffer.wake() // only the first chunk after a drain needs to wake the owner
	}
}

func (buffer *outputBuffer) drain(dst []byte) []byte {
	buffer.mu.Lock()
	dst = append(dst, buffer.data...)
	buffer.data = termoutput.AfterDrain(buffer.data)
	buffer.mu.Unlock()
	buffer.space.Broadcast()
	return dst
}

func (buffer *outputBuffer) size() int {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return len(buffer.data)
}

// finish releases a reader that is blocked on a full buffer.
func (buffer *outputBuffer) finish() {
	buffer.mu.Lock()
	buffer.finished = true
	buffer.mu.Unlock()
	buffer.space.Broadcast()
}

// inputItem is bytes for the shell, or (when data is nil) a window change.
type inputItem struct {
	data []byte
	size termsize.Size
}

// inputQueue carries input from the window thread to the sender goroutine.
type inputQueue struct {
	mu      sync.Mutex
	ready   *sync.Cond
	wake    func()
	blocked bool
	items   []inputItem
	bytes   int
	closed  bool
}

func (queue *inputQueue) init(wake func()) {
	queue.ready = sync.NewCond(&queue.mu)
	queue.wake = wake
}

func (queue *inputQueue) put(item inputItem) bool {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.closed {
		return false
	}
	if queue.bytes+len(item.data) > maxPendingInput {
		queue.blocked = queue.blocked || len(item.data) <= maxPendingInput
		return false
	}
	queue.items = append(queue.items, item)
	queue.bytes += len(item.data)
	queue.ready.Signal()
	return true
}

func (queue *inputQueue) putResize(size termsize.Size) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.closed {
		return
	}
	item := inputItem{size: size}
	if last := len(queue.items) - 1; last >= 0 && queue.items[last].data == nil {
		queue.items[last] = item
	} else {
		queue.items = append(queue.items, item)
	}
	queue.ready.Signal()
}

// take waits for input and returns it; ok is false once the queue is closed
// and empty.
func (queue *inputQueue) take() (items []inputItem, ok bool) {
	queue.mu.Lock()
	for len(queue.items) == 0 && !queue.closed {
		queue.ready.Wait()
	}
	items, queue.items, queue.bytes = queue.items, nil, 0
	ok = !queue.closed || len(items) > 0
	wake := queue.blocked && !queue.closed
	queue.blocked = false
	queue.mu.Unlock()
	if wake && queue.wake != nil {
		queue.wake()
	}
	return items, ok
}

func (queue *inputQueue) close() {
	queue.mu.Lock()
	queue.closed = true
	queue.mu.Unlock()
	queue.ready.Broadcast()
}

// deleteByte is DEL, the byte the Backspace key sends unless a host chose
// Ctrl+H (term.EncodeKey).
const deleteByte byte = 0x7f

// ttyOpIUTF8 is RFC 8160's SSH PTY mode opcode for IUTF8 (opcode 42).
// Enabling it lets the remote kernel line discipline (n_tty) erase whole
// UTF-8 characters in canonical mode instead of single bytes, preventing
// partial-byte leftovers or over-erasing into the shell prompt.
const ttyOpIUTF8 uint8 = 42

// ptyModes are the terminal modes a pty is asked for. They name the erase
// character, as OpenSSH does from its own terminal: a system whose terminals
// erase with Control+H by default, AIX and HP-UX among them, would otherwise
// echo every Backspace as ^? instead of deleting. erase is the byte the
// Backspace key sends, so the server erases what the key erases.
// When utf8 is true, IUTF8 is also requested; hosts configured for a legacy
// non-UTF-8 remote charset leave it unset.
func ptyModes(erase byte, utf8 bool) ssh.TerminalModes {
	if erase == 0 {
		erase = deleteByte
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.VERASE:        uint32(erase),
		ssh.TTY_OP_ISPEED: 38400,
		ssh.TTY_OP_OSPEED: 38400,
	}
	if utf8 {
		modes[ttyOpIUTF8] = 1
	}
	return modes
}

// requestPty sends RFC 4254's pty-req for the given terminal. ssh.Session's own
// RequestPty fills the window size's pixel fields with eight pixels per cell, a
// placeholder that programs laying images out by the character cell — the kitty
// graphics protocol, yazi, chafa — then size their pictures to, so the image is
// stretched by however far the real cell is from 8×8. The request here is the
// one that method sends, with the terminal's own pixel size in place of the
// placeholder.
func requestPty(session *ssh.Session, term string, size termsize.Size, modes ssh.TerminalModes) error {
	ok, err := session.SendRequest("pty-req", true, ssh.Marshal(&struct {
		Term          string
		Columns, Rows uint32
		Width, Height uint32
		Modelist      string
	}{
		Term:     term,
		Columns:  uint32(max(size.Cols, 1)),
		Rows:     uint32(max(size.Rows, 1)),
		Width:    uint32(max(size.PixelWidth, 0)),
		Height:   uint32(max(size.PixelHeight, 0)),
		Modelist: string(encodeTerminalModes(modes)),
	}))
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("ssh: pty-req failed")
	}
	return nil
}

// windowChange sends RFC 4254's window-change for the given terminal. It is
// ssh.Session's own window-change, whose pixel fields carry the same placeholder
// as RequestPty's.
func windowChange(session *ssh.Session, size termsize.Size) error {
	_, err := session.SendRequest("window-change", false, ssh.Marshal(&struct {
		Columns, Rows, Width, Height uint32
	}{
		Columns: uint32(max(size.Cols, 1)),
		Rows:    uint32(max(size.Rows, 1)),
		Width:   uint32(max(size.PixelWidth, 0)),
		Height:  uint32(max(size.PixelHeight, 0)),
	}))
	return err
}

// encodeTerminalModes encodes terminal modes the way RFC 4254 section 8 does:
// a byte opcode and a uint32 value for each, ended by tty_OP_END.
func encodeTerminalModes(modes ssh.TerminalModes) []byte {
	encoded := make([]byte, 0, len(modes)*5+1)
	for key, value := range modes {
		encoded = append(encoded, ssh.Marshal(&struct {
			Key byte
			Val uint32
		}{key, value})...)
	}
	return append(encoded, 0) // tty_OP_END
}
