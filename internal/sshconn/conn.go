// Package sshconn dials an SSH server, optionally through SSH jump hosts, and
// walks every endpoint through host-key verification and authentication.
// The connection runs on its own goroutine; the UI reads Status snapshots and
// answers prompts through methods, so the window thread never blocks on the
// network.
package sshconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"motty/internal/x11fwd"
)

// Phase is where a connection is in its life.
type Phase uint8

const (
	// PhaseConnecting covers the TCP dial and the key exchange.
	PhaseConnecting Phase = iota
	// PhaseHostKeyPrompt waits for the user to accept or reject a new or
	// changed host key.
	PhaseHostKeyPrompt
	// PhaseAuthenticating covers key and agent attempts, no input needed.
	PhaseAuthenticating
	// PhaseKeyPassphrasePrompt waits for an encrypted private-key passphrase.
	PhaseKeyPassphrasePrompt
	// PhasePasswordPrompt waits for the account password.
	PhasePasswordPrompt
	// PhaseConnected means the server accepted the credentials.
	PhaseConnected
	// PhaseFailed is terminal; Status.Err says why.
	PhaseFailed
	// PhaseClosed is terminal after a connected session ended or was closed.
	PhaseClosed
)

// Errors a connection can end with. Test with errors.Is.
var (
	ErrCanceled         = errors.New("sshconn: canceled")
	ErrHostKeyRejected  = errors.New("sshconn: host key rejected")
	ErrHostKeyChanged   = errors.New("sshconn: host key changed")
	ErrAuthFailed       = errors.New("sshconn: authentication failed")
	ErrDisconnected     = errors.New("sshconn: disconnected")
	ErrKeepAliveTimeout = errors.New("sshconn: keepalive timed out")
	// ErrHandshakeTimeout is a server that accepted the TCP connection but did
	// not finish its version and key exchange within the dial timeout.
	ErrHandshakeTimeout = errors.New("sshconn: handshake timed out")
	// ErrTooManyAuthAttempts is the authentication failure of a server that
	// ended the connection because the client offered too many keys. It is also
	// ErrAuthFailed, so callers that only distinguish refused credentials keep
	// working; a caller that can name the setting which avoids it tests this
	// error first.
	ErrTooManyAuthAttempts = errors.New("sshconn: too many authentication attempts")
	// ErrInteractiveOnly reports that the connection is confined to its
	// interactive session, so a service that needs another session channel on
	// it (such as SFTP or SCP) is refused instead of sent.
	ErrInteractiveOnly = errors.New("sshconn: interactive session only")
)

// maxPasswordAttempts is how many passwords the user may try per method.
const maxPasswordAttempts = 3

// HostKeyInfo describes the key a server presented.
type HostKeyInfo struct {
	// Address is the host:port the key was presented for.
	Address string
	// Type is the key algorithm, such as ssh-ed25519.
	Type string
	// Fingerprint is the SHA256 fingerprint in the form OpenSSH prints.
	Fingerprint string
	// Changed says the address has a trusted key of this type and the server
	// presented a different one.
	Changed bool
	// Known lists the fingerprints on file for this address whose key type
	// matches the presented key when Changed is set; it is empty for a first
	// connection.
	Known []string
	// File is the known-hosts file that holds (or will hold) the entry.
	File string
	// AutoTrusted says accept-new saved this first connection's key without
	// asking. The connection continues and the key is now in File.
	AutoTrusted bool
}

// Endpoint identifies one SSH account.
type Endpoint struct {
	Host string
	Port uint16
	User string
}

// Authentication describes which credentials one endpoint may use.
type Authentication struct {
	// Methods limits the SSH authentication methods offered. Zero uses the
	// default methods. Kerberos is opt-in.
	Methods AuthMethods
	// RequirePublicKey permits other methods only after the server reports
	// partial success for publickey. A rejected or unavailable key cannot fall
	// back to a password or keyboard-interactive login.
	RequirePublicKey bool
	// IdentityFiles lists private keys to try. Nil means the default OpenSSH
	// identities; an empty slice disables identity files.
	IdentityFiles []string
	// AdditionalIdentityFiles are tried after IdentityFiles, or after the
	// default identities when IdentityFiles is nil.
	AdditionalIdentityFiles []string
	// Agent controls whether the running ssh-agent is offered.
	Agent          bool
	IdentitiesOnly bool
}

// Equal reports whether two endpoints would authenticate the same way: the
// methods, identities and agent they offer. A connection authenticated under
// one policy is not another endpoint's connection, so it must not stand in for
// a login that endpoint is configured to make (and that the server may refuse).
// Nil and empty identity lists differ: nil tries the default identities, empty
// tries none.
func (authentication Authentication) Equal(other Authentication) bool {
	return authentication.Methods == other.Methods &&
		authentication.RequirePublicKey == other.RequirePublicKey &&
		authentication.Agent == other.Agent &&
		authentication.IdentitiesOnly == other.IdentitiesOnly &&
		equalIdentities(authentication.IdentityFiles, other.IdentityFiles) &&
		equalIdentities(authentication.AdditionalIdentityFiles, other.AdditionalIdentityFiles)
}

func equalIdentities(left, right []string) bool {
	return (left == nil) == (right == nil) && slices.Equal(left, right)
}

// SecurityKeyRequest names one hardware security-key identity the connection
// has to use. Path is a file path, or a StoredKeyPrefix reference.
type SecurityKeyRequest struct {
	Path      string
	PublicKey ssh.PublicKey
}

// StoredKeyPrefix starts the name of a private key that is not a file but is
// kept by the application, which Config.StoredKey reads. An absolute path never
// starts with it.
const StoredKeyPrefix = "sshkey:"

// IsStoredKey reports whether an entry of an identity list names a key kept by
// the application and not a file.
func IsStoredKey(ref string) bool { return strings.HasPrefix(ref, StoredKeyPrefix) }

// AuthMethods is a bit set of SSH authentication methods.
type AuthMethods uint8

const (
	AuthPublicKey AuthMethods = 1 << iota
	AuthKeyboardInteractive
	AuthPassword
	AuthKerberos
	AuthAll = AuthPublicKey | AuthKeyboardInteractive | AuthPassword
)

// EndpointRole says which endpoint currently owns the connection status.
type EndpointRole uint8

const (
	EndpointTarget EndpointRole = iota
	EndpointProxyJump
)

// Question is one prompt a server asks during keyboard-interactive
// authentication. The plain password method is one secret question without
// wording.
type Question struct {
	// Text is the server's own wording of what to answer: the last line of
	// the prompt, as a terminal client leaves the cursor after it.
	Text string
	// Context is what the server said before that line and the user must read
	// to answer it: the round's name and instruction ahead of the first
	// question, then the earlier lines of a multi-line prompt such as a menu
	// of second factors. Empty for most questions.
	Context string
	// Secret marks an answer that must not be shown as it is typed.
	Secret bool
}

