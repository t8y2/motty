package workbench

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"motty/internal/adb"
	"motty/internal/ftpclient"
	"motty/internal/i18n"
	"motty/internal/serial"
	"motty/internal/sshconn"
	"motty/internal/term"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The protocol part of the host dialog: which way the host is reached, and for
// a serial port the device, the line and the flow control.

// hostProtocolUiHits is the place of the controls this file paints.
var hostProtocolUiHits = tree.Feature("host-protocol-ui")

var (
	hitDialogViaSSH               = tree.ID(hostProtocolUiHits, "dialog-via-ssh")
	hitDialogClipboard            = tree.ID(hostProtocolUiHits, "dialog-clipboard")
	hitDialogReadOnly             = tree.ID(hostProtocolUiHits, "dialog-read-only")
	hitDialogShowLocalPointer     = tree.ID(hostProtocolUiHits, "dialog-show-local-pointer")
	hitDialogConsole              = tree.ID(hostProtocolUiHits, "dialog-console")
	hitDialogRemoteAudio          = tree.ID(hostProtocolUiHits, "dialog-remote-audio")
	hitDialogMicrophone           = tree.ID(hostProtocolUiHits, "dialog-microphone")
	hitDialogAllMonitors          = tree.ID(hostProtocolUiHits, "dialog-all-monitors")
	hitDialogFullscreenDisplay    = tree.ID(hostProtocolUiHits, "dialog-fullscreen-display")
	hitDialogAllMonitorsHelp      = tree.ID(hostProtocolUiHits, "dialog-all-monitors-help")
	hitDialogAutoFullscreen       = tree.ID(hostProtocolUiHits, "dialog-auto-fullscreen")
	hitDialogVNCAuthOnly          = tree.ID(hostProtocolUiHits, "dialog-vnc-auth-only")
	hitDialogStandardSecurity     = tree.ID(hostProtocolUiHits, "dialog-standard-security")
	hitDialogStandardSecurityHelp = tree.ID(hostProtocolUiHits, "dialog-standard-security-help")
	hitDialogSpiceTLS             = tree.ID(hostProtocolUiHits, "dialog-spice-tls")
	hitDialogTLSOnly              = tree.ID(hostProtocolUiHits, "dialog-tls-only")
	hitDialogStandardFallback     = tree.ID(hostProtocolUiHits, "dialog-standard-fallback")
	hitDialogTLSOnlyHelp          = tree.ID(hostProtocolUiHits, "dialog-tls-only-help")
	hitDialogLegacyTLS            = tree.ID(hostProtocolUiHits, "dialog-legacy-tls")
	hitDialogLegacyTLSHelp        = tree.ID(hostProtocolUiHits, "dialog-legacy-tls-help")
	hitDialogRawNTLM              = tree.ID(hostProtocolUiHits, "dialog-raw-ntlm")
	hitDialogRawNTLMHelp          = tree.ID(hostProtocolUiHits, "dialog-raw-ntlm-help")
	hitDialogH264                 = tree.ID(hostProtocolUiHits, "dialog-h264")
	hitDialogH264Help             = tree.ID(hostProtocolUiHits, "dialog-h264-help")
	hitDialogResolution           = tree.ID(hostProtocolUiHits, "dialog-resolution")
	hitDialogEffectWallpaper      = tree.ID(hostProtocolUiHits, "dialog-effect-wallpaper")
	hitDialogEffectFontSmoothing  = tree.ID(hostProtocolUiHits, "dialog-effect-font-smoothing")
	hitDialogEffectComposition    = tree.ID(hostProtocolUiHits, "dialog-effect-composition")
	hitDialogEffectWindowDrag     = tree.ID(hostProtocolUiHits, "dialog-effect-window-drag")
	hitDialogEffectAnimations     = tree.ID(hostProtocolUiHits, "dialog-effect-animations")
	hitDialogEffectThemes         = tree.ID(hostProtocolUiHits, "dialog-effect-themes")
	hitDialogEffectCursorShadow   = tree.ID(hostProtocolUiHits, "dialog-effect-cursor-shadow")
	hitDialogReconnectOnResize    = tree.ID(hostProtocolUiHits, "dialog-reconnect-on-resize")
	hitDialogChromeless           = tree.ID(hostProtocolUiHits, "dialog-chromeless")
	hitDialogPortsTrigger         = tree.ID(hostProtocolUiHits, "dialog-ports-trigger")
	hitDialogADBDevices           = tree.ID(hostProtocolUiHits, "dialog-adb-devices")
	hitDialogADBDetect            = tree.ID(hostProtocolUiHits, "dialog-adb-detect")
	hitDialogPromptUsername       = tree.ID(hostProtocolUiHits, "dialog-prompt-username")
	hitDialogADBPairToggle        = tree.ID(hostProtocolUiHits, "dialog-adb-pair-toggle")
	hitDialogADBPairAddress       = tree.ID(hostProtocolUiHits, "dialog-adb-pair-address")
	hitDialogADBPairCode          = tree.ID(hostProtocolUiHits, "dialog-adb-pair-code")
	hitDialogADBPairSubmit        = tree.ID(hostProtocolUiHits, "dialog-adb-pair-submit")
	hitDialogADBAutoMirror        = tree.ID(hostProtocolUiHits, "dialog-adb-auto-mirror")
	hitDialogBaud                 = tree.ID(hostProtocolUiHits, "dialog-baud")
	hitDialogAlgorithms           = tree.ID(hostProtocolUiHits, "dialog-algorithms")
	hitDialogSetEnv               = tree.ID(hostProtocolUiHits, "dialog-set-env")
	hitDialogGlobalLogin          = tree.ID(hostProtocolUiHits, "dialog-global-login")
	hitDialogLoginCommand         = tree.ID(hostProtocolUiHits, "dialog-login-command")
	hitDialogLoginSnippet         = tree.ID(hostProtocolUiHits, "dialog-login-snippet")
	hitDialogLoginCommandPolicy   = tree.ID(hostProtocolUiHits, "dialog-login-command-policy")
	hitDialogNotes                = tree.ID(hostProtocolUiHits, "dialog-notes")
	hitDialogDetails              = tree.ID(hostProtocolUiHits, "dialog-details")
	hitDialogAdvanced             = tree.ID(hostProtocolUiHits, "dialog-advanced")
	hitDialogForwardX11           = tree.ID(hostProtocolUiHits, "dialog-forward-x11")
	hitDialogAgentForward         = tree.ID(hostProtocolUiHits, "dialog-agent-forward")
	hitDialogShareTabs            = tree.ID(hostProtocolUiHits, "dialog-share-tabs")
	hitDialogShareTabsHelp        = tree.ID(hostProtocolUiHits, "dialog-share-tabs-help")
	hitDialogInteractiveSFTP      = tree.ID(hostProtocolUiHits, "dialog-interactive-sftp")
	hitDialogInteractiveSFTPHelp  = tree.ID(hostProtocolUiHits, "dialog-interactive-sftp-help")
	hitDialogInteractiveOnly      = tree.ID(hostProtocolUiHits, "dialog-interactive-only")
	hitDialogDeviceConsole        = tree.ID(hostProtocolUiHits, "dialog-device-console")
	hitDialogNoHistory            = tree.ID(hostProtocolUiHits, "dialog-no-history")
	hitDialogNoShellIntegration   = tree.ID(hostProtocolUiHits, "dialog-no-shell-integration")
	hitDialogAutoRecord           = tree.ID(hostProtocolUiHits, "dialog-auto-record")
	hitDialogIdentitiesOnly       = tree.ID(hostProtocolUiHits, "dialog-identities-only")
	hitDialogIdentitiesOnlyHelp   = tree.ID(hostProtocolUiHits, "dialog-identities-only-help")
	hitDialogAgentAccess          = tree.ID(hostProtocolUiHits, "dialog-agent-access")
	hitDialogAgentAccessHelp      = tree.ID(hostProtocolUiHits, "dialog-agent-access-help")
	hitDialogLoginPassword        = tree.ID(hostProtocolUiHits, "dialog-login-password")
	hitDialogLoginPrompt          = tree.ID(hostProtocolUiHits, "dialog-login-prompt")
	hitDialogOTPSection           = tree.ID(hostProtocolUiHits, "dialog-otp-section")
	hitDialogOTP                  = tree.ID(hostProtocolUiHits, "dialog-otp")
	hitDialogAppendTOTP           = tree.ID(hostProtocolUiHits, "dialog-append-totp")
	hitDialogAppendTOTPHelp       = tree.ID(hostProtocolUiHits, "dialog-append-totp-help")
	hitDialogOTPRemove            = tree.ID(hostProtocolUiHits, "dialog-otp-remove")
	hitDialogOTPScan              = tree.ID(hostProtocolUiHits, "dialog-otp-scan")
	hitDialogOTPPaste             = tree.ID(hostProtocolUiHits, "dialog-otp-paste")
)

// maxListedPorts bounds the picker: a machine with more serial devices than
// this is not choosing from a list.
const maxListedPorts = 12

// hostConnectionType is one entry of the host form's connection-type choice.
// Mosh and Eternal Terminal are connection types to the user even though the
// saved host is an SSH host whose terminal transport is theirs.
type hostConnectionType uint8

const (
	connectionAll hostConnectionType = iota // unfiltered host search
	connectionSSH
	connectionMosh
	connectionET
	connectionTelnet
	connectionSerial
	connectionVNC
	connectionRDP
	connectionSPICE
	connectionWSL
	connectionLocal
	connectionADB
	connectionWeb
	connectionFTP
	connectionSFTP
)

func (kind hostConnectionType) protocol() hostProtocol {
	switch kind {
	case connectionMosh, connectionET, connectionSSH:
		return protocolSSH
	case connectionSFTP:
		return protocolSFTP
	case connectionFTP:
		return protocolFTP
	case connectionTelnet:
		return protocolTelnet
	case connectionSerial:
		return protocolSerial
	case connectionVNC:
		return protocolVNC
	case connectionRDP:
		return protocolRDP
	case connectionSPICE:
		return protocolSPICE
	case connectionWSL:
		return protocolWSL
	case connectionLocal:
		return protocolLocal
	case connectionADB:
		return protocolADB
	case connectionWeb:
		return protocolWeb
	}
	return protocolSSH
}

func (kind hostConnectionType) terminal() hostTerminal {
	switch kind {
	case connectionMosh:
		return terminalMosh
	case connectionET:
		return terminalET
	}
	return terminalSSH
}

// quickConnectTarget maps the host toolbar's selected type to the protocol and
// terminal transport for a temporary connection typed beside it. Types that
// cannot be reached from an address alone report false.
func (kind hostConnectionType) quickConnectTarget() (hostProtocol, hostTerminal, bool) {
	switch kind {
	case connectionSSH, connectionMosh, connectionET:
		return protocolSSH, kind.terminal(), true
	case connectionFTP, connectionSFTP:
		return kind.protocol(), terminalSSH, true
	case connectionTelnet:
		return protocolTelnet, terminalSSH, true
	case connectionVNC:
		return protocolVNC, terminalSSH, true
	case connectionRDP:
		return protocolRDP, terminalSSH, true
	case connectionSPICE:
		return protocolSPICE, terminalSSH, true
	}
	return protocolSSH, terminalSSH, false
}

