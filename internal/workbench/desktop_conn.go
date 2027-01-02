package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"motty/internal/desktop"
	"motty/internal/desktop/pins"
	"motty/internal/desktop/rdp"
	spicebackend "motty/internal/desktop/spice"
	"motty/internal/rfb"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// vncAccount is the name under which a VNC password is asked for and kept in the
// vault prompt: "vnc@host:port". RealVNC system accounts use the separate prefix.
const vncAccount = "vnc"

const vncAccountPrefix = "vnc:"

// spiceAccount is the vault identity a SPICE ticket password is asked for and
// kept under: "spice@host:port". SPICE has no user name of its own.
const spiceAccount = "spice"

// rdpAccountPrefix starts the name of an RDP account in an endpoint: "rdp:alice"
// is alice's RDP login, whose password is kept in the vault as
// "password:rdp:alice@host:port", apart from an SSH account of the same name on
// the same machine. It also tells the RDP server's own questions from those of
// the SSH connection a tunneled desktop goes through.
const rdpAccountPrefix = "rdp:"

// rdpAccount splits what the user typed as an RDP account into the user and the
// domain: "CORP\alice" is alice in CORP. A plain name, or a user principal name
// ("alice@corp.example"), has no separate domain.
func rdpAccount(account string) (user, domain string) {
	if index := strings.IndexByte(account, '\\'); index > 0 {
		return account[index+1:], account[:index]
	}
	return account, ""
}

// desktopRequest is what opening a remote desktop needs.
type desktopRequest struct {
	Host      Host
	Timeout   time.Duration
	KeepAlive time.Duration
	Proxy     *sshconn.Proxy
	// Tunnel, when set, is the SSH connection the server is reached through: the
	// address is then dialed from the SSH server, as its own loopback.
	Tunnel Connection
	// TunnelTarget makes the tunnel dial the host's own address and port rather
	// than the SSH server's loopback: a jump route reaches the desktop from
	// another machine, while the ViaSSH switch reaches a server bound to the
	// loopback of the machine it runs on.
	TunnelTarget bool
	// TunnelRelay is the program, with the tokens of ExpandProxyCommand, a
	// tunnel runs in a shell on its host to reach the desktop: the relay of a
	// jump route that goes through the jump host's shell. Empty means a
	// forwarded channel.
	TunnelRelay string
	// Direct opens the server's byte stream when there is no tunnel. Nil dials
	// with this computer's network stack. A page whose network lives behind a
	// relay supplies its own dialer here, as it does for SSH.
	Direct func(context.Context, string, string) (net.Conn, error)
	// ViaSSH says the username is the SSH gateway's, not the desktop's, for a
	// server reached on that gateway's loopback. A jump route leaves it false:
	// the account is the desktop's there.
	ViaSSH bool
	// VNCUser is the saved desktop account, separate from any SSH login.
	VNCUser string
	// Ask is called when the server wants a password; see desktop.Options.
	Ask func() (string, error)
	// AskAccount is called when an RDP server redirects the connection to
	// another account without its password; see desktop.Options.
	AskAccount     func(domain, username string) (string, error)
	Notify         func()
	AskCredentials func() (username, password string, err error)
	// Width, Height and Scale are the desktop the pane asks for, in device
	// pixels and display scale; see desktop.Options.
	Width, Height int
	Scale         float32
	// LockKeys is which of this computer's lock keys are on when the connection
	// opens; see desktop.Options.LockKeys.
	LockKeys desktop.LockKeys
	// Verify decides on the certificate a desktop server presents; see
	// desktop.Options.VerifyCertificate.
	Verify          func(address string, der []byte) error
	VerifyServerKey func(address string, publicKeyDER []byte) error
}

// A same-machine tunnel owns Host.User. A jump route leaves it to the desktop.
func (request *desktopRequest) desktopUsername() string {
	if request.VNCUser != "" {
		return request.VNCUser
	}
	if request.ViaSSH {
		return ""
	}
	return request.Host.User
}