// Status is a consistent snapshot of a connection.
type Status struct {
	// Version increases with every change, so a reader can tell cheaply
	// whether anything happened since it last looked.
	Version uint64
	// ConnectionGeneration identifies this authenticated transport for its
	// lifetime. Shared tabs keep the value of the connection they borrow.
	ConnectionGeneration uint64
	Phase                Phase
	// Endpoint is the account currently being connected or authenticated.
	Endpoint Endpoint
	// EndpointRole distinguishes the final target from its jump hosts.
	EndpointRole EndpointRole
	// Attempt counts authentication attempts, starting at 1. Above 1 the
	// previous attempt was refused.
	Attempt int
	// Round counts prompt rounds within the current authentication attempt,
	// starting at 1. Plain password authentication has one round; a single
	// keyboard-interactive exchange may ask several (for example, a forced
	// password change).
	Round int
	// Exchange identifies one authentication exchange. A partial success starts
	// another at attempt 1, round 1, so attempt and round alone do not: the
	// next factor can ask the same question as the factor the server accepted.
	// Rounds inside one exchange share it. Prompt numbers each published
	// question, so the window can tell those rounds apart as well.
	Exchange int
	// Prompt numbers the questions this connection publishes, from the first
	// it ever asked. A reader that has answered one prompt needs this number
	// to recognize the next: a server may accept one method as a partial
	// success and then ask its second factor through another, whose attempt
	// and round both start again at 1. It names the question Phase asks.
	Prompt uint64
	// Questions are the prompts the server is waiting for, in order. The
	// plain password method is one secret question with no wording.
	Questions []Question
	// IdentityPath is the encrypted private key awaiting a passphrase.
	IdentityPath string
	HostKey      HostKeyInfo
	Banner       string
	// ServerVersion is the server's identification string once known.
	ServerVersion string
	// Method names how the user authenticated, once connected.
	Method string
	// SecurityKey is set while an ssh-agent is waiting for the user to touch
	// or approve a hardware security key.
	SecurityKey bool
	// System is detected after authentication without writing to the user's
	// interactive shell. It remains unknown when command sessions are refused.
	System RemoteSystem
	// SystemProvisional marks System as the identification string's guess
	// rather than the host's own answer. A derivative shares its parent's
	// OpenSSH, so the guess may name the distribution the host was built from
	// instead of the one it is: it fills a blank, and never more than that.
	SystemProvisional bool
	// ProbeRefused reports that the server refused the client's optional command
	// probes, by refusing a command channel or by ending the established
	// connection on one. It withholds later command sessions on this transport;
	// it does not prove file transports are unavailable, since a bastion may
	// refuse exec requests while serving SFTP.
	ProbeRefused bool
	// ProbeRefusalEndedConnection reports that the server ended the established
	// connection around a failed optional command probe, rather than merely
	// refusing that probe on a live connection. Only this is evidence that
	// extra session channels break the transport, so only this confines the
	// host to Config.InteractiveOnly for a file transport as well.
	ProbeRefusalEndedConnection bool
	// ProbesAnswered reports that the server ran one of the client's optional
	// command probes, so it permits command sessions. A close of such a
	// connection is never a probe refusal, and neither is one of the host's
	// later connections.
	ProbesAnswered bool
	// Negotiated is what the last endpoint agreed on, once its handshake is done.
	Negotiated Negotiated
	// Skipped names identity files not offered to the server: those the user
	// chose not to unlock, and unusable ones, which carry the reason.
	Skipped []string
	// AgentErr is why the ssh-agent supplied no key to an endpoint whose login
	// depends on it: no agent, an unreachable one, or one holding no keys. It
	// lets a refused login say the agent was never used instead of blaming the
	// server. Nil when the agent listed keys, or when the endpoint's other
	// credentials made the agent unnecessary.
	AgentErr error
	// Err describes a failed connection attempt or an unexpected end to an
	// established connection. It is nil when Close or Cancel ended the session.
	Err error
}

var nextConnectionGeneration atomic.Uint64

// KeepAliveConfig probes an established SSH connection for liveness. A zero
// value is disabled and starts no timer or goroutine.
type KeepAliveConfig struct {
	// Interval is the idle time between probes. A positive value enables
	// keepalive; zero disables it.
	Interval time.Duration
	// Timeout bounds each probe response. It must be positive when Interval is.
	Timeout  time.Duration
	CountMax *int
	// UseTCP avoids SSH global requests on gateways that do not answer them,
	// such as bastions that accept only an interactive shell or file
	// transfers. Non-TCP streams retain the request-based probe as a fallback.
	UseTCP bool
	// SendIgnore supplements TCP probes on file-only connections with idle
	// SSH traffic for intermediaries that expire streams without payload.
	SendIgnore bool
}