// connectionType is the form's current connection type.
func (editor *hostEditor) connectionType() hostConnectionType {
	if editor.protocol == protocolSSH {
		switch editor.terminal {
		case terminalMosh:
			return connectionMosh
		case terminalET:
			return connectionET
		}
		return connectionSSH
	}
	switch editor.protocol {
	case protocolSFTP:
		return connectionSFTP
	case protocolFTP:
		return connectionFTP
	case protocolTelnet:
		return connectionTelnet
	case protocolSerial:
		return connectionSerial
	case protocolVNC:
		return connectionVNC
	case protocolRDP:
		return connectionRDP
	case protocolSPICE:
		return connectionSPICE
	case protocolWSL:
		return connectionWSL
	case protocolLocal:
		return connectionLocal
	case protocolADB:
		return connectionADB
	case protocolWeb:
		return connectionWeb
	}
	return connectionSSH
}

// hostConnectionChoices are the connection types the host dialog offers, in
// the order its chooser lists them.
var hostConnectionChoices = [...]hostConnectionType{connectionSSH, connectionTelnet, connectionSerial, connectionVNC, connectionRDP, connectionSPICE, connectionADB, connectionMosh, connectionET, connectionWeb, connectionFTP, connectionSFTP, connectionLocal, connectionWSL}

// The segmented choices of the host form. Each is a Choice of the form's own
// page, declared at the row its layout reserved.
var (
	hostFlowChoices        = [...]serial.Flow{serial.FlowNone, serial.FlowHardware, serial.FlowSoftware}
	hostBackspaceChoices   = [...]term.DeleteSequence{term.DeleteSequenceDefault, term.DeleteSequenceCtrlH, term.DeleteSequenceVT220}
	hostDeleteKeyChoices   = [...]term.DeleteSequence{term.DeleteSequenceDefault, term.DeleteSequenceDEL, term.DeleteSequenceCtrlH}
	hostEnterChoices       = [...]bool{false, true}
	hostAlgoChoices        = [...]algoMode{algoDefault, algoCompatible, algoCustom}
	hostSixelChoices       = [...]hostSixelMode{hostSixelDefault, hostSixelOn, hostSixelOff}
	hostLoginPolicyChoices = [...]loginFailurePolicy{loginFailureStop, loginFailureContinue}
)

// hostConnectionChoiceLabel names one connection type as the form, the type
// chooser and the host filter show it.
func (state *State) hostConnectionChoiceLabel(kind hostConnectionType) string {
	switch kind {
	case connectionAll:
		return state.messages.SessionLogs.ProtocolAll
	case connectionMosh:
		return state.messages.Tools.ProtocolMosh
	case connectionET:
		return state.messages.Tools.ProtocolET
	case connectionWeb:
		return state.messages.Tools.ProtocolWeb
	}
	return state.hostProtocolChoiceLabel(kind.protocol())
}

// hostProtocolChoiceLabel names one protocol as the form's choice shows it.
func (state *State) hostProtocolChoiceLabel(protocol hostProtocol) string {
	switch protocol {
	case protocolSFTP:
		return "SFTP"
	case protocolFTP:
		return state.messages.Tools.ProtocolFTP
	case protocolTelnet:
		return state.messages.Tools.ProtocolTelnet
	case protocolSerial:
		return state.messages.Tools.ProtocolSerial
	case protocolVNC:
		return state.messages.Desktop.ProtocolVNC
	case protocolRDP:
		return state.messages.Desktop.ProtocolRDP
	case protocolSPICE:
		return state.messages.Desktop.ProtocolSPICE
	case protocolADB:
		return state.messages.Tools.ProtocolADB
	case protocolWSL:
		return "WSL"
	case protocolLocal:
		return state.messages.Tools.ProtocolLocal
	case protocolWeb:
		return state.messages.Tools.ProtocolWeb
	default:
		return state.messages.Tools.ProtocolSSH
	}
}

// hostFlowChoiceLabel names one flow control as the form's choice shows it.
func (state *State) hostFlowChoiceLabel(flow serial.Flow) string {
	switch flow {
	case serial.FlowHardware:
		return state.messages.Tools.FlowHardware
	case serial.FlowSoftware:
		return state.messages.Tools.FlowSoftware
	default:
		return state.messages.Tools.FlowNone
	}
}

// hostBackspaceChoiceLabel names the sequence the Backspace key sends as the form's
// choice shows it.
func (state *State) hostBackspaceChoiceLabel(key term.DeleteSequence) string {
	if key == term.DeleteSequenceDefault {
		key = term.DeleteSequenceDEL
	}
	return state.hostDeleteKeyChoiceLabel(key)
}

func (state *State) hostDeleteKeyChoiceLabel(key term.DeleteSequence) string {
	switch key {
	case term.DeleteSequenceDEL:
		return state.messages.Tools.DeleteSequenceDEL
	case term.DeleteSequenceCtrlH:
		return state.messages.Tools.DeleteSequenceCtrlH
	default:
		return state.messages.Tools.DeleteSequenceVT220
	}
}

// hostAlgoChoiceLabel names one algorithm mode as the form's choice shows it.
func (state *State) hostAlgoChoiceLabel(mode algoMode) string {
	switch mode {
	case algoCompatible:
		return state.messages.Tools.AlgoCompatible
	case algoCustom:
		return state.messages.Tools.AlgoCustom
	default:
		return state.messages.Tools.AlgoDefault
	}
}

func (state *State) hostSixelChoiceLabel(mode hostSixelMode) string {
	switch mode {
	case hostSixelOn:
		return state.messages.HostSixelOn
	case hostSixelOff:
		return state.messages.HostSixelOff
	default:
		return state.messages.HostSixelDefault
	}
}

// hostLoginPolicyChoiceLabel names one post-login failure policy as the form's choice shows it.
func (state *State) hostLoginPolicyChoiceLabel(policy loginFailurePolicy) string {
	switch policy {
	case loginFailureContinue:
		return state.messages.Tools.LoginCommandContinueOnError
	default:
		return state.messages.Tools.LoginCommandStopOnError
	}
}

// declareHostFlowChoice declares the serial flow-control choice in the form's
// page. The click that already wrote editor.flow only has the form's error to
// clear.
func (state *State) declareHostFlowChoice() ui.Box {
	choice := hostFormChoice(state.messages.Tools.FieldFlow, hostFormRowHeight, &state.editor.flow, hostFlowChoices[:], state.hostFlowChoiceLabel)
	if choice.Changed() {
		state.dialogError = ""
	}
	return choice
}

// declareHostDeleteKeys declares the legacy key choices side by side.
func (state *State) declareHostDeleteKeys(backspace, deleteKey *ui.Box) {
	m, keys := state.messages.Tools, &state.editor.deleteKeys
	ui.Row().FillWidth().Height(hostFormRowHeight).Gap(metrics.GapItem).Children(func() {
		ui.Column().Basis(0).Grow(1).Children(func() {
			*backspace = hostFormChoice(m.FieldBackspace, hostFormRowHeight, &keys.Backspace, hostBackspaceChoices[:], state.hostBackspaceChoiceLabel)
		})
		ui.Column().Basis(0).Grow(1).Children(func() {
			*deleteKey = hostFormChoice(m.FieldDeleteKey, hostFormRowHeight, &keys.Delete, hostDeleteKeyChoices[:], state.hostDeleteKeyChoiceLabel)
		})
	})
	if backspace.Changed() || deleteKey.Changed() {
		state.dialogError = ""
	}
}

// declareHostAlgoChoice declares the SSH algorithm choice in the form's page.
func (state *State) declareHostAlgoChoice() ui.Box {
	choice := hostFormChoice(state.messages.Tools.AlgoField, hostFormRowHeight, &state.editor.algoMode, hostAlgoChoices[:], state.hostAlgoChoiceLabel)
	if choice.Changed() {
		state.dialogError = ""
	}
	return choice
}

