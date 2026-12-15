package workbench

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/vivaui/viva/components"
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
	password string
	// attempt and prompt number the questions this connection has published, the
	// way an SSH transport's do: the window tells a fresh question from the answer
	// it already gave by the prompt number alone.
	attempt int
	prompt  uint64
	// tlsUsed says the login that proved this account ran inside TLS. A server
	// that would not take it is what the window warns about.
	tlsUsed bool
}

// newFTPConn starts the login and returns at once, the way a Telnet or serial
// tab's connection does.
func (state *State) newFTPConn(host Host, notify func()) *ftpConn {
	ctx, cancel := context.WithCancel(context.Background())
	open := state.openFTP
	if open == nil {
		open = state.ftpDial
	}
	conn := &ftpConn{host: host, notify: notify, open: open, ctx: ctx, cancel: cancel,
		answers: make(chan []string, 1),
		status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting,
			Endpoint: sshconn.Endpoint{Host: host.Address, Port: host.Port, User: state.login(host)}}}
	// ponytail: URL/link password first; avoids burning one server auth allowance. Upgrade path: unify with vault autofill.
	conn.password = host.linkPassword
	if conn.password == "" {
		conn.password = state.credentialPassword(host)
	}
	go conn.run()
	return conn
}

// ftpDial opens one FTP session for host. The host's proxy carries the data
// connections as well as the control one: a server behind a gateway answers PASV
// with a port on itself, and that port is only reachable by the same route.
func (state *State) ftpDial(ctx context.Context, host Host, password string) (*ftpclient.Client, error) {
	mode := ftpclient.TLSTry
	if host.FTPSecure {
		mode = ftpclient.TLSRequired
	}
	config := ftpclient.Config{
		Address:  net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port))),
		User:     host.User,
		Password: password,
		TLS:      mode,
		Timeout:  state.connectionTimeout,
	}
	if proxy := state.proxyForHost(host); proxy.Uses(config.Address) {
		timeout := config.Timeout
		config.Dialer = func(ctx context.Context, address string) (net.Conn, error) {
			return proxy.DialAs(ctx, timeout, address, host.User)
		}
	}
	return ftpclient.Dial(ctx, config)
}

// credentialPassword is the password saved for an FTP host, and an empty string
// when none is: a shared password the host names, or the host's own. A host with
// no saved password is asked for one when the server refuses the account, the way
// a remote desktop's is.
func (state *State) credentialPassword(host Host) string {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() {
		return ""
	}
	if host.Credential != "" {
		if value, found, err := vaultFile.Get(credentialSecretName(host.Credential)); err == nil && found {
			return value
		}
	}
	if name, ok := hostPasswordSecretName(host); ok {
		if value, found, err := vaultFile.Get(name); err == nil && found {
			return value
		}
	}
	return ""
}

func (conn *ftpConn) run() {
	for {
		session, err := conn.open(conn.ctx, conn.host, conn.secret())
		if err == nil {
			// The account is proved. The panel dials the sessions it transfers
			// through, so this one is given back rather than held idle: an FTP
			// server ends an idle control connection whenever it likes.
			secured := session.TLS()
			_ = session.Close()
			conn.mu.Lock()
			conn.tlsUsed = secured
			conn.mu.Unlock()
			conn.publish(sshconn.PhaseConnected, nil)
			return
		}
		if conn.ctx.Err() != nil {
			return
		}
		if !ftpRefusedLogin(err) {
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

func (conn *ftpConn) secret() string {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.password
}

// publish reports a phase the window can act on.
func (conn *ftpConn) publish(phase sshconn.Phase, err error) {
	conn.mu.Lock()
	conn.status.Version++
	conn.status.Phase = phase
	conn.status.Err = err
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
	conn.attempt++
	conn.prompt++
	conn.status.Version++
	conn.status.Phase = sshconn.PhasePasswordPrompt
	conn.status.Err = nil
	conn.status.Attempt = conn.attempt
	conn.status.Prompt = conn.prompt
	conn.status.Questions = []sshconn.Question{{Secret: true}}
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
		conn.password = answers[0]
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
	password := conn.secret()
	open := func() (sftpclient.FTPAccount, error) {
		session, err := conn.open(conn.ctx, conn.host, password)
		if err != nil {
			return nil, err
		}
		conn.track(session)
		return session, nil
	}
	return sftpclient.OpenFTP(open), nil
}

// track remembers a session so the end of the connection can close what the
// panel did not, and drops the ones already given back.
func (conn *ftpConn) track(session *ftpclient.Client) {
	conn.mu.Lock()
	kept := conn.sessions[:0]
	for _, held := range conn.sessions {
		if held != session && !held.Done() {
			kept = append(kept, held)
		}
	}
	conn.sessions = append(kept, session)
	conn.mu.Unlock()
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
	// ponytail: replace a stale buffered answer so a repeated submit cannot block the UI.
	// Upgrade path: carry prompt/attempt id like the SSH transport.
	select {
	case conn.answers <- answers:
		return
	case <-conn.ctx.Done():
		return
	default:
	}
	select {
	case <-conn.answers:
	default:
	}
	select {
	case conn.answers <- answers:
	case <-conn.ctx.Done():
	}
}

// Cancel stops the login and gives up every session the panel still holds.
func (conn *ftpConn) Cancel() {
	conn.cancel()
	conn.mu.Lock()
	sessions := conn.sessions
	conn.sessions = nil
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

// encrypted reports whether the account was proved over a TLS connection.
func (conn *ftpConn) encrypted() bool {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.tlsUsed
}

// warnFTPPlaintext tells the person reading the panel, once per window, that the
// server took no TLS. A Telnet tab gets the same sentence in its terminal; a file
// manager has no terminal, so the notice lives on the window itself.
func (state *State) warnFTPPlaintext(w *sftpWindow, s *Session) {
	if s.host.Protocol != protocolFTP || w.ftpWarned {
		return
	}
	conn, ok := s.conn.(*ftpConn)
	if !ok || conn.encrypted() {
		return
	}
	w.ftpWarned = true
	w.notices.show(state.messages.Tools.ProtocolFTP, state.messages.Tools.FTPPlaintext, components.ToastWarning)
}

// ftpRefusedLogin reports a server that said no to the account. The client's own
// message carries the server's line, which begins with the 530 code.
func ftpRefusedLogin(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "530") || strings.Contains(text, "430") || strings.Contains(text, "ftp: login:")
}