// desktopKeepAliveConfig translates the configured idle duration into
// operating-system TCP keepalive parameters matching a 5s three-probe retry.
func desktopKeepAliveConfig(interval time.Duration) sshconn.KeepAliveConfig {
	if interval <= 0 {
		return sshconn.KeepAliveConfig{}
	}
	count := 3
	return sshconn.KeepAliveConfig{
		Interval: interval,
		Timeout:  min(interval, 5*time.Second),
		CountMax: &count,
	}
}

// desktopSource is a Connection that carries a remote desktop.
type desktopSource interface {
	Desktop() desktop.Session
}

// desktopConn is the Connection of a remote-desktop tab. It connects in the
// background, so the tab shows the connection page meanwhile; asks for the
// password through the same dialog an SSH password uses; and, for a host reached
// through SSH, lets the SSH connection's questions (host key, password) through
// first. Once up it holds the desktop session for the tab to show.
type desktopConn struct {
	resizeRedial     bool
	keyboardReleased bool
	notify           func()
	ctx              context.Context
	cancel           context.CancelFunc
	request          desktopRequest
	open             func(context.Context, desktopRequest) (desktop.Session, error)
	inner            Connection // the SSH tunnel, nil for a direct connection

	mu               sync.Mutex
	status           sshconn.Status
	session          desktop.Session
	answers          chan []string
	asking           bool // the open question is the VNC password's, not the SSH tunnel's
	credentialUser   string
	credentialMode   bool
	credentialFields int
	// certs keeps the server identities the user trusted; trusted holds those accepted
	// for this connection (the library connects more than once while it
	// negotiates), and certAsking says the open question is about a certificate.
	certs        *pins.Store
	identityFile string
	trusted      map[string]bool
	verifiedKey  sshconn.HostKeyInfo
	certAnswers  chan certReply
	certAsking   bool
	certAsked    int
	attempt      int
	prompt       uint64
	// redirectAccount is the account an RDP redirection named, as DOMAIN\user,
	// while its password is asked for; redirectAttempts counts the questions
	// for each such account, apart from those for the user's own. redirectAnswers
	// keeps what the user answered for each, for the next attempt and the
	// redial of a resized pane; it is never saved. redirectRefused says the
	// server refused one of them: the next question for the user's own account
	// is a first try again, since that account was accepted, so the vault
	// answers it (with a fresh one-time code) and the dialog does not call it
	// refused.
	redirectAccount  string
	redirectAsking   bool
	redirectRefused  bool
	redirectAttempts map[string]int
	redirectAnswers  map[string]string
	innerVersion     uint64
	dialing          bool
	closed           bool
}

// inherit takes over what the connection of a pane that is redialed for a new
// size learned: the certificates the user trusted, and the answers for the
// accounts a redirection named, which are not asked about again as the
// user's own password is not (inheritedPassword).
func (conn *desktopConn) inherit(previous *desktopConn) {
	previous.mu.Lock()
	defer previous.mu.Unlock()
	for identity, trusted := range previous.trusted {
		conn.trusted[identity] = trusted
	}
	for account, answer := range previous.redirectAnswers {
		if conn.redirectAnswers == nil {
			conn.redirectAnswers = map[string]string{}
		}
		conn.redirectAnswers[account] = answer
	}
}

// newDesktopConn starts connecting host and returns at once. tunnel, if not nil,
// is the SSH connection to go through; its notifications must be routed to
// innerChanged by the caller (see State.newDesktopConn).
func newDesktopConn(host Host, notify func(), open func(context.Context, desktopRequest) (desktop.Session, error), timeout time.Duration, proxy *sshconn.Proxy, certs *pins.Store) *desktopConn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &desktopConn{
		notify: notify, ctx: ctx, cancel: cancel, open: open, answers: make(chan []string, 1),
		certs: certs, trusted: map[string]bool{}, certAnswers: make(chan certReply, 1),
	}
	if !host.tunneled() {
		conn.credentialUser = host.User
	}
	conn.request = desktopRequest{
		Host: host, Timeout: timeout, Proxy: proxy, Ask: conn.ask, AskAccount: conn.askAccount, Notify: notify,
		AskCredentials: conn.askCredentials,
		Verify:         conn.verifyCertificate, VerifyServerKey: conn.verifyServerKey,
		ViaSSH: host.tunneled(),
	}
	conn.status = sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting, Endpoint: conn.endpoint()}
	return conn
}