// declareHostEndpointSlots lays the endpoint block out in the form's page: the
// address and the port, and the credentials under them, by the protocol. The
// fields are page controls; the roles a protocol does not use alias one it does,
// so the event pass of a protocol change can still paint the protocol now in
// effect.
func (state *State) declareHostEndpointSlots(parent ui.Box, rowHeight float32) {
	editor := &state.editor
	form := &editor.form
	slots := &editor.form.body.endpointSlots
	*slots = hostEndpointSlots{}
	m, tools := state.messages, state.messages.Tools
	addressRowHeight := rowHeight
	detectLabel := tools.ADBDetect
	if editor.adbScanning {
		detectLabel = tools.ADBDetecting
	}
	parent.Children(func() {
		switch editor.protocol {
		case protocolWSL:
			state.declareWSLEndpoint(slots, rowHeight)
		case protocolLocal:
			state.declareLocalHostEndpoint(slots, rowHeight)
		case protocolSerial:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostTextField(slots.address, &form.fieldAddress, hitDialogAddress, &editor.address, tools.FieldDevice, tools.FieldDevicePlaceholder, false, rowHeight)
				slots.picker = ui.Slot().WidthPercent(30)
				state.declareHostPortsSelect(slots.picker, rowHeight)
			})
			// The common rate list sits beside the line field: the field still
			// takes any rate and frame, and the list writes the rate it names.
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				state.declareHostTextField(slots.second, &form.fieldPort, hitDialogPort, &editor.port, tools.FieldLine, tools.FieldLinePlaceholder, false, rowHeight)
				state.declareHostBaudSelect(ui.Slot().Width(hostBaudWidth).Shrink(0), rowHeight)
			})
			// The flow control is a three-way choice: it takes the row under
			// the line settings rather than sharing one with them, where its
			// labels would be cut.
			slots.third = ui.Slot().Height(rowHeight)
		case protocolTelnet, protocolFTP:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostAddressField(slots.address, rowHeight)
				slots.third = ui.Slot().Width(hostPortWidth).Shrink(0)
				state.declareHostTextField(slots.third, &form.fieldPort, hitDialogPort, &editor.port, m.FieldPort, "", false, rowHeight)
			})
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				state.declareHostTextField(slots.second, &form.fieldUser, hitDialogUser, &editor.user, m.FieldUser, state.hostUserHint(m.FieldUserPlaceholder), false, rowHeight)
				slots.password = ui.Slot().Grow(1)
				state.declareHostPasswordField(slots.password, m.FieldPassword)
			})
			if editor.protocol == protocolFTP {
				old := editor.defaultPortText(protocolFTP)
				choice := state.ftpEncryptionChoice(rowHeight, &editor.ftpMode)
				if choice.Changed() {
					state.dialogError = ""
					if editor.value(fieldPort) == old || editor.value(fieldPort) == "" {
						editor.port = text.Editor{}
						editor.port.Insert(editor.defaultPortText(protocolFTP))
					}
				}
				if editor.ftpMode == ftpclient.TLSOff {
					ui.Text(tools.FTPPlaintext).Color(ui.PageTheme().Warning).Height(24)
				}
				if !browserPlatform() {
					state.declareDialogCheck(hitDialogAgentAccess, tools.AgentAccess, editor.agentAccess, 0, dialogRowGap)
				}
			}
		case protocolWeb:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostTextField(slots.address, &form.fieldAddress, hitDialogAddress, &editor.address, m.FieldWebURL, m.FieldWebURLPlaceholder, false, rowHeight)
			})
		case protocolADB:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostTextField(slots.address, &form.fieldAddress, hitDialogAddress, &editor.address, tools.ADBDevice, tools.ADBDevicePlaceholder, false, rowHeight)
				ui.Button(detectLabel).Small().Outline().Hit(hitDialogADBDetect, detectLabel).
					MinWidth(92).Height(30).Shrink(0).Self(ui.Center).Disabled(editor.adbScanning)
				pairToggleLabel := tools.ADBPair
				if editor.adbPairOpen {
					pairToggleLabel = tools.ADBPairCancel
				}
				ui.Button(pairToggleLabel).Small().Outline().Hit(hitDialogADBPairToggle, pairToggleLabel).
					MinWidth(76).Height(30).Shrink(0).Self(ui.Center)
			})
			if editor.adbPairOpen {
				pairLabel := tools.ADBPair
				if editor.adbPairing {
					pairLabel = tools.ADBPairing
				}
				ui.Row().Height(rowHeight).Gap(8).Children(func() {
					pairAddrSlot := ui.Slot().Grow(1)
					state.declareHostTextField(pairAddrSlot, &form.adbPairAddressField, hitDialogADBPairAddress, &editor.adbPairAddress, tools.ADBPairAddress, tools.ADBPairAddressPlaceholder, false, rowHeight)
					pairCodeSlot := ui.Slot().Width(148).Shrink(0)
					state.declareHostTextField(pairCodeSlot, &form.adbPairCodeField, hitDialogADBPairCode, &editor.adbPairCode, tools.ADBPairCode, tools.ADBPairCodePlaceholder, true, rowHeight)
					ui.Button(pairLabel).Small().Outline().Hit(hitDialogADBPairSubmit, pairLabel).
						MinWidth(84).Height(30).Shrink(0).Self(ui.Center).Disabled(editor.adbPairing)
				})
				ui.Text(tools.ADBPairHint).Color(state.pal.muted).Height(24).Ellipsis().EllipsisTooltip(true)
			}
			slots.second = ui.Slot().Grow(1)
			state.declareHostADBDevicesSelect(slots.second, rowHeight)
			if editor.adbPairError != "" {
				ui.Text(editor.adbPairError).Color(state.pal.danger).Height(24).Ellipsis().EllipsisTooltip(true)
			} else if editor.adbPairedHost != "" {
				ui.Paragraph(editor.adbPairStatus, 2).Color(state.pal.muted).LineHeight(20).Height(40).EllipsisTooltip(true)
			} else if editor.adbPairStatus != "" {
				ui.Text(editor.adbPairStatus).Color(state.pal.muted).Height(24).Ellipsis().EllipsisTooltip(true)
			}
			row := ui.Row().Height(rowHeight).Items(ui.Center).Children(func() {
				ui.Checkbox(state.pageFlag(editor.autoMirror), tools.ADBMirrorAuto).
					Hit(hitDialogADBAutoMirror, tools.ADBMirrorAuto).Grow(1)
			})
			state.noteCheck(hitDialogADBAutoMirror, row)
		case protocolVNC:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostAddressField(slots.address, rowHeight)
				slots.third = ui.Slot().Width(hostPortWidth).Shrink(0)
				state.declareHostTextField(slots.third, &form.fieldPort, hitDialogPort, &editor.port, m.FieldPort, "", false, rowHeight)
			})
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				label := state.messages.Desktop.FieldVNCUser
				hint := state.hostUserHint(state.messages.Desktop.VNCUserHint)
				if editor.viaSSH && !state.desktopRouteConfigured() {
					label = state.messages.Desktop.FieldSSHUser
					hint = state.hostUserHint(state.hostSystemUserHint())
				}
				state.declareHostTextField(slots.second, &form.fieldUser, hitDialogUser, &editor.user, label, hint, false, rowHeight)
				slots.password = ui.Slot().Grow(1)
				state.declareHostPasswordField(slots.password, m.FieldVNCPassword)
			})
		case protocolSSH, protocolSFTP:
			ui.Row().Height(addressRowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostAddressField(slots.address, addressRowHeight)
				slots.third = ui.Slot().Width(hostPortWidth).Shrink(0)
				state.declareHostTextField(slots.third, &form.fieldPort, hitDialogPort, &editor.port, m.FieldPort, "", false, addressRowHeight)
			})
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				state.declareHostTextField(slots.second, &form.fieldUser, hitDialogUser, &editor.user, m.FieldUser, state.hostSSHUserHint(), false, rowHeight)
				slots.authentication = ui.Slot().Grow(1)
				state.declareHostAuthenticationChoice(slots.authentication, rowHeight)
				if editor.auth == authPrivateKey {
					slots.identity = ui.Slot().Grow(1)
				} else if editor.auth.usesPassword() {
					// Leave room for the empty-field warning between the two icons.
					slots.authentication.Grow(0.75)
					slots.password = ui.Slot().Grow(1.25)
					if state.language == i18n.Russian {
						slots.second.Grow(0.85)
						slots.password.Grow(1.4)
					}
					state.declareHostPasswordField(slots.password, m.FieldPassword)
				}
			})
			state.declareDialogCheck(hitDialogPromptUsername, m.HostPromptUsername, editor.promptUsername, 0, dialogRowGap)
			if state.hostAsksKeyPassphrase() {
				slots.passphrase = ui.Slot().Height(rowHeight)
				state.declareHostTextField(slots.passphrase, &form.fieldPassphrase, hitDialogPassphrase, &editor.passphrase, m.KeyPassphraseLabel, state.hostPassphraseHint(), true, rowHeight)
			}
			if editor.etTerminal() {
				slots.etPort = ui.Slot().Height(rowHeight)
				state.declareHostTextField(slots.etPort, &form.fieldETPort, hitDialogETPort, &editor.etPort, tools.FieldETPort, "", false, rowHeight)
			}
		case protocolSPICE:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostAddressField(slots.address, rowHeight)
				slots.third = ui.Slot().Width(hostPortWidth).Shrink(0)
				state.declareHostTextField(slots.third, &form.fieldPort, hitDialogPort, &editor.port, m.FieldPort, "", false, rowHeight)
			})
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				slots.password = slots.second
				state.declareHostPasswordField(slots.password, m.FieldPassword)
			})
		case protocolRDP:
			ui.Row().Height(addressRowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostAddressField(slots.address, addressRowHeight)
				slots.third = ui.Slot().Width(hostPortWidth).Shrink(0)
				state.declareHostTextField(slots.third, &form.fieldPort, hitDialogPort, &editor.port, m.FieldPort, "", false, addressRowHeight)
			})
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				state.declareHostTextField(slots.second, &form.fieldUser, hitDialogUser, &editor.user, state.messages.Desktop.FieldRDPUser, state.hostUserHint(state.messages.Desktop.RDPUserHint), false, rowHeight)
				slots.password = ui.Slot().Grow(1)
				state.declareHostPasswordField(slots.password, m.FieldPassword)
			})
			state.declarePasswordTOTP()
		default:
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.address = ui.Slot().Grow(1)
				state.declareHostAddressField(slots.address, rowHeight)
				slots.third = ui.Slot().Width(hostPortWidth).Shrink(0)
				state.declareHostTextField(slots.third, &form.fieldPort, hitDialogPort, &editor.port, m.FieldPort, "", false, rowHeight)
			})
			ui.Row().Height(rowHeight).Gap(8).Children(func() {
				slots.second = ui.Slot().Grow(1)
				state.declareHostTextField(slots.second, &form.fieldUser, hitDialogUser, &editor.user, m.FieldUser, state.hostUserHint(state.hostSystemUserHint()), false, rowHeight)
				slots.password = ui.Slot().Grow(1)
				state.declareHostPasswordField(slots.password, m.FieldPassword)
			})
		}
	})
	// A role this protocol has no row for aliases one it does, so a protocol
	// change can paint the new protocol in the frame's event pass.
	if !slots.picker.Valid() {
		slots.picker = slots.address
	}
	if !slots.second.Valid() {
		slots.second = slots.address
	}
	if !slots.authentication.Valid() {
		slots.authentication = slots.second
	}
	if !slots.password.Valid() {
		slots.password = slots.second
	}
	if !slots.identity.Valid() {
		slots.identity = slots.second
	}
	if !slots.passphrase.Valid() {
		slots.passphrase = slots.third
	}
}

// declareHostTextField declares one labelled text field of the endpoint block in
// the page and remembers it for the form's tab ring.
func (state *State) declareHostTextField(parent ui.Box, field *dialogField, id gfx.ID, editor *text.Editor, label, placeholder string, secret bool, height float32) {
	parent.Children(func() {
		field.declare(state, editor, dialogFieldSpec{ID: id, Label: label, Placeholder: placeholder, Secret: secret, Height: height,
			Disabled: id == hitDialogUser && state.editor.protocol.usesSSH() && state.editor.promptUsername})
	})
	state.editor.form.body.addField(id, field)
}

// declareHostPathField is declareHostTextField for a field that holds a path: the
// keyboard's entry into it selects the whole path, so the paste that follows
// replaces it (#3549, ui.SelectAllOnFocus).
func (state *State) declareHostPathField(parent ui.Box, field *dialogField, id gfx.ID, editor *text.Editor, label, placeholder string, height float32) {
	parent.Children(func() {
		field.declare(state, editor, dialogFieldSpec{ID: id, Label: label, Placeholder: placeholder, Path: true, Height: height})
	})
	state.editor.form.body.addField(id, field)
}

func (state *State) declareHostTextAreaField(parent ui.Box, field *dialogField, id gfx.ID, editor *text.Editor, label, placeholder string, height float32) {
	parent.Children(func() {
		field.declare(state, editor, dialogFieldSpec{ID: id, Label: label, Placeholder: placeholder, Multiline: true, Height: height})
	})
	state.editor.form.body.addField(id, field)
}

// declareHostAuthenticationChoice declares the authentication policy as a page
// select over the protocols' fixed choices. A change closes the pickers over the
// field and refills the secrets the new policy needs.
func (state *State) declareHostAuthenticationChoice(parent ui.Box, rowHeight float32) {
	editor := &state.editor
	form := &editor.form
	var choices [authCount]hostAuth
	count := authCount
	if !sshconn.KerberosAvailable {
		count = authKerberos
	}
	for index := authAutomatic; index < count; index++ {
		choices[int(index)] = index
	}
	label := state.messages.FieldAuthentication
	parent.Children(func() {
		ui.FormField(&form.authField, label).FillWidth().Height(rowHeight).Children(func() {
			form.authBox = ui.Select(&editor.auth, choices[:count], state.authLabel).Label(label)
			if form.authBox.Changed() {
				editor.identityOpen, editor.credentialOpen = false, false
				// The old method's identity and key do not belong to the new one.
				editor.identity, editor.credential = "", ""
				if !editor.auth.usesPassword() {
					editor.appendTOTP = false
				}
				state.dialogError = ""
				ui.After(func() { state.prefillKeyPassphrase() })
			}
		})
	})
}

