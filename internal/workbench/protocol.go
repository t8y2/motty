package workbench

import (
	"context"
	"errors"
	"fmt"
	"motty/internal/ftpclient"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"motty/internal/adb"
	"motty/internal/charset"
	"motty/internal/desktop"
	"motty/internal/localshell"
	"motty/internal/serial"
	"motty/internal/sftpclient"
	"motty/internal/sshconfig"
	"motty/internal/sshconn"
	"motty/internal/telnet"
	"motty/internal/term"
)

// A host is reached over SSH unless it says otherwise. Telnet and a serial port
// give the same terminal tab, without the things only an SSH server offers:
// files, forwarding, remote commands and the resource monitor.

type hostProtocol uint8

const (
	protocolSSH hostProtocol = iota
	protocolTelnet
	protocolSerial
	protocolVNC
	protocolRDP
	protocolWSL
	protocolLocal
	protocolADB
	protocolWeb
	protocolSPICE
	protocolFTP
	protocolSFTP
)

const (
	defaultFTPPort         = 21
	defaultImplicitFTPPort = 990
)

// SFTP shares SSH authentication and routing, but is never a shell or jump host.
func (p hostProtocol) usesSSH() bool { return p == protocolSSH || p == protocolSFTP }

func (p hostProtocol) supportsPromptCredentials() bool {
	return p == protocolTelnet || p == protocolRDP || p == protocolVNC || p == protocolFTP
}

func (p hostProtocol) filesOnly() bool { return p == protocolFTP || p == protocolSFTP }

func (host Host) fileEndpoint() bool {
	return (host.isSSH() && !host.bootTerminal() || host.Protocol.filesOnly()) && host.ID != localHostID
}

// hostTerminal is how an SSH host's interactive session is carried. Mosh and
// Eternal Terminal are not protocols of their own: each is bootstrapped and
// authenticated over SSH and then carries the terminal itself (mosh over UDP,
// Eternal Terminal over a reconnecting TCP connection), so the host keeps every
// SSH setting.
type hostTerminal uint8

const (
	terminalSSH hostTerminal = iota
	terminalMosh
	terminalET
)

// defaultTelnetPort is the port a Telnet host without an explicit one uses,
// defaultVNCPort the one of a VNC server (display :0) and defaultRDPPort the one
// of Remote Desktop.
const (
	defaultTelnetPort = 23
	defaultVNCPort    = 5900
	defaultRDPPort    = 3389
	defaultSPICEPort  = 5930
	// defaultETPort is where etserver listens; it is not the SSH port the
	// bootstrap uses.
	defaultETPort = 2022
)

// isSSH reports whether the host is an SSH terminal, including Mosh and ET.
func (host Host) isSSH() bool { return host.Protocol == protocolSSH }

// isWeb reports whether the host is a web link opened in the system browser
// rather than a connection of its own.
func (host Host) isWeb() bool { return host.Protocol == protocolWeb }

// interactiveOnly reports whether the host is kept to its interactive session:
// by its own switch, or because that session is a device CLI.
func (host Host) interactiveOnly() bool { return host.InteractiveOnly || host.DeviceConsole }

// probesDisabled reports whether background command probes and other auxiliary
// command sessions must not be sent: the host is kept to its interactive
// session, or its server refused command probes. File transports remain
// available unless interactiveOnly is set.
func (host Host) probesDisabled() bool {
	return host.Protocol == protocolSFTP || host.interactiveOnly() || host.ProbesRefused
}

func (host Host) isWSL() bool { return host.Protocol == protocolWSL }

func (host Host) isLocal() bool {
	return host.ID == localHostID || host.isWSL() || host.Protocol == protocolLocal
}

// mosh reports whether this SSH host's interactive terminal runs over mosh.
// The SSH connection is used only for the bootstrap; the session has no SSH
// server once the terminal is up.
func (host Host) mosh() bool { return host.Protocol == protocolSSH && host.Terminal == terminalMosh }

// et reports whether this SSH host's interactive terminal runs over Eternal
// Terminal. The SSH connection is used only for the bootstrap, as with mosh.
func (host Host) et() bool { return host.Protocol == protocolSSH && host.Terminal == terminalET }

// bootTerminal reports whether the terminal is carried by a transport started
// over SSH, and so leaves the session with no SSH server.
func (host Host) bootTerminal() bool { return host.mosh() || host.et() }

func (state *State) sshHostCount() int {
	count := 0
	for _, host := range state.hosts {
		if host.isSSH() {
			count++
		}
	}
	return count
}

// routeTargetCount is how many hosts a jump route can reach: SSH hosts, remote
// desktops and web links.
func (state *State) routeTargetCount() int {
	count := 0
	for _, host := range state.hosts {
		if host.isRouteTarget() {
			count++
		}
	}
	return count
}

// defaultPort is the port a host of its protocol uses when it names none.
func (host Host) defaultPort() uint16 {
	switch host.Protocol {
	case protocolFTP:
		if host.FTPMode == ftpclient.TLSImplicit {
			return defaultImplicitFTPPort
		}
		return defaultFTPPort
	case protocolTelnet:
		return defaultTelnetPort
	case protocolVNC:
		return defaultVNCPort
	case protocolRDP:
		return defaultRDPPort
	case protocolSPICE:
		return defaultSPICEPort
	case protocolWSL, protocolLocal, protocolADB, protocolWeb:
		return 0
	}
	return defaultPort
}

// isDesktop reports whether the protocol carries a remote desktop.
func (protocol hostProtocol) isDesktop() bool {
	return protocol == protocolVNC || protocol == protocolRDP || protocol == protocolSPICE
}

func (protocol hostProtocol) supportsPasswordTOTP() bool {
	return protocol.usesSSH() || protocol == protocolRDP
}

func (protocol hostProtocol) hasEnterKeyChoice() bool {
	return protocol == protocolSSH || protocol == protocolTelnet || protocol == protocolSerial
}

// isDesktop reports whether the host is a remote desktop: its tab shows a
// picture, not a terminal.
func (host Host) isDesktop() bool {
	return host.Protocol.isDesktop()
}

// desktopReadOnly reports whether the host opens a read-only VNC desktop.
func (host Host) desktopReadOnly() bool {
	return host.Protocol == protocolVNC && host.ReadOnly
}

// supportsPasswordTOTP reports whether the host authenticates with a password
// that can carry a TOTP suffix.
func (host Host) supportsPasswordTOTP() bool {
	return host.Protocol == protocolRDP || host.Protocol.usesSSH() && host.Auth.usesPassword()
}

// applyNewHostDefaults fills the choices a freshly created host starts with,
// before the user changes any. A remote desktop shares its clipboard by default,
// as the Windows remote desktop client's local clipboard redirect does; the
// host editor carries the same default for a host its form creates.
func (host *Host) applyNewHostDefaults() {
	if host.isDesktop() {
		host.Clipboard = true
	}
}

// isRouteTarget reports whether a jump route can reach the host as its target:
// an SSH host, whose connection the route extends, a remote desktop, whose
// port the route's jump host forwards, or a web link, which opens in the SSH
// browser through the route's jump host. A jump itself is always an SSH host.
func (host Host) isRouteTarget() bool {
	return host.Protocol.usesSSH() || host.isDesktop() || host.isWeb()
}

