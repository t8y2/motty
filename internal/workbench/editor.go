package workbench

import (
	"context"
	"errors"
	"fmt"
	"motty/internal/adb"
	"motty/internal/desktop"
	"motty/internal/desktop/rdp"
	"motty/internal/ftpclient"
	"strconv"
	"strings"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/charset"
	"motty/internal/i18n"
	"motty/internal/otp"
	"motty/internal/serial"
	"motty/internal/sshconfig"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// hostEditor holds the New Host dialog state: one text editor per field.
// Keyboard focus belongs to the runtime; the dialog never tracks it.
type hostEditor struct {
	expect expectDraft
	// sshDefaults are the Connection settings' defaults for the new SSH host
	// being added: in the form while it is on SSH, out of it on another
	// protocol. Nil when the form edits or copies a saved host.
	sshDefaults *newSSHHostDefaults
	// sshOverrides are the defaulted options the user changed on this form.
	sshOverrides sshOverrides
	// A new SSH host starts with the port from Connection settings.
	// Loading an existing or copied host clears this override.
	newSSHPort int
	// The fallback for the current draft when saving or testing a new SSH host.
	defaultSSHUsername string
	promptUsername     bool

	label   text.Editor
	address text.Editor
	user    text.Editor
	notes   text.Editor
	// password is the value shown in this dialog: what was typed, or the saved one
	// read back from the vault. It is never copied into Host; a successful submit
	// stores it separately.
	password      text.Editor
	passwordBlink components.CaretBlink
	// passwordScroll keeps the caret of a password wider than its field in view.
	passwordScroll base.InputScroll
	// passphrase unlocks the private key the host is pinned to; it is kept in
	// the vault under the key, never in the host.
	passphrase text.Editor
	// passphraseFor is the key whose saved passphrase the form last looked up.
	passphraseFor string
	// passwordSaved says the password field was filled from the vault when the
	// dialog opened, so that emptying it means taking the password away.
	passwordSaved bool
	// loginPassword answers the password prompt of the host's login command
	// (su, enable). Like password it is read back from the vault when the dialog
	// opens, and loginPasswordSaved lets an emptied field take it away.
	loginPassword      text.Editor
	loginPasswordSaved bool
	// keyLostError is the dialog error a failed save put up because the vault's key
	// is gone. The recovery button shows only while that error is still the one
	// on screen, so a later, unrelated error does not keep offering it.
	keyLostError string
	group        text.Editor
	groupPicker  hostGroupPicker
	tags         text.Editor
	tagPicker    hostTagPicker
	// encoding is the remote charset the host's shells or FTP file names use:
	// empty is UTF-8.
	encoding      string
	containerTool string
	icon          hostIcon
	color         text.Editor
	form          hostFormScroll
	// system is the system the host was last detected to run, whose badge the
	// automatic icon shows.
	system sshconn.RemoteSystem
	// iconChosen says the user picked an icon, or the host being edited already
	// has one, so a protocol switch must not replace it with that protocol's
	// default.
	iconChosen bool
	// port is the current protocol's port or the line settings of a serial host.
	port text.Editor
	// portDrafts remembers SSH and VNC values while this form is open.
	portDrafts map[hostProtocol]string
	// etPort is etserver's port of an Eternal Terminal host, beside the SSH
	// port the bootstrap uses.
	etPort text.Editor

	// algoMode is the SSH algorithm choice; algorithms holds the custom list.
	algoMode     algoMode
	auth         hostAuth
	identity     string
	sshOptions   *sshconfig.ConnectionOptions
	authOpen     bool
	identityOpen bool
	// identitiesOnly is the automatic-authentication switch that offers the
	// ssh-agent only keys matching the configured identities.
	identitiesOnly bool
	// credential is the saved password the host takes its password from, and
	// credentialOpen its list being open.
	credential     string
	credentialOpen bool
	// credentialAnchor is where the password field was painted, which the list
	// of shared passwords opens under.
	credentialAnchor gfx.Rect
	transfer         transferMode
	algorithms       text.Editor
	// loginCommand is the line typed into the host's shells after login.
	loginCommand text.Editor
	// loginPrompt is the prompt pattern the login command waits for.
	loginPrompt text.Editor
	setEnv      text.Editor
	// idleKeepAlive is the Advanced section's inactivity probe: the chosen
	// interval, its custom value and unit, and what the probe sends.
	idleKeepAlive   idleKeepAlivePreset
	idleInterval    text.Editor
	idleUnit        idleIntervalUnit
	idleInput       idleInputMode
	idleInputChosen bool
	idleInputCustom text.Editor
	// The three lists the probe's selects open, and the interval field.
	idleKeepAliveOpen, idleUnitOpen, idleInputOpen bool
	remoteLogPaths                                 []remoteLogPath
	// forwardX11 is the host's "Forward X11" switch.
	forwardX11 bool
	// agentForward is the host's "Forward ssh-agent" switch.
	agentForward bool
	shareTabs    bool
	// interactiveOnly is the host's "Interactive session only" switch: it keeps
	// the connection to the pty and shell a gateway permits.
	interactiveOnly bool
	interactiveSFTP bool
	// deviceConsole is the host's "Network device CLI" switch. It implies the
	// interactive session only, whose switch then shows checked and inert.
	deviceConsole bool
	// agentAccess is the "Allow MCP agents to connect to this host" switch. It is not
	// part of the host: it is kept for this computer (see savedState.AgentHosts).
	agentAccess        bool
	agentAccessChanged bool
	// noHistory is the host's "Don't record commands" switch.
	noHistory bool
	// noShellIntegration keeps the integration script out of this host's shell.
	noShellIntegration bool
	// sixelMode overrides the global Sixel compatibility mode for this host.
	sixelMode hostSixelMode
	// autoRecord is the host's "Auto-start recording" switch.
	autoRecord         bool
	skipGlobalLogin    bool
	loginFailurePolicy loginFailurePolicy
	// loginSnippet is the record ID of the snippet loaded at login.
	loginSnippet string
	// proxy is nil to inherit the global proxy, ProxyNone to force a direct
	// connection, or a dedicated proxy. proxyProfile names a saved proxy profile
	// instead, with proxyBypass as this host's own direct list. proxyPassword is
	// staged until the outer host form is saved.
	proxy         *outboundProxy
	proxyProfile  string
	proxyBypass   string
	proxyPassword string
	// otp is a new one-time code secret to save with the host. A saved one is
	// never shown again; otpSaved only says there is one.
	otp                 text.Editor
	otpSaved, otpRemove bool
	otpOpen, appendTOTP bool
	// advancedOpen is the SSH form's Advanced section being open: the algorithm
	// choice and the session switches. It opens by itself
	// for a host that sets any of them and for a value that fails validation.
	advancedOpen            bool
	detailsOpen             bool
	startFoldersOpen        bool
	localStart, remoteStart text.Editor
	// sharedFolder is an RDP host's local directory shared as a drive.
	sharedFolder                  text.Editor
	availableDrives, sharedDrives driveLetters
	// alternateShell is an RDP host's startup program instead of the default
	// desktop shell; bastion hosts carry one-time SSO credentials in it.
	alternateShell text.Editor

	wslDistro                                 string
	wslUseUser, wslNoGUI                      bool
	wslUser, startupDirectory, startupCommand text.Editor
	// localShell is the shell choice of a local shell host, or empty for the
	// settings' default local shell. startupDirectory and startupCommand are
	// shared with WSL hosts: one startup folder and one command after start.
	localShell string

	protocol hostProtocol
	// terminal is an SSH host's terminal transport: SSH itself or mosh.
	terminal hostTerminal
	// connection is the form's connection-type choice (SSH, Mosh, Telnet, ...).
	connection hostConnectionType
	// choosingType shows the connection-type chooser page before the form on
	// narrow windows where the split sidebar cannot sit beside the form.
	choosingType bool
	typeSearch   ui.Field
	pendingFocus gfx.ID
	flow         serial.Flow
	deleteKeys   term.DeleteKeys
	enterCRLF    bool
	receiveCRLF  bool
	// viaSSH, clipboard, readOnly, showLocalPointer and chromeless are the
	// switches of a VNC or RDP host; readOnly and showLocalPointer are VNC's own;
	// console, noAudio, microphone, allMonitors, autoFullscreen and the security
	// switches are RDP's own: the server's console (administrative) session,
	// muting remote sound, forwarding the local microphone, covering every
	// monitor when fullscreen, starting fullscreen when the desktop opens,
	// Standard RDP Security, TLS without NLA, raw NTLM tokens for a server that
	// mishandles SPNEGO, and the legacy TLS suites an old server needs.
	reconnectOnResize                                                                                                                                           bool
	fullscreenMonitor                                                                                                                                           string
	autoFullscreen                                                                                                                                              bool
	viaSSH, clipboard, readOnly, showLocalPointer, console, noAudio, microphone, allMonitors, standardSecurity, tlsOnly, legacyTLS, rawNTLM, noH264, chromeless bool
	// spiceTLS is a SPICE host's switch to connect to the server's TLS port.
	spiceTLS bool
	// standardFallback accepts Standard RDP Security from a server that offers
	// no TLS; the connection page's action turns it on
	// (State.retryWithStandardSecurity). Standard security alone and TLS only
	// make it moot, so it is not saved with either.
	standardFallback bool

	vncAuthOnly bool
	// colorDepth, desktopEncoding and effects are a desktop host's quality
	// choices: the bits per pixel (zero is 32), the VNC encoding listed first,
	// and the visual effects an RDP server may render.
	colorDepth      int
	desktopEncoding desktop.Encoding
	effects         desktop.Effects
	// resolution is the remote resolution choice of an RDP host, and
	// resolutionCustom the size typed when the choice is a custom one.
	resolution       desktopSize
	resolutionCustom text.Editor
	// desktopScale is the remote interface scale choice of an RDP host.
	desktopScale desktopScale
	// ports are the serial ports found when the picker was last opened.
	ports []serial.Port
	// adbDevices is the last explicit adb discovery result. Discovery is
	// cancelled when this dialog is reset or loaded for another host.
	adbDevices        []adb.Device
	adbMDNSServices   []adb.MDNSService
	adbScanning       bool
	adbScanCancel     context.CancelFunc
	adbScanGeneration uint64
	// Wireless ADB pairing state in the host dialog.
	adbPairOpen       bool
	adbPairAddress    text.Editor
	adbPairCode       text.Editor
	adbPairing        bool
	adbPairCancel     context.CancelFunc
	adbPairGeneration uint64
	adbPairStatus     string
	adbPairError      string
	adbPairedHost     string
	// adbPairKnownDevices holds device and connect-service endpoints visible
	// when the current wireless pair finished, so refresh discovery cannot
	// select an old target that only shares the paired host.
	adbPairKnownDevices map[string]struct{}
	// autoMirror opens scrcpy when this ADB host connects.
	autoMirror bool
	ftpMode    ftpclient.TLSMode
}

type hostField uint8

const (
	fieldLabel hostField = iota
	fieldAddress
	fieldUser
	fieldPassword
	fieldGroup
	fieldPort
	fieldETPort
	fieldTags
	fieldColor
	fieldAlgorithms
	fieldOTP
	fieldLoginPassword
	fieldPassphrase
	fieldLoginCommand
	fieldLoginPrompt
	fieldIdleInterval
	fieldIdleInputCustom
	fieldResolution
	fieldNotes
	fieldCount
)

// field returns the editor backing one form field.
func (editor *hostEditor) field(field hostField) *text.Editor {
	switch field {
	case fieldLabel:
		return &editor.label
	case fieldAddress:
		return &editor.address
	case fieldUser:
		return &editor.user
	case fieldPassword:
		return &editor.password
	case fieldGroup:
		return &editor.group
	case fieldTags:
		return &editor.tags
	case fieldColor:
		return &editor.color
	case fieldAlgorithms:
		return &editor.algorithms
	case fieldOTP:
		return &editor.otp
	case fieldLoginPassword:
		return &editor.loginPassword
	case fieldPassphrase:
		return &editor.passphrase
	case fieldLoginCommand:
		return &editor.loginCommand
	case fieldLoginPrompt:
		return &editor.loginPrompt
	case fieldIdleInterval:
		return &editor.idleInterval
	case fieldResolution:
		return &editor.resolutionCustom
	case fieldIdleInputCustom:
		return &editor.idleInputCustom
	case fieldNotes:
		return &editor.notes
	case fieldETPort:
		return &editor.etPort
	default:
		return &editor.port
	}
}

// value is a field's text without surrounding blanks; pasted addresses often
// carry them.
func (editor *hostEditor) value(field hostField) string {
	raw := editor.field(field).String()
	switch field {
	case fieldLoginCommand:
		return normalizeLoginCommand(raw)
	case fieldNotes:
		return normalizeHostNotes(raw)
	default:
		return strings.TrimSpace(raw)
	}
}

// moshTerminal reports whether the form describes a mosh session, whose
// settings are narrower than an SSH session's.
func (editor *hostEditor) moshTerminal() bool {
	return editor.protocol == protocolSSH && editor.terminal == terminalMosh
}

// etTerminal reports whether the form describes an Eternal Terminal session.
func (editor *hostEditor) etTerminal() bool {
	return editor.protocol == protocolSSH && editor.terminal == terminalET
}

// bootTerminal reports whether the form describes a terminal carried by a
// transport started over SSH: its session has no SSH server, no X11 or agent
// forwarding and no SSH pty to configure.
func (editor *hostEditor) bootTerminal() bool { return editor.moshTerminal() || editor.etTerminal() }

// etPortNumber returns the etserver port the form describes and whether it is
// valid. An empty field means the default.
func (editor *hostEditor) etPortNumber() (uint16, bool) {
	value := editor.value(fieldETPort)
	if value == "" {
		return defaultETPort, true
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return uint16(port), true
}

// portNumber returns the port the form describes and whether it is valid. An empty
// field means the default.
func (editor *hostEditor) portNumber() (uint16, bool) {
	value := editor.value(fieldPort)
	if value == "" {
		return editor.protocolPort(editor.protocol), true
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return uint16(port), true
}

// validate returns the first user-visible error, or empty when the form is
// submittable. A host is a duplicate only when it is the same destination under
// the same name in the same group (see sameHost and sameHostGroup): the same
// machine under another account, or reached through a bastion under another name,
// is a different host, and so is the same server filed in a second group.
func (editor *hostEditor) validate(hosts []Host, ignoreID uint32, messages i18n.Messages) string {
	if editor.protocol == protocolLocal {
		if !validEndpoint(protocolLocal, strings.TrimSpace(editor.localShell)) {
			return messages.LocalShell.ErrShell
		}
		if !validLocalHostDirectory(strings.TrimSpace(editor.startupDirectory.String())) {
			editor.advancedOpen = true
			return messages.LocalShell.ErrDirectory
		}
		if !validSingleLineCommand(editor.startupCommand.String()) {
			editor.advancedOpen = true
			return messages.SettingsLocalStartupInvalid
		}
	}
	if editor.protocol != protocolWSL && editor.protocol != protocolLocal && (editor.value(fieldAddress) == "" || editor.protocol == protocolWeb && strings.TrimSpace(editor.value(fieldAddress)) == "") {
		if editor.protocol == protocolSerial {
			return messages.ErrDeviceRequired
		}
		if editor.protocol == protocolADB {
			return messages.Tools.ADBInvalid
		}
		return messages.ErrAddressRequired
	}
	if editor.protocol == protocolWSL {
		if !validEndpoint(protocolWSL, editor.wslDistro) {
			return messages.WSL.ErrDistribution
		}
		user := strings.TrimSpace(editor.wslUser.String())
		if editor.wslUseUser && (user == "" || !validWSLUser(user)) {
			return messages.WSL.ErrUser
		}
		if !validWSLDirectory(editor.startupDirectory.String()) {
			editor.advancedOpen = true
			return messages.WSL.ErrDirectory
		}
		if !validSingleLineCommand(editor.startupCommand.String()) {
			editor.advancedOpen = true
			return messages.SettingsLocalStartupInvalid
		}
	} else if editor.protocol == protocolADB {
		if !validEndpoint(protocolADB, editor.value(fieldAddress)) {
			return messages.Tools.ADBInvalid
		}
	} else if editor.protocol == protocolWeb {
		if !validEndpoint(protocolWeb, strings.TrimSpace(editor.value(fieldAddress))) {
			return messages.ErrWebURLInvalid
		}
	} else if editor.protocol == protocolSerial {
		if !validEndpoint(protocolSerial, editor.value(fieldAddress)) {
			return messages.Tools.ErrSerialDevice
		}
		if _, err := serial.ParseLine(editor.value(fieldPort), editor.flow); err != nil {
			return messages.Tools.ErrSerialLine
		}
	} else if editor.protocol == protocolLocal {
		// A local shell host has no network port.
	} else if _, ok := editor.portNumber(); !ok {
		return messages.ErrPortInvalid
	}
	if editor.protocol == protocolRDP && editor.value(fieldUser) == "" {
		return messages.Desktop.ErrRDPUser
	}
	if editor.protocol == protocolRDP {
		if _, ok := editor.resolutionSize(); !ok {
			return messages.Desktop.ErrResolution
		}
		if !rdp.ValidAlternateShell(strings.TrimSpace(editor.alternateShell.String())) {
			return messages.Desktop.ErrAlternateShell
		}
	}
	if editor.protocol.supportsPasswordTOTP() && editor.value(fieldOTP) != "" {
		if _, err := otp.Parse(editor.value(fieldOTP)); err != nil {
			editor.otpOpen = true
			return messages.Tools.ErrOTPInvalid
		}
	}
	if editor.protocol.usesSSH() && editor.algoMode == algoCustom {
		list := editor.value(fieldAlgorithms)
		if list == "" {
			editor.advancedOpen = true
			return messages.Tools.ErrAlgoRequired
		}
		if _, err := sshconn.ParseAlgorithms(list); err != nil {
			editor.advancedOpen = true
			var unknown *sshconn.UnknownAlgorithmError
			if errors.As(err, &unknown) {
				return fmt.Sprintf(messages.Tools.ErrAlgoUnknownFmt, unknown.Name)
			}
			return messages.Tools.ErrAlgoRequired
		}
	}
	if editor.protocol == protocolSSH && !editor.bootTerminal() {
		if _, ok := parseHostSetEnv(editor.setEnv.String()); !ok {
			editor.advancedOpen = true
			return messages.Tools.ErrSetEnv
		}
	}
	if editor.protocol == protocolSSH && !validLoginCommand(editor.value(fieldLoginCommand)) {
		editor.advancedOpen = true
		return messages.Tools.ErrLoginCommand
	}
	if editor.loginPromptShown() && !validLoginPrompt(editor.value(fieldLoginPrompt)) {
		editor.advancedOpen = true
		return messages.Tools.ErrLoginPrompt
	}
	if editor.moshTerminal() && editor.encoding != "" && editor.encoding != charset.UTF8 {
		return messages.Tools.ErrMoshEncoding
	}
	if editor.moshTerminal() && (editor.forwardX11 || editor.agentForward) {
		editor.advancedOpen = true
		return messages.Tools.ErrMoshForwarding
	}
	if editor.moshTerminal() && (editor.interactiveOnly || editor.deviceConsole) {
		editor.advancedOpen = true
		return messages.Tools.ErrMoshInteractive
	}
	if editor.etTerminal() {
		if _, ok := editor.etPortNumber(); !ok {
			return messages.Tools.ErrETPort
		}
		if editor.forwardX11 || editor.agentForward {
			editor.advancedOpen = true
			return messages.Tools.ErrETForwarding
		}
		if editor.interactiveOnly || editor.deviceConsole {
			editor.advancedOpen = true
			return messages.Tools.ErrETInteractive
		}
	}
	if idleKeepAliveProtocol(editor.protocol) {
		if _, ok := editor.idleKeepAliveDuration(); !ok {
			editor.advancedOpen = true
			return messages.Tools.ErrIdleKeepAliveInterval
		} else if editor.idleInputValue() == idleInputCustom {
			// The payload is saved whether or not the probe is on, so it is
			// validated the same way: text the next load would drop must not be
			// saved just because the interval is off.
			if _, err := parseIdleEscapes(editor.value(fieldIdleInputCustom)); err != nil {
				editor.advancedOpen = true
				return messages.Tools.ErrIdleKeepAliveInput
			}
		}
	}
	if _, ok := parseHostTags(editor.value(fieldTags)); !ok {
		return messages.ErrHostTagsInvalid
	}
	if _, ok := normalizeHostColor(editor.value(fieldColor)); !ok {
		return messages.ErrHostColorInvalid
	}
	if !validHostNotes(editor.value(fieldNotes)) {
		return messages.ErrHostNotesInvalid
	}
	candidate := editor.host(0)
	for _, host := range hosts {
		if host.ID != ignoreID && sameHost(host, candidate) && sameHostGroup(host, candidate) {
			return messages.ErrAddressTaken
		}
	}
	return ""
}

// serialPorts lists the machine's serial ports, for the serial host form and the
// picker that reloads them when it opens. A test replaces it.
var serialPorts = serial.Ports

func (editor *hostEditor) cancelADBScan() {
	editor.adbScanGeneration++
	if editor.adbScanCancel != nil {
		editor.adbScanCancel()
	}
	editor.adbScanCancel = nil
	editor.adbScanning = false
	editor.adbDevices = nil
	editor.adbMDNSServices = nil
	editor.cancelADBPair()
	editor.adbPairOpen = false
	editor.adbPairAddress = text.Editor{}
	editor.adbPairCode = text.Editor{}
}

func (editor *hostEditor) cancelADBPair() {
	editor.adbPairGeneration++
	if editor.adbPairCancel != nil {
		editor.adbPairCancel()
	}
	editor.adbPairCancel = nil
	editor.adbPairing = false
	editor.adbPairStatus = ""
	editor.adbPairError = ""
	editor.adbPairedHost = ""
	editor.adbPairKnownDevices = nil
}

func (editor *hostEditor) supportsPasswordTOTP() bool {
	return editor.protocol == protocolRDP || editor.protocol.usesSSH() && editor.auth.usesPassword()
}

func (editor *hostEditor) load(host Host) {
	editor.expect = expectDraft{}
	editor.sshDefaults, editor.sshOverrides = nil, sshOverrides{}
	editor.newSSHPort = 0
	editor.defaultSSHUsername = ""
	editor.cancelADBScan()
	editor.agentAccessChanged = false
	editor.choosingType = false
	editor.typeSearch.SetText("")
	editor.pendingFocus = gfx.ID{}
	editor.form = hostFormScroll{}
	editor.notes = text.Editor{}
	editor.notes.Insert(host.Notes)
	editor.detailsOpen = host.Notes != "" || host.Color != "" || host.Icon != hostIconAuto
	editor.color = text.Editor{}
	editor.color.Insert(host.Color)
	editor.label = text.Editor{}
	editor.address = text.Editor{}
	editor.user = text.Editor{}
	editor.password, editor.passphrase, editor.passphraseFor, editor.passwordSaved = text.Editor{}, text.Editor{}, "", false
	editor.passwordBlink.Rest()
	editor.passwordScroll = base.InputScroll{}
	editor.keyLostError = ""
	editor.group = text.Editor{}
	editor.tags = text.Editor{}
	editor.tagPicker = hostTagPicker{}
	editor.groupPicker = hostGroupPicker{}
	editor.encoding = host.Encoding
	editor.containerTool = host.ContainerTool
	editor.icon = hostIconAuto
	editor.port = text.Editor{}
	editor.portDrafts = nil
	editor.etPort = text.Editor{}
	editor.algorithms = text.Editor{}
	editor.loginCommand = text.Editor{}
	editor.loginCommand.Insert(host.LoginCommand)
	editor.loginPrompt = text.Editor{}
	editor.loginPrompt.Insert(host.LoginPrompt)
	editor.setEnv = text.Editor{}
	editor.setEnv.Insert(host.SetEnv)
	editor.promptUsername = host.PromptUsername
	editor.skipGlobalLogin = host.SkipGlobalLogin
	editor.loginFailurePolicy = host.LoginCommandPolicy
	editor.loginSnippet = host.LoginSnippet
	editor.loadIdleKeepAlive(host)
	editor.remoteLogPaths = host.RemoteLogPaths
	editor.otp, editor.otpSaved, editor.otpRemove, editor.otpOpen = text.Editor{}, false, false, false
	editor.appendTOTP = host.supportsPasswordTOTP() && host.AppendTOTP
	editor.loginPassword, editor.loginPasswordSaved = text.Editor{}, false
	editor.algoMode = host.algoMode()
	editor.auth, editor.identity, editor.credential = host.Auth, host.Identity, host.Credential
	editor.sshOptions = host.SSHOptions.Clone()
	editor.identitiesOnly = host.IdentitiesOnly
	editor.authOpen, editor.identityOpen, editor.credentialOpen = false, false, false
	editor.ftpMode = host.FTPMode
	editor.autoMirror = host.Protocol == protocolADB && host.AutoMirror
	editor.forwardX11 = host.ForwardX11
	editor.agentForward = host.AgentForward
	editor.shareTabs = host.ShareTabs
	editor.interactiveOnly = host.InteractiveOnly
	editor.interactiveSFTP = host.InteractiveSFTP
	editor.deviceConsole = host.DeviceConsole
	editor.noHistory = host.NoHistory
	editor.noShellIntegration = host.NoShellIntegration
	editor.sixelMode = host.SixelMode
	editor.autoRecord = host.AutoRecord
	editor.proxy, editor.proxyProfile, editor.proxyBypass = cloneOutboundProxy(host.Proxy), host.ProxyProfile, host.ProxyBypass
	editor.proxyPassword = ""
	editor.transfer = host.Transfer
	editor.startFoldersOpen = false
	editor.localStart, editor.remoteStart = text.Editor{}, text.Editor{}
	editor.localStart.Insert(host.SFTPLocalStart)
	editor.sharedFolder = text.Editor{}
	editor.availableDrives, editor.sharedDrives = 0, 0
	if host.Protocol == protocolRDP {
		editor.sharedFolder.Insert(host.SharedFolder)
		editor.availableDrives, editor.sharedDrives = localDriveLetters(), host.SharedDrives
	}
	editor.alternateShell = text.Editor{}
	if host.Protocol == protocolRDP {
		editor.alternateShell.Insert(host.AlternateShell)
	}
	editor.remoteStart.Insert(host.SFTPRemoteStart)
	editor.advancedOpen = host.Protocol.usesSSH() && (host.Algo != nil || host.ForwardX11 || host.AgentForward || host.ShareTabs || host.interactiveOnly() || host.NoHistory || host.NoShellIntegration || host.SixelMode != hostSixelDefault || host.AutoRecord || host.IdentitiesOnly || host.SkipGlobalLogin || host.LoginCommand != "" || host.LoginSnippet != "" || host.LoginPrompt != "" || host.SetEnv != "" || host.LoginCommandPolicy != loginFailureStop)
	if host.Protocol.usesSSH() && (host.ContainerTool != "" || host.isSSH() && host.Transfer != transferAuto || host.SFTPLocalStart != "" || host.SFTPRemoteStart != "" || host.Encoding != "" || host.Proxy != nil || host.ProxyBypass != "" || host.ProxyProfile != "" || host.loginSteps.key() != "") {
		editor.advancedOpen = true
	}
	if idleKeepAliveProtocol(host.Protocol) && (host.IdleKeepAlive > 0 || host.IdleInput != idleInputProtocolDefault) {
		editor.advancedOpen = true
	}
	if host.Algo != nil {
		editor.algorithms.Insert(host.Algo.list)
	}
	editor.label.Insert(host.Label)
	editor.loadWSL(host)
	editor.loadLocalHost(host)
	if !host.isWSL() && !host.isLocalShell() {
		editor.address.Insert(host.Address)
		editor.user.Insert(host.User)
	}
	editor.group.Insert(host.Group)
	editor.tags.Insert(formatHostTags(host))
	editor.icon, editor.iconChosen, editor.system = host.Icon, true, host.System
	editor.protocol, editor.flow = host.Protocol, host.Line.Flow
	editor.deleteKeys = term.DeleteKeys{}
	if hostHasDeleteKeys(host.Protocol, host.Terminal) {
		editor.deleteKeys = host.DeleteKeys
	}
	editor.enterCRLF = host.EnterCRLF
	editor.receiveCRLF = host.ReceiveCRLF
	editor.terminal = host.Terminal
	editor.viaSSH, editor.clipboard, editor.chromeless = host.ViaSSH, host.Clipboard, host.Chromeless
	editor.readOnly = host.Protocol == protocolVNC && host.ReadOnly
	editor.showLocalPointer = host.Protocol == protocolVNC && host.ShowLocalPointer
	editor.reconnectOnResize = host.Protocol == protocolRDP && host.ReconnectOnResize
	editor.console = host.Protocol == protocolRDP && host.Console
	editor.noAudio = host.Protocol == protocolRDP && host.NoAudio
	editor.microphone = host.Protocol == protocolRDP && host.Microphone
	editor.allMonitors = host.Protocol == protocolRDP && host.AllMonitors
	editor.fullscreenMonitor = ""
	if host.Protocol == protocolRDP && !editor.allMonitors {
		editor.fullscreenMonitor = host.FullscreenMonitor
	}
	editor.autoFullscreen = host.Protocol == protocolRDP && host.AutoFullscreen
	editor.vncAuthOnly = host.Protocol == protocolVNC && host.VNCAuthOnly
	editor.tlsOnly = host.Protocol == protocolRDP && host.TLSOnly
	editor.spiceTLS = host.Protocol == protocolSPICE && host.SpiceTLS
	editor.standardSecurity = host.Protocol == protocolRDP && host.StandardSecurity && !editor.tlsOnly
	editor.standardFallback = host.Protocol == protocolRDP && host.StandardFallback
	editor.legacyTLS = host.Protocol == protocolRDP && host.LegacyTLS
	editor.rawNTLM = host.Protocol == protocolRDP && host.RawNTLM
	editor.noH264 = host.Protocol == protocolRDP && host.NoH264
	editor.colorDepth, editor.desktopEncoding, editor.effects = 0, desktop.EncodingAuto, desktop.DefaultEffects()
	editor.resolution, editor.resolutionCustom, editor.desktopScale = desktopSize{}, text.Editor{}, desktopScaleDefault
	switch host.Protocol {
	case protocolVNC:
		editor.colorDepth, editor.desktopEncoding = host.ColorDepth, host.PreferredEncoding
	case protocolRDP:
		editor.colorDepth, editor.desktopEncoding = host.ColorDepth, host.PreferredEncoding
		editor.effects, editor.desktopScale = host.desktopEffects(), host.DesktopScale
		if size, fixed := host.fixedDesktopSize(); fixed {
			editor.resolution = desktopSizeChoice(size)
			if editor.resolution == customDesktopSize {
				editor.resolutionCustom.Insert(size.String())
			}
		}
	}
	if host.Protocol == protocolSerial {
		editor.port.Insert(host.Line.String())
		editor.ports = serialPorts()
		return
	}
	if host.isWeb() || host.isLocalShell() {
		return
	}
	editor.port.Insert(strconv.Itoa(int(host.Port)))
	etPort := host.ETPort
	if etPort == 0 {
		etPort = defaultETPort
	}
	editor.etPort.Insert(strconv.Itoa(int(etPort)))
}

func (editor *hostEditor) loadWSL(host Host) {
	editor.wslDistro, editor.wslUseUser, editor.wslNoGUI = "", false, false
	editor.wslUser = text.Editor{}
	if !host.isWSL() {
		return
	}
	editor.wslDistro, editor.wslUseUser, editor.wslNoGUI = host.Address, host.User != "", host.WSLNoGUI
	editor.wslUser.Insert(host.User)
	editor.advancedOpen = host.WSLDirectory != "" || host.LoginCommand != "" || host.WSLNoGUI || host.NoHistory || host.AutoRecord
}

// loadLocalHost fills the shell, startup folder and startup command of a local
// shell host; a WSL host uses the same folder and command fields.
func (editor *hostEditor) loadLocalHost(host Host) {
	editor.localShell = ""
	editor.startupDirectory, editor.startupCommand = text.Editor{}, text.Editor{}
	switch {
	case host.isWSL():
		editor.startupDirectory.Insert(host.WSLDirectory)
		editor.startupCommand.Insert(host.LoginCommand)
	case host.isLocalShell():
		editor.localShell = host.Address
		editor.startupDirectory.Insert(host.LocalDirectory)
		editor.startupCommand.Insert(host.LoginCommand)
		editor.advancedOpen = host.LocalDirectory != "" || host.LoginCommand != "" || host.NoHistory || host.AutoRecord
	}
}

// host builds the host the form currently describes.
func (editor *hostEditor) host(id uint32) Host {
	username := editor.value(fieldUser)
	// Keep a fixed account the user entered earlier when toggling the
	// prompt, but never manufacture one from the new-host default.
	if username == "" && editor.protocol.usesSSH() && !editor.promptUsername {
		username = editor.defaultSSHUsername
	}
	tags, _ := parseHostTags(editor.value(fieldTags))
	color, _ := normalizeHostColor(editor.value(fieldColor))
	host := Host{
		Color:      color,
		ID:         id,
		Label:      editor.value(fieldLabel),
		Group:      editor.value(fieldGroup),
		Notes:      editor.value(fieldNotes),
		Icon:       editor.icon,
		Address:    editor.value(fieldAddress),
		User:       username,
		Protocol:   editor.protocol,
		Encoding:   editor.encoding,
		AppendTOTP: editor.supportsPasswordTOTP() && editor.appendTOTP,
	}
	if host.isWSL() {
		host.Address, host.User = editor.wslDistro, ""
		if editor.wslUseUser {
			host.User = strings.TrimSpace(editor.wslUser.String())
		}
		host.WSLDirectory, host.WSLNoGUI = editor.startupDirectory.String(), editor.wslNoGUI
		host.LoginCommand, host.NoHistory, host.AutoRecord = strings.TrimSpace(editor.startupCommand.String()), editor.noHistory, editor.autoRecord
	} else if editor.protocol == protocolLocal {
		host.Address, host.User = strings.TrimSpace(editor.localShell), ""
		host.LocalDirectory = strings.TrimSpace(editor.startupDirectory.String())
		host.LoginCommand, host.NoHistory, host.AutoRecord = strings.TrimSpace(editor.startupCommand.String()), editor.noHistory, editor.autoRecord
	} else if editor.protocol == protocolSerial {
		host.Line, _ = serial.ParseLine(editor.value(fieldPort), editor.flow)
	} else if editor.protocol == protocolWeb {
		host.Address = strings.TrimSpace(editor.value(fieldAddress))
	} else {
		host.Port, _ = editor.portNumber()
	}
	if editor.etTerminal() {
		host.ETPort, _ = editor.etPortNumber()
	}
	if hostHasDeleteKeys(editor.protocol, editor.terminal) {
		host.DeleteKeys = editor.deleteKeys
	}
	host.EnterCRLF = editor.protocol.hasEnterKeyChoice() && editor.enterCRLF
	host.ReceiveCRLF = editor.protocol == protocolSerial && editor.receiveCRLF
	if editor.protocol == protocolVNC || editor.protocol == protocolRDP || editor.protocol == protocolSPICE {
		host.ViaSSH, host.Clipboard, host.Chromeless = editor.viaSSH, editor.clipboard, editor.chromeless
	}
	if editor.protocol == protocolSPICE {
		host.SpiceTLS = editor.spiceTLS
	}
	if editor.protocol == protocolRDP {
		host.ReconnectOnResize = editor.reconnectOnResize
		host.Console = editor.console
		host.NoAudio = editor.noAudio
		host.Microphone = editor.microphone
		host.AllMonitors, host.FullscreenMonitor = editor.allMonitors, editor.fullscreenMonitor
		host.AutoFullscreen = editor.autoFullscreen
		host.SharedFolder = strings.TrimSpace(editor.sharedFolder.String())
		host.SharedDrives = editor.sharedDrives
		host.AlternateShell = strings.TrimSpace(editor.alternateShell.String())
		host.StandardSecurity = editor.standardSecurity
		// TLS only is a request not to fall back; standard security already
		// asks for that layer.
		host.StandardFallback = editor.standardFallback && !editor.tlsOnly && !editor.standardSecurity
		host.TLSOnly = editor.tlsOnly
		host.LegacyTLS = editor.legacyTLS
		host.RawNTLM = editor.rawNTLM
		host.NoH264 = editor.noH264
		host.ColorDepth, host.PreferredEncoding = rdpColorDepth(editor.colorDepth, editor.desktopEncoding)
		if size, ok := editor.resolutionSize(); ok {
			host.DesktopWidth, host.DesktopHeight = savedDesktopSize(size.width, size.height)
		}
		// A fixed resolution is at 100% whatever the choice; it is kept for
		// when the host follows its pane again.
		host.DesktopScale = editor.desktopScale
		if editor.effects != desktop.DefaultEffects() {
			effects := editor.effects
			host.Effects = &effects
		}
	}
	if editor.protocol == protocolVNC {
		host.ReadOnly = editor.readOnly
		host.ShowLocalPointer = editor.showLocalPointer
		host.ColorDepth = vncColorDepth(editor.colorDepth)
		if editor.desktopEncoding.ValidVNC() {
			host.PreferredEncoding = editor.desktopEncoding
		}
		host.VNCAuthOnly = editor.vncAuthOnly
	}
	if editor.protocol.usesSSH() {
		host.SSHOptions = editor.sshOptions.Clone()
		host.Auth, host.Identity = editor.auth, editor.identity
		host.IdentitiesOnly = editor.identitiesOnly
		if host.Auth != authPrivateKey {
			host.Identity = ""
		}
		host.PromptUsername = editor.promptUsername
		host.SFTPLocalStart, host.SFTPRemoteStart = editor.localStart.String(), editor.remoteStart.String()
		switch editor.algoMode {
		case algoCompatible:
			host.Algo = &hostAlgo{mode: algoCompatible}
		case algoCustom:
			host.Algo = &hostAlgo{mode: algoCustom, list: editor.value(fieldAlgorithms)}
		}
	}
	if editor.protocol == protocolSSH {
		host.SixelMode = editor.sixelMode
		host.Terminal = editor.terminal
		host.ForwardX11 = editor.forwardX11
		host.AgentForward = editor.agentForward
		host.ShareTabs = editor.shareTabs && !editor.bootTerminal()
		host.InteractiveOnly = editor.interactiveOnly
		host.InteractiveSFTP = editor.interactiveOnly && !editor.deviceConsole && editor.interactiveSFTP
		host.DeviceConsole = editor.deviceConsole
		host.NoHistory = editor.noHistory
		host.NoShellIntegration = editor.noShellIntegration
		host.AutoRecord = editor.autoRecord
		host.LoginCommand = editor.value(fieldLoginCommand)
		host.SkipGlobalLogin = editor.skipGlobalLogin
		host.LoginCommandPolicy = editor.loginFailurePolicy
		host.LoginSnippet = editor.loginSnippet
		host.LoginPrompt = ""
		if editor.loginPromptShown() {
			host.LoginPrompt = editor.value(fieldLoginPrompt)
		}
		if !editor.bootTerminal() {
			host.SetEnv = strings.Trim(strings.ReplaceAll(editor.setEnv.String(), "\r\n", "\n"), "\n")
		}
		host.RemoteLogPaths = editor.remoteLogPaths
		host.Transfer = editor.transfer
	}
	if editor.protocol == protocolSFTP {
		host.Encoding = ""
	}
	if editor.protocol == protocolADB {
		host.AutoMirror = editor.autoMirror
	}
	if editor.protocol != protocolSerial && editor.protocol != protocolADB && editor.protocol != protocolWeb && editor.protocol != protocolLocal && !host.isWSL() {
		host.Proxy = cloneOutboundProxy(editor.proxy)
		host.ProxyProfile, host.ProxyBypass = editor.proxyProfile, editor.proxyBypass
	}
	if editor.protocol == protocolFTP {
		host.FTPMode = editor.ftpMode
	}
	if host.isSSH() {
		host.ContainerTool = editor.containerTool
	}
	if idleKeepAliveProtocol(editor.protocol) {
		host.IdleKeepAlive, _ = editor.idleKeepAliveDuration()
		host.IdleInput = editor.idleInputModeForSave()
		if host.IdleInput == idleInputCustom {
			host.IdleInputCustom = editor.value(fieldIdleInputCustom)
		}
	}
	// A host takes an identity when it signs in with a password or a key: a password
	// identity shares its password, a key identity shares its key and login
	// name. A private-key host pinned to a raw key keeps no identity.
	switch {
	case editor.protocol == protocolTelnet, editor.protocol == protocolVNC, editor.protocol == protocolRDP, editor.protocol == protocolSPICE, editor.protocol == protocolFTP:
		host.Credential = editor.credential
	case editor.protocol.usesSSH() && (editor.auth.usesPassword() || editor.auth == authPrivateKey):
		host.Credential = editor.credential
	}
	host.normalizeEndpoint()
	if host.Label == "" {
		host.Label = autoHostLabel(host)
	}
	setHostTags(&host, tags)
	host.finish()
	return host
}

// reset clears every field back to defaults for a fresh dialog session.
func (editor *hostEditor) reset() {
	editor.expect = expectDraft{}
	editor.cancelADBScan()
	editor.choosingType = false
	editor.typeSearch.SetText("")
	editor.pendingFocus = gfx.ID{}
	editor.loadWSL(Host{})
	editor.loadLocalHost(Host{})
	editor.sshDefaults, editor.sshOverrides = nil, sshOverrides{}
	editor.defaultSSHUsername = ""
	editor.form = hostFormScroll{}
	editor.notes = text.Editor{}
	editor.color = text.Editor{}
	editor.label = text.Editor{}
	editor.address = text.Editor{}
	editor.user = text.Editor{}
	editor.password, editor.passphrase, editor.passphraseFor, editor.passwordSaved = text.Editor{}, text.Editor{}, "", false
	editor.passwordBlink.Rest()
	editor.passwordScroll = base.InputScroll{}
	editor.keyLostError = ""
	editor.group = text.Editor{}
	editor.tags = text.Editor{}
	editor.tagPicker = hostTagPicker{}
	editor.groupPicker = hostGroupPicker{}
	editor.encoding = ""
	editor.containerTool = ""
	editor.icon, editor.iconChosen, editor.system = hostIconAuto, false, sshconn.SystemUnknown
	editor.port = text.Editor{}
	editor.portDrafts = nil
	editor.algorithms = text.Editor{}
	editor.loginCommand = text.Editor{}
	editor.loginPrompt = text.Editor{}
	editor.setEnv = text.Editor{}
	editor.promptUsername = false
	editor.skipGlobalLogin = false
	editor.loginFailurePolicy = loginFailureStop
	editor.loginSnippet = ""
	editor.resetIdleKeepAlive()
	editor.remoteLogPaths = nil
	editor.otp, editor.otpSaved, editor.otpRemove, editor.otpOpen = text.Editor{}, false, false, false
	editor.appendTOTP = false
	editor.loginPassword, editor.loginPasswordSaved = text.Editor{}, false
	editor.algoMode, editor.auth, editor.identity, editor.credential = algoDefault, authAutomatic, "", ""
	editor.sshOptions = nil
	editor.identitiesOnly = false
	editor.authOpen, editor.identityOpen, editor.credentialOpen = false, false, false
	editor.ftpMode = ftpclient.TLSRequired
	editor.autoMirror = false
	editor.shareTabs = false
	editor.forwardX11, editor.agentForward, editor.noHistory, editor.autoRecord, editor.transfer = false, false, false, false, transferAuto
	editor.sixelMode = hostSixelDefault
	editor.interactiveOnly, editor.deviceConsole, editor.interactiveSFTP = false, false, false
	editor.agentAccess = false
	editor.agentAccessChanged = false
	editor.proxy, editor.proxyPassword = nil, ""
	editor.detailsOpen = false
	editor.advancedOpen = false
	editor.startFoldersOpen = false
	editor.sharedFolder = text.Editor{}
	editor.availableDrives, editor.sharedDrives = 0, 0
	editor.alternateShell = text.Editor{}
	editor.localStart, editor.remoteStart = text.Editor{}, text.Editor{}
	editor.port.Insert(editor.defaultPortText(protocolSSH))
	editor.etPort = text.Editor{}
	editor.etPort.Insert(strconv.Itoa(defaultETPort))
	editor.protocol, editor.terminal, editor.flow = protocolSSH, terminalSSH, serial.FlowNone
	editor.deleteKeys = term.DeleteKeys{}
	editor.enterCRLF = false
	editor.receiveCRLF = false
	editor.viaSSH, editor.readOnly, editor.showLocalPointer, editor.console, editor.noAudio, editor.microphone, editor.allMonitors, editor.chromeless = false, false, false, false, false, false, false, false
	// A remote desktop shares its clipboard until the user unchecks the box, as
	// the Windows remote desktop client's local clipboard redirect does. The
	// choice is only read for a VNC or RDP host, so a terminal form keeps it too.
	editor.clipboard = true
	editor.reconnectOnResize = false
	editor.autoFullscreen, editor.fullscreenMonitor = false, ""
	editor.standardSecurity, editor.tlsOnly, editor.legacyTLS, editor.rawNTLM, editor.noH264 = false, false, false, false, false
	editor.spiceTLS = false
	editor.standardFallback = false
	editor.colorDepth, editor.desktopEncoding, editor.effects = 0, desktop.EncodingAuto, desktop.DefaultEffects()
	editor.vncAuthOnly = false
}

// defaultPortText is what the port field holds for a protocol until the user
// types something: the standard port, or the line most serial devices start with.
func (editor *hostEditor) defaultPortText(protocol hostProtocol) string {
	if protocol == protocolSerial {
		return serial.Default.String()
	}
	if protocol == protocolADB || protocol == protocolWeb || protocol == protocolLocal {
		return ""
	}
	return strconv.Itoa(int(editor.protocolPort(protocol)))
}

func (editor *hostEditor) protocolPort(protocol hostProtocol) uint16 {
	if protocol == protocolSSH && editor.newSSHPort != 0 {
		return uint16(editor.newSSHPort)
	}
	return Host{Protocol: protocol, FTPMode: editor.ftpMode}.defaultPort()
}

// chooseBaud writes a rate the common-rate select chose into the line field,
// keeping the frame the line names. A line that does not parse keeps what
// follows its first word, so mistyping the rate does not cost the frame.
func (editor *hostEditor) chooseBaud(baud string) {
	rate, err := strconv.Atoi(baud)
	if err != nil {
		return
	}
	line := editor.value(fieldPort)
	if settings, err := serial.ParseLine(line, editor.flow); err == nil {
		settings.Baud = int32(rate)
		line = settings.String()
	} else if fields := strings.FieldsFunc(line, serialLineSeparator); len(fields) > 1 {
		line = baud + " " + strings.Join(fields[1:], " ")
	} else {
		line = baud
	}
	editor.port = text.Editor{}
	editor.port.Insert(line)
}

// setProtocol switches the form to another protocol. A serial form with no
// device yet offers the first port the machine has.
func (editor *hostEditor) setProtocol(protocol hostProtocol) {
	if protocol == editor.protocol {
		return
	}
	previous := editor.protocol
	editor.protocol = protocol
	editor.applyProtocol(previous)
}

// applyConnection maps the form's connection-type choice to the protocol and
// terminal transport the rest of the form reads. SSH-based connections share the same
// account, so switching between them keeps the credentials and custom port.
func (editor *hostEditor) applyConnection(previous hostConnectionType) {
	protocol := editor.connection.protocol()
	terminal := editor.connection.terminal()
	editor.protocol, editor.terminal = protocol, terminal
	if protocol != previous.protocol() && protocol.usesSSH() && previous.protocol().usesSSH() {
		editor.switchPort(previous.protocol())
	} else if protocol != previous.protocol() {
		editor.applyProtocol(previous.protocol())
		editor.terminal = terminal // applyProtocol resets it for a non-SSH protocol
	}
	if terminal == terminalMosh {
		// mosh-server needs a UTF-8 locale, and a mosh session carries no X11
		// or agent forwarding.
		editor.forwardX11, editor.agentForward = false, false
		editor.encoding = ""
	}
	if terminal == terminalET {
		// An Eternal Terminal session carries no X11 or agent forwarding.
		editor.forwardX11, editor.agentForward = false, false
	}
	if protocol == protocolSSH && terminal == terminalSSH && previous.protocol() == protocolSSH && previous.terminal() != terminalSSH {
		editor.restoreSSHForwardingDefaults()
	}
}

func (editor *hostEditor) switchPort(previous hostProtocol) {
	protocol := editor.protocol
	if previous == protocolSSH || previous == protocolVNC {
		if editor.portDrafts == nil {
			editor.portDrafts = make(map[hostProtocol]string)
		}
		editor.portDrafts[previous] = editor.port.String()
	}

	// Separate the SSH and VNC drafts even if another protocol was visited
	// between them. Until then, retain the usual port handling.
	opposite := protocolSSH
	if protocol == protocolSSH {
		opposite = protocolVNC
	}
	_, separatePorts := editor.portDrafts[opposite]
	separatePorts = separatePorts && (protocol == protocolSSH || protocol == protocolVNC)
	if separatePorts {
		port, remembered := editor.portDrafts[protocol]
		if !remembered {
			port = editor.defaultPortText(protocol)
		}
		editor.port = text.Editor{}
		editor.port.Insert(port)
		return
	}
	if value := editor.value(fieldPort); value != "" && value != editor.defaultPortText(previous) {
		return
	}
	editor.port = text.Editor{}
	editor.port.Insert(editor.defaultPortText(protocol))
}

// applyProtocol applies the protocol the page's choice already wrote. previous is
// the protocol the form was showing: what the port and device fields were filled
// from before the choice replaced it.
func (editor *hostEditor) applyProtocol(previous hostProtocol) {
	protocol := editor.protocol
	if previous == protocolADB && protocol != protocolADB {
		editor.cancelADBScan()
	}
	if protocol.filesOnly() || previous.filesOnly() {
		editor.agentAccess, editor.agentAccessChanged = false, false
	}
	// A password typed for one protocol's account is not another's.
	editor.password, editor.passphrase = text.Editor{}, text.Editor{}
	editor.passwordBlink.Rest()
	editor.passwordScroll = base.InputScroll{}
	editor.otp, editor.otpSaved, editor.otpRemove, editor.otpOpen = text.Editor{}, false, false, false
	editor.appendTOTP = false
	editor.switchPort(previous)
	if protocol == protocolRDP {
		editor.availableDrives = localDriveLetters()
	}
	if previous == protocolSerial {
		// The device the form offered means nothing to another protocol.
		for _, port := range editor.ports {
			if editor.value(fieldAddress) == port.Device {
				editor.address = text.Editor{}
				break
			}
		}
	}
	// Serial and Telnet keep their key choices between them. Switching to or
	// from SSH starts with the new protocol's defaults.
	if protocol == protocolSSH || previous == protocolSSH {
		editor.deleteKeys = term.DeleteKeys{}
	}
	editor.protocol = protocol
	if protocol != protocolSSH {
		editor.terminal = terminalSSH
	}
	if (protocol == protocolSSH) != (previous == protocolSSH) {
		editor.applySSHDefaults(protocol == protocolSSH)
	}
	if !editor.iconChosen {
		switch {
		case protocol == protocolSerial:
			editor.icon = hostIconSerial
		case protocol == protocolWeb:
			editor.icon = hostIconGlobe
		case editor.icon == hostIconSerial || editor.icon == hostIconGlobe:
			editor.icon = hostIconAuto
		}
	}
	editor.authOpen, editor.identityOpen, editor.credentialOpen = false, false, false
	editor.idleKeepAliveOpen, editor.idleUnitOpen, editor.idleInputOpen = false, false, false
	if protocol == protocolSerial {
		editor.ports = serialPorts()
		if editor.value(fieldAddress) == "" && len(editor.ports) > 0 {
			editor.address.Insert(editor.ports[0].Device)
		}
	}
}
