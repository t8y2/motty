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

func TestHostCardConnectionLabel(t *testing.T) {
	state := newTestState(t, Options{})
	for _, tc := range []struct {
		host Host
		want string
	}{
		{Host{Protocol: protocolSSH, User: "deploy", target: "web:22"}, "deploy@web:22"},
		{Host{Protocol: protocolRDP, target: "desktop:3389"}, "desktop:3389"},
		{Host{Protocol: protocolVNC, User: "deploy", target: "via deploy@web"}, "via deploy@web"},
	} {
		if got := state.hostCardConnection(tc.host); got != tc.want {
			t.Errorf("host card = %q, want %q", got, tc.want)
		}
	}
}

// The list subtitle is the account a host signs in as, or a protocol name when
// a host signs in to nothing (RDP/SPICE/VNC without a user, ADB, Web). The
// privacy mode's user mask covers the whole subtitle line, so no host keeps a
// readable subtitle while its neighbours are blurred.
func TestHostPrivacyMasksHostSubtitles(t *testing.T) {
	state := newTestState(t, Options{})
	// Hide the protocol column so protocol names can only come from the
	// subtitle line this test guards.
	state.hostFields.hideProtocol = true
	state.systemUser = "fallbackuser"
	addStreamHost(state, Host{Label: "Alpha", Address: "198.51.100.12", Port: 5900, Protocol: protocolSPICE})
	addStreamHost(state, Host{Label: "Bravo", Address: "198.51.100.13", Port: 5900, Protocol: protocolSPICE, ViaSSH: true, User: "tunneluser"})
	addStreamHost(state, Host{Label: "Charlie", Address: "198.51.100.14", Port: 5900, Protocol: protocolSPICE, ViaSSH: true})
	addStreamHost(state, Host{Label: "Delta", Address: "198.51.100.10", User: "rdpuser", Protocol: protocolRDP})
	addStreamHost(state, Host{Label: "Echo", Address: "198.51.100.11", Protocol: protocolRDP})
	addStreamHost(state, Host{Label: "Foxtrot", Address: "198.51.100.15", Port: 5900, Protocol: protocolVNC})
	addStreamHost(state, Host{Label: "Golf", Address: "198.51.100.16", Port: 5900, Protocol: protocolVNC, ViaSSH: true})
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
			if canvasTextContains(canvas, protocol) {
				t.Errorf("list: masked protocol subtitle %q is painted as text", protocol)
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