// Config describes one connection attempt.
type Config struct {
	Host string
	Port uint16
	User string
	// ProxyJumps routes the target connection through independently verified and
	// authenticated SSH endpoints, ordered outermost to innermost. An empty slice
	// connects directly.
	ProxyJumps []Endpoint
	// KnownHostsPath is the app-owned file that remembers trusted keys. It is
	// created on first use.
	KnownHostsPath string
	// TrustTunnelHostKey accepts and saves the host key a server presents
	// without asking, for a one-shot bastion tunnel on this computer whose
	// ephemeral endpoint has no stable identity to compare against. It is set
	// only by the .xsh open path (see ADR 0041) and never for a saved host.
	TrustTunnelHostKey bool
	// AcceptNewHostKeys saves the key of a server never seen before without
	// asking, as OpenSSH's StrictHostKeyChecking accept-new does. A key that
	// differs from the one on file still asks. EndpointAcceptNewHostKeys says
	// the same for each jump, keyed like EndpointKeepAlive.
	AcceptNewHostKeys         bool
	EndpointAcceptNewHostKeys map[Endpoint]bool
	// OpenSSHKnownHosts are the known_hosts files OpenSSH reads, the user's
	// and the system's. They are only read: accept-new does not trust a host
	// OpenSSH knows by another key, and a host Motty has no key for offers
	// the types on file there first, as OpenSSH would.
	OpenSSHKnownHosts []string
	// IdentityFiles lists private keys to try. Nil means ~/.ssh/id_ed25519,
	// id_ecdsa, and id_rsa when they exist; an empty slice disables defaults.
	IdentityFiles []string
	// AdditionalIdentityFiles are tried after IdentityFiles (or the default
	// identities when IdentityFiles is nil).
	AdditionalIdentityFiles []string
	// StoredKey reads the private key the application keeps for itself, named in
	// the identity lists by a StoredKeyPrefix reference instead of a file path.
	// It is called from the connection's goroutine, only after the host key is
	// accepted. Nil means the application keeps none, and such a reference is
	// skipped.
	StoredKey func(ref string) ([]byte, error)
	// StoredCertificate reads the OpenSSH user certificate the application keeps
	// with the stored key ref. Nil, an empty slice, or a nil error with no
	// certificate means the key has none, and it is offered on its own. Like
	// StoredKey it is called only after the host key is accepted.
	StoredCertificate func(ref string) ([]byte, error)
	// Agent controls whether the running ssh-agent is offered. It is ignored
	// when there is no agent to offer (see AgentAddress).
	Agent bool
	// AgentAddress is where the ssh-agent listens: a Unix socket path, or on
	// Windows a named pipe such as \\.\pipe\openssh-ssh-agent. Empty uses
	// SSH_AUTH_SOCK, and on Windows the OpenSSH pipe when that is unset.
	AgentAddress string
	// SecurityKeyAgent prepares an agent for a hardware security key (an
	// OpenSSH sk-* identity). It is called only after the host key is accepted,
	// once for each security-key identity. The returned release is called when
	// the connection closes; nil means nothing to release. Nil disables the
	// preparation, and such a key then uses the default agent or is reported
	// as skipped.
	SecurityKeyAgent func(SecurityKeyRequest) (address string, release func(), err error)
	// Authentication overrides the legacy identity, agent and password policy
	// for individual endpoints. An endpoint not in the map uses the fields
	// above and every supported authentication method.
	Authentication map[Endpoint]Authentication
	// Relays names the endpoints whose connection leaves the hop before them
	// through a relay program run in that hop's shell, instead of a direct-tcpip
	// channel: for a jump host that only offers a shell. The key is the endpoint
	// reached, so only the target and every jump host but the first can have one.
	Relays map[Endpoint]Relay
	// Proxy, when set and not bypassed for the destination, carries the first
	// TCP connection: to the target, or to the first jump host.
	Proxy *Proxy
	// TargetDialContext opens the target's TCP connection in place of dialing
	// directly or through Proxy. It cannot be combined with ProxyJumps.
	TargetDialContext func(context.Context, Endpoint) (net.Conn, error)
	// DialTimeout bounds each TCP connect, including connects made through jump
	// hosts. Zero disables the timeout.
	DialTimeout time.Duration
	// KeepAlive optionally detects an unresponsive established connection.
	KeepAlive         KeepAliveConfig
	EndpointKeepAlive map[Endpoint]KeepAliveConfig
	// InteractiveOnly keeps the connection to the interactive session alone:
	// by default the client asks only for the pty and the shell. A
	// gateway that permits only an interactive login ends the whole connection
	// on a command session, a shell integration probe or a locale request, so
	// none of those may be sent to one. The cost is that the host's system and
	// default shell stay unknown, and that directories cannot be followed.
	InteractiveOnly bool
	// InteractiveSFTP opts an interactive-only host into the SFTP subsystem
	// on this transport. It never permits command-backed file protocols.
	InteractiveSFTP bool
	// DeviceConsole says the interactive session is a network device's command
	// line rather than a shell: one command line at a time, a prompt when it
	// returns, no shell syntax and no exit status. The shell is reported as
	// shellkind.Console. A device takes nothing beside its CLI, so this implies
	// InteractiveOnly. A server whose identification string names a device
	// vendor is treated the same way without it.
	DeviceConsole bool
	// PrimaryShell says this connection will carry an interactive shell, so the
	// optional command sessions must not open before it. sshd sends the
	// connection's login message (PAM's MOTD, pam_lastlog) to the first session
	// channel and drops it for a command session: a probe that opens first
	// consumes the user's login banner. With PrimaryShell the probes wait for
	// OpenShell to accept its shell request (see ADR 0025).
	PrimaryShell bool
	// ProbesRefused says the server refused this host's optional command probes
	// on an earlier connection, so no command session is sent on this one. It
	// withholds probes, integration probes and commands but leaves file
	// transports available: refusing exec does not imply refusing SFTP.
	ProbesRefused bool
	// NoProbes keeps optional command sessions off this connection entirely.
	// It is for a connection that carries one service of its own — a file
	// transport, say — where a server may allow only that channel and where a
	// probe could take its place.
	NoProbes bool
	// Auxiliary marks a dedicated non-interactive connection dialed to carry
	// SFTP/SCP, server tools, monitoring, or forwarding channels beside a
	// single-channel interactive terminal. It suppresses background probes and
	// uses OS TCP keepalive, while permitting explicit file and command
	// channels even when the server banner matches a single-channel gateway.
	Auxiliary bool
	// Algorithms sets what each endpoint negotiates, keyed by "host:port" as
	// Endpoint formats it. An endpoint without an entry keeps the defaults.
	Algorithms map[string]Algorithms
	// Notify is called from the connection goroutine after every change of
	// Status. It must be safe to call from any goroutine and must not block.
	Notify func()
	// DebugLog receives a redaction-safe trace of connection stages when it is
	// set. It is called from the connection goroutine and must be safe to call
	// from any goroutine and must not block. Secrets, terminal content and
	// server-supplied prompt text are never passed to it.
	DebugLog func(format string, args ...any)
	// DebugEnabled is consulted before each trace line. A shared nil hook can
	// then follow a switch that changes while connections are open. Nil means
	// DebugLog alone decides.
	DebugEnabled func() bool
}

// interactiveOnly reports whether the connection is confined to its interactive
// session: by the owner's choice, or because that session is a device CLI.
func (config *Config) interactiveOnly() bool { return config.InteractiveOnly || config.DeviceConsole }

// commandSessionsDisabled reports whether auxiliary command sessions (exec)
// must be withheld on this connection: the owner confined it to its interactive
// session, the server's banner identifies a device CLI or single-channel
// bastion, the host is known to refuse probes, or the server refused one on
// this transport. File transports are governed only by the owner's explicit
// confinement (Config.interactiveOnly): a banner or a refused command probe
// does not prove that SFTP is unavailable.
func (conn *Conn) commandSessionsDisabled() bool {
	if conn.config.Auxiliary {
		return conn.probeState().hasRefused()
	}
	return conn.config.interactiveOnly() || InteractiveOnlyBanner(conn.Status().ServerVersion) ||
		conn.config.ProbesRefused || conn.probeState().hasRefused()
}

