//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ftpclient"
)

func TestHostGridProtocolLeavesConnectionLineFree(t *testing.T) {
	state := newTestState(t, Options{})
	state.hostView = hostViewGrid
	// The longer account used to elide the end of the address in a
	// three-column grid. The adjacent card has the same protocol badge.
	host := addStreamHost(state, Host{Label: "Staging", Protocol: protocolRDP, Address: "192.0.2.14", User: "Administrator"})
	addStreamHost(state, Host{Label: "Build", Protocol: protocolRDP, Address: "192.0.2.12", User: "admin"})
	addStreamHost(state, Host{Label: "Development", Address: "192.0.2.13", User: "ops"})
	view := gridPageWindow(t, state, gfx.Size{Width: 1280, Height: 800})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	checkID := hitHostCheckList.At(int(host.ID))
	revealHostGridCheckbox(t, view, checkID)
	snapshot := view.Snapshot()
	check, ok := hitByIDSnapshot(snapshot.Hits, checkID)
	if !ok {
		t.Fatal("missing checkbox on hovered card")
	}
	card, ok := hitByIDSnapshot(snapshot.Hits, hitHostList.At(int(host.ID)))
	if !ok {
		t.Fatal("missing host card")
	}
	var name, protocol, connection gfx.Rect
	for _, label := range snapshot.Texts {
		if !pointInRect(label.Bounds.X, label.Bounds.Y, card.Bounds) {
			continue
		}
		switch label.Value {
		case host.Label:
			name = label.Bounds
		case "RDP":
			protocol = label.Bounds
		case "Administrator · 192.0.2.14":
			connection = label.Bounds
		}
	}
	if name.Width == 0 || protocol.Width == 0 || connection.Width == 0 {
		t.Fatalf("incomplete card: name=%v protocol=%v connection=%v", name, protocol, connection)
	}
	if protocol.X < name.Right()+8 || protocol.Bottom() > check.Bounds.Y || connection.Right() > check.Bounds.X || protocol.X < check.Bounds.X-8 || protocol.X > check.Bounds.Right() {
		t.Fatalf("unexpected trailing column: name=%v protocol=%v connection=%v check=%v card=%v", name, protocol, connection, check.Bounds, card.Bounds)
	}
}

func TestHostCardTargetKeepsDistinctConnectionDetails(t *testing.T) {
	for _, tc := range []struct {
		host Host
		want string
	}{
		{Host{Protocol: protocolRDP, Address: "display", Port: 3390}, "display:3390"},
		{Host{Protocol: protocolVNC, Address: "display"}, "display"},
		{Host{Protocol: protocolSPICE, Address: "desktop"}, "desktop"},
		{Host{Protocol: protocolTelnet, Address: "switch"}, "switch"},
		{Host{Protocol: protocolFTP, Address: "files", FTPMode: ftpclient.TLSImplicit}, "files"},
		{Host{Protocol: protocolFTP, Address: "files", FTPMode: ftpclient.TLSImplicit, Port: 21}, "files:21"},
		{Host{Protocol: protocolRDP, Address: "2001:db8::1", Port: 3390}, "[2001:db8::1]:3390"},
		{Host{Protocol: protocolRDP, Address: "desktop", ViaSSH: true}, "rdp+ssh://desktop"},
		{Host{Protocol: protocolVNC, Address: "desktop", ViaSSH: true, User: "ops"}, "vnc+ssh://ops@desktop"},
		{Host{Protocol: protocolWeb, Address: "https://example.test/path"}, "https://example.test/path"},
	} {
		h := tc.host
		h.normalizeEndpoint()
		h.finish()
		if got := hostCardTarget(h); got != tc.want {
			t.Errorf("card target for %q = %q, want %q", h.target, got, tc.want)
		}
	}
}

func TestHostGridNarrowCardKeepsPortAndTagsClearOfCheckbox(t *testing.T) {
	state := newTestState(t, Options{})
	state.hostView = hostViewGrid
	host := addStreamHost(state, Host{Label: "Integration gateway west deployment", Address: "gateway-west.example.test", User: "operations", Port: 65535, Tags: "test, lab, prod"})
	addStreamHost(state, Host{Label: "Second", Address: "192.0.2.11"})
	addStreamHost(state, Host{Label: "Third", Address: "192.0.2.12"})
	view := gridPageWindow(t, state, gfx.Size{Width: 1130, Height: 720})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	id := hitHostCheckList.At(int(host.ID))
	revealHostGridCheckbox(t, view, id)
	snapshot := view.Snapshot()
	card, ok := hitByIDSnapshot(snapshot.Hits, hitHostList.At(int(host.ID)))
	if !ok {
		t.Fatal("missing narrow card")
	}
	check, ok := hitByIDSnapshot(snapshot.Hits, id)
	if !ok {
		t.Fatal("missing checkbox")
	}
	var title, protocol, connection, tag gfx.Rect
	for _, label := range snapshot.Texts {
		if !pointInRect(label.Bounds.X, label.Bounds.Y, card.Bounds) {
			continue
		}
		switch {
		case strings.HasPrefix(label.Value, "Integration") && strings.HasSuffix(label.Value, "…"):
			title = label.Bounds
		case label.Value == "SSH":
			protocol = label.Bounds
		case strings.HasSuffix(label.Value, ":65535"):
			connection = label.Bounds
		case label.Value == "test":
			tag = label.Bounds
		}
	}
	if title.Width == 0 || protocol.Width == 0 || connection.Width == 0 || tag.Width == 0 {
		t.Fatalf("missing narrow card text: card=%v title=%v protocol=%v connection=%v tag=%v", card.Bounds, title, protocol, connection, tag)
	}
	if title.Right() > protocol.X || protocol.Bottom() > check.Bounds.Y || connection.Right() > tag.X || tag.Right() > check.Bounds.X {
		t.Fatalf("overlapping card content: title=%v protocol=%v connection=%v tag=%v check=%v", title, protocol, connection, tag, check.Bounds)
	}
}
