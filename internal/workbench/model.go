package workbench

import (
	"motty/internal/ftpclient"
	"motty/internal/muxsession"
	"time"

	"motty/internal/desktop"
	"motty/internal/serial"
	"motty/internal/sessionlog"
	"motty/internal/sshconfig"
	"motty/internal/sshconn"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

// Host is one saved destination: an SSH server unless Protocol says otherwise. CatalogID is stable across restarts and
// exports; ID is the run-local hit identity and target is derived.
type Host struct {
	ContainerTool string // Empty selects automatic discovery on SSH hosts.
	ID            uint32
	CatalogID     string
	Label         string
	Group         string
	Tags          string
	Notes         string
	Icon          hostIcon
	Color         string // optional #RRGGBB connection accent
	Address       string
	User          string
	Port          uint16
	System        sshconn.RemoteSystem
	// Protocol says how the host is reached. A serial host keeps its device in
	// Address and its line settings in Line; it has no user or port.
	Protocol hostProtocol
	FTPMode  ftpclient.TLSMode
	// AutoMirror opens the device's screen in scrcpy when an ADB host connects.
	// It is meaningful only for protocolADB, and off unless the user chose it.
	AutoMirror bool
	// Terminal is how an SSH host's interactive session is carried. The zero
	// value is SSH itself; terminalMosh bootstraps mosh-server over SSH and
	// carries the terminal over UDP. It is meaningful only for protocolSSH.
	Terminal hostTerminal
	// ETPort is etserver's port for an Eternal Terminal host: it differs from
	// the SSH port, which the bootstrap uses.
	ETPort uint16
	Line   serial.Settings
	// DeleteKeys specifies the legacy Backspace and Delete sequences for the host.
	DeleteKeys term.DeleteKeys
	// EnterCRLF sends CR LF for a plain Enter. The default sends CR.
	EnterCRLF bool
	// ReceiveCRLF converts bare LF to CR LF in serial output.
	ReceiveCRLF bool
	// A WSL host uses Address for its distribution and User for the Linux
	// account. Both may be empty to use WSL's defaults.
	WSLDirectory string
	WSLNoGUI     bool
	// A local shell host uses Address for the shell program (empty starts the
	// shell chosen in Settings) and LocalDirectory for its startup folder.
	// LoginCommand runs in each new shell once it is ready for input.
	LocalDirectory string
	// Algo, when set, replaces the default SSH algorithms for this host. Nil is
	// the default, so a host that never asked costs one pointer.
	Algo *hostAlgo
	// Auth limits which credentials an SSH connection offers. Identity is the
	// fingerprint of a specific imported private key when Auth is authPrivateKey;
	// an empty value lets that mode try the default and imported keys.
	Auth       hostAuth
	Identity   string
	SSHOptions *sshconfig.ConnectionOptions
	// IdentitiesOnly keeps automatic authentication to the identities
	// configured here: the ssh-agent is offered only the keys that match a
	// default, imported or host-specific identity, so an agent holding many
	// keys cannot spend the server's authentication budget first.
	IdentitiesOnly bool
	// Credential is the id of the saved password (see credentials.go) the host
	// takes its password from; empty keeps the host's own. An id that no saved
	// password has is treated as empty.
	Credential string
	// AppendTOTP sends the account password followed by the current TOTP code.
	AppendTOTP bool
	// ForwardX11 asks the server to forward the X11 connections of this host's
	// shells to the local display. Off unless the user turned it on.
	ForwardX11 bool
	// AgentForward asks the server to let programs in this host's shells use
	// the local ssh-agent. Off unless the user turned it on.
	AgentForward bool
	// ShareTabs lets other opted-in SSH terminals use this transport.
	ShareTabs bool
	// InteractiveOnly keeps this host to its interactive session: no command
	// probes, shell integration, locale requests or implicit file transports are sent
	// beside the shell. It is how a gateway that permits only an interactive
	// login is reached, and is also learned when a server ends the connection
	// around the client's probes.
	InteractiveOnly bool
	// InteractiveSFTP allows manual SFTP on an interactive-only connection.
	InteractiveSFTP bool
	// InteractiveAuxConn opens separate probe-free SSH connections for SFTP/SCP,
	// server tools, resource monitor, and port forwards so an interactive-only
	// single-channel terminal stays undisturbed.
	InteractiveAuxConn bool
	// ProbesRefused records that this host's server refused the client's
	// command probes on a live connection, so no command session is sent to it.
	// File transports remain available: a bastion may refuse exec while still
	// serving SFTP. It is learned from connections, not set in the host form.
	ProbesRefused bool
	// ProbesAnswered records that this host's server has run one of the
	// client's command probes, so it permits command sessions. It is what tells
	// a connection that ended during a probe on a poor link from a gateway that
	// refuses probes, and keeps the first from being saved as InteractiveOnly.
	// It is learned from connections, not set in the host form.
	ProbesAnswered bool
	// DeviceConsole says this host's interactive session is a network device's
	// command line, not a shell: commands typed for the user go in as they are
	// and end at the device's prompt, with no exit status. A device takes
	// nothing beside its CLI, so it is also kept to the interactive session
	// (see interactiveOnly).
	DeviceConsole bool
	// NoHistory keeps what is typed in this host's terminals out of the command
	// history, whatever the global switch says.
	NoHistory bool
	// NoShellIntegration keeps Motty from injecting its integration script into
	// this host's shell, whatever the global switch says.
	NoShellIntegration bool
	// SixelMode overrides the global Sixel compatibility mode for this host:
	// default follows it, off hides Sixel, and on advertises it.
	SixelMode hostSixelMode
	// AutoRecord starts a terminal recording automatically when a new tab opens
	// for this host.
	AutoRecord bool
	// SetEnv holds one literal NAME=value per line for the SSH shell.
	SetEnv string
	// Login steps only run on the device that approved the plan for this endpoint.
	loginSteps savedLoginSteps
	// LoginCommand is typed into each new shell of an SSH host once it is ready
	// for input, as the user would type it. One or more lines, empty for none.
	LoginCommand       string
	PromptUsername     bool // Ask before each new SSH login, independent of the global default.
	SkipGlobalLogin    bool
	LoginCommandPolicy loginFailurePolicy
	// LoginSnippet is the record ID of the snippet loaded into each new Bash or
	// Zsh of an SSH host, unseen and before LoginCommand. Empty for none.
	LoginSnippet string
	// LoginPrompt is the pattern of the shell prompt the login command waits
	// for before typing each line, where the shell does not report its prompt
	// itself. Empty keeps the quiet-output rule.
	LoginPrompt    string
	RemoteLogPaths []remoteLogPath
	// Encoding is the character set of the remote shell's byte stream or an
	// FTP server's file names. Empty means UTF-8. A legacy server whose LANG
	// names GB18030, Big5 or Shift_JIS needs its output decoded and its input
	// encoded with that charset.
	Encoding string
	// IdleKeepAlive types input into an idle shell at this interval, which some
	// servers require to keep a session from being closed for inactivity. Zero
	// is off. IdleInput chooses what is typed, and IdleInputCustom holds the
	// escaped text when that choice is custom.
	IdleKeepAlive   time.Duration
	IdleInput       idleInputMode
	IdleInputCustom string
	// tunnel marks the ephemeral host of a .xsh bastion tunnel opened on this
	// computer. It is never saved, so only that launch gets the relaxed policy.
	tunnel bool
	// linkPassword is the password a link carried in its userinfo. It answers
	// that one connection and is cleared when it is used; it has no saved
	// field, so it never reaches the state file.
	linkPassword string
	// quickConnect marks a temporary host made from a typed target. It is never
	// saved with the host catalog; saving its password also remembers the
	// account under the address and protocol.
	quickConnect bool
	// askedUser marks a User the tab was given by the SSH username prompt
	// because the host named none. It belongs to the tab and is never saved
	// with the host.
	askedUser bool
	// linkOrigin marks the link open that gave this host its one-time password.
	// Copies made for a split keep it, another link open gets its own, and
	// zero is an ordinary host. Transports are shared only within one origin,
	// so a link neither borrows another connection nor lends its own after
	// linkPassword is cleared. Runtime-only, never saved.
	linkOrigin uint64
	// tcpKeepAlive marks a copy whose SSH transport carries files only, so it
	// is kept alive by the operating system's TCP probes instead of
	// keepalive@openssh.com global requests, which some file gateways do not
	// answer. It is separate from InteractiveOnly, which would also withhold
	// the file transport itself. Runtime-only, never saved.
	tcpKeepAlive bool
	// Transfer is the file protocol of the host's file panel.
	Transfer                        transferMode
	SFTPLocalStart, SFTPRemoteStart string
	// Proxy overrides the global outbound proxy for this host. Nil inherits the
	// global proxy; an explicit ProxyNone forces a direct connection.
	Proxy *outboundProxy
	// ProxyProfile, when set, is the id of a saved proxy profile (see
	// outbound_proxy_profiles.go) that carries this host instead of Proxy. The
	// profile wins over Proxy; an id no profile has treats the host as direct.
	// ProxyBypass is this host's own direct list for that route, since the
	// profile is shared by several hosts.
	ProxyProfile string
	ProxyBypass  string
	// ViaSSH and Clipboard are a remote desktop host's: its server is reached
	// through an SSH connection to Address (User is then the SSH account), and
	// the clipboard is shared with the remote desktop. Console is an RDP host's:
	// it asks Windows for its console (administrative) session instead of a new
	// one. NoAudio is an RDP host's too: the server is asked for no audio, and
	// this computer opens no output device for the session. Microphone is an
	// RDP host's too: this computer's default microphone is redirected to the
	// server when a remote application records. AllMonitors is an RDP host's
	// too: a fullscreen session covers every monitor of this computer, as
	// the Windows client's "Use all my monitors" does, when the server accepts
	// several monitors. StandardSecurity is
	// an RDP host's as well: the connection uses Standard RDP Security alone,
	// with no TLS or NLA, for a server that requires it. StandardFallback is
	// an RDP host's too: TLS and NLA are asked for first, and Standard RDP
	// Security is accepted from a server that offers nothing else. LegacyTLS is an RDP
	// host's too: the TLS offer includes the RSA key exchange suites (AES-CBC
	// and AES-GCM) that an old server offers and Go leaves out by default.
	// RawNTLM is an RDP host's too: CredSSP starts with unwrapped NTLM tokens
	// for a server whose SPNEGO support is broken. NoH264 is an RDP host's
	// too: the connection does not offer H.264, and the server paints with
	// RemoteFX or ClearCodec. AutoFullscreen is an RDP host's too: a desktop
	// opened by the user starts in fullscreen.
	// An RDP host can share one directory and selected Windows drive
	// letters for the duration of the session. Both default to no access.
	// AlternateShell is an RDP host's too: the program the server starts
	// instead of its default desktop shell. Bastion hosts that hand out
	// one-time single sign-on credentials in that field need it; empty asks
	// for the normal desktop.
	// Chromeless is a desktop host's: its page shows the picture alone,
	// without the bar above it and the status line under it.
	// ReadOnly is a VNC host's: the session shows the remote picture but sends
	// no keyboard, pointer or clipboard input to the server.
	// ShowLocalPointer is a VNC host's too: when the server sends no visible
	// pointer shape, show the local system pointer instead of hiding it.
	ViaSSH            bool
	Clipboard         bool
	ReadOnly          bool
	ShowLocalPointer  bool
	Console           bool
	NoAudio           bool
	Microphone        bool
	AllMonitors       bool
	FullscreenMonitor string // Local monitor ID used in single-monitor fullscreen.
	StandardSecurity  bool
	StandardFallback  bool
	TLSOnly           bool // use TLS without CredSSP
	SpiceTLS          bool // SPICE: connect to the TLS port
	LegacyTLS         bool
	RawNTLM           bool
	NoH264            bool
	AutoFullscreen    bool
	SharedFolder      string
	SharedDrives      driveLetters
	AlternateShell    string
	ReconnectOnResize bool
	Chromeless        bool
	// VNCAuthOnly permits RSA-AES modes that encrypt login credentials but
	// leave the remote desktop session unencrypted. Off unless explicitly set.
	VNCAuthOnly bool

	// ColorDepth, PreferredEncoding and Effects are a remote desktop host's
	// quality and bandwidth choices; the zero values are what a host has always
	// had. ColorDepth is the bits per pixel to ask for (VNC 32, 16 or 8; RDP 32,
	// 24 or 16), PreferredEncoding the RDP or VNC encoding choice, and Effects
	// the visual effects an RDP server may render; nil is desktop.DefaultEffects.
	// Effects is never modified in place, so hosts may share it.
	ColorDepth        int
	PreferredEncoding desktop.Encoding
	Effects           *desktop.Effects
	// DesktopWidth and DesktopHeight are the remote resolution an RDP host asks
	// for; zero lets the desktop follow the pane.
	DesktopWidth, DesktopHeight int
	// DesktopScale is the interface scale an RDP host asks the server for.
	DesktopScale desktopScale
	// DesktopScreen and DesktopRegion are which part of a VNC host's remote
	// desktop the tab shows when it is not all of it: DesktopScreen is a screen
	// the server named (see desktop.ScreenSource), DesktopRegion a rectangle the
	// user drew on the picture (x, y, width and height in remote pixels). Both
	// zero shows the whole desktop.
	DesktopScreen uint32
	DesktopRegion desktop.Rect

	// localShell is the shell a local terminal was opened with: a program path,
	// or a WSL distribution as localshell.WSLShell names it. Empty starts the
	// default shell of the settings. Only the local host has one, and it is
	// never saved with the catalog.
	localShell string

	// target is how the address column shows the destination: the host name,
	// plus the port when it is not the default. Built once, not per paint.
	target string
	// notesTip and notesTipSource cache the truncated hover tooltip of Notes so
	// warm host-catalog paints perform no allocations. Built in finish.
	notesTipSource string
	notesTip       string
}

type reuseHostPolicy struct {
	line               serial.Settings
	deleteKeys         term.DeleteKeys
	enterCRLF          bool
	receiveCRLF        bool
	setEnv             string
	encoding           string
	user               string
	localShell         string
	wslDirectory       string
	wslNoGUI           bool
	wslCommand         string
	localAddress       string
	localDirectory     string
	localCommand       string
	viaSSH             bool
	clipboard          bool
	reconnectOnResize  bool
	console            bool
	noAudio            bool
	microphone         bool
	allMonitors        bool
	fullscreenMonitor  string
	standardSecurity   bool
	standardFallback   bool
	tlsOnly            bool
	spiceTLS           bool
	legacyTLS          bool
	rawNTLM            bool
	noH264             bool
	sharedFolder       string
	sharedDrives       driveLetters
	alternateShell     string
	interactiveOnly    bool
	interactiveSFTP    bool
	interactiveAuxConn bool
	deviceConsole      bool
	colorDepth         int
	desktopEncoding    desktop.Encoding
	effects            desktop.Effects
	desktopWidth       int
	desktopHeight      int
	desktopScale       desktopScale
}

func reusePolicyFor(host Host) reuseHostPolicy {
	policy := reuseHostPolicy{line: host.Line, deleteKeys: host.DeleteKeys, enterCRLF: host.EnterCRLF, receiveCRLF: host.ReceiveCRLF, setEnv: host.SetEnv, encoding: host.Encoding, user: host.User,
		localShell: host.localShell, viaSSH: host.ViaSSH, clipboard: host.Clipboard && !host.desktopReadOnly(),
		console: host.Console, noAudio: host.NoAudio, microphone: host.Microphone, allMonitors: host.AllMonitors, fullscreenMonitor: host.FullscreenMonitor, standardSecurity: host.StandardSecurity,
		standardFallback: host.StandardFallback, tlsOnly: host.TLSOnly, spiceTLS: host.SpiceTLS, legacyTLS: host.LegacyTLS, rawNTLM: host.RawNTLM, noH264: host.NoH264, sharedFolder: host.SharedFolder, sharedDrives: host.SharedDrives, alternateShell: host.AlternateShell, interactiveOnly: host.InteractiveOnly, interactiveSFTP: host.InteractiveSFTP, interactiveAuxConn: host.InteractiveAuxConn, deviceConsole: host.DeviceConsole,
		reconnectOnResize: host.ReconnectOnResize,
		colorDepth:        host.ColorDepth, desktopEncoding: host.PreferredEncoding, effects: host.desktopEffects(),
		desktopWidth: host.DesktopWidth, desktopHeight: host.DesktopHeight, desktopScale: host.DesktopScale}
	if host.isWSL() {
		policy.wslDirectory, policy.wslNoGUI, policy.wslCommand = host.WSLDirectory, host.WSLNoGUI, host.LoginCommand
	}
	if host.isLocalShell() {
		policy.localAddress, policy.localDirectory, policy.localCommand = localStartupKey(host.Address), localStartupKey(host.LocalDirectory), host.LoginCommand
	}
	return policy
}

// hostHasDeleteKeys reports which hosts expose the legacy Backspace and
// Delete mappings. Mosh and Eternal Terminal retain their standard mappings.
func hostHasDeleteKeys(protocol hostProtocol, terminal hostTerminal) bool {
	if protocol == protocolSSH {
		return terminal == terminalSSH
	}
	return protocol == protocolSerial || protocol == protocolTelnet
}

// desktopEffects is the effects an RDP host asks for: its own, or the defaults.
func (host Host) desktopEffects() desktop.Effects {
	if host.Effects != nil {
		return *host.Effects
	}
	return desktop.DefaultEffects()
}

// defaultPort is the SSH port a host without an explicit one uses.
const defaultPort = 22

// finish fills the derived fields.
func (host *Host) finish() {
	if host.Protocol == protocolSFTP {
		// File-only accounts cannot fall back to running the scp command.
		host.Transfer = transferSFTP
	}
	host.Group = normalizeHostGroupPath(host.Group)
	if host.CatalogID == "" {
		host.CatalogID = catalogIDFor(*host)
	}
	host.target = hostTarget(*host)
	if host.Notes == "" {
		host.notesTipSource, host.notesTip = "", ""
		return
	}
	host.notesTipSource = host.Notes
	host.notesTip = truncateHostNotesTooltip(normalizeHostNotes(host.Notes))
}

// Session is one terminal tab. Transport and terminal state stay separate from
// presentation state: conn owns the network, term holds the screen and the
// shell, the other fields are what the window last read from the connection.
type Session struct {
	// mcpOwner is runtime-only; a restored or manually created tab has no owner.
	mcpOwner         string
	remoteLogs       *remoteLogView
	forwards         *sessionForwards
	pendingSnippet   *boundSnippet
	workspaceCommand WorkspaceCommand     // immutable workspace configuration for this session
	loginResults     []LoginCommandResult // results of post-login commands executed in this session
	loginAborted     string               // reason remaining post-login commands were aborted
	outputAlert      terminalOutputAlert  // runtime only; connection status stays independent
	programStatus    term.ProgramStatus   // most urgent OSC 7501 record, runtime only
	programStatusOK  bool
	// notifyUnseen says this terminal showed a notification the user has not
	// come back to see. The system's toast goes away; the tab keeps it, and
	// its hover keeps the text in notifyUnseenHint. It is the tab mark of
	// system notifications; notifyUnread is the Dock count, which replaces
	// them in Dock mode, so the two are never set for one notification.
	notifyUnseen     bool
	notifyUnseenHint string

	ID          uint32
	HostID      uint32
	Title       string
	customTitle bool // 仅用户命名或复制自定义名称时设置。
	// Mention is this session's unique @ name. A title that normalizes like
	// another's still gets a distinct mention, so a message names exactly one
	// terminal.
	Mention     string
	mcpID       string
	mcpLocalID  uint32
	mcpWindowID int
	// Cache the hover identity so a warm paint does not allocate. Reordering
	// changes the visible number, moving to another window can change the ID.
	tabHint       string
	tabHintLabel  string
	tabHintNumber string
	tabHintIDFmt  string
	tabHintMCPID  string
	tabHintID     uint32
	// tabDetail caches the connection, tags and notes block a tab's hover
	// adds below its identity. A warm tab strip must not allocate, so the
	// block is rebuilt only when one of its inputs changes.
	tabDetail         string
	tabDetailAddress  string
	tabDetailProtocol string
	tabDetailTags     string
	tabDetailNotes    string
	tabDetailLabel    string
	tabDetailProgram  string
	tabDetailMissed   string
	tabDetailValid    bool
	// tabProgram caches the OSC 7501 status line in the same detail block.
	tabProgram      term.ProgramStatus
	tabProgramOK    bool
	tabProgramLine  string
	tabProgramValid bool
	// tabLead caches the identity line followed by tabDetail, for the same
	// reason: joining them every frame would allocate on a steady strip.
	tabLead           string
	tabLeadBase       string
	tabLeadDetail     string
	tabLeadValid      bool
	tabLockedHintBase string
	tabLockedHintText string
	tabLockedHint     string
	Address           string // dialed address; changes to a saved host take effect on reconnect
	paneSlot          uint8
	// localDirectory is this shell's last reported directory, independent of
	// the files panel and of other sessions on the same machine.
	localDirectory string
	// startDirectory is where this remote shell starts: the last directory a
	// trusted prompt reported, or the place a split asked for. It is a hint to
	// the server, which may no longer have that directory.
	startDirectory string
	// pathCompletion is this session's directory cache and its own reader for
	// path completion. A pointer: it holds channels and a once, and the session
	// value is copied when a tab moves between windows.
	pathCompletion *pathCompletion

	host         Host // current host settings, used on the next dial
	mirrorOpened bool // this session already started its automatic mirror
	// autoFullscreen arms entering fullscreen when this connection's desktop
	// becomes visible. A user-started dial arms it from the host's
	// AutoFullscreen; automatic retries and restored connections do not.
	autoFullscreen  bool
	dialedProtocol  hostProtocol
	dialedTerminal  hostTerminal
	jumpPath        string
	jumpPolicies    []jumpPolicy
	reuseRoute      connectionRoute
	reuseRouteValid bool
	reusePolicy     reuseHostPolicy
	reuseOptions    *sshconfig.ConnectionOptions
	// desktopTunnel says this remote desktop is reached over SSH: its ViaSSH
	// tunnel, or the jump route that carries its port. It is what the desktop's
	// own encryption and login rows follow, where host.tunneled() names only
	// the same-machine switch.
	desktopTunnel bool
	// proxyRoute is the effective outbound proxy frozen when this connection
	// was dialed. Editing the host updates host, but not the live transport.
	proxyRoute string
	// authentication is the policy this connection was dialed with. Like
	// sshOptions it is frozen at the dial: a transport authenticated one way is
	// not lent to a host that would authenticate another (see shareFrom).
	authentication sshconn.Authentication
	// These are the host-owned authentication settings at the time of the dial.
	// Keep them separate from authentication: the resolved policy also contains
	// the global key library, which may change without editing this host.
	dialedHostAuth           hostAuth
	dialedHostIdentity       string
	dialedHostCredential     string
	dialedHostIdentitiesOnly bool
	dialedAlgoMode           string
	dialedAlgoList           string
	// interactiveOnly is the probe policy this connection was dialed with,
	// frozen like authentication. A transport opened for a host confined to its
	// interactive session sent no command probes and carries TCP keepalive, so
	// another tab may not borrow it after the host is edited (see shareFrom).
	interactiveOnly    bool
	interactiveSFTP    bool
	interactiveAuxConn bool
	// deviceConsole is the device CLI setting it was dialed with: the transport
	// reports each shell it opens as a device console or not.
	deviceConsole bool
	sshOptions    *sshconfig.ConnectionOptions
	endpoint      sshconn.Endpoint
	role          sshconn.EndpointRole
	conn          Connection
	browser       sshBrowser
	sudoCommands  bool
	sudoPassword  string
	recordRecent  bool // this user dial may update its recent success once
	shared        bool // conn is a tab on another tab's connection
	// The target and plan belong to this transport. host follows edits and
	// endpoint can temporarily describe an authentication hop.
	dialedTarget       sshconn.Endpoint
	dialedStepApproval string
	// An interactive remote command for this tab only; it is not persisted as a host setting.
	containerCommand string
	// containerArgv is the direct executable and argument vector for
	// containerCommand when launching on native Windows without a host shell.
	containerArgv []string
	// containerToolOverride is the container CLI chosen in the container manager
	// for this session only. Nil inherits from the host and a pointer to an
	// empty string forces automatic discovery. The selected value is immutable.
	containerToolOverride *string
	// localLaunchCommand is the one-shot command a launch request runs in this
	// local shell when it is ready; it is cleared when armed, so a reconnect
	// never replays it.
	localLaunchCommand string
	// pendingExecute holds a one-shot SFTP Execute command queued for a newly
	// opened terminal session. It runs once on the first idle prompt and is
	// cleared immediately so reconnects never replay it.
	pendingExecute pendingSFTPExecute
	// containerSudo starts containerCommand under sudo, with containerSudoPassword
	// as the answer, when the tools' sudo switch authorized it. Both last only
	// until the shell starts.
	containerSudo         bool
	containerSudoPassword string
	// containerName is the container a container shell tab runs in, shown
	// under its terminal. containerTools is the tools window it was opened
	// from, brought back when the shell ends and the tab closes with it.
	containerName    string
	containerTools   *remoteToolsWindow
	initialContainer *sftpContainerTarget // consumed on first open of the file panel
	// commandSeesHostFiles marks a containerCommand whose shell runs on the
	// host itself, as a tmux or screen attach does, so a file uploaded to the
	// host is one the shell can open. A container's shell sees another file
	// system.
	commandSeesHostFiles bool
	// muxName is the multiplexer session a tab the panel opened is attached
	// to, of the kind muxKind, and muxSource the tab whose connection it was
	// opened on. A tab that knows its session's name can bring it back when its
	// connection drops: it attaches again, on the source tab's connection while
	// that tab is up, so the host is logged in to once. A session opened with
	// no name has none, and its tab is not dialed again.
	muxName   string
	muxKind   muxsession.Kind
	muxSource uint32
	// muxRestoring marks a multiplexer tab the restore is attaching again,
	// while it waits for its source tab and looks for its session: it does so
	// as an automatic reconnect does, whatever that setting says, and with
	// nothing to borrow it stops rather than log in on its own. Connect clears
	// it, and so does the dial it leads to, which marks muxRestoreAttach
	// instead: that dial only borrows, and a refused borrow or shell ends the
	// tab rather than dial separately.
	muxRestoring     bool
	muxRestoreAttach bool
	// muxHost names the host as muxSharedKeyOf named it for the source tab when
	// the tab opened: the tab itself may not carry the route it was reached by.
	muxHost muxHostKey
	// muxChecking marks a tab whose session is being looked for on the host
	// before it attaches again.
	muxChecking bool
	// muxBorrow, set for one dial, is the tab whose connection that dial
	// borrows instead of opening its own.
	muxBorrow uint32
	// muxCheckOnOpen, set for one dial, has the tab look for its session on
	// the connection that dial brings before its shell attaches: a tab on this
	// machine, or one with no connected tab to look through first.
	muxCheckOnOpen bool
	// muxManual marks a retry the user asked for that waits for the tab's
	// source tab to come back; it attaches as Enter would when it does.
	muxManual bool
	// muxWaiting and muxWaitSince say the tab has been waiting for its source
	// tab since then; the wait has a limit.
	muxWaiting   bool
	muxWaitSince time.Duration
	// avoidShare makes the next connection a fresh one: the server refused one
	// more channel on the shared connection.
	avoidShare bool
	// A refused cross-tab shell needs a separate login with a fresh code.
	freshOTP bool
	// tabShare records the SSH policy of this attempt. A waiting tab points
	// to the attempt it joined, even when the sessions slice is rearranged.
	tabShare, waitingFor *tabShare
	// Only a split can ask its source for the password on a refused shell.
	sharedFrom uint32
	// splitFrom is the pane whose transport a split or terminal copy borrows.
	splitFrom                uint32
	duplicatePending         bool // the copied terminal has not opened its shell yet
	duplicateReturnWorkspace layoutcore.WorkspaceID
	duplicateReturnSession   uint32
	mcpDuplicate             *mcpDuplicateRequest
	// typedPassword is the account password this tab's connection was answered
	// with, kept in memory for as long as the connection stands: typedPending*
	// is the answer still waiting for the server's acceptance. inheritedPassword
	// is what a tab borrowed from the tab it shared with; it answers one
	// question and is dropped.
	typedPasswordName, typedPassword         string
	typedPendingName, typedPendingValue      string
	inheritedPasswordName, inheritedPassword string
	// fileConnectionSeparate says the server refused a session channel on this
	// terminal's transport, so the file panel opens its own connection instead
	// of asking it again. A new terminal connection forgets it.
	fileConnectionSeparate bool
	// notified is when this terminal last had a notification shown.
	notified     time.Duration
	didNotify    bool
	notifyUnread bool
	// belled is when this terminal last rang the bell.
	belled  time.Duration
	didBell bool
	// filledSecret names the autofilled secret for the next retry. pendingSecret*
	// is what the user asked to save, kept until the server accepts it.
	filledSecret string
	// exchange is the authentication exchange of the open prompt. seenExchange
	// is the last one the password dialog considered. factorAccepted means an
	// earlier factor of this endpoint was accepted.
	exchange                int
	seenExchange            int
	factorAccepted          bool
	pendingSecretName       string
	pendingSecretValue      string
	pendingCredentialHostID uint32
	pendingCredentialID     string
	passwordSaveChoice      passwordSaveChoice
	redialPassword          sshRedialPassword
	term                    *terminal
	// transfer is this terminal's ZMODEM or X/YMODEM transfer. Each session has
	// its own: the protocol uses that shell's bytes, so another tab can transfer
	// at the same time. rzsz is an assistant transfer armed here, waiting for
	// the remote rz or sz.
	transfer fileTransfer
	rzsz     *rzszJob
	// shellRZ records the login account's availability, probed when the shell
	// opens. If unknown, a drop can try rz at a proven prompt in the live shell.
	shellRZ sshconn.RZAvailability
	// desk is the remote desktop a VNC tab shows; nil for every other kind.
	desk    *desktopView
	version uint64
	phase   sshconn.Phase
	attempt int
	round   int
	// prompt is the connection's number for the question it waits on; answered
	// is the one the user has handled. Two prompts can share an attempt and a
	// round (a second factor asked after a partial success), so the number is
	// what tells them apart.
	prompt uint64
	// securityKey is set while the agent waits for a hardware key.
	securityKey bool
	answered    uint64
	// Track each hop separately so a refused code is never sent again by itself.
	otpSent   map[otpEndpoint]bool
	busy      bool
	tone      tone
	hostKey   sshconn.HostKeyInfo
	questions []sshconn.Question
	identity  string
	files     *sftpView
	// The docked file panel can show a container's filesystem instead of the
	// host's; filesHost keeps the host view and filesContainers caches visited
	// containers.
	filesHost       *sftpView
	filesContainer  *sftpContainerLocation
	filesContainers map[string]*sftpContainerLocation

	// Idle pane history lives with this session, not its worker.
	fileHistory [2]sftpSavedHistory
	// pastingImage is set while a pasted image is on its way to the server.
	pastingImage bool
	foreground   localForeground
	// relay is where this session's background goroutines report progress. It
	// points at the window the session is in, and moves with the session.
	relay *notifyRelay
	stats *remoteStatsView

	*sessionLatency
	rttLastPing time.Time

	// The connection page. stage is the furthest step the connection reached
	// (see stageConnect...), since and finished bound the elapsed time (finished
	// stays zero while the connection is still being made), and showLog swaps
	// the page for the terminal that holds the full log. The strings are what
	// the page says in the current language, built when the connection changes
	// or the language does rather than on every paint.
	stage         int
	since         time.Duration
	finished      time.Duration
	showLog       bool
	serverVersion string
	method        string
	err           error  // why the connection or its shell failed
	agentErr      error  // why the ssh-agent supplied no key, when the login depended on it
	shellFailed   bool   // err came from asking for the shell
	restored      bool   // tab metadata was restored without opening a connection
	autoRestore   bool   // the connection in progress was started by restoring the session
	restoreNote   string // why restore left this tab unconnected, in the current language
	details       [stageCount]string
	failure       string
	elapsed       string
	elapsedSecond int64
	railShown     float32       // where the ball is on the connection rail, easing to where the connection stands
	railFrom      float32       // where it was when it last set out
	railTo        float32       // where it is going
	railStart     time.Duration // when it set out

	established        bool
	hasConnectedSSH    bool          // a later successful dial can also recover this host's file workspace
	establishedAt      time.Duration // when the current connection reached PhaseConnected, to tell a stable link from one that drops at once
	endedAt            time.Time     // wall-clock time this attempt ended, shown once on the terminal summary line
	disconnected       bool          // the user ended the connection on purpose; the closed status that follows is not a failure
	reconnectAttempt   int
	reconnectDue       time.Duration
	reconnectPending   bool
	reconnectStop      func()
	reconnectExhausted bool
	reconnectText      string
	reconnectSecond    int64
	connectionStory    []connectionEvent
	// lastTransferTrace is how the newest file transfer of this tab went, frame
	// by frame, kept for the connection log and the diagnostics report.
	lastTransferTrace []string

	// usernameAsked marks a tab whose SSH host names no login while the
	// username prompt setting is on: it waits on its page for one.
	// usernameQueued says the question waits its turn among the prompts (see
	// showNextPrompt).
	usernameAsked  bool
	usernameQueued bool
	// usernameSuggested is what the username prompt starts with, used once.
	usernameSuggested string

	// logRecordID is the stable identifier of this tab's row in the session
	// journal. It is a random value, not the integer session ID: a tab keeps it
	// when it moves between panes or windows, and session IDs may be reused.
	// logStatus is what this window believes the row says, so a final status is
	// written once even though several close paths can reach it.
	logRecordID  string
	logStatus    sessionlog.Status
	logFinished  bool
	logBarrier   <-chan struct{} // earlier window's writes must land before this tab's writes
	logLastEvent sessionlog.EventKind

	// keptAfterShell: the shell ended but the file panel or window still uses the
	// connection, which closes with the last of them.
	keptAfterShell bool
	// localProxy is this session's subscription to the process-owned tunnel for
	// its exact authenticated SSH transport. Zero means it has not joined one.
	localProxy localProxySubscription
}