// Conn is one SSH connection. Methods are safe for concurrent use.
type Conn struct {
	config Config
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	status  Status
	timings []connectTiming
	pending *prompt
	client  *ssh.Client
	// proxyJumpClient is the innermost authenticated jump, retained so a
	// follow-up target connection can reuse its transport.
	proxyJumpClient *ssh.Client
	// route is every jump client of this connection, outermost first, so a
	// handshake that runs out of time can end the path its channel runs on.
	route []interface{ Close() error }
	// handshakeDeadline bounds the handshake in progress, which the waits for
	// the user pause; nil between handshakes.
	handshakeDeadline *handshakeDeadline
	// attempts counts password prompts across authentication methods.
	attempts int
	// exchange counts authentication exchanges. It advances for a new password
	// prompt and for each keyboard-interactive method, including the one a
	// partial success opens, and stays put across rounds of that method.
	exchange int
	// prompts counts every question this connection published, so a prompt
	// can be told from the one before it even when both look the same.
	prompts    uint64
	lastMethod string
	// debugVersion is the status Version the detailed trace last wrote, so a
	// notify that follows no status change does not repeat a line.
	debugVersion uint64
	// debugWritten is the version whose trace was handed to the writer. It is
	// set under mu, so two status changes cannot be written out of order by
	// two concurrent notify calls.
	debugWritten uint64
	// debugTrace keeps the most recent trace lines for the connection's own
	// exported log, under mu and bounded like the report's recent log.
	debugTrace []string
	// debugMu serializes the snapshot and its write. Status versions increment
	// under mu, but two notify calls could otherwise capture versions in one
	// order and call the writer in the other, putting an older round after a
	// newer one in the log.
	debugMu sync.Mutex
	closers []io.Closer
	// closersClosed is set by closeAuxiliary under mu: a closer registered
	// afterwards is closed at once instead of waiting for a drain that already
	// happened.
	closersClosed bool
	// disconnectErr records why an established connection was force-closed.
	disconnectErr error
	// disconnectLocal is true when the client itself closed the transport
	// (such as a keepalive timeout or link change), so an aborted auxiliary
	// probe must not be attributed to server refusal.
	disconnectLocal bool
	// tcpKeepAlive reports that the target transport is probed by the operating
	// system's TCP keepalive instead of keepalive@openssh.com requests. It is
	// written by the target handshake and read by the keepalive worker and the
	// probe methods, always under mu.
	tcpKeepAlive bool
	// alive is the target transport's byte watcher, written by the target
	// handshake and read by Verify under mu. It is what lets Verify tell a
	// keepalive answer queued behind a transfer's data from one that never
	// comes.
	alive *aliveSocket
	// verifySilence overrides verifyTimeout for tests; zero keeps the package
	// bound.
	verifySilence time.Duration

	// x11 serves the X11 channels of the current client for every tab on it.
	x11mu     sync.Mutex
	x11client *ssh.Client
	x11       *x11fwd.Hub

	// agentClient is the local ssh-agent, dialed once for authentication;
	// agentForwardClient is the client whose "auth-agent@openssh.com" channels
	// are already being served, each over its own link to the agent;
	// agentForwardAccepted records a client whose server already accepted
	// auth-agent-req@openssh.com once (OpenSSH sshd rejects repeat requests on
	// the same connection while keeping SSH_AUTH_SOCK active for every session).
	agentmu              sync.Mutex
	agentClient          agent.ExtendedAgent
	agentForwardClient   *ssh.Client
	agentForwardAccepted *ssh.Client

	// A connection can carry several tabs (see Share). The Conn that dialed is
	// the owner: it holds the client and the goroutine, and lives on, retired,
	// while shares remain after its own tab has closed. A shared Conn has the
	// owner it borrows from and no goroutine.
	owner         *Conn
	shares        []*Conn
	retired       bool
	terminated    bool
	listenPending chan struct{}
	doneOnce      sync.Once
	// pingPending is set while one global request of this transport is waiting
	// for its answer, whichever code sent it. The SSH client answers global
	// requests one at a time, so a second one would only queue behind the first.
	pingPending atomic.Bool
	// probeSince is when that request was sent, in Unix nanoseconds, so a probe
	// can be judged by its own age rather than by how long a later one waited.
	probeSince atomic.Int64

	// probes tracks the optional command sessions opened beside the user's
	// shell. It is shared by every tab on this transport, because the server's
	// answer to one is about the connection, not the tab.
	probes *auxiliaryProbes

	// primary is closed once the interactive shell this connection is for has
	// been accepted, or the connection ends without one. The optional probes
	// wait on it so the login message reaches the shell, not a command session
	// that sshd prints nothing for.
	primary     chan struct{}
	primaryOnce sync.Once

	// fileMu serializes the dedicated auxiliary SSH transport opened for file
	// transfers so bulk uploads do not share the interactive shell's TCP send
	// buffer. fileFallback latches after one failed dial/auth so later file
	// operations reuse the primary connection without repeatedly timing out.
	fileMu        sync.Mutex
	fileEntry     *fileTransport
	fileFallback  bool
	fileClosed    bool
	fileStop      chan struct{}
	fileStopOnce  sync.Once
	fileAuth      fileAuthSnapshot
	hasShell      atomic.Bool
	shellInputGen atomic.Uint64
}

// finish closes the done channel once, whichever of the goroutine ending and
// the tab letting go comes first.
func (conn *Conn) finish() { conn.doneOnce.Do(func() { close(conn.done) }) }

// prompt is a question the connection goroutine is blocked on.
type prompt struct {
	phase Phase
	reply chan reply
}

type reply struct {
	accept   bool
	save     bool
	reusable bool
	// answers are the replies to Questions, in order; a key passphrase is one.
	answers []string
}

// Dial starts connecting in the background and returns at once.
func Dial(config Config) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	generation := nextConnectionGeneration.Add(1)
	conn := &Conn{
		config:   config,
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		probes:   newAuxiliaryProbes(),
		fileStop: make(chan struct{}),
	}
	if config.PrimaryShell {
		conn.primary = make(chan struct{})
	}
	conn.status.ConnectionGeneration = generation
	go conn.run()
	return conn
}

// releasePrimaryShell lets the optional command sessions run. The interactive
// shell has been accepted (or can no longer come), so the connection's login
// message has already reached the session that was going to display it.
func (conn *Conn) releasePrimaryShell() {
	conn = conn.transport()
	if conn.primary == nil {
		return
	}
	conn.primaryOnce.Do(func() { close(conn.primary) })
}

// transport is the Conn that dialed the SSH connection: a tab sharing it has
// no gate of its own, because the login message is the transport's.
func (conn *Conn) transport() *Conn {
	if conn.owner != nil {
		return conn.owner
	}
	return conn
}

// waitPrimaryShell blocks until the shell this connection is for has been
// accepted. A connection that never asked for one is not delayed.
func (conn *Conn) waitPrimaryShell() {
	conn = conn.transport()
	if conn.primary == nil {
		return
	}
	select {
	case <-conn.primary:
	case <-conn.ctx.Done():
	}
}

// SessionClient returns the authenticated client for a session that is not the
// connection's interactive shell: a command, a file transfer, a monitor. Such a
// session waits until the shell has been accepted, because sshd gives the
// connection's login message to the first session that starts a program and
// drops it for anything but a shell (ADR 0025). It returns early, with the
// error that ended the wait, when ctx or the connection is done.
func (conn *Conn) SessionClient(ctx context.Context) (*ssh.Client, error) {
	if err := conn.CommandReady(ctx); err != nil {
		return nil, err
	}
	client := conn.Client()
	if client == nil {
		return nil, errors.New("sshconn: not connected")
	}
	return client, nil
}

// CommandReady waits until a session that is not the interactive shell may
// start: until the shell has been accepted, as SessionClient does. A server
// slow to log a user in keeps every command waiting here, so a caller that
// bounds how long its command may run starts that clock once this returns. It
// returns ctx's error, or ErrCanceled when the connection or the tab sharing it
// is done; a connection that never asked for a shell does not wait. Asked with
// a context that is done already, it reports without waiting whether the shell
// has been accepted.
func (conn *Conn) CommandReady(ctx context.Context) error {
	gate := conn.transport()
	if gate.primary == nil {
		return nil
	}
	// A shell accepted already answers at once, even to a context that is
	// done: a caller may ask without waiting.
	select {
	case <-gate.primary:
		return nil
	default:
	}
	// A tab sharing the transport also stops waiting when it lets go.
	var own <-chan struct{}
	if conn.ctx != nil {
		own = conn.ctx.Done()
	}
	select {
	case <-gate.primary:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-own:
		return ErrCanceled
	case <-gate.ctx.Done():
		return ErrCanceled
	}
}

// Status returns the current snapshot.
func (conn *Conn) Status() Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

// Done is closed once the connection goroutine has finished, which is when the
// connection failed, was closed, or its session ended.
func (conn *Conn) Done() <-chan struct{} { return conn.done }

// Client returns the authenticated SSH client, or nil before PhaseConnected.
func (conn *Conn) Client() *ssh.Client {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.client
}

// DialContext opens one stream through the authenticated SSH connection. It
// fails before PhaseConnected and observes ctx while the channel is opening.
func (conn *Conn) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	client := conn.Client()
	if client == nil {
		return nil, errors.New("sshconn: not connected")
	}
	return client.DialContext(ctx, network, address)
}

