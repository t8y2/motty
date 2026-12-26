//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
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
		case "Administrator · rdp://192.0.2.14":
			connection = label.Bounds
		}
	}
	if name.Width == 0 || protocol.Width == 0 || connection.Width == 0 {
		t.Fatalf("incomplete card: name=%v protocol=%v connection=%v", name, protocol, connection)
	}
	if protocol.Y+protocol.Height > connection.Y || connection.X+connection.Width <= protocol.X || protocol.X < name.X+name.Width || protocol.X+protocol.Width > check.Bounds.X {
		t.Fatalf("protocol must fit between title and checkbox: name=%v protocol=%v connection=%v check=%v", name, protocol, connection, check.Bounds)
	}
}