// hostBaudWidth is the width of the common-rate select beside the line field:
// six digits and the chevron fit.
const hostBaudWidth = 126

const customSerialBaud = "custom"

// serialLineSeparator splits a line into its rate and frame, as serial.ParseLine
// does.
func serialLineSeparator(r rune) bool { return r == ' ' || r == ',' || r == '\t' }

// serialBaudPresets are the rates the line field offers beside it. The line
// takes any rate from 50 to the serial maximum; these are the ones devices
// commonly use.
var serialBaudPresets = [...]string{"1200", "2400", "4800", "9600", "19200", "38400", "57600", "115200", "230400", "460800", "921600"}

// serialLineBaud is the rate the line field starts with, which the common-rate
// select shows. It reads only the first word, so a frame still being typed does
// not empty the select. Empty when the line does not start with a rate.
func serialLineBaud(line string) string {
	fields := strings.FieldsFunc(line, serialLineSeparator)
	if len(fields) == 0 {
		return ""
	}
	rate, err := strconv.Atoi(fields[0])
	if err != nil || rate < 50 || rate > serial.MaxBaud {
		return ""
	}
	return strconv.Itoa(rate)
}

// baudChoices includes the current rate so a custom value stays visible in the
// select, and ends with the action to edit the line's rate directly.
func baudChoices(choices []string, current string) []string {
	choices = append(choices, serialBaudPresets[:]...)
	if current != "" && !slices.Contains(serialBaudPresets[:], current) {
		choices = append(choices, current)
	}
	return append(choices, customSerialBaud)
}

// declareHostBaudSelect declares the common baud rates as a page select beside
// the serial line field. A choice rewrites the rate in the line and keeps the
// frame it names.
func (state *State) declareHostBaudSelect(parent ui.Box, rowHeight float32) {
	editor, form := &state.editor, &state.editor.form
	form.baudChoice = serialLineBaud(editor.value(fieldPort))
	form.baudChoices = baudChoices(form.baudChoices[:0], form.baudChoice)
	tools := state.messages.Tools
	parent.Children(func() {
		ui.FormField(&form.baudField, "").FillWidth().Height(rowHeight).Children(func() {
			form.baudBox = ui.Select(&form.baudChoice, form.baudChoices, func(choice string) string {
				if choice == customSerialBaud {
					return tools.FieldCustomBaudRate
				}
				return choice
			}).Label(tools.FieldBaudRates).Placeholder("—")
			if form.baudBox.Changed() {
				if form.baudChoice == customSerialBaud {
					line := editor.port.String()
					rest := strings.TrimLeftFunc(line, serialLineSeparator)
					start := len(line) - len(rest)
					end := strings.IndexFunc(rest, serialLineSeparator)
					if end < 0 {
						end = len(rest)
					}
					editor.port.SetSelection(text.Range{Start: start, End: start + end})
					ui.Canvas().RequestFocusOnce(hitDialogPort)
				} else {
					editor.chooseBaud(form.baudChoice)
				}
				state.dialogError = ""
			}
		})
	})
}

// declareHostPortsSelect declares the detected serial ports as a page select
// under the form's board. A choice writes the device into the device field.
func (state *State) declareHostPortsSelect(parent ui.Box, rowHeight float32) {
	editor, form := &state.editor, &state.editor.form
	// A serial device can be plugged in while the form is open: the old picker
	// looked the machine's ports up each time it was opened, and the page select
	// reads them again on the press that opens it.
	if canvas := ui.Canvas(); canvas != nil && canvas.Clicked(hitDialogPortsTrigger) {
		editor.ports = serialPorts()
	}
	form.portChoices = form.portChoices[:0]
	count := min(len(editor.ports), maxListedPorts)
	for index := 0; index < count; index++ {
		form.portChoices = append(form.portChoices, editor.ports[index].Device)
	}
	form.portChoice = editor.value(fieldAddress)
	label := state.messages.Tools.PortsPicker
	parent.Children(func() {
		ui.FormField(&form.portsField, label).FillWidth().Height(rowHeight).Children(func() {
			form.portsBox = ui.Select(&form.portChoice, form.portChoices, editor.portLabel).
				Label(label).Placeholder("—").Small()
			if form.portsBox.Changed() {
				editor.address = text.Editor{}
				editor.address.Insert(form.portChoice)
				state.dialogError = ""
			}
		})
	})
}

// portLabel names a detected port in the picker: its device and, when the
// system knows one, the device's name, the same pair Port.Label joins. A device
// that is not in the list (typed by hand) is shown as it was typed.
func (editor *hostEditor) portLabel(device string) string {
	for _, port := range editor.ports {
		if port.Device == device {
			return port.Label()
		}
	}
	return device
}

// declareHostADBDevicesSelect declares the devices and mDNS wireless services
// found by the last explicit detection. Choosing a connected or ready-to-connect
// entry writes its exact serial/address into the editable field; choosing a
// pairing service opens the wireless pairing section with its address prefilled.
func (state *State) declareHostADBDevicesSelect(parent ui.Box, rowHeight float32) {
	editor, form := &state.editor, &state.editor.form
	options := adbDiscoveredOptions(editor.adbDevices, editor.adbMDNSServices, state.messages.Tools)
	form.adbChoices = form.adbChoices[:0]
	form.adbChoice = ""
	currentAddress := editor.value(fieldAddress)
	for _, option := range options {
		form.adbChoices = append(form.adbChoices, option.Label)
		if option.Kind != adbDiscoveredWirelessPairing && option.Address == currentAddress {
			form.adbChoice = option.Label
		}
	}
	label := state.messages.Tools.ADBDevices
	placeholder := "—"
	if editor.adbScanning {
		placeholder = state.messages.Tools.ADBDetecting
	}
	parent.Children(func() {
		ui.FormField(&form.adbField, label).FillWidth().Height(rowHeight).Children(func() {
			form.adbBox = ui.Select(&form.adbChoice, form.adbChoices, func(choice string) string { return choice }).
				Label(label).Placeholder(placeholder).Small().Disabled(editor.adbPairing || len(form.adbChoices) == 0)
			if form.adbBox.Changed() {
				if index := slices.Index(form.adbChoices, form.adbChoice); index >= 0 && index < len(options) {
					selected := options[index]
					if selected.Kind == adbDiscoveredWirelessPairing {
						editor.form.adbPairCodeField.shown = false
						editor.adbPairOpen = true
						editor.adbPairAddress = text.Editor{}
						editor.adbPairAddress.Insert(selected.Address)
						editor.adbPairCode = text.Editor{}
						editor.adbPairError = ""
						editor.adbPairStatus = ""
						editor.adbPairedHost = ""
						editor.adbPairKnownDevices = nil
						editor.pendingFocus = hitDialogADBPairCode
						state.dialogError = ""
					} else {
						editor.address = text.Editor{}
						editor.address.Insert(selected.Address)
						editor.adbPairedHost = ""
						editor.adbPairStatus = ""
						editor.adbPairKnownDevices = nil
						state.dialogError = ""
					}
				}
			}
		})
	})
}

// declareHostPasswordField declares the password row's title as a page form
// field and keeps the slot its hand-painted addons and text go in.
func (state *State) declareHostPasswordField(parent ui.Box, title string) {
	form := &state.editor.form
	parent.Children(func() {
		// The title labels the hand-painted control: a press on it focuses and
		// clicks the field, as BeginField's For did.
		form.passwordField.For = hitDialogPassword
		ui.FormField(&form.passwordField, title).FillWidth().Height(float32(hostFormRowHeight)).Children(func() {
			form.passwordControl = ui.Slot().Fill()
		})
	})
}

// paintHostEndpointRows paints the endpoint controls a page select cannot show:
// the identity picker's import row and the shared-password field with its
// addons. Everything else in the endpoint block is the page's.
func (state *State) paintHostEndpointRows(canvas *gfx.Canvas) {
	m, editor := state.messages, &state.editor
	otp := &editor.form.body.otp
	if otp.header.Valid() {
		state.paintHostSectionHeader(canvas, hitDialogOTPSection, otp.header, otp.icon, editor.form.sections.otp)
	}
	if otp.appendHelp.Valid() && editor.otpOpen {
		canvas.Clip(otp.rows.Rect())
		state.paintHelpIcon(canvas, hitDialogAppendTOTPHelp, m.Tools.AppendTOTPNote, otp.appendHelp.Rect())
		canvas.Unclip()
	}
	if otp.scan.Valid() && (!otp.header.Valid() || editor.otpOpen) {
		state.paintOTPRows()
	}
	slots := &editor.form.body.endpointSlots
	password := slots.password.Rect()
	if editor.form.passwordControl.Valid() {
		password = editor.form.passwordControl.Rect()
	}
	switch editor.protocol {
	case protocolSSH, protocolSFTP:
		if editor.auth == authAgent && slots.authentication.Valid() {
			state.paintHostAgentHelp(canvas, slots.authentication.Rect())
		}
		if editor.auth == authBitwarden && slots.authentication.Valid() {
			state.paintHostBitwardenHelp(canvas, slots.authentication.Rect())
		}
		if editor.auth == authPrivateKey {
			state.paintHostIdentityChoice(canvas, slots.identity.Rect())
		} else if editor.auth.usesPassword() {
			state.paintHostPasswordWithCredential(canvas, password, m.FieldPassword, state.hostPasswordHint())
		}
	case protocolTelnet, protocolFTP:
		state.paintHostPasswordWithCredential(canvas, password, m.FieldPassword, state.hostPasswordHint())
	case protocolVNC:
		state.paintHostPasswordWithCredential(canvas, password, m.FieldVNCPassword, state.hostPasswordHint())
	case protocolRDP, protocolSPICE:
		state.paintHostPasswordWithCredential(canvas, password, m.FieldPassword, state.hostPasswordHint())
	}
}

func (state *State) hostPasswordHint() string {
	switch state.hostDialogMode {
	case hostDialogEdit:
		editor := &state.editor
		current := Host{Protocol: editor.protocol, User: editor.value(fieldUser), ViaSSH: editor.viaSSH}
		if editor.passwordSaved && !vncPasswordAccountChanged(state.hostDialogOriginal, current) {
			return state.messages.FieldPasswordDropHint
		}
	case hostDialogCopy:
		return state.messages.FieldPasswordCopyHint
	}
	return state.messages.FieldPasswordHint
}

