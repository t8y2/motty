package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// Every pane in a split carries its close control on its own bar, wherever the
// keyboard is. Closing from the bar removes the pane the bar names and leaves
// the keyboard where it was; a shell that is still running asks first.
func TestSplitPaneBarClosesThePaneItNames(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	driver := paneDriver(t, state, size)
	first, second := &state.sessions[0], &state.sessions[1]
	// The new split is the active one; press the first pane's grid to put the
	// keyboard back there, as a user would.
	clickPaneGrid(t, state, driver, first)
	if state.activeSessionID != first.ID {
		t.Fatalf("the first pane did not become active: %d", state.activeSessionID)
	}

	// Both bars show the control at rest, with the pointer over neither of them.
	for _, session := range []*Session{first, second} {
		pane := paneBoundsOf(t, state, size, session)
		hit := hitOf(t, driver, hitPaneBarCloseList.At(int(session.ID)))
		if bar := (gfx.Rect{X: pane.X, Y: pane.Y, Width: pane.Width, Height: infoBarHeight}); !inside(hit.Bounds, bar) {
			t.Fatalf("session %d's close control %+v is outside its bar %+v", session.ID, hit.Bounds, bar)
		}
	}

	secondHit := hitOf(t, driver, hitPaneBarCloseList.At(int(second.ID)))
	if err := driver.Click(secondHit.Bounds.X+secondHit.Bounds.Width/2, secondHit.Bounds.Y+secondHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	// The second shell still runs, so the close asks before ending it.
	confirm := hitOf(t, driver, hitTabsCloseConfirm)
	if state.modal != modalCloseTabs || len(state.sessions) != 2 {
		t.Fatalf("closing a running pane went ahead: modal=%v sessions=%d", state.modal, len(state.sessions))
	}
	if err := driver.Click(confirm.Bounds.X+confirm.Bounds.Width/2, confirm.Bounds.Y+confirm.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if len(state.sessions) != 1 || state.sessions[0].ID != first.ID {
		t.Fatalf("after closing the second pane the sessions are %+v, want only %d", state.sessions, first.ID)
	}
	if state.activeSessionID != first.ID {
		t.Fatalf("closing a pane the keyboard was not in moved the keyboard to %d, want %d", state.activeSessionID, first.ID)
	}
}

// Splitting to another host opens an empty pane that has no session yet. Its
// bar still carries a close control so the user can dismiss the split without
// having to pick a host first.
func TestEmptySplitPaneBarClosesActiveEmptyPane(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	connect(t, state, world)
	firstID := state.activeSessionID

	state.splitToOtherHost(layoutcore.Horizontal)
	panes := state.Panes(nil)
	if len(panes) != 2 {
		t.Fatalf("panes after splitToOtherHost = %d, want 2", len(panes))
	}
	var emptyPane Pane
	for _, pane := range panes {
		if pane.SessionID == 0 {
			emptyPane = pane
		}
	}
	if emptyPane.ID == 0 || !emptyPane.Active {
		t.Fatalf("expected an active empty pane, got %+v", panes)
	}

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	driver := paneDriver(t, state, size)

	frame := state.workspacePixelBounds(size)
	paneRect := pixelBounds(frame, emptyPane.Bounds)
	bar := gfx.Rect{X: paneRect.X, Y: paneRect.Y, Width: paneRect.Width, Height: infoBarHeight}
	maxHit := hitOf(t, driver, hitPaneMaximizeList.At(int(emptyPane.ID)))
	closeHit := hitOf(t, driver, hitEmptyPaneBarCloseList.At(int(emptyPane.ID)))
	if !inside(closeHit.Bounds, bar) {
		t.Fatalf("empty pane close control %+v is outside its bar %+v", closeHit.Bounds, bar)
	}
	if closeHit.Bounds.X <= maxHit.Bounds.X {
		t.Fatalf("empty pane close control %+v should sit to the right of maximize %+v", closeHit.Bounds, maxHit.Bounds)
	}

	if err := driver.Click(closeHit.Bounds.X+closeHit.Bounds.Width/2, closeHit.Bounds.Y+closeHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalNone {
		t.Fatalf("closing an empty pane opened modal %v, want none", state.modal)
	}
	if got := state.Panes(nil); len(got) != 1 || got[0].SessionID != firstID {
		t.Fatalf("after closing empty pane, panes = %+v, want single pane for session %d", got, firstID)
	}
	if state.activeSessionID != firstID {
		t.Fatalf("activeSessionID = %d, want %d", state.activeSessionID, firstID)
	}
}

// Closing an inactive empty pane from its bar removes only that pane and keeps
// the keyboard in whichever pane was active.
func TestEmptySplitPaneBarClosesInactiveEmptyPaneWithoutMovingFocus(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	first := &state.sessions[0]
	state.splitToOtherHost(layoutcore.Horizontal)

	var emptyPane Pane
	for _, pane := range state.Panes(nil) {
		if pane.SessionID == 0 {
			emptyPane = pane
		}
	}
	if emptyPane.ID == 0 {
		t.Fatalf("expected an empty pane after splitToOtherHost, got %+v", state.Panes(nil))
	}

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	driver := paneDriver(t, state, size)

	clickPaneGrid(t, state, driver, first)
	if state.activeSessionID != first.ID {
		t.Fatalf("first pane did not become active: %d", state.activeSessionID)
	}

	closeHit := hitOf(t, driver, hitEmptyPaneBarCloseList.At(int(emptyPane.ID)))
	if err := driver.Click(closeHit.Bounds.X+closeHit.Bounds.Width/2, closeHit.Bounds.Y+closeHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := state.Panes(nil); len(got) != 2 {
		t.Fatalf("after closing inactive empty pane, panes = %d, want 2", len(got))
	}
	if state.activeSessionID != first.ID {
		t.Fatalf("closing inactive empty pane moved active session to %d, want %d", state.activeSessionID, first.ID)
	}
}
