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

	addressField, userField, portField dialogField
	protocolRow                        ui.FormFieldState
}

// openQuickConnect resets the dialog and shows it.
func (state *State) openQuickConnect() {
	state.quickConnect = quickConnectDialog{protocol: connectionSSH, protocolBefore: connectionSSH}
	state.quickConnect.port.Insert(quickConnectDefaultPort(connectionSSH))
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
	}
	dialog.protocolBefore = dialog.protocol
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
	if at := strings.LastIndex(address, "@"); at >= 0 {
		if user == "" {
			user = address[:at]
		}
		address = address[at+1:]
	}
	host, addressPort, err := splitHostPort(address)
	if err != nil || !validHost(host) {
		state.dialogError = messages.QuickConnectInvalidAddress
		return
	}
	port := Host{Protocol: dialog.protocol.protocol()}.defaultPort()
	fieldPort := strings.TrimSpace(dialog.port.String())
	// A port written into the address wins over the default the dialog filled
	// in, but not over a port the user typed into the port field.
	if addressPort != "" && (fieldPort == "" || fieldPort == quickConnectDefaultPort(dialog.protocol)) {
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
func (state *State) declareQuickConnectDialog(c ui.C) {
	messages := state.messages
	dialog := &state.quickConnect
	theme := c.Theme()
	row := dialogRowHeight(theme)
	// No scrim dismiss: a press beside the form must not discard what was typed.
	viewport := dialogViewport(c)
	height := dialogContentHeight(c.Canvas(), *theme, viewport, 460, messages.QuickConnectDescription,
		4*row+withError(0, state.dialogError))
	box := ui.Dialog(c, ui.DialogSpec{
		Title: messages.QuickConnect, Description: messages.QuickConnectDescription,
		Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitQuickConnectClose, InitialFocusID: hitQuickConnectAddress,
	})
	box.Body(func() {
		dialog.addressField.declare(c, state, &dialog.address, dialogFieldSpec{
			ID: hitQuickConnectAddress, Label: messages.FieldAddress,
			Placeholder: messages.QuickConnectAddressPlaceholder, Height: row,
		})
		ui.FormField(c, &dialog.protocolRow, messages.QuickConnectProtocol).FillWidth().Height(row).Children(func() {
			selector := ui.Select(c, &dialog.protocol, quickConnectProtocols[:], state.hostConnectionChoiceLabel).
				Label(messages.QuickConnectProtocol).FillWidth().Height(theme.Metrics.ControlHeight)
			if selector.Changed() {
				c.After(state.quickConnectProtocolChanged)
			}
		})
		dialog.portField.declare(c, state, &dialog.port, dialogFieldSpec{
			ID: hitQuickConnectPort, Label: messages.FieldPort,
			Placeholder: quickConnectDefaultPort(dialog.protocol), Height: row,
		})
		dialog.userField.declare(c, state, &dialog.user, dialogFieldSpec{
			ID: hitQuickConnectUser, Label: messages.FieldUser,
			Placeholder: messages.QuickConnectUserPlaceholder, Height: row,
		})
		if state.dialogError != "" {
			ui.Paragraph(c, state.dialogError, 0).FontSize(theme.Metrics.FontSizeS).
				Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(18)
		}
	})
	box.Footer(func() {
		state.dialogActionFooter(c,
			components.ButtonAction{ID: hitQuickConnectCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitQuickConnectSubmit, Label: messages.Connect},
		)
	})
}
