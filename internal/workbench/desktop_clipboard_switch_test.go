package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The status line's clipboard switch turns sharing on and off while a desktop
// runs, and saves the choice with the host, as the host editor's switch does.
func TestDesktopClipboardSwitchSharesAndSaves(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	host := Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, DesktopScale: desktopScaleStandard}
	state, session, server, _, _ := followStateOf(t, 1, true, size, host)
	if session.desk.clipboard {
		t.Fatal("a host that never shared starts sharing")
	}
	// Each paint into a canvas of its own: a canvas keeps the hits earlier
	// paints made, and this test reads the switch after it changed.
	paint := func() *gfx.Canvas {
		t.Helper()
		canvas := &gfx.Canvas{}
		canvas.SetPixelScale(1)
		state.Resize(size)
		canvas.BeginFrame()
		state.Paint(canvas, size)
		canvas.EndFrame()
		return canvas
	}
	id := state.paneIdentity(session, hitDesktopClipboard)

	canvas := paint()
	hit, ok := hitByID(canvas, id)
	if !ok || hit.Role != gfx.RoleCheckbox || hit.Checked {
		t.Fatalf("the status line's clipboard switch = %+v", hit)
	}
	state.Click(hit.ID)
	if !session.desk.clipboard || !server.sharedClipboard() {
		t.Fatalf("sharing the clipboard left the view at %v and the session at %v", session.desk.clipboard, server.sharedClipboard())
	}
	index := state.hostIndex(session.HostID)
	if index < 0 || !state.hosts[index].Clipboard {
		t.Fatalf("the host was saved with sharing = %v", index >= 0 && state.hosts[index].Clipboard)
	}

	hit, ok = hitByID(paint(), id)
	if !ok || !hit.Checked {
		t.Fatalf("the status line's clipboard switch after sharing = %+v", hit)
	}
	state.Click(hit.ID)
	if session.desk.clipboard || server.sharedClipboard() {
		t.Fatalf("turning sharing off left the view at %v and the session at %v", session.desk.clipboard, server.sharedClipboard())
	}
	if index := state.hostIndex(session.HostID); index < 0 || state.hosts[index].Clipboard {
		t.Fatalf("the host was saved with sharing = %v", index >= 0 && state.hosts[index].Clipboard)
	}
}
