package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostsPanelClickFocusesOpenTerminal(t *testing.T) {
	state, world, _, _ := liveSession(t)
	first := state.activeSessionID
	state.Click(hitHosts)
	state.Click(hitHostList.At(2))
	connect(t, state, world)
	state.startupReuse = false
	state.hostsPanel.open = true
	state.hostsPanel.stale = true

	clickHost := func(id uint32) {
		t.Helper()
		canvas, _ := paintedTexts(state)
		for _, hit := range canvas.Hits() {
			if host, ok := state.hostsPanelHostFromHit(hit.ID); ok && host.ID == id {
				var pass gfx.Canvas
				pass.BeginEventPass(hit.ID, gfx.ClickInfo{})
				state.Paint(&pass, gfx.Size{Width: 1400, Height: 900})
				pass.EndEventPass()
				pass.RunAfterPaint()
				return
			}
		}
		t.Fatalf("no session manager row for host %d", id)
	}
	if state.activeSessionID == first {
		t.Fatal("expected another terminal in front")
	}
	clickHost(state.sessions[0].HostID)
	if state.activeSessionID != first || len(state.sessions) != 2 {
		t.Fatalf("click selected session %d of %d, want %d of 2", state.activeSessionID, len(state.sessions), first)
	}
	clickHost(state.hosts[2].ID)
	if state.activeSessionID != first || len(state.sessions) != 2 || state.hostsPanel.selected != state.hosts[2].ID {
		t.Fatal("click on an unopened host should only select its row")
	}
}
