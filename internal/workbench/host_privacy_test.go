package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func canvasTextContains(canvas *gfx.Canvas, value string) bool {
	for _, text := range canvas.Texts() {
		if strings.Contains(text.Value, value) {
			return true
		}
	}
	return false
}

// A SPICE or VNC host reached over SSH shows the SSH login under its name, so
// the privacy mode's user mask must cover it, as it does any other account. A
// direct SPICE or VNC host shows only its protocol there, and keeps it visible
// like RDP hosts that sign in to nothing.
func TestHostPrivacyMasksSpiceTunnelLogin(t *testing.T) {
	state := newTestState(t, Options{})
	state.systemUser = "fallbackuser"
	addStreamHost(state, Host{Label: "Demo SPICE", Address: "198.51.100.12", Port: 5900, Protocol: protocolSPICE})
	addStreamHost(state, Host{Label: "Demo SPICE tunnel", Address: "198.51.100.13", Port: 5900, Protocol: protocolSPICE, ViaSSH: true, User: "tunneluser"})
	addStreamHost(state, Host{Label: "Demo SPICE default login", Address: "198.51.100.14", Port: 5900, Protocol: protocolSPICE, ViaSSH: true})
	addStreamHost(state, Host{Label: "Demo RDP", Address: "198.51.100.10", User: "rdpuser", Protocol: protocolRDP})
	addStreamHost(state, Host{Label: "Demo RDP bare", Address: "198.51.100.11", Protocol: protocolRDP})
	addStreamHost(state, Host{Label: "Demo VNC", Address: "198.51.100.15", Port: 5900, Protocol: protocolVNC})
	addStreamHost(state, Host{Label: "Demo VNC default login", Address: "198.51.100.16", Port: 5900, Protocol: protocolVNC, ViaSSH: true})
	spice := state.messages.Desktop.ProtocolSPICE
	protocols := []string{spice, state.messages.Desktop.ProtocolRDP, state.messages.Desktop.ProtocolVNC}
	accounts := []string{"tunneluser", "fallbackuser", "rdpuser"}

	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		return &canvas
	}

	state.hostView = hostViewList
	canvas := paint()
	for _, value := range append(append([]string{}, protocols...), accounts...) {
		if !containsCanvasText(canvas, value) {
			t.Errorf("privacy off: list subtitle %q is not painted", value)
		}
	}

	// Switching the mask on repaints the same rows with the accounts hidden.
	state.hostPrivacy = hostPrivacyState{enabled: true, maskUser: true}
	for _, view := range []hostViewMode{hostViewList, hostViewGrid} {
		state.hostView = view
		canvas = paint()
		for _, account := range accounts {
			if canvasTextContains(canvas, account) {
				t.Errorf("view %d: masked login %q is painted as text", view, account)
			}
		}
		if view != hostViewList {
			continue
		}
		for _, protocol := range protocols {
			if !containsCanvasText(canvas, protocol) {
				t.Errorf("list: protocol subtitle %q is hidden", protocol)
			}
		}
	}

	// And switching it off brings them back.
	state.hostPrivacy.enabled = false
	state.hostView = hostViewList
	canvas = paint()
	for _, account := range accounts {
		if !containsCanvasText(canvas, account) {
			t.Errorf("privacy off again: %q is not painted", account)
		}
	}
}