func (conn *desktopConn) endpoint() sshconn.Endpoint {
	host := conn.request.Host
	if host.Protocol == protocolRDP {
		account := host.User
		if conn.redirectAsking {
			account = conn.redirectAccount
		}
		return sshconn.Endpoint{Host: host.Address, Port: host.Port, User: rdpAccountPrefix + account}
	}
	if host.Protocol == protocolSPICE {
		return sshconn.Endpoint{Host: host.Address, Port: host.Port, User: spiceAccount}
	}
	if conn.credentialMode {
		return sshconn.Endpoint{Host: host.Address, Port: host.Port, User: vncAccountPrefix + conn.credentialUser}
	}
	return sshconn.Endpoint{Host: host.Address, Port: host.Port, User: vncAccount}
}

// certReply is the user's answer to a certificate question.
type certReply struct{ accept, save bool }

// verifyCertificate is the question a desktop server's certificate raises
// mid-handshake. A certificate the user trusted before, as the same server,
// passes; a new one, or a changed one, waits for the user, and a refusal ends
// the connection. It blocks until the question is answered or the connection
// cancelled.
func (conn *desktopConn) verifyCertificate(address string, der []byte) error {
	if conn.request.Host.Protocol == protocolSPICE {
		return conn.verifyIdentity(pins.Endpoint{Protocol: pins.SPICE, Address: address}, spiceCertificateType, der)
	}
	if conn.request.Host.Protocol == protocolVNC {
		return conn.verifyIdentity(pins.Endpoint{Protocol: pins.VNC, Address: address}, vncCertificateType, der)
	}
	return conn.verifyIdentity(pins.Endpoint{Protocol: pins.RDP, Address: address}, rdpCertificateType, der)
}

func (conn *desktopConn) verifyServerKey(address string, publicKeyDER []byte) error {
	return conn.verifyIdentity(pins.Endpoint{Protocol: pins.VNC, Address: address}, vncServerKeyType, publicKeyDER)
}

func (conn *desktopConn) verifyIdentity(endpoint pins.Endpoint, keyType string, der []byte) error {
	fingerprint := pins.Fingerprint(der)
	trustedName := endpoint.String() + "\x00" + fingerprint
	info := sshconn.HostKeyInfo{Address: endpoint.Address, Type: keyType, Fingerprint: fingerprint, File: conn.identityFile}
	conn.mu.Lock()
	if conn.trusted[trustedName] {
		conn.verifiedKey = info
		conn.mu.Unlock()
		return nil
	}
	conn.mu.Unlock()
	var previous string
	if conn.certs != nil {
		pinned, err := conn.certs.Lookup(endpoint)
		if err != nil {
			return fmt.Errorf("reading the trusted server identities: %w", err)
		}
		if pinned == fingerprint {
			conn.mu.Lock()
			conn.trusted[trustedName] = true
			conn.verifiedKey = info
			conn.mu.Unlock()
			return nil
		}
		previous = pinned
	}
	if previous != "" {
		info.Known = []string{previous}
		if conn.request.Host.Protocol == protocolVNC {
			conn.mu.Lock()
			conn.status.HostKey = info
			conn.publish()
			return fmt.Errorf("%w for %s", sshconn.ErrHostKeyChanged, endpoint.Address)
		}
	}
	conn.mu.Lock()
	conn.certAsked++
	conn.prompt++
	conn.certAsking = true
	conn.status = sshconn.Status{
		Version: conn.status.Version, Phase: sshconn.PhaseHostKeyPrompt, Prompt: conn.prompt, Endpoint: conn.endpoint(),
		Attempt: conn.certAsked, HostKey: info,
	}
	conn.publish()
	var reply certReply
	select {
	case reply = <-conn.certAnswers:
	case <-conn.ctx.Done():
		return sshconn.ErrCanceled
	}
	conn.mu.Lock()
	conn.certAsking = false
	rejectedKey := conn.status.HostKey
	conn.status = sshconn.Status{Version: conn.status.Version, Phase: sshconn.PhaseConnecting, Endpoint: conn.endpoint()}
	if !reply.accept {
		conn.status.HostKey = rejectedKey
	}
	conn.publish()
	if !reply.accept {
		return sshconn.ErrHostKeyRejected
	}
	if reply.save {
		if conn.certs == nil {
			return errors.New("server identity store is unavailable")
		}
		if err := conn.certs.Remember(endpoint, fingerprint, previous); err != nil {
			return fmt.Errorf("remembering the server identity: %w", err)
		}
	}
	conn.mu.Lock()
	conn.trusted[trustedName] = true
	conn.verifiedKey = info
	conn.mu.Unlock()
	return nil
}

