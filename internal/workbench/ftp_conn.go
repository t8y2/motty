package workbench

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"

	"motty/internal/ftpclient"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// An FTP host has no shell to run, no host key to trust and no port to forward:
// its whole session is the file manager's. ftpConn is the connection such a
// window dials. It publishes the same status an SSH transport does, so the
// connect page, its password prompt and its retry button all work unchanged, and
// it answers OpenSFTP with a file backend that speaks FTP.
//
// One connection is not one FTP session. A server takes one command at a time on
// its control connection, so a panel that lists a folder while a file uploads
// needs two, which is what every FTP client has done since the protocol began:
// each backend the window opens dials a session of its own and keeps it until the
// panel gives it back.

// errFTPTerminal is what an FTP host says to a request for a shell.
var errFTPTerminal = errors.New("workbench: an FTP host has no terminal")

type ftpConn struct {
	host   Host
	notify func()
	open   func(context.Context, Host, string) (*ftpclient.Client, error)

	answers chan []string
	ctx     context.Context
	cancel  context.CancelFunc

	mu       sync.Mutex
	status   sshconn.Status
	sessions []*ftpclient.Client
	initial  *ftpclient.Client
	password string
	// attempt and prompt number the questions this connection has published, the
	// way an SSH transport's do: the window tells a fresh question from the answer
	// it already gave by the prompt number alone.
	attempt int
	prompt  uint64
}

// newFTPConn starts the login and returns at once, the way a Telnet or serial
// tab's connection does.
func (state *State) newFTPConn(host Host, notify func()) *ftpConn {
	if host.PromptCredentials {
		// Only an explicit "anonymous" answer may choose anonymous login.
		host.User, host.Credential = "", ""
	} else {
		host.User = state.login(host)
	}
	needsPassword := host.PromptCredentials || host.User != "anonymous" || host.linkPassword != ""
	host.linkPassword = ""
	ctx, cancel := context.WithCancel(context.Background())
	open := state.openFTP
	if open == nil {
		open = state.ftpDialer(host)
	}
	conn := &ftpConn{host: host, notify: notify, open: open, ctx: ctx, cancel: cancel,
		answers: make(chan []string, 1),
		status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting,
			Endpoint: sshconn.Endpoint{Host: host.Address, Port: host.Port, User: host.User}}}
	go conn.run(needsPassword)
	return conn
}

// Freeze the proxy and timeout on the UI thread for control and data sockets.
func (state *State) ftpDialer(host Host) func(context.Context, Host, string) (*ftpclient.Client, error) {
	var proxy *sshconn.Proxy
	if state.options.DialDirect == nil {
		proxy = state.proxyForHost(host)
	}
	return state.hostCatalog.ftpDialer(host, proxy, state.options.DialDirect)
}

func (catalog *hostCatalog) ftpDialer(host Host, proxy *sshconn.Proxy, direct func(context.Context, string, string) (net.Conn, error)) func(context.Context, Host, string) (*ftpclient.Client, error) {
	config := ftpclient.Config{
		Address:  net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port))),
		TLS:      host.FTPMode,
		Encoding: host.Encoding,
		Timeout:  catalog.connectionTimeout,
	}
	if direct != nil {
		config.Dialer = func(ctx context.Context, address string) (net.Conn, error) { return direct(ctx, "tcp", address) }
	}
	return func(ctx context.Context, account Host, password string) (*ftpclient.Client, error) {
		c := config
		c.User, c.Password = account.User, password
		if direct == nil && proxy.Uses(c.Address) {
			c.Dialer = func(ctx context.Context, address string) (net.Conn, error) {
				return proxy.DialAs(ctx, config.Timeout, address, account.User)
			}
		}
		return ftpclient.Dial(ctx, c)
	}
}

func (conn *ftpConn) run(needsPassword bool) {
	if needsPassword && !conn.ask() {
		return
	}
	for conn.ctx.Err() == nil {
		conn.mu.Lock()
		host, password := conn.host, conn.password
		conn.mu.Unlock()
		session, err := conn.open(conn.ctx, host, password)
		if err == nil {
			// Hand the authenticated control socket to the first browser. A
			// listing should not cost a second login or consume a second ticket.
			conn.mu.Lock()
			if conn.ctx.Err() != nil {
				conn.mu.Unlock()
				_ = session.Close()
				return
			}
			conn.initial = session
			conn.sessions = append(conn.sessions, session)
			conn.mu.Unlock()
			conn.publish(sshconn.PhaseConnected, nil)
			return
		}
		if conn.ctx.Err() != nil {
			return
		}
		if !errors.Is(err, ftpclient.ErrLogin) {
			conn.publish(sshconn.PhaseFailed, err)
			return
		}
		// A refused password is the one question an FTP server asks. The window
		// answers it the way it answers a remote desktop's.
		if !conn.ask() {
			return
		}
	}
}