// DialProxyJumpContext opens a TCP stream through this connection's innermost
// authenticated proxy jump. It fails if the connection has no live jump.
func (conn *Conn) DialProxyJumpContext(ctx context.Context, endpoint Endpoint) (net.Conn, error) {
	owner := conn
	if conn.owner != nil {
		owner = conn.owner
	}
	owner.mu.Lock()
	client := owner.proxyJumpClient
	connected := owner.status.Phase == PhaseConnected
	owner.mu.Unlock()
	if client == nil || !connected {
		return nil, errors.New("sshconn: no connected proxy jump")
	}
	endpoint = endpoint.normalized()
	if endpoint.Host == "" {
		return nil, errors.New("sshconn: no target host")
	}
	return client.DialContext(ctx, "tcp", endpoint.address())
}

// IsChannelRefused reports whether err is the server declining to open an SSH
// channel, which is how a server that disallows forwarding answers a forwarded
// connection: administratively prohibited.
func IsChannelRefused(err error) bool {
	var refused *ssh.OpenChannelError
	return errors.As(err, &refused) && refused.Reason == ssh.Prohibited
}

// IsRemoteForwardRefused reports whether err is the server declining a
// tcpip-forward request, such as when AllowTcpForwarding is disabled or
// PermitListen forbids the requested listener. The vendored ssh package reports
// the refusal as a plain error (third_party/golang.org/x/crypto/ssh/tcpip.go),
// so the text is the only thing to match; update this with that file.
func IsRemoteForwardRefused(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "tcpip-forward request denied by peer")
}

// Listen asks the authenticated SSH server to open one remote listener.
func (conn *Conn) Listen(network, address string) (net.Listener, error) {
	return conn.ListenContext(context.Background(), network, address, nil)
}

// TrustHostKey answers a host-key prompt by accepting the key. With save the
// key is remembered; without it the key is trusted for this connection only.
func (conn *Conn) TrustHostKey(save bool) {
	conn.answer(PhaseHostKeyPrompt, reply{accept: true, save: save})
}

// RejectHostKey answers a host-key prompt by refusing the key.
func (conn *Conn) RejectHostKey() {
	conn.answer(PhaseHostKeyPrompt, reply{})
}

// SubmitAnswers answers the open keyboard-interactive or password prompt with
// one answer per question, in the order the server asked them.
func (conn *Conn) SubmitAnswers(answers []string) {
	conn.answer(PhasePasswordPrompt, reply{accept: true, answers: append([]string(nil), answers...)})
}

// SubmitPassword answers a password prompt, which is one question. Callers
// that supply an interactive or potentially one-time credential (such as an OTP
// or password+TOTP) use this method; it is never replayed on auxiliary
// transports.
func (conn *Conn) SubmitPassword(password string) {
	conn.SubmitAnswers([]string{password})
}

// SubmitReusablePassword answers a password prompt with a static credential
// known to be reusable (for example, a saved vault password without any OTP
// combined), allowing FileClient to open a dedicated auxiliary file transport
// without prompting again.
func (conn *Conn) SubmitReusablePassword(password string) {
	conn.answer(PhasePasswordPrompt, reply{accept: true, reusable: true, answers: []string{password}})
}

// SubmitKeyPassphrase answers an encrypted private-key prompt.
func (conn *Conn) SubmitKeyPassphrase(passphrase string) {
	conn.answer(PhaseKeyPassphrasePrompt, reply{accept: true, answers: []string{passphrase}})
}

// SkipIdentity declines the encrypted private key currently awaiting a
// passphrase and continues with the remaining authentication methods.
func (conn *Conn) SkipIdentity() {
	conn.answer(PhaseKeyPassphrasePrompt, reply{})
}

// Cancel starts ending the connection and answers any open prompt as
// canceled. It returns at once, so the UI thread can call it; Done reports when
// the goroutine has finished. A connection that other tabs share is not ended
// for them: this tab lets go of it, and the last to do so ends it.
func (conn *Conn) Cancel() {
	if conn.letGo() {
		return
	}
	conn.cancel()
}

// Close is Cancel that also waits for the connection goroutine, so it must not
// be called from Notify.
func (conn *Conn) Close() {
	conn.Cancel()
	<-conn.done
}

// answer delivers a reply to the prompt of the given phase, if one is open.
func (conn *Conn) answer(phase Phase, response reply) {
	conn.mu.Lock()
	open := conn.pending
	if open == nil || open.phase != phase {
		conn.mu.Unlock()
		return
	}
	conn.pending = nil
	conn.mu.Unlock()
	open.reply <- response // buffered, never blocks
}

// ask publishes a prompt and blocks until it is answered or the connection is
// closed. fill sets the status fields the UI needs to show the prompt.
func (conn *Conn) ask(phase Phase, fill func(*Status)) (reply, error) {
	open := &prompt{phase: phase, reply: make(chan reply, 1)}
	conn.mu.Lock()
	conn.pending = open
	conn.prompts++
	conn.status.Version++
	conn.status.Phase = phase
	conn.status.Prompt = conn.prompts
	conn.status.Questions = nil
	if fill != nil {
		fill(&conn.status)
	}
	conn.mu.Unlock()
	conn.notify()
	// The user's time is not the network's: the handshake's bound waits.
	resume := conn.pauseHandshake()
	defer resume()

	select {
	case response := <-open.reply:
		return response, nil
	case <-conn.ctx.Done():
		conn.mu.Lock()
		if conn.pending == open {
			conn.pending = nil
		}
		conn.mu.Unlock()
		return reply{}, ErrCanceled
	}
}

// update mutates the status under the lock and tells the UI.
func (conn *Conn) update(change func(*Status)) {
	conn.mu.Lock()
	change(&conn.status)
	conn.status.Version++
	conn.mu.Unlock()
	conn.notify()
}

// connectionDebugStatus names one status change without printing credentials,
// server-supplied prompt text, banners or terminal content.
func connectionDebugStatus(status Status) string {
	role := "target"
	if status.EndpointRole == EndpointProxyJump {
		role = "jump"
	}
	line := fmt.Sprintf("ssh status gen=%d phase=%s role=%s attempt=%d round=%d exchange=%d method=%s server=%s",
		status.ConnectionGeneration, phaseName(status.Phase), role, status.Attempt, status.Round, status.Exchange, status.Method, status.ServerVersion)
	if status.AgentErr != nil {
		line += " agent=unavailable"
	}
	if len(status.Skipped) > 0 {
		// Only the count: a skipped entry names a local key path and its
		// reason, which the redacted export must not need.
		line += fmt.Sprintf(" skipped=%d", len(status.Skipped))
	}
	if status.Negotiated != (Negotiated{}) {
		line += " algorithms=" + status.Negotiated.String()
	}
	if status.Err != nil {
		line += " error=" + errorKind(status.Err)
	}
	return line
}

func phaseName(phase Phase) string {
	switch phase {
	case PhaseConnecting:
		return "connecting"
	case PhaseHostKeyPrompt:
		return "host-key-prompt"
	case PhaseAuthenticating:
		return "authenticating"
	case PhaseKeyPassphrasePrompt:
		return "key-passphrase-prompt"
	case PhasePasswordPrompt:
		return "password-prompt"
	case PhaseConnected:
		return "connected"
	case PhaseFailed:
		return "failed"
	case PhaseClosed:
		return "closed"
	}
	return fmt.Sprintf("phase-%d", phase)
}