// clickHostProtocol handles the protocol controls of the host dialog. Its
// segmented choices are pages now; the clicks they deliver write their own value.
func (state *State) clickHostProtocol(id gfx.ID) bool {
	editor := &state.editor
	switch {
	case id == hitDialogADBDetect:
		state.scanADBDevices()
		return true
	case id == hitDialogTailscalePick:
		state.openTailscalePicker()
		return true
	case id == hitDialogPromptUsername && editor.protocol.usesSSH():
		editor.promptUsername = !editor.promptUsername
		state.dialogError = ""
		return true
	case id == hitDialogADBPairToggle:
		editor.form.adbPairCodeField.shown = false
		editor.adbPairOpen = !editor.adbPairOpen
		if !editor.adbPairOpen {
			editor.cancelADBPair()
			editor.adbPairCode = text.Editor{}
			editor.adbPairError = ""
			return true
		}
		editor.adbPairError = ""
		editor.adbPairStatus = ""
		editor.adbPairedHost = ""
		editor.adbPairKnownDevices = nil
		if editor.adbPairAddress.String() == "" {
			var only *adb.MDNSService
			for index := range editor.adbMDNSServices {
				if !editor.adbMDNSServices[index].IsPairing {
					continue
				}
				if only != nil {
					only = nil
					break
				}
				only = &editor.adbMDNSServices[index]
			}
			if only != nil {
				editor.adbPairAddress = text.Editor{}
				editor.adbPairAddress.Insert(only.Address)
				editor.pendingFocus = hitDialogADBPairCode
			}
		}
		return true
	case id == hitDialogADBPairSubmit:
		state.pairADBDevice()
		return true
	case id == hitDialogADBAutoMirror:
		editor.autoMirror = !editor.autoMirror
		return true
	case id == hitDialogViaSSH:
		// A route owns the connection of a host that has one; the same-machine
		// tunnel cannot also apply.
		if !state.desktopRouteConfigured() {
			editor.viaSSH = !editor.viaSSH
		}
	case id == hitDialogClipboard:
		if editor.protocol == protocolVNC && editor.readOnly {
			return true
		}
		editor.clipboard = !editor.clipboard
	case id == hitDialogReadOnly && editor.protocol == protocolVNC:
		editor.readOnly = !editor.readOnly
	case id == hitDialogShowLocalPointer && editor.protocol == protocolVNC:
		editor.showLocalPointer = !editor.showLocalPointer
	case id == hitDialogChromeless:
		editor.chromeless = !editor.chromeless
	case id == hitDialogSpiceTLS && editor.protocol == protocolSPICE:
		editor.spiceTLS = !editor.spiceTLS
	case id == hitDialogReconnectOnResize && editor.protocol == protocolRDP:
		editor.reconnectOnResize = !editor.reconnectOnResize
	case id == hitDialogConsole:
		editor.console = !editor.console
	case id == hitDialogRemoteAudio:
		editor.noAudio = !editor.noAudio
	case id == hitDialogMicrophone:
		editor.microphone = !editor.microphone
	case id == hitDialogAllMonitors:
		editor.allMonitors = !editor.allMonitors
		editor.fullscreenMonitor = ""
	case id == hitDialogAutoFullscreen:
		editor.autoFullscreen = !editor.autoFullscreen
	case editor.protocol == protocolRDP && editor.toggleSharedDrive(id):
	case id == hitSharedFolderBrowse && editor.protocol == protocolRDP:
		state.chooseSharedFolder()
		return true
	case id == hitDialogVNCAuthOnly:
		if editor.protocol == protocolVNC {
			editor.vncAuthOnly = !editor.vncAuthOnly
		}
	case id == hitDialogStandardSecurity:
		editor.standardSecurity = !editor.standardSecurity
		if editor.standardSecurity {
			editor.tlsOnly = false
			editor.standardFallback = false
		}
	case id == hitDialogTLSOnly:
		editor.tlsOnly = !editor.tlsOnly
		if editor.tlsOnly {
			editor.standardSecurity = false
			editor.standardFallback = false
		}
	case id == hitDialogStandardFallback:
		editor.standardFallback = !editor.standardFallback
		if editor.standardFallback {
			editor.tlsOnly = false
			editor.standardSecurity = false
		}
	case id == hitDialogLegacyTLS:
		editor.legacyTLS = !editor.legacyTLS
	case id == hitDialogRawNTLM:
		editor.rawNTLM = !editor.rawNTLM
	case id == hitDialogH264 && editor.rdpGraphicsEnabled():
		editor.noH264 = !editor.noH264
	case state.clickDesktopQuality(id):
		// An RDP effect switch flipped its own setting.
	case id == hitDialogWSLUseUser:
		editor.wslUseUser = !editor.wslUseUser
	case id == hitDialogWSLGraphics:
		editor.wslNoGUI = !editor.wslNoGUI
	case id == hitStartFolders:
		editor.startFoldersOpen = !editor.startFoldersOpen
	case id == hitStartBrowse:
		state.chooseLocalStartFolder()
		return true
	case id == hitDialogDetails:
		editor.detailsOpen = !editor.detailsOpen
	case id == hitDialogAdvanced:
		editor.advancedOpen = !editor.advancedOpen
	case state.clickHostAlgorithmPicker(id):
	case id == hitDialogForwardX11:
		editor.forwardX11, editor.sshOverrides.forwardX11 = !editor.forwardX11, true
		editor.sshOverrides.forwardX11Value = editor.forwardX11
	case id == hitDialogShareTabs:
		editor.shareTabs, editor.sshOverrides.shareTabs = !editor.shareTabs, true
	case id == hitDialogAgentForward:
		editor.agentForward, editor.sshOverrides.agentForward = !editor.agentForward, true
		editor.sshOverrides.agentForwardValue = editor.agentForward
	case id == hitDialogInteractiveOnly:
		editor.interactiveOnly = !editor.interactiveOnly
		editor.interactiveSFTP = false
	case id == hitDialogInteractiveSFTP && editor.interactiveOnly && !editor.deviceConsole:
		editor.interactiveSFTP = !editor.interactiveSFTP
	case id == hitDialogDeviceConsole:
		editor.deviceConsole = !editor.deviceConsole
		editor.interactiveSFTP = false
	case id == hitDialogIdentitiesOnly:
		editor.identitiesOnly = !editor.identitiesOnly
	case id == hitDialogNoHistory:
		editor.noHistory, editor.sshOverrides.noHistory = !editor.noHistory, true
	case id == hitDialogNoShellIntegration:
		editor.noShellIntegration = !editor.noShellIntegration
	case id == hitDialogAutoRecord:
		editor.autoRecord, editor.sshOverrides.autoRecord = !editor.autoRecord, true
	case id == hitDialogGlobalLogin:
		editor.skipGlobalLogin = !editor.skipGlobalLogin
	case id == hitDialogLoginCommandPolicy:
		if editor.loginFailurePolicy == loginFailureStop {
			editor.loginFailurePolicy = loginFailureContinue
		} else {
			editor.loginFailurePolicy = loginFailureStop
		}
	case id == hitDialogAgentAccess:
		editor.agentAccess = !editor.agentAccess
		editor.agentAccessChanged = true
	case state.clickHostAuthentication(id):
	case state.clickHostCredential(id):
	case state.clickHostColor(id):
	case id == hitDialogOTPSection:
		editor.otpOpen = !editor.otpOpen
	case id == hitDialogAppendTOTP:
		editor.appendTOTP = !editor.appendTOTP
	case id == hitDialogOTPRemove:
		editor.otpRemove = !editor.otpRemove
	case id == hitDialogOTPScan:
		state.scanOTPImage()
		return true // it sets the dialog's error itself
	case id == hitDialogOTPPaste:
		state.pasteOTPImage()
		return true
	default:
		return false
	}
	state.dialogError = ""
	return true
}

// hostFormRowHeight is the height of one labelled row of the host dialog.
const hostFormRowHeight = 70

// hostPortWidth is the width of the port field: the label and five digits fit,
// and the address keeps the rest of the row.
const hostPortWidth = 84

// hostEndpointRows is how many labelled rows the endpoint block of the form
// takes: the address with the port and, under it, the credentials. A serial
// port adds line, flow control and key choices. Telnet adds the key choices
// below its address and login.
func (state *State) hostEndpointRows() int {
	switch state.editor.protocol {
	case protocolSerial:
		return 4
	case protocolTelnet, protocolFTP:
		return 3
	case protocolADB:
		return 3
	case protocolWeb:
		return 1
	case protocolLocal:
		return 1
	case protocolSSH, protocolSFTP:
		rows := 2
		if state.hostAsksKeyPassphrase() {
			rows++
		}
		if state.editor.etTerminal() {
			rows++
		}
		return rows
	}
	return 2
}

// hostAsksKeyPassphrase reports whether the form takes the passphrase of the
// key the host is pinned to: only a single, encrypted key has one to take. With
// every key in play there is no one passphrase to ask for here.
func (state *State) hostAsksKeyPassphrase() bool {
	editor := &state.editor
	if !editor.protocol.usesSSH() || editor.auth != authPrivateKey || editor.identity == "" {
		return false
	}
	identity, ok := state.identityForFingerprint(editor.identity)
	return ok && identity.Encrypted && !identity.SecurityKey
}

func (state *State) hostPassphraseHint() string {
	if state.hostDialogMode == hostDialogEdit {
		return state.messages.FieldPasswordKeepHint
	}
	return state.messages.FieldPasswordHint
}

// hostNotesAreaHeight matches the login command textarea so multiline notes fit
// directly inside the host form alongside the host's general metadata.
const hostNotesAreaHeight = loginCommandAreaHeight

// Size the body from its rows; short viewports scroll instead of shrinking them.
// Name, Group/Tags and the details disclosure are common to all protocols.
// The sidebar replaces the inline connection type on wider windows.
func (state *State) hostFormHeight(sections hostSections, split bool, availWidth float32) float32 {
	editor := &state.editor
	height := float32(2+2*hostFormRowHeight+advancedHeaderHeight) + state.hostEndpointHeight(availWidth) + state.hostDialogExtra(sections)
	height += sections.details * (hostFormRowHeight + hostNotesAreaHeight)
	if !split {
		height += 44
	}
	options := editor.loginStepsHeight()
	if state.hostShowsEncoding() || editor.protocol == protocolSSH && !editor.bootTerminal() {
		options += hostFormRowHeight
	}
	switch editor.protocol {
	case protocolSSH, protocolSFTP:
		height += advancedHeaderHeight
		if sections.otp > 0 {
			height += sections.otp * (otpFieldHeight + state.otpButtonsHeight(availWidth))
			if editor.auth.usesPassword() {
				height += sections.otp * passwordTOTPRowHeight
			}
		}
		if editor.bootTerminal() {
			height += 36
		}
		// Folder fields have their own disclosure inside Advanced.
		options += 2*hostFormRowHeight + state.startFoldersHeight(sections.folders)
		options *= sections.advanced
	case protocolVNC, protocolRDP, protocolSPICE:
		options += 2 * hostFormRowHeight
	case protocolSerial, protocolWSL, protocolLocal, protocolADB:
	default:
		options += hostFormRowHeight // Web has a jump route instead of a proxy.
	}
	height += options
	if state.hostErrorInBody() {
		height += 32 + 38
	}
	return height
}

// The Advanced section of an SSH host has two groups of switches:
// the session ones ("Forward X11", "Forward ssh-agent", "Don't record commands")
// and the one that opens the host to AI agents, which explains itself in a help
// tooltip.
//
// A switch's hit region is 32px high, so consecutive rows keep that distance (a
// 20px row and 12px above it) for their hit regions not to overlap, and all of
// them are the same distance apart.
const (
	// otpFieldHeight is the label and input of the one-time code secret, with
	// only the little room under it that keeps its buttons tied to it.
	otpFieldHeight = 58
	// groupHeadingHeight is a rule and the small heading under it.
	groupHeadingHeight = 40
)