// tunneled reports whether the host is reached through an SSH connection of its
// own: a remote desktop whose server is only listening on the SSH server's own
// loopback.
func (host Host) tunneled() bool { return host.isDesktop() && host.ViaSSH }

// hasServer reports whether the session talks to an SSH server: the only kind
// that can list files, forward ports and run commands. A mosh or Eternal
// Terminal host keeps no SSH connection after its bootstrap, so it has none of
// those.
func (session *Session) hasServer() bool {
	return !session.isLocal() && session.host.isSSH() && !session.host.bootTerminal()
}

// canBrowseFiles reports whether the session has files to show: the server's
// over SFTP, this computer's for a local terminal, or the Android device's
// through adb.
func (session *Session) canBrowseFiles() bool {
	return session.isLocal() || session.hasServer() || session.host.Protocol == protocolADB || session.host.Protocol.filesOnly()
}

// hostSixelMode is a host's Sixel advertisement override: default follows the
// global compatibility mode, off hides Sixel, and on advertises it.
type hostSixelMode uint8

const (
	hostSixelDefault hostSixelMode = iota
	hostSixelOff
	hostSixelOn
)

func (mode hostSixelMode) saved() string {
	switch mode {
	case hostSixelOff:
		return "off"
	case hostSixelOn:
		return "on"
	}
	return ""
}

func parseHostSixelMode(value string) hostSixelMode {
	switch value {
	case "off":
		return hostSixelOff
	case "on":
		return hostSixelOn
	}
	return hostSixelDefault
}

// savedTransport is how a host that is not SSH is reached, in the state file and
// in a host catalog. Fields a protocol does not use stay empty, and a file
// without any of them describes an SSH host as before.
type savedTransport struct {
	FTPMode       ftpclient.TLSMode `json:"ftp_mode,omitempty"`
	ContainerTool string            `json:"container_tool,omitempty"`
	Protocol      string            `json:"protocol,omitempty"`    // Empty for SSH, otherwise the protocol name in lowercase.
	AutoMirror    bool              `json:"auto_mirror,omitempty"` // adb: open scrcpy when the host connects
	WSLDirectory  string            `json:"wsl_directory,omitempty"`
	WSLNoGUI      bool              `json:"wsl_no_gui,omitempty"`
	// LocalDirectory is the startup folder of a local shell host, on this
	// computer's own filesystem.
	LocalDirectory string `json:"local_directory,omitempty"`
	// Terminal is "mosh" or "et" for an SSH host whose interactive session runs
	// over mosh or Eternal Terminal. Empty is SSH, and a file without it
	// describes the host as before.
	Terminal string `json:"terminal,omitempty"`
	// ETPort is etserver's port for an "et" host; zero is the default.
	ETPort uint16 `json:"et_port,omitempty"`
	// Encoding is the charset of the remote shell's byte stream or an FTP
	// server's file names. Empty (or "UTF-8") is the default; any other value
	// names a charset.Encodings entry.
	Encoding  string              `json:"encoding,omitempty"`
	Line      string              `json:"line,omitempty"`       // serial: "115200 8N1"
	Flow      string              `json:"flow,omitempty"`       // serial: "rtscts" or "xonxoff"
	Backspace term.DeleteSequence `json:"backspace,omitempty"`  // Default: DEL
	DeleteKey term.DeleteSequence `json:"delete_key,omitempty"` // Default: VT220 Delete
	EnterCRLF bool                `json:"enter_crlf,omitempty"`
	// ReceiveCRLF is opt-in for serial hosts. Older records keep VT behavior.
	ReceiveCRLF bool `json:"receive_crlf,omitempty"`
	// Proxy is nil when this host inherits the global outbound proxy. An entry
	// whose kind is "direct" explicitly bypasses it.
	Proxy *savedOutboundProxy `json:"proxy,omitempty"`
	// ProxyProfile, when set, names a saved proxy profile that carries the host
	// instead of Proxy, and ProxyBypass is the host's own direct list for it.
	ProxyProfile string `json:"proxy_profile,omitempty"`
	ProxyBypass  string `json:"proxy_bypass,omitempty"`
	// Algorithms is "compatible" or "custom" for an SSH host that does not use
	// the default algorithms; AlgorithmList is the custom list.
	Algorithms    string `json:"algorithms,omitempty"`
	AlgorithmList string `json:"algorithm_list,omitempty"`
	// Authentication is "password", "key", "agent" or "kerberos" when an SSH host does
	// not use the automatic authentication order. Identity optionally selects
	// one imported key fingerprint for the key policy.
	Authentication string                       `json:"authentication,omitempty"`
	Identity       string                       `json:"identity,omitempty"`
	SSHOptions     *sshconfig.ConnectionOptions `json:"ssh_options,omitempty"`
	// IdentitiesOnly is set for an automatic SSH host that offers the
	// ssh-agent only the keys matching its configured identities.
	IdentitiesOnly bool `json:"identities_only,omitempty"`
	// Credential is the id of the saved password an SSH, VNC or RDP host takes
	// its password from (see credentials.go).
	Credential string `json:"credential,omitempty"`
	AppendTOTP bool   `json:"append_totp,omitempty"`
	// ForwardX11 is set for an SSH host that forwards X11.
	ForwardX11 bool `json:"forward_x11,omitempty"`
	// AgentForward is set for an SSH host whose shells may use the local
	// ssh-agent.
	AgentForward bool `json:"agent_forward,omitempty"`
	ShareTabs    bool `json:"share_tabs,omitempty"`
	// InteractiveOnly is set for an SSH host that must be sent only the pty and
	// shell requests, the way a gateway that permits only an interactive login
	// requires. A host whose server ended a connection around the client's
	// probes is saved this way; a server that merely refused exec requests is
	// recorded in ProbesRefused instead.
	InteractiveOnly bool `json:"interactive_only,omitempty"`
	InteractiveSFTP bool `json:"interactive_sftp,omitempty"`
	// DeviceConsole is set for an SSH host whose session is a network device's
	// command line rather than a shell.
	DeviceConsole bool `json:"device_console,omitempty"`
	// NoHistory is set for an SSH host whose commands are not remembered.
	NoHistory bool `json:"no_history,omitempty"`
	// NoShellIntegration is set for an SSH host whose shell gets no script.
	NoShellIntegration bool `json:"no_shell_integration,omitempty"`
	// Sixel is "off" to hide Sixel from this host's terminal capability query,
	// or "on" to advertise it even when the global compatibility mode is on.
	Sixel string `json:"sixel,omitempty"`
	// AutoRecord starts recording automatically when a new tab opens for this host.
	AutoRecord bool `json:"auto_record,omitempty"`
	// LoginCommand is the command lines an SSH host types into its shell after login.
	LoginCommand       string `json:"login_command,omitempty"`
	SetEnv             string `json:"set_env,omitempty"`
	PromptUsername     bool   `json:"prompt_username,omitempty"`
	PromptCredentials  bool   `json:"prompt_credentials,omitempty"`
	SkipGlobalLogin    bool   `json:"skip_global_login,omitempty"`
	LoginCommandPolicy string `json:"login_command_policy,omitempty"`
	// LoginSnippet is the record ID of the snippet loaded at login.
	LoginSnippet string `json:"login_snippet,omitempty"`
	// LoginPrompt is the prompt pattern the login command waits for.
	LoginPrompt string `json:"login_prompt,omitempty"`
	// IdleKeepAliveSeconds is how often an idle terminal is sent input; zero is
	// off. IdleInput is "cr", "nul" or "custom" (empty follows the protocol),
	// and IdleInputCustom is the escaped text for "custom".
	IdleKeepAliveSeconds int             `json:"idle_keepalive_seconds,omitempty"`
	IdleInput            string          `json:"idle_keepalive_input,omitempty"`
	IdleInputCustom      string          `json:"idle_keepalive_custom,omitempty"`
	RemoteLogPaths       []remoteLogPath `json:"remote_log_paths,omitempty"`
	// Transfer is "sftp" or "scp" for an SSH host whose file panel does not
	// choose by itself.
	Transfer        string `json:"transfer,omitempty"`
	SFTPLocalStart  string `json:"sftp_local_start,omitempty"`
	SFTPRemoteStart string `json:"sftp_remote_start,omitempty"`
	// ViaSSH and Clipboard are a remote desktop host's (VNC or RDP): reached
	// through an SSH connection to the same machine, and sharing the clipboard
	// with the remote desktop. Console is an RDP host's: connect to the server's
	// console session instead of a new one, as mstsc /admin does. NoAudio is an
	// RDP host's too: ask the server for no audio. StandardSecurity is an RDP
	// host's as well: use Standard RDP Security alone, with no TLS or NLA.
	// StandardFallback is an RDP host's too: accept Standard RDP Security from
	// a server that offers nothing else, after asking for TLS and NLA.
	// LegacyTLS is an RDP host's too: offer the RSA key exchange TLS suites
	// that an old server requires. RawNTLM is an RDP host's as well: start
	// CredSSP with unwrapped NTLM tokens for a server whose SPNEGO support is
	// broken. NoH264 is an RDP host's as well: do not offer H.264 to the
	// server, which then paints with RemoteFX or ClearCodec. AlternateShell is
	// an RDP host's too: the program the server starts instead of its default
	// desktop shell. AutoFullscreen is an RDP host's as well: a desktop opened
	// by the user starts in fullscreen.
	// Chromeless is a desktop host's: its page shows the picture without the
	// bars around it. ReadOnly and ShowLocalPointer are a VNC host's: it sends
	// no input to the server, and shows the local pointer when the server sends
	// no visible pointer shape.
	// The password is never here: it is asked for, and kept in the vault only if
	// the user says so.
	ViaSSH            bool   `json:"via_ssh,omitempty"`
	Clipboard         bool   `json:"clipboard,omitempty"`
	ReadOnly          bool   `json:"read_only,omitempty"`
	ShowLocalPointer  bool   `json:"show_local_pointer,omitempty"`
	Console           bool   `json:"console,omitempty"`
	NoAudio           bool   `json:"no_audio,omitempty"`
	Microphone        bool   `json:"microphone,omitempty"`
	AllMonitors       bool   `json:"all_monitors,omitempty"`
	FullscreenMonitor string `json:"fullscreen_monitor,omitempty"`
	SharedFolder      string `json:"shared_folder,omitempty"`
	SharedDrives      string `json:"shared_drives,omitempty"`
	AlternateShell    string `json:"alternate_shell,omitempty"`
	StandardSecurity  bool   `json:"standard_security,omitempty"`
	StandardFallback  bool   `json:"standard_fallback,omitempty"`
	TLSOnly           bool   `json:"tls_only,omitempty"`
	LegacyTLS         bool   `json:"legacy_tls,omitempty"`
	RawNTLM           bool   `json:"raw_ntlm,omitempty"`
	NoH264            bool   `json:"no_h264,omitempty"`
	AutoFullscreen    bool   `json:"auto_fullscreen,omitempty"`
	ReconnectOnResize bool   `json:"reconnect_on_resize,omitempty"`
	Chromeless        bool   `json:"chromeless,omitempty"`
	// ColorDepth, DesktopEncoding and Effects are a desktop host's quality
	// choices. They are written only when they differ from what a host that never
	// chose has, so an older record stays byte-for-byte what it was.
	ColorDepth      int              `json:"color_depth,omitempty"`
	DesktopEncoding desktop.Encoding `json:"desktop_encoding,omitempty"`
	Effects         *desktop.Effects `json:"effects,omitempty"`
	// DesktopWidth and DesktopHeight are an RDP host's fixed remote resolution.
	DesktopWidth  int `json:"desktop_width,omitempty"`
	DesktopHeight int `json:"desktop_height,omitempty"`
	// DesktopScale is an RDP host's remote interface scale: "display" to follow
	// this computer's display, "100" for 100%, omitted for the default of the
	// platform that opens it.
	DesktopScale string `json:"desktop_scale,omitempty"`
	// DesktopScreen and DesktopRegion are the part of a VNC host's remote
	// desktop the tab shows when it is not all of it: a screen the server named,
	// or a rectangle the user drew.
	DesktopScreen uint32              `json:"desktop_screen,omitempty"`
	DesktopRegion *savedDesktopRegion `json:"desktop_region,omitempty"`
	// TLS is a SPICE host's: connect to the server's TLS port and encrypt the
	// session from the first byte.
	TLS bool `json:"tls,omitempty"`
}

