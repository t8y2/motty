package workbench

import (
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// quickConnectHits is the place of the quick connect dialog's controls.
var quickConnectHits = tree.Feature("quick-connect")

var (
	hitQuickConnectAddress = tree.ID(quickConnectHits, "address")
	hitQuickConnectUser    = tree.ID(quickConnectHits, "user")
	hitQuickConnectPort    = tree.ID(quickConnectHits, "port")
	hitQuickConnectClose   = tree.ID(quickConnectHits, "close")
	hitQuickConnectCancel  = tree.ID(quickConnectHits, "cancel")
	hitQuickConnectSubmit  = tree.ID(quickConnectHits, "submit")
)

// quickConnectProtocols are the connection types an address and port can name.
// A serial device, WSL and ADB are not reached by host and port, and Mosh is an
// SSH transport rather than a protocol of its own.
var quickConnectProtocols = [...]hostConnectionType{connectionSSH, connectionTelnet, connectionVNC, connectionRDP}

// quickConnectDialog is a one-off connection typed into the toolbar: where to
// connect, how to reach it, and who to log in as. Nothing is saved as a host.
type quickConnectDialog struct {
	address  text.Editor
	user     text.Editor
	port     text.Editor
	protocol hostConnectionType
	// protocolBefore is the protocol the port field was last brought in step
	// with, so a switch replaces only the port the dialog filled in itself.
	protocolBefore hostConnectionType
	// portEditCursor is the port editor's revision after the dialog last filled
	// the field. An edit past it, even one that retypes the default, means the
	// user chose the port and the address's own port no longer overrides it.
	portEditCursor uint64

	addressField, userField, portField dialogField
	protocolRow                        ui.FormFieldState
}

// openQuickConnect resets the dialog and shows it.
func (state *State) openQuickConnect() {
	state.quickConnect = quickConnectDialog{protocol: connectionSSH, protocolBefore: connectionSSH}
	state.quickConnect.port.Insert(quickConnectDefaultPort(connectionSSH))
	state.quickConnect.portEditCursor = state.quickConnect.port.TrackEdits()
	state.dialogError = ""
	state.modal = modalQuickConnect
}

// quickConnectDefaultPort is the port a connection type uses when its address
// names none.
func quickConnectDefaultPort(kind hostConnectionType) string {
	return strconv.Itoa(int(Host{Protocol: kind.protocol()}.defaultPort()))
}

// quickConnectProtocolChanged brings the port field to the new protocol's
// default when it still holds the previous one. A port the user typed stays.
func (state *State) quickConnectProtocolChanged() {
	dialog := &state.quickConnect
	previous := dialog.protocolBefore
	if previous == dialog.protocol {
		return
	}
	current := strings.TrimSpace(dialog.port.String())
	if current == "" || current == quickConnectDefaultPort(previous) {
		dialog.port = text.Editor{}
		dialog.port.Insert(quickConnectDefaultPort(dialog.protocol))
		dialog.portEditCursor = dialog.port.TrackEdits()
	}
	dialog.protocolBefore = dialog.protocol
}

// quickConnectPortEdited reports whether the user changed the port field since
// the dialog last filled it. The edit journal sees a value retyped to the same
// default too, which comparing the text cannot.
func quickConnectPortEdited(dialog *quickConnectDialog) bool {
	_, cursor, tracked := dialog.port.EditsSince(dialog.portEditCursor, nil)
	if !tracked {
		// The journal was not kept or expired; fall back to the text.
		return strings.TrimSpace(dialog.port.String()) != quickConnectDefaultPort(dialog.protocol)
	}
	return cursor != dialog.portEditCursor
}

// clickQuickConnect handles the dialog's buttons; a click on a field only moves
// focus, which the runtime already did.
func (state *State) clickQuickConnect(id gfx.ID) {
	switch id {
	case hitQuickConnectClose, hitQuickConnectCancel:
		state.modal = modalNone
		state.dialogError = ""
		state.quickConnect = quickConnectDialog{}
	case hitQuickConnectSubmit:
		state.submitQuickConnect()
	}
}

// submitQuickConnect reads the form and opens the connection it names.
func (state *State) submitQuickConnect() {
	dialog := &state.quickConnect
	messages := state.messages
	address := strings.TrimSpace(dialog.address.String())
	if address == "" {
		state.dialogError = messages.ErrAddressRequired
		return
	}
	user := strings.TrimSpace(dialog.user.String())
	// A quick connection names its protocol in the dialog and a password in the
	// login prompt, so a URL scheme or a password in the userinfo has no place
	// here: taking it as a username would persist the password in the session.
	if strings.Contains(address, "://") {
		state.dialogError = messages.QuickConnectURLUnsupported
		return
	}
	if at := strings.LastIndex(address, "@"); at >= 0 {
		typedUser := address[:at]
		if strings.Contains(typedUser, ":") {
			state.dialogError = messages.QuickConnectURLUnsupported
			return
		}
		if user == "" {
			user = typedUser
		}
		address = address[at+1:]
	}
	if strings.Contains(user, ":") {
		state.dialogError = messages.QuickConnectURLUnsupported
		return
	}
	host, addressPort, err := splitHostPort(address)
	if err != nil || !validHost(host) {
		state.dialogError = messages.QuickConnectInvalidAddress
		return
	}
	port := Host{Protocol: dialog.protocol.protocol()}.defaultPort()
	fieldPort := strings.TrimSpace(dialog.port.String())
	// A port written into the address wins over the one the dialog filled in,
	// but not over a port the user edited, even when it equals the default.
	if addressPort != "" && !quickConnectPortEdited(dialog) {
		fieldPort = addressPort
	}
	if fieldPort != "" {
		value, err := strconv.Atoi(fieldPort)
		if err != nil || value < 1 || value > 65535 {
			state.dialogError = messages.ErrPortInvalid
			return
		}
		port = uint16(value)
	}
	protocol := dialog.protocol.protocol()
	if protocol == protocolRDP && user == "" {
		// A remote desktop never asks for the Windows login itself, so a typed
		// target has to name it.
		state.dialogError = messages.Desktop.ErrRDPUser
		return
	}
	parsed := connection{
		target:           target{user: user, host: host, port: port},
		protocol:         protocol,
		explicitProtocol: true,
	}
	state.modal = modalNone
	state.dialogError = ""
	state.quickConnect = quickConnectDialog{}
	state.connectParsed(parsed)
}

// quickConnectKey makes Enter in a field or on the button connect, except
// while an input method is composing: that Enter confirms the composition and
// belongs to the input method, so it is consumed without submitting.
func (state *State) quickConnectKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalQuickConnect || event.Key != gfx.KeyEnter || event.Repeat {
		return gfx.EventResult{}, false
	}
	switch event.Target {
	case hitQuickConnectAddress, hitQuickConnectUser, hitQuickConnectPort, hitQuickConnectSubmit:
	default:
		return gfx.EventResult{}, false
	}
	if editor := state.EditorFor(event.Target); editor != nil {
		if _, composing := editor.Composition(); composing {
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	state.submitQuickConnect()
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// declareQuickConnectDialog declares the quick connect dialog of the workbench
// page.
func (state *State) declareQuickConnectDialog() {
	messages := state.messages
	dialog := &state.quickConnect
	theme := ui.PageTheme()
	row := dialogRowHeight(theme)
	// No scrim dismiss: a press beside the form must not discard what was typed.
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *theme, viewport, 460, messages.QuickConnectDescription,
		4*row+withError(0, state.dialogError))
	box := ui.Dialog(ui.DialogSpec{
		Title: messages.QuickConnect, Description: messages.QuickConnectDescription,
		Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitQuickConnectClose, InitialFocusID: hitQuickConnectAddress,
	})
	box.Body(func() {
		dialog.addressField.declare(state, &dialog.address, dialogFieldSpec{
			ID: hitQuickConnectAddress, Label: messages.FieldAddress,
			Placeholder: messages.QuickConnectAddressPlaceholder, Height: row,
		})
		ui.FormField(&dialog.protocolRow, messages.QuickConnectProtocol).FillWidth().Height(row).Children(func() {
			selector := ui.Select(&dialog.protocol, quickConnectProtocols[:], state.hostConnectionChoiceLabel).
				Label(messages.QuickConnectProtocol).FillWidth().Height(theme.Metrics.ControlHeight)
			if selector.Changed() {
				ui.After(state.quickConnectProtocolChanged)
			}
		})
		dialog.portField.declare(state, &dialog.port, dialogFieldSpec{
			ID: hitQuickConnectPort, Label: messages.FieldPort,
			Placeholder: quickConnectDefaultPort(dialog.protocol), Height: row,
		})
		dialog.userField.declare(state, &dialog.user, dialogFieldSpec{
			ID: hitQuickConnectUser, Label: messages.FieldUser,
			Placeholder: messages.QuickConnectUserPlaceholder, Height: row,
		})
		if state.dialogError != "" {
			ui.Paragraph(state.dialogError, 0).FontSize(theme.Metrics.FontSizeS).
				Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(18)
		}
	})
	box.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitQuickConnectCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitQuickConnectSubmit, Label: messages.Connect},
		)
	})
}