// errorKind is the stable class of a failure. The detailed trace never writes
// an error's free text: that text can carry a host, an account, a local path or
// a server-supplied message.
func errorKind(err error) string {
	switch {
	case errors.Is(err, ErrCanceled):
		return "canceled"
	case errors.Is(err, ErrHostKeyRejected):
		return "host-key-rejected"
	case errors.Is(err, ErrHostKeyChanged):
		return "host-key-changed"
	case errors.Is(err, ErrAuthFailed):
		return "auth-failed"
	case errors.Is(err, ErrDisconnected):
		return "disconnected"
	case errors.Is(err, ErrKeepAliveTimeout):
		return "keepalive-timeout"
	default:
		return "other"
	}
}

func (conn *Conn) notify() {
	// The trace is written here, not in update, so every status change is
	// covered: ask, beginEndpoint, a shared tab ending and a detected system
	// all move the status without going through update.
	if debug := conn.config.DebugLog; debug != nil {
		conn.traceDebug(debug)
	}
	if conn.config.Notify != nil {
		conn.config.Notify()
	}
}

// traceDebug takes one status snapshot and writes it, with debugMu held so two
// notify calls cannot hand their lines to the writer in the opposite order to
// the versions they describe. The writer is called after conn.mu is released,
// so it may read the connection again without deadlocking.
func (conn *Conn) traceDebug(write func(format string, args ...any)) {
	conn.debugMu.Lock()
	defer conn.debugMu.Unlock()
	enabled := conn.config.DebugEnabled == nil || conn.config.DebugEnabled()
	conn.mu.Lock()
	version := conn.status.Version
	changed := version != conn.debugVersion
	var line string
	if changed {
		conn.debugVersion = version
		if enabled && version != conn.debugWritten {
			conn.debugWritten = version
			line = connectionDebugStatus(conn.status)
			conn.debugTrace = append(conn.debugTrace, line)
			if len(conn.debugTrace) > maxDebugTraceLines {
				conn.debugTrace = conn.debugTrace[len(conn.debugTrace)-maxDebugTraceLines:]
			}
		}
	}
	conn.mu.Unlock()
	if line != "" {
		write("%s", line)
	}
}

// maxDebugTraceLines bounds what one connection keeps for its own log. The
// global diagnostic log and a connection's exported log are separate: a
// session may be saved long after the global log had room for only its latest
// lines.
const maxDebugTraceLines = 200

// DebugTrace returns the redacted connection stages kept for this connection,
// oldest first. It is for an exported connection log; the global diagnostics
// log holds the same lines as they happen.
func (conn *Conn) DebugTrace() []string {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return append([]string(nil), conn.debugTrace...)
}

func (endpoint Endpoint) normalized() Endpoint {
	if endpoint.Port == 0 {
		endpoint.Port = 22
	}
	return endpoint
}

// EndpointKey is how Config.Algorithms names an endpoint.
func EndpointKey(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

func (endpoint Endpoint) address() string {
	return net.JoinHostPort(endpoint.Host, strconv.Itoa(int(endpoint.Port)))
}

func (conn *Conn) run() {
	defer conn.finish()
	defer conn.closeAuxiliary()
	// A connection that ends before its shell opened (or one that never opens
	// one) must not leave the optional probes waiting for a session that will
	// not come.
	defer conn.releasePrimaryShell()
	err := conn.connect()
	conn.mu.Lock()
	client := conn.client
	conn.mu.Unlock()
	if client != nil {
		// Connected: hold the connection until it ends or Close is called.
		stop := context.AfterFunc(conn.ctx, func() {
			// As during the handshake, a channel's Close can itself wait
			// on a stalled jump. Interrupt the outer socket first.
			conn.closeRoute()
			client.Close()
		})
		keepAlive := conn.startKeepAlive(client)
		waitErr := client.Wait()
		stop()
		if keepAlive != nil {
			close(keepAlive.stop)
			<-keepAlive.done
		}
		closedErr := conn.closedError(waitErr)
		// A gateway that permits only an interactive login answers the client's
		// own probes by ending the transport. Whether a probe reports the refusal
		// or the connection's own end is woken first is a race, so the reports
		// get a bounded moment to name the cause. A client-initiated close
		// (keepalive timeout or link change) aborts in-flight probes too, so it
		// must not be mistaken for a server refusal. A refusal already reported
		// on the live connection does not make a later close probe-caused.
		liveRefusal := conn.probeState().hasRefused()
		endedByProbe := !liveRefusal && closedErr != nil && !conn.isLocalDisconnect() &&
			conn.probeState().settle(auxiliaryProbeSettle)
		probeRefused := liveRefusal || endedByProbe
		conn.update(func(status *Status) {
			status.Phase = PhaseClosed
			status.Err = closedErr
			status.ProbeRefused = probeRefused
			status.ProbeRefusalEndedConnection = endedByProbe
		})
		conn.endShares(closedErr, probeRefused, endedByProbe)
		return
	}
	if conn.ctx.Err() != nil && !errors.Is(err, ErrHostKeyChanged) {
		err = ErrCanceled
		conn.mu.Lock()
		if conn.disconnectErr != nil {
			err = conn.disconnectErr
		}
		conn.mu.Unlock()
	}
	conn.update(func(status *Status) {
		status.Phase = PhaseFailed
		status.Err = err
	})
}

func (conn *Conn) connect() error {
	if err := conn.config.validate(); err != nil {
		return err
	}
	target := Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}.normalized()
	if target.Host == "" {
		return errors.New("sshconn: no host")
	}
	known, err := newHostKeys(conn.config.KnownHostsPath)
	if err != nil {
		return err
	}

	conn.mu.Lock()
	conn.route = nil
	conn.mu.Unlock()
	var previous *ssh.Client
	var previousEndpoint Endpoint
	for index, configured := range conn.config.ProxyJumps {
		jump := configured.normalized()
		if jump.Host == "" {
			return fmt.Errorf("proxy jump %d: no host", index+1)
		}
		var jumpClient *ssh.Client
		if previous == nil {
			jumpClient, err = conn.dialEndpoint(jump, EndpointProxyJump, known)
		} else {
			jumpClient, err = conn.dialEndpointThrough(previous, previousEndpoint, jump, known)
		}
		if err != nil {
			return fmt.Errorf("proxy jump %d %s: %w", index+1, jump.address(), err)
		}
		conn.addCloser(jumpClient)
		conn.mu.Lock()
		conn.route = append(conn.route, jumpClient)
		conn.mu.Unlock()
		previous = jumpClient
		previousEndpoint = jump
	}
	if previous != nil {
		conn.mu.Lock()
		conn.proxyJumpClient = previous
		conn.mu.Unlock()
	}

	conn.beginEndpoint(target, EndpointTarget)
	var socket net.Conn
	if previous != nil {
		socket, err = conn.dialHop(previous, previousEndpoint, target)
		if err != nil {
			return fmt.Errorf("connect to %s through %s: %w", target.address(), previousEndpoint.address(), err)
		}
	} else if conn.config.TargetDialContext != nil {
		timing := conn.startTiming(target, ConnectTransport)
		socket, err = conn.config.TargetDialContext(conn.ctx, target)
		conn.finishTiming(timing, err != nil || socket == nil)
		if err != nil {
			if socket != nil {
				_ = socket.Close()
			}
			return fmt.Errorf("connect to %s: %w", target.address(), err)
		}
		if socket == nil {
			return errors.New("sshconn: target dialer returned no connection")
		}
	} else {
		socket, err = conn.dialTCP(target)
		if err != nil {
			return fmt.Errorf("connect to %s: %w", target.address(), err)
		}
	}
	client, serverVersion, err := conn.handshake(target, socket, known)
	if err != nil {
		return err
	}
	conn.mu.Lock()
	conn.client = client
	method := conn.lastMethod
	conn.mu.Unlock()
	// The banner names the distribution whose OpenSSH the host serves, and a
	// derivative serves its parent's: Ubuntu or Debian here is a guess that the
	// probe below corrects. Reporting it would badge the host as its parent
	// until the answer arrives, so a guess that is about to be checked is not
	// published at all.
	guess := classifyBanner(serverVersion)
	ask := !conn.config.interactiveOnly() && !conn.config.ProbesRefused && !conn.config.NoProbes && !conn.config.Auxiliary && StandardImplementation(serverVersion) &&
		(guess == SystemUnknown || guess == SystemUbuntu || guess == SystemDebian)
	conn.update(func(status *Status) {
		status.Phase = PhaseConnected
		status.ServerVersion = serverVersion
		status.Method = method
		if !ask {
			status.System = guess
			status.SystemProvisional = false
		}
	})
	if ask {
		go conn.detectSystem(client, serverVersion)
	}
	return nil
}