// sshSwitchRowsHeight is the room of the Advanced section's two switch groups:
// the session switches and the AI-agent switch. The first row sits 4px under its
// heading, the others 12px under the row above, and 16px are left at the end.
// Automatic authentication brings one session switch more: the agent-identity
// restriction.
func (state *State) sshSwitchRowsHeight() float32 {
	height := float32(groupHeadingHeight + (4 + 20) + 4*(12+20) + groupHeadingHeight + (4 + 20) + 16)
	if !state.editor.bootTerminal() {
		height += 12 + 20
	}
	if state.editor.interactiveOnly && !state.editor.deviceConsole {
		height += 12 + dialogCheckHeight
	}
	if state.editor.auth == authAutomatic {
		height += 12 + 20
	}
	return height
}

// advancedHeaderHeight is the row that opens the Advanced section of an SSH
// host, with the gap above it.
const advancedHeaderHeight = 48

// advancedHeaderGap is the space above that row, and the same space is left under
// it: 8px each, around its 32px.
const advancedHeaderGap = 8

const loginCommandAreaHeight = 104

// sshAdvancedRowsHeight is the room of the SSH-only part of an open Advanced
// section: the algorithm choice (a third row for a custom list), the login
// command and failure policy, and the switches.
func (state *State) sshAdvancedRowsHeight() float32 {
	if !state.editor.protocol.usesSSH() {
		return 0
	}
	rows := float32(1)
	if state.editor.algoMode == algoCustom {
		rows++
	}
	height := rows * hostFormRowHeight
	if state.editor.algoMode == algoCustom {
		height += state.editor.form.algoPicker.height()
	}
	if state.editor.protocol == protocolSFTP {
		if state.editor.auth == authAutomatic {
			height += dialogCheckHeight + 12
		}
		return height
	}
	height += 3*hostFormRowHeight + loginCommandAreaHeight + state.sshSwitchRowsHeight()
	if !state.editor.bootTerminal() {
		height += loginCommandAreaHeight + 2*hostFormRowHeight // SetEnv, login snippet and deletion keys
		if state.showGlobalLoginChoice() {
			height += dialogCheckHeight + 12
		}
	}
	if state.editor.loginPasswordShown() {
		height += hostFormRowHeight
	}
	if state.hostLoginPromptShown() {
		height += hostFormRowHeight
	}
	return height
}

// idleAdvancedRowsHeight is the room of the idle keepalive rows: a heading, the
// interval, the custom interval and unit when chosen, and the send content with
// its custom field when the probe is on.
func (state *State) idleAdvancedRowsHeight() float32 {
	if !idleKeepAliveProtocol(state.editor.protocol) {
		return 0
	}
	height := float32(groupHeadingHeight + hostFormRowHeight)
	if state.editor.idleKeepAlive == idleKeepAliveCustom {
		height += hostFormRowHeight
	}
	if state.editor.idleKeepAlive != idleKeepAliveOff {
		height += hostFormRowHeight
		if state.editor.idleInputValue() == idleInputCustom {
			height += hostFormRowHeight
		}
	}
	return height + 16
}

// advancedSectionHeight is the room of a terminal host's Advanced section: its
// row alone while closed, and open the protocol's rows plus the idle keepalive.
func (state *State) advancedSectionHeight(progress float32) float32 {
	if progress == 0 {
		return advancedHeaderHeight
	}
	if state.editor.protocol == protocolSFTP {
		return advancedHeaderHeight + progress*state.sshAdvancedRowsHeight()
	}
	if state.editor.protocol == protocolWSL {
		return advancedHeaderHeight + progress*(2*hostFormRowHeight+3*(dialogCheckHeight+12))
	}
	if state.editor.protocol == protocolLocal {
		return advancedHeaderHeight + progress*(2*hostFormRowHeight+2*(dialogCheckHeight+12))
	}
	keyRows := float32(hostFormRowHeight)
	if state.editor.protocol == protocolSerial {
		keyRows += hostFormRowHeight
	}
	return advancedHeaderHeight + progress*(keyRows+state.sshAdvancedRowsHeight()+state.idleAdvancedRowsHeight())
}

func (p hostProtocol) hasAdvancedSection() bool {
	return idleKeepAliveProtocol(p) || p == protocolWSL || p == protocolLocal || p == protocolSFTP
}

// hostDialogExtra is the height the protocol-specific rows add to the host dialog.
func (state *State) hostDialogExtra(sections hostSections) float32 {
	if state.editor.protocol == protocolVNC || state.editor.protocol == protocolRDP || state.editor.protocol == protocolSPICE {
		return state.desktopRowsHeight()
	}
	if !state.editor.protocol.hasAdvancedSection() {
		return 0
	}
	return state.advancedSectionHeight(sections.advanced)
}

// otpButtonsRow is the single-line height of the one-time code action buttons
// below the secret field (30px button + 8px gap below), which wraps onto
// additional lines when localized labels exceed the available form width.
const (
	otpButtonHeight = 30
	otpButtonGap    = 8
	otpButtonsRow   = otpButtonHeight + otpButtonGap
)

// otpButtonsHeight mirrors ui.Flow's line breaks for the OTP action buttons so
// hostFormHeight and hostEndpointHeight reserve the exact wrapped height.
func (state *State) otpButtonsHeight(avail float32) float32 {
	if avail <= 0 {
		return otpButtonsRow
	}
	canvas := ui.Canvas()
	if canvas == nil {
		return otpButtonsRow
	}
	theme := *ui.PageTheme()
	m, editor := state.messages.Tools, &state.editor
	measure := func(label string, minWidth float32) float32 {
		return max(minWidth, components.BeginButton(canvas, theme, gfx.ID{}, gfx.Rect{}).Small().SizeToFit(label).BoundsWidth())
	}
	lines, used := 1, float32(0)
	place := func(width float32) {
		if used > 0 && used+otpButtonGap+width > avail {
			lines++
			used = 0
		}
		if used > 0 {
			used += otpButtonGap
		}
		used += width
	}
	place(measure(m.OTPScan, algoScanWidth))
	place(measure(m.OTPPaste, algoPasteWidth))
	if editor.otpSaved {
		label := m.OTPRemove
		if editor.otpRemove {
			label = m.OTPKeep
		}
		place(measure(label, algoRemoveWidth))
	}
	return float32(lines) * otpButtonsRow
}

// The preceding field or button row already supplies the gap above the checkbox.
const (
	passwordTOTPAbove     = 0
	passwordTOTPBelow     = 10
	passwordTOTPRowHeight = passwordTOTPAbove + dialogCheckHeight + passwordTOTPBelow
)

func (state *State) hostEndpointHeight(availWidth float32) float32 {
	height := float32(state.hostEndpointRows() * hostFormRowHeight)
	if state.editor.protocol == protocolFTP && !browserPlatform() {
		height += dialogCheckHeight + dialogRowGap
	}
	if state.editor.protocol == protocolFTP && state.editor.ftpMode == ftpclient.TLSOff {
		height += 24
	}
	switch state.editor.protocol {
	case protocolSSH, protocolSFTP:
		height += dialogCheckHeight + dialogRowGap
	case protocolRDP:
		height += passwordTOTPRowHeight
		if state.editor.appendTOTP {
			height += otpFieldHeight + state.otpButtonsHeight(availWidth)
		}
	case protocolADB:
		if state.editor.adbPairOpen {
			height += hostFormRowHeight + 24
		}
		if state.editor.adbPairError == "" && state.editor.adbPairedHost != "" {
			height += 40
		} else if state.editor.adbPairError != "" || state.editor.adbPairStatus != "" {
			height += 24
		}
	}
	return height
}

func (state *State) declareSSHOTPRows() {
	editor, m := &state.editor, state.messages.Tools
	b := &editor.form.body.otp
	b.header, b.icon = state.declareHostSectionHeader(hitDialogOTPSection, m.OTPSection, editor.otpOpen)
	ui.Slot().Height(advancedHeaderGap)
	b.rows = state.declareHostSectionRows(editor.otpOpen, editor.form.sections.otp, func() {
		state.declareHostOTPRows()
		if editor.auth.usesPassword() {
			_, b.appendHelp = state.declareDialogCheckHelp(hitDialogAppendTOTP, m.AppendTOTP, editor.appendTOTP, passwordTOTPAbove, passwordTOTPBelow)
		}
	})
}

func (state *State) declarePasswordTOTP() {
	label := state.messages.Tools.AppendTOTP
	state.declareDialogCheck(hitDialogAppendTOTP, label, state.editor.appendTOTP, passwordTOTPAbove, passwordTOTPBelow)
	if state.editor.appendTOTP {
		state.declareHostOTPRows()
	}
}

// declareHostSectionHeader declares the row that opens or closes a host's
// less-used settings, and the chevron it paints, in the form's page.
func (state *State) declareHostSectionHeader(id gfx.ID, label string, open bool) (header, icon ui.Box) {
	pal := state.pal
	ui.Divider().Background(pal.line).Height(1)
	header = ui.Row().FillWidth().MarginTop(advancedHeaderGap-1).Height(32).PadSides(0, 0, 0, 2).Gap(8).Items(ui.Center).
		Radius(radius.control).Hover(ui.Look{}.Background(pal.surfaceSoft)).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Expanded: open})
	header.Children(func() {
		icon = ui.Slot().Size(16, 16)
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(20)
	})
	return header, icon
}

// paintAdvancedSection draws the row that opens or closes an SSH host's
// less-used settings and, while open, the settings under it.
func (state *State) paintAdvancedSection(canvas *gfx.Canvas) {
	form := &state.editor.form
	open := form.layoutAdvancedOpen
	b := &form.body
	state.paintHostSectionHeader(canvas, hitDialogAdvanced, b.advancedHeader, b.advancedHeaderIcon, form.sections.advanced)
	if open && form.layoutProtocol.usesSSH() && b.advancedRows.Valid() {
		canvas.Clip(b.advancedRows.Rect())
		state.paintAlgorithmRows(canvas)
		canvas.Unclip()
	}
}

func (state *State) paintHostSectionHeader(canvas *gfx.Canvas, id gfx.ID, header, icon ui.Box, progress float32) {
	state.rememberHostControl(id, header.Rect())
	canvas.DrawIconTransformed(lucideIcons[iconChevronRight], icon.Rect(), state.pal.muted, gfx.IconTransform{Rotate: progress * math.Pi / 2})
}

// The desktop switches and the SSH algorithm rows are slots of the host form's
// own page.
const (
	// The minimum widths of the one-time code row's buttons.
	algoRemoveWidth, algoScanWidth, algoPasteWidth = 84, 132, 96
)

// hostVNCRowsBody is where the desktop switches' body put each checkbox row.
type hostVNCRowsBody struct {
	fullscreenDisplayChoice                                                                  fullscreenDisplayChoice
	fullscreenDisplayField                                                                   ui.FormFieldState
	fullscreenDisplay                                                                        ui.Box
	standardSecurityHelp, tlsOnlyHelp, legacyTLSHelp, rawNTLMHelp, h264Help, allMonitorsHelp ui.Box
	sharedBrowse                                                                             ui.Box
}

// hostAlgoRowsBody is where the SSH algorithm rows put each control.
type hostAlgoRowsBody struct {
	algo, custom, login, loginPrompt, loginPolicy, loginPassword, backspace, deleteKey ui.Box
	identitiesOnlyHelp, agentHelp, shareTabsHelp, interactiveSFTPHelp                  ui.Box
}