func (conn *desktopConn) verifiedServerIdentity() sshconn.HostKeyInfo {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.verifiedKey
}

// rdpCertificateType is what the host-key dialog calls an RDP server's key.
const rdpCertificateType = "RDP certificate (X.509)"

// spiceCertificateType is what the host-key dialog calls a SPICE server's key.
const spiceCertificateType = "SPICE certificate (X.509)"

const vncServerKeyType = "VNC server key (RSA)"

const vncCertificateType = "VNC certificate (X.509)"

func vncIdentityKind(kind string) bool {
	return kind == vncServerKeyType || kind == vncCertificateType
}

// startDirect begins dialing the VNC server.
func (conn *desktopConn) startDirect() { go conn.run() }

// publish replaces the status and wakes the window. The caller holds the lock
// and has set the fields; publish releases it.
func (conn *desktopConn) publish() {
	conn.status.Version++
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

// ask is the password question the server raises mid-handshake. It blocks until
// the user has answered or the connection was cancelled.
func (conn *desktopConn) ask() (string, error) {
	conn.mu.Lock()
	if conn.redirectRefused {
		conn.attempt = 1
	} else {
		conn.attempt++
	}
	conn.redirectRefused = false
	return conn.askPassword(conn.attempt, false)
}

// askAccount asks for the password of the account an RDP redirection names
// in place of the user's. The question names that account, so the vault keeps
// its answer apart from the host's own password (see passwordPart).
func (conn *desktopConn) askAccount(domain, username string) (string, error) {
	account := username
	if domain != "" {
		account = domain + `\` + username
	}
	key := rdp.RedirectAccountKey(domain, username)
	conn.mu.Lock()
	if answer, ok := conn.redirectAnswers[key]; ok {
		conn.mu.Unlock()
		return answer, nil
	}
	if conn.session != nil {
		// The session runs: a question now would take its pane away, and the
		// running state could only come back before the server has checked
		// the answer. The redirection ends the session instead.
		conn.mu.Unlock()
		return "", fmt.Errorf("the server moved the session to %s, whose password it did not send", account)
	}
	if conn.redirectAttempts == nil {
		conn.redirectAttempts = map[string]int{}
	}
	conn.redirectAccount = account
	conn.redirectAttempts[key]++
	answer, err := conn.askPassword(conn.redirectAttempts[key], true)
	if err == nil {
		conn.mu.Lock()
		if conn.redirectAnswers == nil {
			conn.redirectAnswers = map[string]string{}
		}
		conn.redirectAnswers[key] = answer
		conn.mu.Unlock()
	}
	return answer, err
}

// askPassword publishes one secret question, with conn.mu held, and waits
// for its answer. redirect says it is for the account in redirectAccount.
func (conn *desktopConn) askPassword(attempt int, redirect bool) (string, error) {
	conn.prompt++
	conn.asking = true
	conn.redirectAsking = redirect
	conn.credentialMode, conn.credentialFields = false, 1
	conn.status = sshconn.Status{
		Version: conn.status.Version, Phase: sshconn.PhasePasswordPrompt, Prompt: conn.prompt, Endpoint: conn.endpoint(), Attempt: attempt,
		// A remote desktop asks one plain secret question. Autofill and the
		// save box both decide by the question list; without it a saved VNC or
		// RDP password can be written but never used again.
		Questions: []sshconn.Question{{Secret: true}},
	}
	conn.publish()
	select {
	case answers := <-conn.answers:
		conn.mu.Lock()
		conn.asking, conn.redirectAsking = false, false
		conn.status = sshconn.Status{Version: conn.status.Version, Phase: sshconn.PhaseConnecting, Endpoint: conn.endpoint()}
		conn.publish()
		return answers[0], nil
	case <-conn.ctx.Done():
		return "", sshconn.ErrCanceled
	}
}

// askCredentials keeps system-account passwords separate from password-only
// VNC, including when a user switches between these schemes on one server.
func (conn *desktopConn) askCredentials() (username, password string, err error) {
	conn.mu.Lock()
	questions := []sshconn.Question{{Secret: true}}
	if conn.credentialUser == "" || conn.attempt > 0 {
		questions = []sshconn.Question{{}, {Secret: true}}
	}
	conn.attempt++
	conn.prompt++
	conn.asking, conn.credentialMode = true, true
	conn.credentialFields = len(questions)
	conn.status = sshconn.Status{
		Version: conn.status.Version, Phase: sshconn.PhasePasswordPrompt, Prompt: conn.prompt,
		Endpoint: conn.endpoint(), Attempt: conn.attempt, Questions: questions,
	}
	conn.publish()
	select {
	case answers := <-conn.answers:
		conn.mu.Lock()
		if len(answers) == 2 {
			conn.credentialUser, password = answers[0], answers[1]
		} else {
			password = answers[0]
		}
		username = conn.credentialUser
		conn.asking = false
		conn.status = sshconn.Status{Version: conn.status.Version, Phase: sshconn.PhaseConnecting, Endpoint: conn.endpoint()}
		conn.publish()
		return username, password, nil
	case <-conn.ctx.Done():
		return "", "", sshconn.ErrCanceled
	}
}

// run connects, asking again when the password was refused, and then waits for
// the session to end.
func (conn *desktopConn) run() {
	var session desktop.Session
	var err error
	for {
		// Trust survives an authentication retry, but the displayed identity
		// must come from this handshake, which may use a different security mode.
		conn.mu.Lock()
		conn.verifiedKey = sshconn.HostKeyInfo{}
		conn.mu.Unlock()
		session, err = conn.open(conn.ctx, conn.request)
		// A password the server's redirection sent is not the user's: asking
		// the user again would blame, and forget, the user's own.
		if !isDesktopAuthFailure(err) || errors.Is(err, rdp.ErrRedirectPasswordRefused) || conn.ctx.Err() != nil {
			break
		}
		// Refused: the next attempt asks again, and the dialog says so.
		conn.mu.Lock()
		refused, redirected := errors.AsType[*rdp.RedirectedAccountError](err)
		conn.redirectRefused = redirected
		if redirected {
			// Only the account refused is asked again, as a retry even when
			// its answer came from the pane this one was redialed for.
			key := rdp.RedirectAccountKey(refused.Domain, refused.Username)
			delete(conn.redirectAnswers, key)
			if conn.redirectAttempts == nil {
				conn.redirectAttempts = map[string]int{}
			}
			conn.redirectAttempts[key] = max(conn.redirectAttempts[key], 1)
		}
		conn.mu.Unlock()
	}
	conn.mu.Lock()
	switch {
	case conn.ctx.Err() != nil:
		conn.status.Phase, conn.status.Err = sshconn.PhaseClosed, sshconn.ErrCanceled
		conn.publish()
		if err == nil {
			session.Close()
		}
		return
	case err != nil:
		if isDesktopAuthFailure(err) || errors.Is(err, rfb.ErrAuthRequired) || errors.Is(err, rdp.ErrAuthRequired) {
			err = fmt.Errorf("%w: %v", sshconn.ErrAuthFailed, err)
		}
		conn.status.Phase, conn.status.Err = sshconn.PhaseFailed, err
		conn.publish()
		return
	}
	conn.session = session
	conn.status.Phase, conn.status.Method = sshconn.PhaseConnected, session.Info().Protocol
	conn.status.ServerVersion, conn.status.Err = "", nil
	conn.publish()

	select {
	case <-session.Done():
	case <-conn.ctx.Done():
		session.Close()
		return
	}
	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		return
	}
	reason := session.Err()
	if reason == nil {
		reason = errors.New("the server closed the connection")
	}
	conn.status.Phase, conn.status.Err = sshconn.PhaseClosed, fmt.Errorf("%w: %w", sshconn.ErrDisconnected, reason)
	conn.publish()
}

// innerChanged follows the SSH tunnel: its questions are the user's to answer
// first; once it is connected the VNC server is dialed through it; and if it
// ends, so does the desktop.
func (conn *desktopConn) innerChanged() {
	conn.mu.Lock()
	inner := conn.inner
	conn.mu.Unlock()
	if inner == nil {
		return // newDesktopConn calls again once the tunnel is attached
	}
	status := inner.Status()
	// The SSH target is a gateway of the desktop, so its questions and saved
	// credentials belong to that gateway regardless of its login name.
	status.EndpointRole = sshconn.EndpointProxyJump
	conn.mu.Lock()
	if conn.closed || status.Version == conn.innerVersion {
		conn.mu.Unlock()
		return
	}
	conn.innerVersion = status.Version
	// The desktop's own questions share one numbering with the tunnel's: the
	// VNC password is asked after the gateway's prompt was answered, and a
	// number that started again at 1 would look like that answered question.
	conn.prompt = max(conn.prompt, status.Prompt)
	switch status.Phase {
	case sshconn.PhaseConnected:
		if conn.dialing {
			conn.mu.Unlock()
			return
		}
		conn.dialing = true
		conn.status = sshconn.Status{Version: conn.status.Version, Phase: sshconn.PhaseConnecting, Endpoint: conn.endpoint(), EndpointRole: sshconn.EndpointTarget}
		conn.publish()
		go conn.run()
	case sshconn.PhaseClosed, sshconn.PhaseFailed:
		session := conn.session
		if conn.session != nil || conn.dialing {
			// The tunnel went down under a running (or starting) desktop.
			if status.Err == nil || !errors.Is(status.Err, sshconn.ErrCanceled) {
				status.Err = fmt.Errorf("%w: the SSH connection ended", sshconn.ErrDisconnected)
			}
			conn.cancel()
		}
		status.Version = conn.status.Version
		conn.status = status
		conn.publish()
		if session != nil {
			session.Close()
		}
	default:
		version := conn.status.Version
		conn.status = status
		conn.status.Version = version
		conn.publish()
	}
}

func (conn *desktopConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

// Desktop is the session once the connection is up.
func (conn *desktopConn) Desktop() desktop.Session {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.session
}

// isDesktopAuthFailure reports whether the server refused the password, after
// which the user is asked again.
func isDesktopAuthFailure(err error) bool {
	return errors.Is(err, rfb.ErrAuthFailed) || errors.Is(err, rdp.ErrAuthFailed) || errors.Is(err, spicebackend.ErrAuthFailed)
}

func (conn *desktopConn) TrustHostKey(save bool) {
	conn.mu.Lock()
	certificate := conn.certAsking
	conn.mu.Unlock()
	if certificate {
		select {
		case conn.certAnswers <- certReply{accept: true, save: save}:
		default:
		}
		return
	}
	if conn.inner != nil {
		conn.inner.TrustHostKey(save)
	}
}

func (conn *desktopConn) RejectHostKey() {
	conn.mu.Lock()
	certificate := conn.certAsking
	conn.mu.Unlock()
	if certificate {
		select {
		case conn.certAnswers <- certReply{}:
		default:
		}
		return
	}
	if conn.inner != nil {
		conn.inner.RejectHostKey()
	}
}

func (conn *desktopConn) SubmitPassword(password string) {
	conn.mu.Lock()
	vncQuestion := conn.asking
	fields := conn.credentialFields
	conn.mu.Unlock()
	if !vncQuestion && conn.inner != nil {
		conn.inner.SubmitPassword(password)
		return
	}
	if !vncQuestion || fields != 1 {
		return
	}
	select {
	case conn.answers <- []string{password}:
	default:
	}
}

// SubmitAnswers answers the connection behind a remote desktop. A VNC
// password is the one question desktop.Session asks; anything else belongs to
// the SSH connection the desktop may travel through.
func (conn *desktopConn) SubmitAnswers(answers []string) {
	conn.mu.Lock()
	vncQuestion := conn.asking
	conn.mu.Unlock()
	if !vncQuestion {
		if conn.inner != nil {
			conn.inner.SubmitAnswers(answers)
		}
		return
	}
	conn.mu.Lock()
	fields := conn.credentialFields
	conn.mu.Unlock()
	if len(answers) != fields {
		return
	}
	select {
	case conn.answers <- append([]string(nil), answers...):
	default:
	}
}

func (conn *desktopConn) SubmitKeyPassphrase(passphrase string) {
	if conn.inner != nil {
		conn.inner.SubmitKeyPassphrase(passphrase)
	}
}

func (conn *desktopConn) SkipIdentity() {
	if conn.inner != nil {
		conn.inner.SkipIdentity()
	}
}

// Cancel stops connecting and lets go of the desktop.
func (conn *desktopConn) Cancel() {
	conn.mu.Lock()
	conn.closed = true
	session := conn.session
	conn.mu.Unlock()
	conn.cancel()
	// The desktop owns this tunnel. Stop it before waiting for session
	// shutdown: a final clipboard or TLS write can be stuck on SSH I/O,
	// and a forwarded channel doesn't support socket deadlines.
	if conn.inner != nil {
		conn.inner.Cancel()
	}
	if session != nil {
		session.Close()
	}
}

func (conn *desktopConn) OpenShell(sshconn.ShellConfig) (Shell, error) { return nil, errNoServer }
func (conn *desktopConn) OpenSFTP() (sftpclient.Remote, error)         { return nil, errNoServer }

func (conn *desktopConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *desktopConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *desktopConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *desktopConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *desktopConn) RunCommand(context.Context, string, int) ([]byte, error) {
	return nil, errNoServer
}

func (conn *desktopConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *desktopConn) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errNoServer
}

// rdpCertificatesFile keeps trusted desktop server identities next to SSH's
// known-hosts file. Its existing name preserves saved RDP trust.
const rdpCertificatesFile = "rdp_certificates"

// gatewayFor is the SSH host a tunneled desktop goes through: the saved SSH host
// at its address, with the same account for VNC, so its port, algorithms and
// jump route apply, or else plain SSH on the default port signing in as the
// account the form names. An RDP record names the Windows account, which is the
// SSH login of the same machine; this computer's account is never assumed.
func (state *State) gatewayFor(host Host) Host {
	if host.Protocol == protocolRDP {
		for _, saved := range state.hosts {
			if saved.isSSH() && saved.Address == host.Address {
				return saved
			}
		}
	} else {
		login := state.login(host)
		for _, saved := range state.hosts {
			if saved.isSSH() && saved.Address == host.Address && state.login(saved) == login {
				return saved
			}
		}
	}
	gateway := Host{Address: host.Address, User: host.User, Port: defaultPort}
	gateway.finish()
	return gateway
}

// newDesktopConn creates the connection of a VNC host.
func (state *State) newDesktopConn(session *Session, host Host, target desktopTarget, previous *desktopConn) *desktopConn {
	notify := state.notifyFor(session)
	open := state.dialDesktop
	if open == nil {
		open = openDesktopSession
	}
	var certs *pins.Store
	if state.options.KnownHostsPath != "" {
		certs = pins.New(filepath.Join(filepath.Dir(state.options.KnownHostsPath), rdpCertificatesFile))
	}
	conn := newDesktopConn(host, notify, open, state.connectionTimeout, state.proxyForHost(host), certs)
	if previous != nil {
		conn.inherit(previous)
	}
	if state.options.KnownHostsPath != "" {
		conn.identityFile = filepath.Join(filepath.Dir(state.options.KnownHostsPath), rdpCertificatesFile)
	}
	// A jump route owns a desktop host's connection: it says how the desktop
	// port is reached, and the ViaSSH switch is the same-machine tunnel only for
	// a host without one. A stopped route keeps the host direct, as it does for
	// an SSH host.
	_, routed := state.proxyRouteForTarget(host.ID)
	var runningRoute proxyRecord
	routeRunning := false
	if routed {
		conn.request.ViaSSH = false
		if host.Protocol == protocolVNC {
			conn.credentialUser = host.User
		}
		runningRoute, routeRunning = state.hostCatalog.proxyRoute(host.ID)
	}
	if host.Protocol == protocolVNC {
		if conn.credentialUser == "" {
			owner := state.secretOwner(host, sshconn.Endpoint{}, sshconn.EndpointTarget)
			account, ok, err := state.singleSavedVNCAccount(owner)
			if err != nil {
				state.status = state.vaultErrorText(err)
			} else if ok && account != "" {
				// Only the VNC system account is recovered. Host.User may belong to
				// an SSH tunnel, and password-only VNC still uses its legacy secret.
				// The password is requested after server identity verification.
				conn.credentialUser = account
				conn.request.VNCUser = account
			}
		}
	}
	if size, fixed := host.fixedDesktopSize(); fixed {
		// The server's own interface scale stays 100%: the fixed size is a
		// resolution, and the picture is scaled to the pane on this side.
		target = desktopTarget{width: size.width, height: size.height, scale: 1}
	}
	conn.request.KeepAlive = state.connectionKeepAlive
	conn.request.Direct = state.options.DialDirect
	conn.request.Width, conn.request.Height, conn.request.Scale = target.width, target.height, target.scale
	conn.request.LockKeys = state.lockKeys()
	var config sshconn.Config
	tunneled := false
	switch {
	case routed && routeRunning:
		// The desktop port is dialed at its own address from the route's nearest
		// jump, whose own route carries that SSH connection. A broken route
		// leaves no host to dial, and the connection says so.
		conn.request.TunnelTarget = true
		if runningRoute.ViaShell {
			conn.request.TunnelRelay = runningRoute.relayCommand()
		}
		if chain, valid := state.hostCatalog.proxyChainFor(host); valid && len(chain) > 0 {
			gateway := chain[0]
			if gateway.interactiveAuxConn() {
				config, _ = state.auxiliarySSHConfigFor(session, gateway)
			} else {
				config, _ = state.sshConfigFor(session, gateway)
			}
			hop := formatEndpoint(sshconn.Endpoint{Host: gateway.Address, Port: gateway.Port, User: state.hostCatalog.login(gateway)})
			if session.jumpPath != "" {
				hop = session.jumpPath + " → " + hop
			}
			session.jumpPath = hop
		}
		tunneled = true
	case routed:
		// Stopped: the host goes straight to its desktop, as an SSH host does.
	case host.tunneled():
		gateway := state.gatewayFor(host)
		if gateway.interactiveAuxConn() {
			config, _ = state.auxiliarySSHConfigFor(session, gateway)
		} else {
			config, _ = state.sshConfigFor(session, gateway) // a broken route has no host, and dialing says so
		}
		tunneled = true
	}
	if !tunneled {
		conn.startDirect()
		return conn
	}
	session.desktopTunnel = true
	config.Notify = conn.innerChanged
	inner := state.options.Dial(config)
	conn.mu.Lock()
	conn.inner = inner
	conn.request.Tunnel = inner
	conn.mu.Unlock()
	conn.innerChanged() // what it reported before it was ours to follow
	return conn
}