func (conn *Conn) detectSystem(client *ssh.Client, serverVersion string) {
	system, confirmed := conn.detectRemoteSystem(client, serverVersion)
	if system == SystemUnknown || conn.ctx.Err() != nil {
		return
	}
	conn.mu.Lock()
	if conn.status.Phase != PhaseConnected || conn.status.System == system {
		conn.mu.Unlock()
		return
	}
	conn.status.System = system
	conn.status.SystemProvisional = !confirmed
	conn.status.Version++
	conn.mu.Unlock()
	conn.notify()
}

// tcpDialer leaves keepalive policy to the SSH transport. A zero KeepAlive
// enables Go's implicit operating-system keepalive, which can time out before
// the configured SSH probes and bypass the application's keepalive settings.
func tcpDialer(timeout time.Duration) net.Dialer {
	return net.Dialer{Timeout: timeout, KeepAlive: -1}
}

// dialTCP opens the first connection of a route: straight to the endpoint, or
// through the outbound proxy when one is set for it.
func (conn *Conn) dialTCP(endpoint Endpoint) (net.Conn, error) {
	address := endpoint.address()
	if conn.config.Proxy.Uses(address) {
		index := conn.startTiming(endpoint, ConnectTransport)
		socket, err := conn.config.Proxy.DialAs(conn.ctx, conn.config.DialTimeout, address, endpoint.User)
		conn.finishTiming(index, err != nil)
		return socket, err
	}
	dialer := tcpDialer(conn.config.DialTimeout)
	ctx, finish := conn.dialTrace(conn.ctx, endpoint)
	socket, err := dialer.DialContext(ctx, "tcp", address)
	finish(err)
	return socket, err
}

func (conn *Conn) dialEndpoint(endpoint Endpoint, role EndpointRole, known *hostKeys) (*ssh.Client, error) {
	conn.beginEndpoint(endpoint, role)
	socket, err := conn.dialTCP(endpoint)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", endpoint.address(), err)
	}
	client, _, err := conn.handshake(endpoint, socket, known)
	return client, err
}

// dialHop opens the connection to next from the hop before it: a direct-tcpip
// channel, or the relay the configuration names for next.
func (conn *Conn) dialHop(previous *ssh.Client, previousEndpoint, next Endpoint) (socket net.Conn, err error) {
	index := conn.startTiming(next, ConnectTransport)
	defer func() { conn.finishTiming(index, err != nil) }()
	if relay, ok := conn.config.Relays[next]; ok {
		return conn.dialRelay(previous, previousEndpoint, relay, next)
	}
	return conn.dialThrough(previous, next.address())
}

func (conn *Conn) dialEndpointThrough(previous *ssh.Client, previousEndpoint, endpoint Endpoint, known *hostKeys) (*ssh.Client, error) {
	conn.beginEndpoint(endpoint, EndpointProxyJump)
	socket, err := conn.dialHop(previous, previousEndpoint, endpoint)
	if err != nil {
		return nil, fmt.Errorf("connect to %s through %s: %w", endpoint.address(), previousEndpoint.address(), err)
	}
	client, _, err := conn.handshake(endpoint, socket, known)
	return client, err
}

func (conn *Conn) beginEndpoint(endpoint Endpoint, role EndpointRole) {
	conn.mu.Lock()
	conn.attempts = 0
	conn.exchange = 0
	conn.lastMethod = ""
	conn.status.Version++
	conn.status.Phase = PhaseConnecting
	conn.status.Endpoint = endpoint
	conn.status.EndpointRole = role
	conn.status.Attempt = 0
	conn.status.Round = 0
	conn.status.Exchange = 0
	conn.status.Questions = nil
	conn.status.IdentityPath = ""
	conn.status.HostKey = HostKeyInfo{}
	conn.status.Banner = ""
	conn.status.ServerVersion = ""
	conn.status.Method = ""
	conn.status.System = SystemUnknown
	conn.status.SystemProvisional = false
	conn.status.Skipped = nil
	conn.status.Err = nil
	conn.mu.Unlock()
	conn.notify()
}