// savedDesktopRegion is the rectangle of a remote desktop a VNC host's tab
// shows, in remote pixels.
type savedDesktopRegion struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (host Host) transport() savedTransport {
	transport := savedTransport{Proxy: savedHostProxy(host.Proxy), Credential: host.Credential,
		ProxyProfile: host.ProxyProfile, ProxyBypass: host.ProxyBypass,
		AppendTOTP:        host.supportsPasswordTOTP() && host.AppendTOTP,
		PromptCredentials: host.Protocol.supportsPromptCredentials() && host.PromptCredentials,
		EnterCRLF:         host.Protocol.hasEnterKeyChoice() && host.EnterCRLF}
	if host.isSSH() {
		transport.ContainerTool = host.ContainerTool
	}
	if hostHasDeleteKeys(host.Protocol, host.Terminal) {
		transport.Backspace, transport.DeleteKey = host.DeleteKeys.Backspace, host.DeleteKeys.Delete
	}
	// UTF-8 is the empty value, so a host that never chose a charset keeps its
	// old record byte-for-byte.
	if host.Encoding != "" && host.Encoding != charset.UTF8 {
		transport.Encoding = host.Encoding
	}
	// Every terminal protocol keeps this setting, so it is written before the
	// switch that gives the rest of the transport its protocol-specific shape.
	if validIdleKeepAliveInterval(host.IdleKeepAlive) {
		transport.IdleKeepAliveSeconds = int(host.IdleKeepAlive / time.Second)
	}
	transport.IdleInput = host.savedIdleInput()
	if host.IdleInput == idleInputCustom {
		transport.IdleInputCustom = host.IdleInputCustom
	}
	switch host.Protocol {
	case protocolFTP:
		return savedTransport{Protocol: "ftp", FTPMode: host.FTPMode, Proxy: transport.Proxy, ProxyProfile: host.ProxyProfile, ProxyBypass: host.ProxyBypass,
			Credential: host.Credential, Encoding: transport.Encoding, PromptCredentials: host.PromptCredentials}
	case protocolTelnet:
		transport.Protocol = "telnet"
		return transport
	case protocolVNC:
		transport.Protocol, transport.ViaSSH, transport.Clipboard, transport.Chromeless, transport.ReadOnly = "vnc", host.ViaSSH, host.Clipboard, host.Chromeless, host.ReadOnly
		transport.ShowLocalPointer = host.ShowLocalPointer
		transport.ColorDepth, transport.DesktopEncoding = host.ColorDepth, host.PreferredEncoding
		transport.DesktopScreen = host.DesktopScreen
		if region := host.DesktopRegion; !region.Empty() {
			transport.DesktopRegion = &savedDesktopRegion{X: region.X, Y: region.Y, Width: region.Width, Height: region.Height}
		}
		return transport
	case protocolSPICE:
		transport.Protocol, transport.ViaSSH, transport.Clipboard, transport.Chromeless, transport.TLS = "spice", host.ViaSSH, host.Clipboard, host.Chromeless, host.SpiceTLS
		return transport
	case protocolRDP:
		transport.Protocol, transport.ViaSSH, transport.Clipboard, transport.Chromeless = "rdp", host.ViaSSH, host.Clipboard, host.Chromeless
		transport.ReconnectOnResize = host.ReconnectOnResize
		transport.Console = host.Console
		transport.NoAudio = host.NoAudio
		transport.Microphone = host.Microphone
		transport.AllMonitors, transport.FullscreenMonitor = host.AllMonitors, host.FullscreenMonitor
		transport.SharedFolder = host.SharedFolder
		transport.SharedDrives = host.SharedDrives.letters()
		transport.AlternateShell = host.AlternateShell
		transport.StandardSecurity = host.StandardSecurity
		transport.StandardFallback = host.StandardFallback
		transport.TLSOnly = host.TLSOnly
		transport.LegacyTLS = host.LegacyTLS
		transport.RawNTLM = host.RawNTLM
		transport.NoH264 = host.NoH264
		transport.AutoFullscreen = host.AutoFullscreen
		transport.ColorDepth, transport.DesktopEncoding = host.ColorDepth, host.PreferredEncoding
		transport.Effects = host.Effects
		transport.DesktopWidth, transport.DesktopHeight = savedDesktopSize(host.DesktopWidth, host.DesktopHeight)
		transport.DesktopScale = host.DesktopScale.saved()
		return transport
	case protocolWSL:
		return savedTransport{Protocol: "wsl", WSLDirectory: host.WSLDirectory, WSLNoGUI: host.WSLNoGUI,
			LoginCommand: host.LoginCommand, NoHistory: host.NoHistory, AutoRecord: host.AutoRecord}
	case protocolLocal:
		return savedTransport{Protocol: "local", LocalDirectory: host.LocalDirectory,
			LoginCommand: host.LoginCommand, NoHistory: host.NoHistory, AutoRecord: host.AutoRecord}
	case protocolADB:
		return savedTransport{Protocol: "adb", AutoMirror: host.AutoMirror}
	case protocolWeb:
		return savedTransport{Protocol: "web"}
	case protocolSerial:
		transport.Proxy, transport.Protocol, transport.Line = nil, "serial", host.Line.String()
		transport.ReceiveCRLF = host.ReceiveCRLF
		switch host.Line.Flow {
		case serial.FlowHardware:
			transport.Flow = "rtscts"
		case serial.FlowSoftware:
			transport.Flow = "xonxoff"
		}
		return transport
	}
	mode, list := host.savedAlgo()
	if host.mosh() {
		transport.Terminal = "mosh"
	} else if host.et() {
		transport.Terminal = "et"
		if host.ETPort != defaultETPort {
			transport.ETPort = host.ETPort
		}
	}
	transport.Algorithms, transport.AlgorithmList = mode, list
	transport.Authentication, transport.Identity = host.Auth.saved(), host.Identity
	transport.SSHOptions = host.SSHOptions.Clone()
	transport.IdentitiesOnly = host.IdentitiesOnly
	transport.SFTPLocalStart, transport.SFTPRemoteStart = host.SFTPLocalStart, host.SFTPRemoteStart
	transport.PromptUsername = host.PromptUsername
	if host.Protocol == protocolSFTP {
		transport.Protocol = "sftp"
		return transport
	}
	transport.ShareTabs = host.ShareTabs && !host.bootTerminal()
	transport.ForwardX11, transport.AgentForward, transport.NoHistory, transport.AutoRecord, transport.Transfer = host.ForwardX11, host.AgentForward, host.NoHistory, host.AutoRecord, host.savedTransfer()
	transport.Sixel = host.SixelMode.saved()
	transport.InteractiveOnly, transport.DeviceConsole = host.InteractiveOnly, host.DeviceConsole
	transport.InteractiveSFTP = host.InteractiveOnly && !host.DeviceConsole && host.InteractiveSFTP
	transport.SkipGlobalLogin = host.SkipGlobalLogin
	transport.LoginCommand = host.LoginCommand
	transport.SetEnv = host.SetEnv
	transport.LoginCommandPolicy = host.savedLoginCommandPolicy()
	transport.LoginSnippet = host.LoginSnippet
	transport.LoginPrompt = host.LoginPrompt
	transport.RemoteLogPaths = host.RemoteLogPaths
	return transport
}

