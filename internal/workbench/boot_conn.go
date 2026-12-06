package workbench

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/termsize"
)

// A mosh or Eternal Terminal host is an SSH host whose terminal runs over its
// own transport. The SSH connection authenticates the user and starts the
// remote server process (mosh-server, etterminal); once the client has what it
// printed, that connection is closed and the terminal is carried by the
// transport. The session therefore has no SSH server: file, forwarding,
// monitoring, command and shell-integration features are unavailable (see
// Session.hasServer).

// bootSession is a running terminal transport: what is left once the bootstrap
// has handed over.
type bootSession interface {
	// shell is the workbench's Shell over the transport, at the given size.
	shell(size termsize.Size, notify func(), messages i18n.ToolsMessages) Shell
	// Done is closed when the transport has ended; Err says why.
	Done() <-chan struct{}
	Err() error
	Close()
}

// bootLauncher starts the remote server process over the authenticated SSH
// connection and returns the transport that carries the terminal from here.
type bootLauncher func(ctx context.Context, conn *bootConn) (bootSession, error)

// bootConn is a Connection whose terminal transport is not SSH. It forwards the
// SSH bootstrap's prompts and progress until the user is authenticated, starts
// the transport's remote half, then reports its own connected state and never
// exposes the SSH link again.
type bootConn struct {
	host     Host
	messages i18n.ToolsMessages
	notify   func()
	timeout  time.Duration
	// method is what the connection page names the transport.
	method string
	launch bootLauncher
	// cols and rows are the terminal size the session starts from: the size of
	// the screen it is about to get. The remote terminal is sized by the
	// client, so both ends must start from the same one.
	cols, rows int

	ctx    context.Context
	cancel context.CancelFunc

	mu            sync.Mutex
	status        sshconn.Status
	inner         Connection
	transport     bootSession
	bootstrapping bool
	shell         Shell
}

func (state *State) newBootConn(session *Session, host Host, config sshconn.Config, method string, launch bootLauncher) *bootConn {
	ctx, cancel := context.WithCancel(context.Background())
	timeout := state.connectionTimeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	cols, rows := 80, 24
	if session.term != nil {
		cols, rows = session.term.screen.Size()
	} else if geometry := state.layoutForSession(session.ID); geometry.cols > 0 && geometry.rows > 0 {
		cols, rows = geometry.cols, geometry.rows
	}
	conn := &bootConn{
		host:     host,
		method:   method,
		launch:   launch,
		messages: state.messages.Tools,
		notify:   state.notifyFor(session),
		timeout:  timeout,
		cols:     cols,
		rows:     rows,
		ctx:      ctx,
		cancel:   cancel,
		status:   sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting},
	}
	if state.options.Dial != nil {
		conn.inner = state.options.Dial(config)
	}
	if conn.inner == nil {
		conn.status.Phase = sshconn.PhaseFailed
		conn.status.Err = fmt.Errorf(state.messages.Tools.MoshBootstrapFailedFmt, "no SSH connection")
	}
	return conn
}

// Status returns the SSH bootstrap's status until the user is authenticated.
// The bootstrap's Connected state is deliberately not reported: mosh is not
// ready yet, and a Connected status would start the SSH-only features this
// session cannot have. Once mosh is ready, its own status is the session's.
func (conn *bootConn) Status() sshconn.Status {
	conn.mu.Lock()
	if conn.inner == nil || conn.status.Phase == sshconn.PhaseConnected ||
		conn.status.Phase == sshconn.PhaseFailed || conn.status.Phase == sshconn.PhaseClosed {
		status := conn.status
		conn.mu.Unlock()
		return status
	}
	if conn.bootstrapping {
		inner := conn.inner
		conn.mu.Unlock()
		// The SSH connection may still be refining what it knows, such as the
		// host's system after its probe. Adopt that while mosh starts; the
		// bootstrap copies the final value again when it takes over.
		latest := inner.Status()
		conn.mu.Lock()
		if conn.status.Phase == sshconn.PhaseConnecting &&
			(latest.System != conn.status.System || latest.SystemProvisional != conn.status.SystemProvisional) {
			conn.status.System, conn.status.SystemProvisional = latest.System, latest.SystemProvisional
			conn.status.Version++
		}
		status := conn.status
		conn.mu.Unlock()
		return status
	}
	inner := conn.inner
	conn.mu.Unlock()

	status := inner.Status()
	switch status.Phase {
	case sshconn.PhaseConnected:
		start := false
		conn.mu.Lock()
		if !conn.bootstrapping {
			start = true
			conn.bootstrapping = true
			conn.status = status
			conn.status.Version++
			conn.status.Phase = sshconn.PhaseConnecting
			conn.status.Err = nil
			conn.status.Method = conn.method
			// The SSH identification string stops describing what the tab is
			// doing once mosh takes over. The system it named was already
			// adopted from the same status.
			conn.status.ServerVersion = ""
		}
		result := conn.status
		conn.mu.Unlock()
		if start {
			go conn.bootstrap()
		}
		return result
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		conn.mu.Lock()
		conn.status = status
		conn.mu.Unlock()
		return status
	default:
		return status
	}
}