type hostOTPRowsBody struct {
	rows                     ui.Box
	header, icon, appendHelp ui.Box
	scan, paste, remove      ui.Box
}

func (state *State) paintAlgorithmRows(canvas *gfx.Canvas) {
	m, editor := state.messages.Tools, &state.editor
	form := &editor.form
	b := &form.algoBody
	if form.algoLayout == algoCustom {
		for i, header := range form.algoPicker.headers {
			state.rememberHostControl(hitAlgorithmGroup.At(i), header.Rect())
		}
	}
	if b.shareTabsHelp.Valid() {
		state.paintHelpIcon(canvas, hitDialogShareTabsHelp, m.ShareTabsNote, b.shareTabsHelp.Rect())
	}
	if b.interactiveSFTPHelp.Valid() {
		state.paintHelpIcon(canvas, hitDialogInteractiveSFTPHelp, m.InteractiveSFTPNote, b.interactiveSFTPHelp.Rect())
	}
	if form.algoAuthAutomatic {
		state.paintHelpIcon(canvas, hitDialogIdentitiesOnlyHelp, m.IdentitiesOnlyNote, b.identitiesOnlyHelp.Rect())
	}
	// After the checkbox, whose words reach to the end of the row, so that this is
	// the hit on top where the two meet.
	if b.agentHelp.Valid() {
		state.paintHelpIcon(canvas, hitDialogAgentAccessHelp, m.AgentAccessNote, b.agentHelp.Rect())
	}
}

// declareHostAlgoRows lays out the SSH algorithm choice, the custom list, the
// login command and the session and agent switches.
func (state *State) declareHostAlgoRows() {
	m, editor, pal := state.messages.Tools, &state.editor, state.pal
	form := &editor.form
	b := &editor.form.algoBody
	*b = hostAlgoRowsBody{}
	form.algoBootTerminal = editor.bootTerminal()
	form.algoAuthAutomatic = editor.auth == authAutomatic
	customMode := editor.form.algoLayout == algoCustom
	rowHeight := float32(hostFormRowHeight)
	ui.Column().FillWidth().Children(func() {
		b.algo = ui.Slot().Height(rowHeight)
		if customMode {
			b.custom = ui.Slot().Height(rowHeight)
			state.declareHostTextField(b.custom, &form.fieldAlgoCustom, hitDialogAlgorithms, &editor.algorithms, m.AlgoCustomField, m.AlgoCustomPlaceholder, false, rowHeight)
			state.declareHostAlgorithmPicker()
		}
		if editor.protocol == protocolSFTP {
			if form.algoAuthAutomatic {
				_, b.identitiesOnlyHelp = state.declareDialogCheckHelp(hitDialogIdentitiesOnly, m.IdentitiesOnly, editor.identitiesOnly, 12, 0)
			}
			return
		}
		if !editor.bootTerminal() {
			state.declareHostLoginSnippet(rowHeight)
		}
		if state.showGlobalLoginChoice() {
			state.declareDialogCheck(hitDialogGlobalLogin, m.UseGlobalLogin, !editor.skipGlobalLogin, 4, 8)
		}
		b.login = ui.Slot().Height(loginCommandAreaHeight)
		state.declareHostTextAreaField(b.login, &form.fieldLoginCommand, hitDialogLoginCommand, &editor.loginCommand, m.LoginCommandField, m.LoginCommandPlaceholder, loginCommandAreaHeight)
		if form.loginPromptLayout {
			b.loginPrompt = ui.Slot().Height(rowHeight)
			state.declareHostTextField(b.loginPrompt, &form.fieldLoginPrompt, hitDialogLoginPrompt, &editor.loginPrompt, m.LoginPromptField, m.LoginPromptPlaceholder, false, rowHeight)
		}
		b.loginPolicy = hostFormChoice(m.LoginCommandPolicyField, rowHeight, &editor.loginFailurePolicy, hostLoginPolicyChoices[:], state.hostLoginPolicyChoiceLabel)
		if b.loginPolicy.Changed() {
			state.dialogError = ""
		}
		if form.loginPasswordLayout {
			b.loginPassword = ui.Slot().Height(rowHeight)
			state.declareHostTextField(b.loginPassword, &form.fieldLoginPassword, hitDialogLoginPassword, &editor.loginPassword, m.LoginPasswordField, m.LoginPasswordPlaceholder, true, rowHeight)
		}
		heading := func(title string) {
			ui.Column().Height(groupHeadingHeight).Children(func() {
				ui.Column().Height(1).MarginSides(12, 0, 0, 0).Background(withAlpha(pal.line, 0.7))
				ui.Text(title).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).MarginSides(8, 0, 0, 2)
			})
		}
		heading(m.AdvancedSession)
		if !editor.bootTerminal() {
			slot := ui.Slot().Height(loginCommandAreaHeight)
			state.declareHostTextAreaField(slot, &form.fieldSetEnv, hitDialogSetEnv, &editor.setEnv, m.SetEnvField, m.SetEnvPlaceholder, loginCommandAreaHeight)
			state.declareHostDeleteKeys(&b.backspace, &b.deleteKey)
		}
		state.declareHostEnterKey()
		hostFormChoice(state.messages.FieldContainerTool, rowHeight, &editor.containerTool, hostContainerTools(editor.system), func(tool string) string {
			return containerToolLabel(tool, state.messages.IconAuto)
		})
		choice := hostFormChoice(state.messages.HostSixel, rowHeight, &editor.sixelMode, hostSixelChoices[:], state.hostSixelChoiceLabel)
		if choice.Changed() {
			state.dialogError = ""
		}
		state.declareDialogCheck(hitDialogForwardX11, m.X11Forward, editor.forwardX11, 4, 0)
		state.declareDialogCheck(hitDialogAgentForward, m.AgentForward, editor.agentForward, 12, 0)
		if !form.algoBootTerminal {
			_, b.shareTabsHelp = state.declareDialogCheckHelp(hitDialogShareTabs, m.ShareTabs, editor.shareTabs, 12, 0)
		}
		state.declareDialogCheck(hitDialogNoHistory, state.messages.History.HostNoRecord, editor.noHistory, 12, 0)
		state.declareDialogCheck(hitDialogNoShellIntegration, state.messages.SettingsNoShellIntegration, editor.noShellIntegration, 12, 0)
		state.declareDialogCheck(hitDialogAutoRecord, state.messages.Tools.AutoRecord, editor.autoRecord, 12, 0)
		// A device CLI is reached only interactively, so its switch implies
		// this one, which then shows checked and cannot be turned off.
		if editor.deviceConsole {
			state.declareDialogCheckDisabled(hitDialogInteractiveOnly, m.InteractiveOnly, true, 12, 0)
		} else {
			state.declareDialogCheck(hitDialogInteractiveOnly, m.InteractiveOnly, editor.interactiveOnly, 12, 0)
			if editor.interactiveOnly {
				ui.Column().FillWidth().PadSides(0, 0, 0, 24).Children(func() {
					_, b.interactiveSFTPHelp = state.declareDialogCheckHelp(hitDialogInteractiveSFTP, m.InteractiveSFTP, editor.interactiveSFTP, 12, 0)
				})
			}
		}
		state.declareDialogCheck(hitDialogDeviceConsole, m.DeviceConsole, editor.deviceConsole, 12, 0)
		if form.algoAuthAutomatic {
			_, b.identitiesOnlyHelp = state.declareDialogCheckHelp(hitDialogIdentitiesOnly, m.IdentitiesOnly, editor.identitiesOnly, 12, 0)
		}
		heading(m.AdvancedAgents)
		_, b.agentHelp = state.declareDialogCheckHelp(hitDialogAgentAccess, m.AgentAccess, editor.agentAccess, 4, 0)
		state.declareHostIdleKeepAliveRows()
	})
}

func (state *State) declareHostOTPRows() {
	m, editor := state.messages.Tools, &state.editor
	form := &editor.form
	b := &form.body.otp
	ui.Row().Height(otpFieldHeight).Gap(8).Children(func() {
		field := ui.Slot().Grow(1)
		placeholder := m.OTPPlaceholder
		if editor.otpSaved {
			placeholder = m.OTPSavedPlaceholder
			if editor.otpRemove {
				placeholder = m.OTPRemovingPlaceholder
			}
		}
		state.declareHostTextField(field, &form.fieldOTP, hitDialogOTP, &editor.otp, m.OTPField, placeholder, false, otpFieldHeight)
	})
	ui.Flow().FillWidth().Shrink(0).Gap(otpButtonGap).LineGap(otpButtonGap).MarginBottom(otpButtonGap).Children(func() {
		b.scan = ui.Button(m.OTPScan).Small().Outline().Hit(hitDialogOTPScan, m.OTPScan).MinWidth(algoScanWidth).Height(otpButtonHeight).Shrink(0)
		b.paste = ui.Button(m.OTPPaste).Small().Outline().Hit(hitDialogOTPPaste, m.OTPPaste).MinWidth(algoPasteWidth).Height(otpButtonHeight).Shrink(0)
		if editor.otpSaved {
			label := m.OTPRemove
			if editor.otpRemove {
				label = m.OTPKeep
			}
			b.remove = ui.Button(label).Small().Outline().Hit(hitDialogOTPRemove, label).MinWidth(algoRemoveWidth).Height(otpButtonHeight).Shrink(0)
		}
	})
}

func (state *State) paintOTPRows() {
	b := &state.editor.form.body.otp
	state.rememberHostControl(hitDialogOTPScan, b.scan.Rect())
	state.rememberHostControl(hitDialogOTPPaste, b.paste.Rect())
	if state.editor.otpSaved {
		state.rememberHostControl(hitDialogOTPRemove, b.remove.Rect())
	}
}

func enterKeyLabel(crlf bool) string {
	if crlf {
		return "CRLF"
	}
	return "CR"
}

func receiveNewlineLabel(convert bool) string {
	if convert {
		return "LF → CRLF"
	}
	return "VT"
}

func (state *State) declareHostEnterKey() {
	editor := &state.editor
	editor.form.body.enterKey = hostFormChoice(state.messages.Tools.FieldEnterKey, hostFormRowHeight, &editor.enterCRLF, hostEnterChoices[:], enterKeyLabel)
	if editor.protocol == protocolSerial {
		editor.form.body.receiveNewline = hostFormChoice(state.messages.Tools.FieldReceiveNewline, hostFormRowHeight, &editor.receiveCRLF, hostEnterChoices[:], receiveNewlineLabel)
	}
}

// vncRowsHeight is the room of the three switches every remote desktop host has.
const vncRowsHeight = 4 + 20 + (12 + 20) + (12 + 20) + 16

// vncFormRowsHeight is vncRowsHeight plus the two switches only a VNC host
// has: read-only mode and showing the local pointer.
const vncFormRowsHeight = vncRowsHeight + 2*(12+20)

// spiceRowsHeight is the room of the SPICE switches: the three every remote
// desktop host has, plus Use TLS.
const spiceRowsHeight = vncRowsHeight + (12 + 20)