// applyTransport reads a saved transport into the host. It reports false for a
// serial line that cannot be used, so a damaged entry is dropped rather than
// opened with a guess.
func (host *Host) applyTransport(transport savedTransport) bool {
	host.Proxy = restoredHostProxy(transport.Proxy)
	host.Credential = strings.TrimSpace(transport.Credential)
	host.AppendTOTP = false
	host.PromptCredentials = false
	host.InteractiveSFTP = false
	host.ProxyProfile = strings.TrimSpace(transport.ProxyProfile)
	host.ProxyBypass = strings.TrimSpace(transport.ProxyBypass)
	if host.ProxyProfile != "" {
		// A profile carries the route; a stale per-host proxy in the same
		// record must not shadow it.
		host.Proxy = nil
	}
	// An unknown charset is a damaged record: drop it rather than opening a
	// session that would show replacement characters.
	encoding, ok := charset.Normalize(strings.TrimSpace(transport.Encoding))
	if !ok {
		return false
	}
	if encoding == charset.UTF8 {
		encoding = "" // keep the zero value as the UTF-8 default
	}
	host.Encoding = encoding
	host.Terminal = terminalSSH
	host.applyIdleKeepAlive(transport)
	host.ContainerTool = ""
	host.EnterCRLF = false
	host.ReceiveCRLF = false
	host.DeleteKeys = term.DeleteKeys{}
	switch transport.Protocol {
	case "", "ssh", "sftp":
		if !transport.SSHOptions.Valid() {
			return false
		}
		host.SSHOptions = transport.SSHOptions.Clone()
		var ok bool
		if host.Auth, ok = parseHostAuth(transport.Authentication); !ok {
			return false
		}
		host.AppendTOTP = transport.AppendTOTP && host.Auth.usesPassword()
		host.Identity = strings.TrimSpace(transport.Identity)
		if host.Auth != authPrivateKey {
			host.Identity = ""
		}
		host.IdentitiesOnly = transport.IdentitiesOnly
		host.PromptUsername = transport.PromptUsername
		host.SFTPLocalStart, host.SFTPRemoteStart = transport.SFTPLocalStart, transport.SFTPRemoteStart
		if !host.applyAlgo(transport.Algorithms, transport.AlgorithmList) {
			return false
		}
		if transport.Protocol == "sftp" {
			host.Protocol, host.Transfer = protocolSFTP, transferSFTP
			return true
		}
		host.Protocol = protocolSSH
		host.ContainerTool = transport.ContainerTool
		host.EnterCRLF = transport.EnterCRLF
		host.ForwardX11 = transport.ForwardX11
		host.AgentForward = transport.AgentForward
		host.InteractiveOnly = transport.InteractiveOnly
		host.DeviceConsole = transport.DeviceConsole
		host.NoHistory = transport.NoHistory
		host.AutoRecord = transport.AutoRecord
		host.SixelMode = parseHostSixelMode(transport.Sixel)
		host.LoginCommand = restoredLoginCommand(transport.LoginCommand)
		host.SkipGlobalLogin = transport.SkipGlobalLogin
		host.applyLoginCommandPolicy(transport.LoginCommandPolicy)
		host.LoginSnippet = transport.LoginSnippet
		host.LoginPrompt = restoredLoginPrompt(transport.LoginPrompt)
		host.RemoteLogPaths = restoreRemoteLogPaths(transport.RemoteLogPaths)
		switch transport.Terminal {
		case "", "ssh":
			host.Terminal = terminalSSH
			host.InteractiveSFTP = host.InteractiveOnly && !host.DeviceConsole && transport.InteractiveSFTP
			host.ShareTabs = transport.ShareTabs
			host.SetEnv = transport.SetEnv
		case "mosh":
			// mosh-server needs a UTF-8 locale and a command session to start;
			// X11, agent forwarding, an interactive-only gateway and a device
			// CLI belong to an SSH session, not to a mosh one.
			if host.Encoding != "" {
				return false
			}
			host.Terminal = terminalMosh
			host.ForwardX11, host.AgentForward = false, false
			host.InteractiveOnly, host.DeviceConsole = false, false
		case "et":
			// The bootstrap is a command session, and the remote shell is
			// etterminal's, not the SSH pty's: no forwarding. The byte stream is
			// carried untouched, so any shell encoding applies.
			host.Terminal = terminalET
			host.ETPort = transport.ETPort
			if host.ETPort == 0 {
				host.ETPort = defaultETPort
			}
			host.ForwardX11, host.AgentForward = false, false
			host.InteractiveOnly, host.DeviceConsole = false, false
		default:
			return false
		}
		if !host.bootTerminal() {
			host.DeleteKeys = transport.deleteKeys()
		}
		return host.applyTransfer(transport.Transfer)
	case "ftp":
		switch transport.FTPMode {
		case ftpclient.TLSRequired, ftpclient.TLSImplicit, ftpclient.TLSOff:
		default:
			return false
		}
		host.Protocol, host.FTPMode = protocolFTP, transport.FTPMode
	case "telnet":
		host.Protocol = protocolTelnet
		host.EnterCRLF = transport.EnterCRLF
		host.DeleteKeys = transport.deleteKeys()
	case "vnc":
		host.Protocol, host.ViaSSH, host.Clipboard, host.Chromeless, host.ReadOnly = protocolVNC, transport.ViaSSH, transport.Clipboard, transport.Chromeless, transport.ReadOnly
		host.ShowLocalPointer = transport.ShowLocalPointer
		host.ColorDepth, host.PreferredEncoding = vncColorDepth(transport.ColorDepth), transport.DesktopEncoding
		if !host.PreferredEncoding.ValidVNC() {
			host.PreferredEncoding = desktop.EncodingAuto
		}
		host.DesktopScreen = transport.DesktopScreen
		if region := transport.DesktopRegion; region != nil && host.DesktopScreen == 0 && region.Width > 0 && region.Height > 0 {
			host.DesktopRegion = desktop.Rect{X: region.X, Y: region.Y, Width: region.Width, Height: region.Height}
		}
	case "spice":
		host.Protocol, host.ViaSSH, host.Clipboard, host.Chromeless = protocolSPICE, transport.ViaSSH, transport.Clipboard, transport.Chromeless
		host.SpiceTLS = transport.TLS
	case "rdp":
		host.Protocol, host.ViaSSH, host.Clipboard, host.Chromeless = protocolRDP, transport.ViaSSH, transport.Clipboard, transport.Chromeless
		host.AppendTOTP = transport.AppendTOTP
		host.ReconnectOnResize = transport.ReconnectOnResize
		host.Console = transport.Console
		host.NoAudio = transport.NoAudio
		host.Microphone = transport.Microphone
		host.AllMonitors, host.FullscreenMonitor = transport.AllMonitors, transport.FullscreenMonitor
		host.SharedFolder = transport.SharedFolder
		host.SharedDrives = parseDriveLetters(transport.SharedDrives)
		host.AlternateShell = transport.AlternateShell
		host.StandardSecurity = transport.StandardSecurity
		host.StandardFallback = transport.StandardFallback
		host.TLSOnly = transport.TLSOnly
		host.LegacyTLS = transport.LegacyTLS
		host.RawNTLM = transport.RawNTLM
		host.NoH264 = transport.NoH264
		host.AutoFullscreen = transport.AutoFullscreen
		host.ColorDepth, host.PreferredEncoding = rdpColorDepth(transport.ColorDepth, transport.DesktopEncoding)
		host.Effects = transport.Effects
		host.DesktopWidth, host.DesktopHeight = savedDesktopSize(transport.DesktopWidth, transport.DesktopHeight)
		host.DesktopScale = parseDesktopScale(transport.DesktopScale)
	case "wsl":
		host.Protocol = protocolWSL
		host.WSLDirectory, host.WSLNoGUI = transport.WSLDirectory, transport.WSLNoGUI
		host.LoginCommand, host.NoHistory, host.AutoRecord = transport.LoginCommand, transport.NoHistory, transport.AutoRecord
		return validWSLDirectory(host.WSLDirectory) && validSingleLineCommand(host.LoginCommand)
	case "local":
		host.Protocol = protocolLocal
		host.LocalDirectory = strings.TrimSpace(transport.LocalDirectory)
		host.LoginCommand, host.NoHistory, host.AutoRecord = transport.LoginCommand, transport.NoHistory, transport.AutoRecord
		return validLocalHostDirectory(host.LocalDirectory) && validSingleLineCommand(host.LoginCommand)
	case "adb":
		host.Protocol, host.AutoMirror = protocolADB, transport.AutoMirror
		_, valid := adb.NormalizeSelector(host.Address)
		return valid
	case "web":
		host.Protocol = protocolWeb
		host.Address = strings.TrimSpace(host.Address)
		return host.Address == "" || validWebURL(host.Address)
	case "serial":
		host.Proxy, host.Credential = nil, ""
		flow := serial.FlowNone
		switch transport.Flow {
		case "rtscts":
			flow = serial.FlowHardware
		case "xonxoff":
			flow = serial.FlowSoftware
		}
		line, err := serial.ParseLine(transport.Line, flow)
		if err != nil {
			return false
		}
		host.Protocol, host.Line = protocolSerial, line
		host.ReceiveCRLF = transport.ReceiveCRLF
		host.EnterCRLF = transport.EnterCRLF
		host.DeleteKeys = transport.deleteKeys()
	default:
		return false
	}
	host.PromptCredentials = host.Protocol.supportsPromptCredentials() && transport.PromptCredentials
	return true
}