// bootstrap runs once, off the window's thread: start the transport's remote
// half over the authenticated SSH connection, then connect the client to it.
func (conn *bootConn) bootstrap() {
	ctx, cancel := context.WithTimeout(conn.ctx, conn.timeout)
	defer cancel()

	transport, err := conn.launch(ctx, conn)
	if err != nil {
		conn.fail(err)
		return
	}
	if conn.ctx.Err() != nil {
		// The tab was closed while the bootstrap was running; nobody is
		// waiting for this transport.
		transport.Close()
		return
	}

	conn.mu.Lock()
	conn.transport = transport
	// The SSH probe may have learned the host's system after the Connected
	// status this connection copied; take its latest answer before the SSH
	// connection goes away.
	if conn.inner != nil {
		latest := conn.inner.Status()
		conn.status.System, conn.status.SystemProvisional = latest.System, latest.SystemProvisional
	}
	conn.status.Version++
	conn.status.Phase = sshconn.PhaseConnected
	conn.status.Method = conn.method
	conn.status.Err = nil
	// The SSH connection is gone; its identification string must not make the
	// tab's page say the SSH session is what is connected.
	conn.status.ServerVersion = ""
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}

	// The bootstrap SSH connection has done its work. Closing it must not end
	// the session; Status no longer reads it once the transport is ready.
	if inner := conn.muLockedInner(); inner != nil {
		inner.Cancel()
	}
	go conn.watch(transport)
}

// watch reports the end of the transport as the connection's end, so the
// session status and any SSH-face features agree that it is over.
func (conn *bootConn) watch(transport bootSession) {
	select {
	case <-transport.Done():
	case <-conn.ctx.Done():
		return
	}
	conn.mu.Lock()
	if conn.status.Phase != sshconn.PhaseClosed {
		conn.status.Version++
		conn.status.Phase = sshconn.PhaseClosed
		conn.status.Err = transport.Err()
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

func (conn *bootConn) fail(err error) {
	if conn.ctx.Err() != nil {
		return // cancelled; the session is not waiting for a result
	}
	conn.mu.Lock()
	conn.status.Version++
	conn.status.Phase = sshconn.PhaseFailed
	conn.status.Err = err
	conn.status.ServerVersion = ""
	conn.mu.Unlock()
	if conn.inner != nil {
		conn.inner.Cancel()
	}
	if conn.notify != nil {
		conn.notify()
	}
}

func (conn *bootConn) muLockedInner() Connection {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.inner
}

// The prompt methods belong to the SSH bootstrap. After mosh is ready there is
// nothing to answer.
func (conn *bootConn) TrustHostKey(save bool) {
	if inner := conn.muLockedInner(); inner != nil {
		inner.TrustHostKey(save)
	}
}
func (conn *bootConn) RejectHostKey() {
	if inner := conn.muLockedInner(); inner != nil {
		inner.RejectHostKey()
	}
}
func (conn *bootConn) SubmitPassword(password string) {
	if inner := conn.muLockedInner(); inner != nil {
		inner.SubmitPassword(password)
	}
}
func (conn *bootConn) SubmitAnswers(answers []string) {
	if inner := conn.muLockedInner(); inner != nil {
		inner.SubmitAnswers(answers)
	}
}
func (conn *bootConn) SubmitKeyPassphrase(passphrase string) {
	if inner := conn.muLockedInner(); inner != nil {
		inner.SubmitKeyPassphrase(passphrase)
	}
}
func (conn *bootConn) SkipIdentity() {
	if inner := conn.muLockedInner(); inner != nil {
		inner.SkipIdentity()
	}
}

// Cancel ends the session: the transport's shutdown goes to the remote server,
// and the bootstrap connection, if it is still up, is cancelled too.
func (conn *bootConn) Cancel() {
	conn.cancel()
	conn.mu.Lock()
	transport, inner, shell := conn.transport, conn.inner, conn.shell
	conn.transport = nil
	conn.shell = nil
	if conn.status.Phase != sshconn.PhaseClosed {
		conn.status.Version++
		conn.status.Phase = sshconn.PhaseClosed
	}
	conn.mu.Unlock()
	if shell != nil {
		shell.Close()
	}
	if transport != nil {
		transport.Close()
	}
	if inner != nil {
		inner.Cancel()
	}
}

// OpenShell hands the transport's terminal to the workbench at its size.
func (conn *bootConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	conn.mu.Lock()
	transport := conn.transport
	conn.mu.Unlock()
	if transport == nil {
		return nil, fmt.Errorf(conn.messages.MoshBootstrapFailedFmt, "the terminal transport is not ready")
	}
	shell := transport.shell(config.Size(), conn.notify, conn.messages)
	conn.mu.Lock()
	conn.shell = shell
	conn.mu.Unlock()
	return shell, nil
}

func (conn *bootConn) OpenSFTP() (sftpclient.Remote, error) { return nil, errNoServer }

func (conn *bootConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *bootConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *bootConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *bootConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *bootConn) RunCommand(context.Context, string, int) ([]byte, error) {
	return nil, errNoServer
}

func (conn *bootConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *bootConn) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errNoServer
}

// firstLine is the useful part of a failed bootstrap's output for a message.
func firstLine(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return "no output"
}
