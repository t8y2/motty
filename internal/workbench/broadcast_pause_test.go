package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func TestBroadcastPauseExcludesOneConnectionAndResumes(t *testing.T) {
	state, world, _, shell1 := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	second := connect(t, state, world)
	second.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell2 := second.shell(t)
	shell2.say("\x1b[0m")
	state.Wake()
	if len(state.sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(state.sessions))
	}
	firstSession, secondSession := &state.sessions[0], &state.sessions[1]
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := canvas.HitBounds(hitPaneBroadcastPauseList.At(int(secondSession.ID))); !ok {
		t.Fatal("paused-capable broadcast control missing from the pane bar")
	}

	state.typed(firstSession, []byte("a"))
	if got := shell1.typed(); !strings.HasSuffix(got, "a") {
		t.Fatalf("first shell input = %q, want it to receive a", got)
	}
	if got := shell2.typed(); !strings.HasSuffix(got, "a") {
		t.Fatalf("second shell input = %q, want it to receive the broadcast a", got)
	}

	state.Click(hitPaneBroadcastPauseList.At(int(secondSession.ID)))
	if state.broadcasting(secondSession.ID) || !state.broadcastParticipates(secondSession.ID) {
		t.Fatalf("second pane broadcasting=%v participates=%v after pause, want paused participant", state.broadcasting(secondSession.ID), state.broadcastParticipates(secondSession.ID))
	}
	state.typed(firstSession, []byte("b"))
	if got := shell1.typed(); !strings.HasSuffix(got, "b") {
		t.Fatalf("first shell input = %q, want b", got)
	}
	if got := shell2.typed(); !strings.HasSuffix(got, "a") || strings.HasSuffix(got, "b") {
		t.Fatalf("second shell input = %q, paused connection must not receive b", got)
	}

	state.typed(secondSession, []byte("c"))
	if got := shell2.typed(); !strings.HasSuffix(got, "c") {
		t.Fatalf("second shell input = %q, want its own typing c", got)
	}
	if got := shell1.typed(); strings.HasSuffix(got, "c") {
		t.Fatalf("first shell input = %q, paused connection must not broadcast c", got)
	}

	state.Click(hitPaneBroadcastPauseList.At(int(secondSession.ID)))
	if !state.broadcasting(secondSession.ID) {
		t.Fatal("second pane did not resume broadcasting")
	}
	state.typed(firstSession, []byte("d"))
	if got := shell2.typed(); !strings.HasSuffix(got, "d") {
		t.Fatalf("second shell input = %q, want resumed broadcast d", got)
	}

	// Stopping a tab broadcast that is not active must not drop a paused pane
	// from a window-wide broadcast.
	state.clearBroadcast()
	state.broadcastAll = true
	state.toggleBroadcastPause(secondSession.ID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), false)
	if !state.broadcastPausedSession(secondSession.ID) {
		t.Fatal("clearing an inactive tab broadcast dropped a paused pane from the window broadcast")
	}
}

func TestSinglePaneToolbarOffersBroadcastPause(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.broadcastAll = true
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := canvas.HitBounds(hitBroadcastPause); !ok {
		t.Fatal("single-pane toolbar missing broadcast pause control")
	}
	state.Click(hitBroadcastPause)
	if !state.broadcastPausedSession(state.activeSessionID) {
		t.Fatal("toolbar broadcast control did not pause the active connection")
	}
}