// deleteKeys restores the non-default mappings. Missing or unrecognized
// values use the key's default, including the original empty Backspace value.
func (transport savedTransport) deleteKeys() term.DeleteKeys {
	var keys term.DeleteKeys
	switch transport.Backspace {
	case term.DeleteSequenceCtrlH, term.DeleteSequenceVT220:
		keys.Backspace = transport.Backspace
	}
	switch transport.DeleteKey {
	case term.DeleteSequenceDEL, term.DeleteSequenceCtrlH:
		keys.Delete = transport.DeleteKey
	}
	return keys
}

// validEndpoint reports whether address can name a destination of the protocol:
// a host name for the network protocols, a device name for a serial port.
func validEndpoint(protocol hostProtocol, address string) bool {
	if protocol == protocolWeb {
		return validWebURL(address)
	}
	if protocol == protocolADB {
		_, valid := adb.NormalizeSelector(address)
		return valid
	}
	if protocol == protocolWSL {
		_, valid := localshell.WSLDistro(localshell.WSLShell(address))
		return address == "" || valid
	}
	if protocol == protocolLocal {
		return validLocalHostProgram(address)
	}
	if protocol != protocolSerial {
		return validHost(address)
	}
	if address == "" || len(address) > 256 || strings.HasPrefix(address, "-") {
		return false
	}
	for _, r := range address {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// validWebURL reports whether raw is an http or https address the system browser
// can open. Only the two web schemes are accepted, so a saved link cannot turn
// into a local file or another program's handler.
func validWebURL(raw string) bool {
	if raw == "" || len(raw) > 4096 || raw != strings.TrimSpace(raw) {
		return false
	}
	if strings.IndexFunc(raw, func(r rune) bool { return r < ' ' || r == 0x7f || unicode.IsSpace(r) }) >= 0 {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return (scheme == "http" || scheme == "https") && parsed.Host != ""
}

// sameEndpoint reports whether two hosts are the same destination: for SSH and
// Telnet the address, account and port, for a serial port the device. The
// terminal transport is part of an SSH destination: typing its SSH address must
// not silently open the mosh host saved for it.
func sameEndpoint(a Host, b Host) bool {
	if a.isWSL() && b.isWSL() {
		return strings.EqualFold(a.Address, b.Address) && a.User == b.User
	}
	if a.isLocalShell() && b.isLocalShell() {
		return localStartupKey(a.Address) == localStartupKey(b.Address) &&
			localStartupKey(a.LocalDirectory) == localStartupKey(b.LocalDirectory) &&
			a.LoginCommand == b.LoginCommand
	}
	if a.Protocol == protocolFTP && a.FTPMode != b.FTPMode {
		return false
	}
	if a.Protocol != b.Protocol || a.Terminal != b.Terminal || a.Address != b.Address {
		return false
	}
	return a.Protocol == protocolSerial || a.Protocol == protocolADB || a.Protocol == protocolWeb || a.User == b.User && a.Port == b.Port && a.ViaSSH == b.ViaSSH
}

// sameDestination reports whether two hosts dial the same server. Unlike
// sameEndpoint, the account, the terminal transport and the route are left out:
// they say how the server is reached, not which server reported what it runs.
func sameDestination(a, b Host) bool {
	return a.Protocol == b.Protocol && a.Address == b.Address && a.Port == b.Port
}

// streamRequest is what opening a Telnet or serial stream needs.
type streamRequest struct {
	Host    Host
	Timeout time.Duration
	Proxy   *sshconn.Proxy
	// Direct opens the device's byte stream when set. Nil dials with this
	// computer's network stack. A page whose network lives behind a relay
	// supplies its own dialer here, as it does for SSH and remote desktops.
	Direct func(context.Context, string, string) (net.Conn, error)
	Notify func()
}

// openStream opens the stream a Telnet or serial host describes. Tests replace
// it on the state with one that talks to no network or device.
func openStream(ctx context.Context, request streamRequest) (Shell, error) {
	host := request.Host
	switch host.Protocol {
	case protocolTelnet:
		address := net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port)))
		var dialer telnet.Dialer
		switch {
		case request.Direct != nil:
			// The client's network owns how the device is reached; a transport
			// proxy configured for this computer has nothing to add to that path.
			dialer = func(ctx context.Context, address string) (net.Conn, error) {
				return request.Direct(ctx, "tcp", address)
			}
		case request.Proxy.Uses(address):
			dialer = func(ctx context.Context, address string) (net.Conn, error) {
				return request.Proxy.DialAs(ctx, request.Timeout, address, host.User)
			}
		}
		session, err := telnet.Dial(ctx, address, request.Timeout, dialer, telnet.Config{Cols: 80, Rows: 24, Notify: request.Notify})
		if err != nil {
			return nil, err // not the typed nil a Shell would hold
		}
		return session, nil
	case protocolSerial:
		session, err := serial.Start(ctx, serial.Config{Device: host.Address, Settings: host.Line, Notify: request.Notify})
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	return nil, errors.New("workbench: not a stream protocol")
}

// errNoServer is what the capabilities only an SSH server has say to a Telnet or
// serial session.
var errNoServer = errors.New("workbench: not available without an SSH server")

// streamConn is the Connection of a Telnet or serial tab. It dials in the
// background, so the tab shows the connection page while it waits, and hands the
// stream to the terminal once it is up. A Telnet login, when requested, is
// handed to the terminal's prompt detector only after the dial succeeds.
type streamConn struct {
	method string
	notify func()
	cancel context.CancelFunc
	// The serial target this connection was dialled with. Saved host edits
	// update the tab's settings, but the open device is still the one named
	// here until the tab is dialled again.
	serialDevice string
	serialLine   serial.Settings

	mu     sync.Mutex
	status sshconn.Status
	shell  Shell
	login  *telnetLogin
	start  func(string)
}

// newStreamConn starts dialing host and returns at once.
func (state *State) newStreamConn(host Host, notify func()) *streamConn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &streamConn{notify: notify, cancel: cancel, method: "telnet"}
	if host.Protocol == protocolSerial {
		conn.method = "serial"
		conn.serialDevice, conn.serialLine = host.Address, host.Line
	}
	conn.status = sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting}
	request := streamRequest{Host: host, Timeout: state.connectionTimeout, Proxy: state.proxyForHost(host), Direct: state.options.DialDirect, Notify: notify}
	open := state.openStream
	if open == nil {
		open = openStream
	}
	if host.Protocol == protocolTelnet && host.PromptCredentials {
		request.Host.User, request.Host.Credential, request.Host.linkPassword = "", "", ""
		conn.status.Phase, conn.status.Prompt, conn.status.Attempt = sshconn.PhasePasswordPrompt, 1, 1
		conn.status.Endpoint = sshconn.Endpoint{Host: host.Address, Port: host.Port}
		conn.status.Questions = loginQuestions()
		conn.start = func(user string) {
			request.Host.User = user
			go conn.run(ctx, open, request)
		}
		if notify != nil {
			notify()
		}
	} else {
		go conn.run(ctx, open, request)
	}
	return conn
}