// publish reports a phase the window can act on.
func (conn *ftpConn) publish(phase sshconn.Phase, err error) {
	conn.mu.Lock()
	if conn.ctx.Err() != nil {
		conn.mu.Unlock()
		return
	}
	conn.status.Version++
	conn.status.Phase = phase
	conn.status.Err = err
	if phase == sshconn.PhaseFailed && conn.host.PromptCredentials {
		conn.host.User, conn.password = "", ""
	}
	if phase == sshconn.PhaseConnected {
		conn.status.Method = "ftp"
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

// ask raises the password question and waits for the window's answer.
func (conn *ftpConn) ask() bool {
	conn.mu.Lock()
	if conn.ctx.Err() != nil {
		conn.mu.Unlock()
		return false
	}
	conn.attempt++
	conn.prompt++
	conn.status.Version++
	conn.status.Phase = sshconn.PhasePasswordPrompt
	conn.status.Err = nil
	conn.status.Attempt = conn.attempt
	conn.status.Prompt = conn.prompt
	conn.status.Questions = []sshconn.Question{{Secret: true}}
	if conn.host.PromptCredentials {
		conn.host.User, conn.password = "", ""
		conn.status.Questions = loginQuestions()
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
	select {
	case answers := <-conn.answers:
		if len(answers) == 0 {
			return false
		}
		conn.mu.Lock()
		if conn.ctx.Err() != nil {
			conn.mu.Unlock()
			return false
		}
		if conn.host.PromptCredentials {
			conn.host.User = answers[0]
		}
		conn.password = answers[len(answers)-1]
		conn.status.Version++
		conn.status.Phase = sshconn.PhaseConnecting
		conn.status.Questions = nil
		conn.mu.Unlock()
		return true
	case <-conn.ctx.Done():
		return false
	}
}

// OpenSFTP opens the files behind the account. The backend dials its own session
// on first use and gives it up when the panel closes it, so a listing and a
// transfer never wait on each other.
func (conn *ftpConn) OpenSFTP() (sftpclient.Remote, error) {
	// A lazy backend must not retain a password after cancellation or
	// silently dial as anonymous while the account question is still open.
	open := func() (sftpclient.FTPAccount, error) {
		conn.mu.Lock()
		if conn.ctx.Err() != nil || conn.status.Phase != sshconn.PhaseConnected {
			conn.mu.Unlock()
			return nil, net.ErrClosed
		}
		host, password := conn.host, conn.password
		first := conn.initial
		conn.initial = nil
		conn.mu.Unlock()
		if first != nil {
			return first, nil
		}
		session, err := conn.open(conn.ctx, host, password)
		if err != nil {
			return nil, err
		}
		if !conn.track(session) {
			_ = session.Close()
			return nil, net.ErrClosed
		}
		return session, nil
	}
	return sftpclient.OpenFTP(open, conn.host.Encoding), nil
}

// track remembers a session so the end of the connection can close what the
// panel did not, and drops the ones already given back.
func (conn *ftpConn) track(session *ftpclient.Client) bool {
	conn.mu.Lock()
	if conn.ctx.Err() != nil {
		conn.mu.Unlock()
		return false
	}
	kept := conn.sessions[:0]
	for _, held := range conn.sessions {
		if held != session && !held.Done() {
			kept = append(kept, held)
		}
	}
	conn.sessions = append(kept, session)
	conn.mu.Unlock()
	return true
}

// Status is the connection page's view of the login.
func (conn *ftpConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

// TrustHostKey, RejectHostKey, SubmitKeyPassphrase and SkipIdentity answer the
// questions an FTP connection never asks.
func (conn *ftpConn) TrustHostKey(bool)          {}
func (conn *ftpConn) RejectHostKey()             {}
func (conn *ftpConn) SubmitKeyPassphrase(string) {}
func (conn *ftpConn) SkipIdentity()              {}

func (conn *ftpConn) SubmitPassword(password string) { conn.SubmitAnswers([]string{password}) }

func (conn *ftpConn) SubmitAnswers(answers []string) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.status.Phase != sshconn.PhasePasswordPrompt || conn.ctx.Err() != nil || len(answers) != len(conn.status.Questions) {
		return
	}
	if conn.host.PromptCredentials && strings.TrimSpace(answers[0]) == "" {
		return
	}
	conn.status.Phase = sshconn.PhaseConnecting
	conn.status.Version++
	conn.answers <- append([]string(nil), answers...)
}

// Cancel stops the login and gives up every session the panel still holds.
func (conn *ftpConn) Cancel() {
	conn.cancel()
	conn.mu.Lock()
	sessions := conn.sessions
	conn.sessions = nil
	conn.initial = nil
	conn.password = ""
	if conn.host.PromptCredentials {
		conn.host.User = ""
	}
	conn.status.Version++
	conn.status.Phase = sshconn.PhaseClosed
	conn.mu.Unlock()
	for _, session := range sessions {
		_ = session.Close()
	}
	if conn.notify != nil {
		conn.notify()
	}
}

// OpenShell has nothing to start: an FTP server offers no shell.
func (conn *ftpConn) OpenShell(sshconn.ShellConfig) (Shell, error) { return nil, errFTPTerminal }

// The capabilities only an SSH server has, said the way a Telnet session says
// them, so a menu item that reaches an FTP host fails with words instead of a
// panic.
func (conn *ftpConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *ftpConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *ftpConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *ftpConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *ftpConn) RunCommand(context.Context, string, int) ([]byte, error) {
	return nil, errNoServer
}

func (conn *ftpConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *ftpConn) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errNoServer
}