func (conn *Conn) handshake(endpoint Endpoint, socket net.Conn, known *hostKeys) (result *ssh.Client, version string, resultErr error) {
	timing := conn.startTiming(endpoint, ConnectPreparation)
	defer func() { conn.finishTiming(timing, resultErr != nil) }()
	keepAlive := conn.keepAliveFor(endpoint)
	target := (Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}).normalized()
	// Restricted gateways can end the transport on a global keepalive request;
	// TCP probes detect a lost network path without sending SSH protocol traffic.
	useTCP := keepAlive.UseTCP || (conn.config.interactiveOnly() || conn.config.Auxiliary) && endpoint.normalized() == target
	tcpKeepAlive := useTCP && ConfigureTCPKeepAlive(socket, keepAlive)
	if endpoint.normalized() == target {
		conn.mu.Lock()
		conn.tcpKeepAlive = tcpKeepAlive
		conn.mu.Unlock()
	}
	// Watch the bytes every SSH transport delivers, even one whose keepalive is
	// off: a link change still asks Verify, and a busy transfer is evidence the
	// transport is up whether or not the user asked for probes.
	var monitored *aliveSocket
	var idle *idleFileSocket
	if tcpKeepAlive && keepAlive.SendIgnore {
		idle = &idleFileSocket{Conn: socket, started: time.Now()}
		socket = idle
	} else if !tcpKeepAlive {
		monitored = &aliveSocket{Conn: socket, received: make(chan struct{}, 1)}
		socket = monitored
		if endpoint.normalized() == target {
			conn.mu.Lock()
			conn.alive = monitored
			conn.mu.Unlock()
		}
	}
	address := endpoint.address()
	wanted := conn.config.Algorithms[address]
	keyExchanges := wanted.KeyExchanges
	if len(keyExchanges) == 0 {
		keyExchanges = defaultKeyExchanges()
	}
	authentication := conn.authentication(endpoint)
	if authentication.Methods&AuthKerberos != 0 && !KerberosAvailable {
		socket.Close()
		return nil, "", errors.New("Kerberos authentication is not available in this build")
	}
	isTarget := endpoint.normalized() == target
	var capture *fileAuthCapture
	if isTarget {
		capture = &fileAuthCapture{}
	}
	auth, interactive := conn.authMethods(endpoint.Host, authentication, capture)
	// The dial timeout bounds the TCP connect only. A path that accepted the
	// connect and then went dark (a VPN still coming back after the machine
	// woke) would leave the handshake waiting forever, and the tab stuck
	// connecting with nothing to reconnect. The same bound covers the network
	// waits of the handshake until authentication starts, each time from the
	// server's last bytes; the host-key question pauses it (pauseHandshake),
	// as the user must not be timed out.
	handshakeSocket := socket
	deadline := armHandshakeDeadline(conn.config.DialTimeout, func() {
		conn.abandonHandshake(handshakeSocket)
	})
	socket = &boundSocket{Conn: socket, deadline: deadline}
	conn.mu.Lock()
	conn.handshakeDeadline = deadline
	conn.mu.Unlock()
	defer func() {
		conn.mu.Lock()
		if conn.handshakeDeadline == deadline {
			conn.handshakeDeadline = nil
		}
		conn.mu.Unlock()
	}()
	clientConfig := &ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: keyExchanges, Ciphers: wanted.Ciphers, MACs: wanted.MACs},
		User:   endpoint.User,
		Auth:   auth,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			if err := conn.verifyHostKey(known, hostname, remote, key, conn.acceptNewHostKeyFor(endpoint)); err != nil {
				return err
			}
			capture.recordHostKey(key)
			return nil
		},
		BannerCallback: func(message string) error {
			conn.update(func(status *Status) { status.Banner = message })
			return nil
		},
		HostKeyAlgorithms: hostKeyAlgorithms(conn.knownAlgorithms(known, address, endpoint), wanted.HostKeys),
		ClientVersion:     "SSH-2.0-Motty",
		AuthenticationStarted: func() {
			conn.finishTiming(timing, false)
			timing = conn.startTiming(endpoint, ConnectAuthentication)
		},
	}

	chooses := authentication.RequirePublicKey || interactive != nil || capture != nil
	// The callback runs once the server has answered the "none" request, before
	// every method after it. The bound has ended before then, when the "none"
	// request was sent (boundSocket.Write); stop here only learns whether it
	// ran out first. (nil, nil) keeps x/crypto's own choice from Auth.
	clientConfig.AuthCallback = func(authCtx *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
		if deadline.stop() {
			return nil, ErrHandshakeTimeout
		}
		if !chooses {
			return nil, nil
		}
		if len(authCtx.PartialSuccessMethods) > 0 {
			capture.markPartialSuccess()
		}
		if authentication.RequirePublicKey {
			if method, err := requirePublicKey(authCtx); method != nil || err != nil {
				return method, err
			}
		}
		return interactive.next(authCtx)
	}

	// Closing the socket is the only way to interrupt a handshake that is
	// blocked on the network or on a prompt. Through a jump host that socket
	// is a channel on a path that may be stalled, so the route goes first.
	stop := context.AfterFunc(conn.ctx, func() { conn.abandonHandshake(handshakeSocket) })
	defer stop()

	conn.finishTiming(timing, false)
	timing = conn.startTiming(endpoint, ConnectKeyExchange)
	sshConn, channels, requests, err := ssh.NewClientConn(socket, address, clientConfig)
	// A bound that expired just as the "none" request went out has already
	// closed the route, even if the server then let "none" in: the client
	// would be dead on arrival.
	timedOut := deadline.stop()
	if err == nil && timedOut {
		sshConn.Close()
		err = ErrHandshakeTimeout
	}
	if err != nil {
		socket.Close()
		if timedOut {
			return nil, "", fmt.Errorf("%w: no SSH answer from %s within %s", ErrHandshakeTimeout, address, conn.config.DialTimeout)
		}
		return nil, "", conn.explain(err)
	}
	if capture != nil {
		conn.mu.Lock()
		conn.fileAuth = capture.finish(conn.lastMethod)
		conn.mu.Unlock()
	}
	if negotiated, ok := negotiatedFrom(sshConn); ok {
		conn.update(func(status *Status) { status.Negotiated = negotiated })
	}
	client := ssh.NewClient(sshConn, channels, requests)
	if idle != nil {
		conn.startIdleIgnore(client, idle, keepAlive.Interval)
	} else if monitored != nil && keepAlive.Interval > 0 && keepAlive.CountMax != nil {
		conn.startCountKeepAlive(client, monitored, keepAlive)
	}
	return client, string(sshConn.ServerVersion()), nil
}

func (conn *Conn) authentication(endpoint Endpoint) Authentication {
	if authentication, ok := conn.config.Authentication[endpoint.normalized()]; ok {
		return authentication
	}
	return Authentication{
		Methods:                 AuthAll,
		IdentityFiles:           conn.config.IdentityFiles,
		AdditionalIdentityFiles: conn.config.AdditionalIdentityFiles,
		Agent:                   conn.config.Agent,
	}
}

// explain turns a handshake error into one of the package errors when it is
// one, so callers can branch on errors.Is.
func (conn *Conn) explain(err error) error {
	// A negotiation error includes the peer's algorithm names. Do not
	// interpret their contents as an authentication failure.
	var negotiation *ssh.AlgorithmNegotiationError
	if errors.As(err, &negotiation) {
		return err
	}
	conn.mu.Lock()
	status := conn.status
	conn.mu.Unlock()
	switch {
	case errors.Is(err, ErrCanceled), errors.Is(err, ErrHostKeyRejected), errors.Is(err, ErrHostKeyChanged):
		return err
	case containsTooManyAuthAttempts(err):
		return &tooManyAuthAttemptsError{cause: err}
	case status.Attempt >= maxPasswordAttempts || containsAuthFailure(err):
		return fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	return err
}

// tooManyAuthAttemptsError keeps the server's own message while matching both
// ErrTooManyAuthAttempts and ErrAuthFailed.
type tooManyAuthAttemptsError struct{ cause error }

func (err *tooManyAuthAttemptsError) Error() string { return err.cause.Error() }

func (err *tooManyAuthAttemptsError) Unwrap() error { return err.cause }

func (err *tooManyAuthAttemptsError) Is(target error) bool {
	return target == ErrTooManyAuthAttempts || target == ErrAuthFailed
}

func containsAuthFailure(err error) bool {
	message := err.Error()
	return strings.Contains(message, "unable to authenticate") ||
		strings.Contains(message, "no supported methods remain") ||
		containsTooManyAuthAttempts(err)
}

// containsTooManyAuthAttempts reports the disconnect OpenSSH servers send once
// refused key offers reach MaxAuthTries. The message is the only signal: SSH has
// no error code for it, and servers differ in capitalization.
func containsTooManyAuthAttempts(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "too many authentication failures")
}

func (conn *Conn) addCloser(closer io.Closer) {
	conn.mu.Lock()
	if conn.closersClosed {
		conn.mu.Unlock()
		// The drain is over; releasing it here keeps "released with the
		// connection" true even when Close races the probe's timeout.
		closer.Close()
		return
	}
	conn.closers = append(conn.closers, closer)
	conn.mu.Unlock()
}

// closeAuxiliary releases jump connections from innermost to outermost.
func (conn *Conn) closeAuxiliary() {
	conn.mu.Lock()
	closers := conn.closers
	conn.closers = nil
	conn.closersClosed = true
	conn.fileAuth = fileAuthSnapshot{}
	conn.mu.Unlock()
	conn.closeFileClient()
	for index := len(closers) - 1; index >= 0; index-- {
		closers[index].Close()
	}
}