// serialTarget reports the device and line settings this connection was
// dialled with. It is false for a Telnet connection.
func (conn *streamConn) serialTarget() (string, serial.Settings, bool) {
	if conn == nil || conn.serialDevice == "" {
		return "", serial.Settings{}, false
	}
	return conn.serialDevice, conn.serialLine, true
}

func (conn *streamConn) run(ctx context.Context, open func(context.Context, streamRequest) (Shell, error), request streamRequest) {
	shell, err := open(ctx, request)
	conn.mu.Lock()
	if err != nil {
		conn.login = nil
	}
	switch {
	case ctx.Err() != nil:
		// Cancelled while dialing: nobody is waiting for the result.
		conn.status.Version++
		conn.status.Phase = sshconn.PhaseClosed
		if shell != nil {
			defer shell.Close()
		}
	case err != nil:
		conn.status.Version++
		conn.status.Phase = sshconn.PhaseFailed
		conn.status.Err = err
	default:
		conn.shell = shell
		conn.status.Version++
		conn.status.Phase = sshconn.PhaseConnected
		conn.status.Method = conn.method
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

func (conn *streamConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

func (conn *streamConn) TrustHostKey(bool)          {}
func (conn *streamConn) RejectHostKey()             {}
func (conn *streamConn) SubmitPassword(string)      {}
func (conn *streamConn) SubmitKeyPassphrase(string) {}
func (conn *streamConn) SkipIdentity()              {}

func (conn *streamConn) SubmitAnswers(answers []string) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.start == nil || len(answers) != 2 {
		return
	}
	conn.login = newTelnetLogin(answers[0], answers[1], true, 0)
	conn.status.Version++
	conn.status.Phase, conn.status.Questions = sshconn.PhaseConnecting, nil
	conn.start(answers[0])
	conn.start = nil
}

// Cancel stops dialing, or lets go of a stream the terminal has not taken.
func (conn *streamConn) Cancel() {
	conn.cancel()
	conn.mu.Lock()
	waiting := conn.start != nil
	if waiting {
		conn.start = nil
		conn.status.Version++
		conn.status.Questions = nil
		conn.status.Phase, conn.status.Err = sshconn.PhaseClosed, sshconn.ErrCanceled
	}
	conn.login = nil
	shell := conn.shell
	conn.shell = nil
	conn.mu.Unlock()
	if shell != nil {
		shell.Close()
	}
	if waiting && conn.notify != nil {
		conn.notify()
	}
}

// OpenShell hands over the stream the dial produced, at the terminal's size.
func (conn *streamConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	conn.mu.Lock()
	shell := conn.shell
	conn.shell = nil
	conn.mu.Unlock()
	if shell == nil {
		return nil, errors.New("workbench: the connection has no stream")
	}
	shell.Resize(config.Size())
	return shell, nil
}

func (conn *streamConn) OpenSFTP() (sftpclient.Remote, error) { return nil, errNoServer }

func (conn *streamConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *streamConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *streamConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *streamConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *streamConn) RunCommand(context.Context, string, int) ([]byte, error) {
	return nil, errNoServer
}

func (conn *streamConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *streamConn) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errNoServer
}

// lineText is how a serial host's line is shown: "115200 8N1", with its flow
// control when it has one.
func lineText(line serial.Settings) string {
	switch line.Flow {
	case serial.FlowHardware:
		return line.String() + " RTS/CTS"
	case serial.FlowSoftware:
		return line.String() + " XON/XOFF"
	}
	return line.String()
}

// hostTarget is how the address column shows a destination: a Telnet or VNC host
// with its scheme, since a bare name reads as SSH, and a serial port with its line.
func hostTarget(host Host) string {
	switch host.Protocol {
	case protocolWSL:
		if host.Address == "" {
			return "WSL"
		}
		return host.Address
	case protocolLocal:
		return host.Address
	case protocolVNC:
		target := "vnc://" + host.Address
		if host.ViaSSH {
			target = "vnc+ssh://"
			if host.User != "" {
				target += host.User + "@"
			}
			target += host.Address
		}
		if host.Port != defaultVNCPort {
			target += ":" + strconv.Itoa(int(host.Port))
		}
		return target
	case protocolSPICE:
		target := "spice://"
		if host.ViaSSH {
			target = "spice+ssh://"
			if host.User != "" {
				target += host.User + "@"
			}
		}
		target += host.Address
		if host.Port != defaultSPICEPort {
			target += ":" + strconv.Itoa(int(host.Port))
		}
		return target
	case protocolRDP:
		target := "rdp://"
		if host.ViaSSH {
			target = "rdp+ssh://"
		}
		target += host.Address
		if host.Port != defaultRDPPort {
			target += ":" + strconv.Itoa(int(host.Port))
		}
		return target
	case protocolSerial:
		return fmt.Sprintf("%s · %s", host.Address, lineText(host.Line))
	case protocolADB:
		return host.Address
	case protocolWeb:
		return host.Address
	case protocolSFTP:
		address := host.Address
		if host.Port != defaultPort || strings.Contains(address, ":") {
			address = net.JoinHostPort(address, strconv.Itoa(int(host.Port)))
		}
		return "sftp://" + address
	case protocolFTP:
		scheme := "ftps"
		if host.FTPMode == ftpclient.TLSOff {
			scheme = "ftp"
		}
		address := host.Address
		if host.Port != defaultFTPPort || strings.Contains(address, ":") {
			address = net.JoinHostPort(address, strconv.Itoa(int(host.Port)))
		}
		return scheme + "://" + address
	case protocolTelnet:
		target := "telnet://" + host.Address
		if host.Port != defaultTelnetPort {
			target += ":" + strconv.Itoa(int(host.Port))
		}
		return target
	}
	if host.Port != defaultPort {
		return host.Address + ":" + strconv.Itoa(int(host.Port))
	}
	return host.Address
}

// normalizeEndpoint gives a host the port its protocol defaults to when it has
// none, and takes the account and port away from one that has no use for them.
func (host *Host) normalizeEndpoint() {
	if host.Protocol != protocolADB {
		host.AutoMirror = false
	}
	if host.Protocol == protocolADB {
		host.Address, _ = adb.NormalizeSelector(host.Address)
		host.User, host.Port, host.System = "", 0, sshconn.SystemUnknown
		host.Credential, host.Proxy, host.ProxyProfile, host.ProxyBypass = "", nil, "", ""
		host.Encoding, host.IdleKeepAlive, host.IdleInput, host.IdleInputCustom = "", 0, idleInputProtocolDefault, ""
		return
	}
	if host.isWSL() {
		host.Port, host.System = 0, wslHostSystem(host.Address)
		host.Credential, host.Proxy, host.ProxyProfile, host.ProxyBypass = "", nil, "", ""
		host.Encoding, host.IdleKeepAlive, host.IdleInput, host.IdleInputCustom = "", 0, idleInputProtocolDefault, ""
		return
	}
	if host.Protocol == protocolLocal {
		host.Address, host.LocalDirectory = strings.TrimSpace(host.Address), strings.TrimSpace(host.LocalDirectory)
		host.User, host.Port, host.System = "", 0, localSystem()
		host.Credential, host.Proxy, host.ProxyProfile, host.ProxyBypass = "", nil, "", ""
		host.Encoding, host.IdleKeepAlive, host.IdleInput, host.IdleInputCustom = "", 0, idleInputProtocolDefault, ""
		return
	}
	if host.Protocol == protocolSerial {
		host.User, host.Port = "", 0
		return
	}
	if host.Protocol == protocolWeb {
		host.Address = strings.TrimSpace(host.Address)
		host.User, host.Port, host.System = "", 0, sshconn.SystemUnknown
		host.Credential, host.Proxy, host.ProxyProfile, host.ProxyBypass = "", nil, "", ""
		host.Encoding, host.IdleKeepAlive, host.IdleInput, host.IdleInputCustom = "", 0, idleInputProtocolDefault, ""
		return
	}
	if host.Port == 0 {
		host.Port = host.defaultPort()
	}
}

// sameHost reports whether two hosts are one entry as the user sees it: the same
// destination under the same name. A host is identified by its catalog ID, not
// by where it connects, so several hosts may share a destination as long as they
// are named apart: a bastion host is reached at one address, and each target
// behind it is its own host. This is only the test for an accidental repeat, such
// as adding or importing the same entry twice.
func sameHost(a Host, b Host) bool {
	return sameEndpoint(a, b) && strings.EqualFold(strings.TrimSpace(a.Label), strings.TrimSpace(b.Label))
}

// sameHostGroup reports whether two hosts are filed under one group. A host may
// repeat a name and a destination in another group: the user keeps the same
// server in two places on purpose, and the rows are told apart by the group they
// sit in. A repeat inside one group is still the accidental duplicate the form
// refuses.
func sameHostGroup(a Host, b Host) bool {
	return sameHostGroupPath(a, b.Group)
}

// sameHostGroupPath reports whether host is filed under group, as sameHostGroup
// compares two hosts.
func sameHostGroupPath(host Host, group string) bool {
	return normalizeHostGroupPath(host.Group) == normalizeHostGroupPath(group)
}

// hostGroupTaken reports whether hosts already hold this destination under this
// name in group, other than by the host itself. Moving a host there would make
// the accidental duplicate the form refuses, and the fold that reconciles hosts
// saved on two devices would drop one of the two on the next start.
//
// It reads the fold's own identity (mergeKeyOf, with the group swapped for the
// one the host would land in) so the guard and the fold can never disagree about
// which rows are the same host.
func hostGroupTaken(hosts []Host, host Host, group string) bool {
	want := mergeKeyInGroup(host, group)
	for _, other := range hosts {
		if other.ID != host.ID && mergeKeyOf(other) == want {
			return true
		}
	}
	return false
}

// mergeKeyInGroup is mergeKeyOf(host) with the group replaced: the identity the
// fold would use for host once it is filed under group.
func mergeKeyInGroup(host Host, group string) mergeKey {
	host.Group = group
	return mergeKeyOf(host)
}

// groupMoveRepeat reports the first moving host the fold would drop once the
// moving hosts (given by their indexes in hosts) are all filed under group: one
// that group already holds under the same identity, or one that repeats another
// host moving with it. Hosts already in group change nothing and are left out of
// moving by the caller.
//
// It keys hosts by mergeKeyOf, the fold's own identity, so the check is one
// linear pass instead of a scan per host and a pairwise pass over the selection,
// and it cannot drift from the fold as that key gains fields.
func groupMoveRepeat(hosts []Host, moving []int, group string) (Host, bool) {
	movingSet := make(map[uint32]bool, len(moving))
	for _, index := range moving {
		movingSet[hosts[index].ID] = true
	}
	seen := make(map[mergeKey]Host, len(hosts))
	for _, host := range hosts {
		key := mergeKeyOf(host)
		if movingSet[host.ID] {
			key = mergeKeyInGroup(host, group)
		}
		if other, ok := seen[key]; ok && other.ID != host.ID {
			if movingSet[host.ID] {
				return host, true
			}
			if movingSet[other.ID] {
				return other, true
			}
		}
		seen[key] = host
	}
	return Host{}, false
}

// hostIndexByEndpoint is where the list has a host that is the same destination
// as host, or -1. The SSH config sync uses it to tell a block that only names a
// server already saved from a host of its own. A session imported from another
// client is identified by its name as well (see sameHost), because one bastion
// address can hold several saved sessions.
func (state *State) hostIndexByEndpoint(host Host) int {
	for index, saved := range state.hosts {
		if sameEndpoint(saved, host) {
			return index
		}
	}
	return -1
}

// hostIndexSame is where the list has the same host as host (see sameHost), filed
// under the group host is, or -1.
func (state *State) hostIndexSame(host Host) int {
	for index, saved := range state.hosts {
		if sameHost(saved, host) && sameHostGroup(saved, host) {
			return index
		}
	}
	return -1
}

// hostIndexSameName is where the list already holds host's name at its
// destination, whatever group that host is filed in, or -1. An import asks this
// rather than hostIndexSame: a session the user already saved is not imported
// again just because the file files it under another group.
func (state *State) hostIndexSameName(host Host) int {
	for index, saved := range state.hosts {
		if sameHost(saved, host) {
			return index
		}
	}
	return -1
}

// endpointShared reports whether a host of the list other than those with the
// given IDs connects to the destination of host.
func (state *State) endpointShared(host Host, except ...uint32) bool {
	for _, other := range state.hosts {
		if !slices.Contains(except, other.ID) && sameEndpoint(other, host) {
			return true
		}
	}
	return false
}

// sayStreamOpened writes the one line a Telnet or serial tab starts with: that
// Telnet is not encrypted, or which port was opened at what line.
func (state *State) sayStreamOpened(session *Session) {
	m := state.messages.Tools
	switch session.host.Protocol {
	case protocolTelnet:
		session.term.say(sgrWarn, m.TelnetPlaintext)
	case protocolVNC, protocolSPICE:
		protected := session.host.tunneled() || session.desktopTunnel
		if source, ok := session.conn.(desktopSource); ok && source.Desktop() != nil {
			protected = protected || source.Desktop().Info().Encrypted
		}
		if !protected {
			if session.host.Protocol == protocolSPICE {
				session.term.say(sgrWarn, state.messages.Desktop.SPICEPlaintext)
			} else {
				session.term.say(sgrWarn, state.messages.Desktop.VNCPlaintext)
			}
		}
	case protocolSerial:
		session.term.say(sgrMuted, fmt.Sprintf(m.SerialOpenedFmt, session.host.Address, lineText(session.host.Line)))
	}
}