// rdpSwitch is one switch only an RDP host has: its control, the words beside
// it, the setting it shows and the help icon it may show. A zero id stands for
// the alternate shell and shared folder rows that separate the connection
// switches from the security ones.
type rdpSwitch struct {
	id      gfx.ID
	label   func(i18n.DesktopMessages) string
	checked func(*hostEditor) bool
	help    func(*hostVNCRowsBody) *ui.Box
}

// rdpSwitches is an RDP host's rows in the order the form shows them. The body
// declares its rows from this table and rdpRowsHeight counts its switches, so a
// switch added here reserves its room without a second edit.
var rdpSwitches = [...]rdpSwitch{
	{hitDialogConsole, func(m i18n.DesktopMessages) string { return m.ConsoleSession }, func(e *hostEditor) bool { return e.console }, nil},
	{hitDialogRemoteAudio, func(m i18n.DesktopMessages) string { return m.RemoteAudio }, func(e *hostEditor) bool { return !e.noAudio }, nil},
	{hitDialogH264, func(m i18n.DesktopMessages) string { return m.H264 }, func(e *hostEditor) bool { return !e.noH264 }, func(b *hostVNCRowsBody) *ui.Box { return &b.h264Help }},
	{hitDialogMicrophone, func(m i18n.DesktopMessages) string { return m.Microphone }, func(e *hostEditor) bool { return e.microphone }, nil},
	{hitDialogAllMonitors, func(m i18n.DesktopMessages) string { return m.AllMonitors }, func(e *hostEditor) bool { return e.allMonitors }, func(b *hostVNCRowsBody) *ui.Box { return &b.allMonitorsHelp }},
	{hitDialogAutoFullscreen, func(m i18n.DesktopMessages) string { return m.FullscreenOnConnect }, func(e *hostEditor) bool { return e.autoFullscreen }, nil},
	{},
	{hitDialogTLSOnly, func(m i18n.DesktopMessages) string { return m.TLSOnly }, func(e *hostEditor) bool { return e.tlsOnly }, func(b *hostVNCRowsBody) *ui.Box { return &b.tlsOnlyHelp }},
	{hitDialogRawNTLM, func(m i18n.DesktopMessages) string { return m.RawNTLM }, func(e *hostEditor) bool { return e.rawNTLM }, func(b *hostVNCRowsBody) *ui.Box { return &b.rawNTLMHelp }},
	{hitDialogLegacyTLS, func(m i18n.DesktopMessages) string { return m.LegacyTLS }, func(e *hostEditor) bool { return e.legacyTLS }, func(b *hostVNCRowsBody) *ui.Box { return &b.legacyTLSHelp }},
	{hitDialogStandardSecurity, func(m i18n.DesktopMessages) string { return m.StandardSecurity }, func(e *hostEditor) bool { return e.standardSecurity }, func(b *hostVNCRowsBody) *ui.Box { return &b.standardSecurityHelp }},
	{hitDialogStandardFallback, func(m i18n.DesktopMessages) string { return m.StandardFallback }, func(e *hostEditor) bool { return e.standardFallback }, nil},
	{hitDialogReconnectOnResize, func(m i18n.DesktopMessages) string { return m.ReconnectOnResize }, func(e *hostEditor) bool { return e.reconnectOnResize }, nil},
}

// rdpRowsHeight is the RDP switches plus the alternate shell and shared folder
// rows.
func rdpRowsHeight() float32 {
	switches := 0
	for _, row := range rdpSwitches {
		if !row.id.IsZero() {
			switches++
		}
	}
	return vncRowsHeight + float32(switches*(12+dialogCheckHeight)) + alternateShellRowHeight + sharedFolderRowHeight
}

// desktopRowsHeight is the room paintVNCRows takes for the protocol on screen.
func (state *State) desktopRowsHeight() float32 {
	if state.editor.protocol == protocolRDP {
		height := rdpRowsHeight() + state.editor.driveRowsHeight() + desktopQualityRowsHeight(protocolRDP)
		if state.showFullscreenDisplayChoice() {
			height += hostFormRowHeight - (12 + dialogCheckHeight)
		}
		return height
	}
	if state.editor.protocol == protocolSPICE {
		return spiceRowsHeight
	}
	height := vncFormRowsHeight + desktopQualityRowsHeight(protocolVNC) + (12 + 20) + 12 + 54
	if state.editor.viaSSH && !state.desktopRouteConfigured() {
		height += 8 + 36
	}
	return height
}

// paintVNCRows paints the switches of a VNC or RDP host in the slots the host
// form's page laid out: connecting through SSH, sharing the clipboard, showing
// the picture without the bars around it and, for RDP, asking Windows for its
// console (administrative) session, playing remote sound, starting CredSSP
// with raw NTLM tokens, choosing Standard RDP Security and allowing the legacy
// TLS suites. A host whose route carries
// the connection cannot also use the same-machine tunnel, so that switch is
// dimmed and inert.
func (state *State) paintVNCRows(canvas *gfx.Canvas) {
	editor, m := &state.editor, state.messages.Desktop
	b := &editor.form.vncBody
	// The rows this frame laid out are the ones before a protocol click wrote
	// its new value at the end of the declaration: painting the console row
	// needs the RDP rows on the page, not just RDP in effect.
	if editor.form.layoutProtocol == protocolRDP {
		// After the checkbox, whose words reach to the end of the row, so that
		// this is the hit on top where the two meet.
		if b.h264Help.Valid() {
			state.paintHelpIcon(canvas, hitDialogH264Help, m.H264Note, b.h264Help.Rect())
		}
		if b.fullscreenDisplay.Valid() {
			state.rememberHostControl(hitDialogFullscreenDisplay, b.fullscreenDisplay.Rect())
		}
		if b.allMonitorsHelp.Valid() {
			state.paintHelpIcon(canvas, hitDialogAllMonitorsHelp, m.AllMonitorsNote, b.allMonitorsHelp.Rect())
		}
		state.paintHelpIcon(canvas, hitDialogRawNTLMHelp, m.RawNTLMNote, b.rawNTLMHelp.Rect())
		state.paintHelpIcon(canvas, hitDialogLegacyTLSHelp, m.LegacyTLSNote, b.legacyTLSHelp.Rect())
		state.paintHelpIcon(canvas, hitDialogTLSOnlyHelp, m.TLSOnlyNote, b.tlsOnlyHelp.Rect())
		state.paintHelpIcon(canvas, hitDialogStandardSecurityHelp, m.StandardSecurityNote, b.standardSecurityHelp.Rect())
		if b.sharedBrowse.Valid() {
			state.rememberHostControl(hitSharedFolderBrowse, b.sharedBrowse.Rect())
		}
	}
}

// declareHostVNCRows lays out the switches of a VNC or RDP host: connecting
// through SSH, sharing the clipboard, showing the picture without the bars
// around it and, for RDP, asking Windows for its console (administrative)
// session, playing remote sound, choosing Standard RDP Security and allowing
// the legacy TLS suites.
func (state *State) declareHostVNCRows() {
	editor, m := &state.editor, state.messages.Desktop
	b := &editor.form.vncBody
	*b = hostVNCRowsBody{}
	viaLabel, routed := m.ViaSSH, state.desktopRouteConfigured()
	if routed {
		viaLabel = m.ViaSSHRouted
	}
	ui.Column().Fill().Children(func() {
		if routed {
			state.declareDialogCheckDisabled(hitDialogViaSSH, viaLabel, editor.viaSSH, 4, 0)
		} else {
			state.declareDialogCheck(hitDialogViaSSH, viaLabel, editor.viaSSH, 4, 0)
		}
		if editor.protocol == protocolVNC {
			state.declareDialogCheck(hitDialogReadOnly, m.ReadOnly, editor.readOnly, 12, 0)
		}
		if editor.protocol == protocolVNC && editor.readOnly {
			state.declareDialogCheckDisabled(hitDialogClipboard, m.ShareClipboard, false, 12, 0)
		} else {
			state.declareDialogCheck(hitDialogClipboard, m.ShareClipboard, editor.clipboard, 12, 0)
		}
		state.declareDialogCheck(hitDialogChromeless, m.HideBars, editor.chromeless, 12, 0)
		if editor.protocol == protocolVNC {
			state.declareDialogCheck(hitDialogShowLocalPointer, m.ShowLocalPointer, editor.showLocalPointer, 12, 0)
		}
		if editor.protocol == protocolSPICE {
			state.declareDialogCheck(hitDialogSpiceTLS, m.SpiceTLS, editor.spiceTLS, 12, 0)
		}
		if editor.protocol == protocolRDP {
			for _, row := range rdpSwitches {
				if row.id.IsZero() {
					state.declareAlternateShellRow()
					state.declareSharedFolderRow()
					state.declareSharedDrives()
					continue
				}
				if row.id == hitDialogAllMonitors && state.showFullscreenDisplayChoice() {
					state.declareFullscreenDisplayChoice(b)
					continue
				}
				label := row.label(m)
				if row.id == hitDialogH264 && !editor.rdpGraphicsEnabled() {
					// Retain the host's preference for when it returns to accelerated graphics.
					state.declareDialogCheckDisabled(row.id, label, false, 12, 0)
					continue
				}
				if row.help == nil {
					state.declareDialogCheck(row.id, label, row.checked(editor), 12, 0)
					continue
				}
				_, box := state.declareDialogCheckHelp(row.id, label, row.checked(editor), 12, 0)
				*row.help(b) = box
			}
		} else if editor.protocol == protocolVNC {
			state.declareDialogCheck(hitDialogVNCAuthOnly, m.AllowVNCAuthOnly, editor.vncAuthOnly, 12, 0)
			ui.Paragraph(m.VNCNegotiationHint, 3).FontSize(metrics.FontSizeS).LineHeight(18).Color(state.pal.muted).MarginSides(12, 0, 0, 0)
			if editor.viaSSH && !routed {
				ui.Paragraph(m.VNCTunnelCredentialsHint, 2).FontSize(metrics.FontSizeS).LineHeight(18).Color(state.pal.muted).MarginSides(8, 0, 0, 0)
			}
		}
		ui.Slot().Height(16)
		if editor.protocol == protocolVNC || editor.protocol == protocolRDP {
			state.declareDesktopQualityRows()
		}
	})
}

var containerTools = [...]string{"", "docker", "podman", "nerdctl", "crictl"}

func hostContainerTools(system sshconn.RemoteSystem) []string {
	if system == sshconn.SystemWindows {
		return containerTools[:len(containerTools)-1]
	}
	return containerTools[:]
}

func containerToolLabel(tool, automatic string) string {
	switch tool {
	case "":
		return automatic
	case "docker":
		return "Docker"
	case "podman":
		return "Podman"
	default:
		return tool
	}
}

func (state *State) ftpEncryptionChoice(rowHeight float32, value *ftpclient.TLSMode) ui.Box {
	tools := state.messages.Tools
	return hostFormChoice(tools.FTPEncryption, rowHeight, value, []ftpclient.TLSMode{ftpclient.TLSRequired, ftpclient.TLSImplicit, ftpclient.TLSOff}, func(mode ftpclient.TLSMode) string {
		switch mode {
		case ftpclient.TLSImplicit:
			return tools.FTPImplicit
		case ftpclient.TLSOff:
			return tools.FTPPlain
		}
		return tools.FTPExplicit
	})
}
