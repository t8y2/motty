package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// pressAt presses the topmost hit the painted frame has at x, y, as the window
// would report it.
func pressAt(t *testing.T, state *State, canvas *gfx.Canvas, x, y float32, button gfx.PointerButton, clicks int) gfx.EventResult {
	t.Helper()
	hits := canvas.Hits()
	for i := len(hits) - 1; i >= 0; i-- {
		hit := hits[i]
		if hit.Block || hit.ID.IsZero() || !pointInRect(x, y, hit.Bounds) {
			continue
		}
		return state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: button, ClickCount: clicks,
			Target: hit.ID, X: x, Y: y, Viewport: state.viewport,
		})
	}
	t.Fatalf("nothing is hittable at %v, %v", x, y)
	return gfx.EventResult{}
}

// pressPaneBar presses the empty middle of the bar of the pane showing
// sessionID.
func pressPaneBar(t *testing.T, state *State, sessionID uint32, button gfx.PointerButton, clicks int) gfx.EventResult {
	t.Helper()
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	pane, ok := state.paneForSession(sessionID)
	if !ok {
		t.Fatalf("session %d has no pane", sessionID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(state.viewport), pane.Bounds)
	return pressAt(t, state, canvas, bounds.X+bounds.Width/2, bounds.Y+infoBarHeight/2, button, clicks)
}

// pressHit presses the middle of the painted control id.
func pressHit(t *testing.T, state *State, id gfx.ID, button gfx.PointerButton) gfx.EventResult {
	t.Helper()
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	hit := panelHit(t, canvas, id)
	return pressAt(t, state, canvas, hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2, button, 1)
}

func TestPaneTitleRightClickTargetsItsConnection(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := &state.sessions[0]
	if state.activeSessionID == background.ID {
		t.Fatal("the first pane should be in the background")
	}
	background.phase = sshconn.PhaseClosed
	background.term.ended = true
	result := pressPaneBar(t, state, background.ID, gfx.PointerButtonSecondary, 1)
	if !result.Handled || !state.terminalMenu.open || state.terminalMenu.session != background.ID || state.activeSessionID != background.ID {
		t.Fatalf("right click opened menu=%+v, active=%d, result=%+v", state.terminalMenu, state.activeSessionID, result)
	}
	// A closed connection is offered Connect, which dials again without asking.
	clickPageMenuRow(t, state, state.messages.SessionReconnect)
	if state.modal != modalNone || background.phase == sshconn.PhaseClosed {
		t.Fatalf("Connect did not dial again: modal=%v phase=%v", state.modal, background.phase)
	}
}

// The keyboard follows the pane the title named: the bar is not focusable, so
// the press has to hand the keys to that pane's terminal, where they stay once
// the menu is dismissed.
func TestPaneTitleRightClickMovesTheKeyboardToItsConnection(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := &state.sessions[0]
	previous, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || previous.ID == background.ID {
		t.Fatal("the first pane should be in the background")
	}
	result := pressPaneBar(t, state, background.ID, gfx.PointerButtonSecondary, 1)
	want := state.paneIdentity(background, state.paneGroundFocus(background))
	if want.IsZero() || result.Focus != want {
		t.Fatalf("right click focused %v, want the terminal of session %d (%v)", result.Focus, background.ID, want)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: result.Focus})
	if state.terminalMenu.open {
		t.Fatal("Escape did not close the menu")
	}
	if typed := state.terminalPageSession(result.Focus); typed == nil || typed.ID != background.ID || state.activeSessionID != background.ID {
		t.Fatalf("keys after the menu reach session %v, active %d, want %d", typed, state.activeSessionID, background.ID)
	}
}

func TestPaneTitleReconnectAsksForALiveConnection(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := &state.sessions[0]
	background.phase = sshconn.PhaseConnected
	pressPaneBar(t, state, background.ID, gfx.PointerButtonSecondary, 1)
	if !state.terminalMenu.open || state.terminalMenu.session != background.ID {
		t.Fatalf("right click opened menu=%+v", state.terminalMenu)
	}
	clickPageMenuRow(t, state, state.messages.MenuReconnect)
	if state.modal != modalSessionLink || state.sessionLink.session != background.ID || state.sessionLink.disconnect {
		t.Fatalf("Reconnect did not ask first: modal=%v link=%+v", state.modal, state.sessionLink)
	}
}

// paneTabsWorkspace opens a workspace of two connections as tabs, the first one
// active, each titled so its tab can be found.
func paneTabsWorkspace(t *testing.T) (*State, *Session, *Session) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	workspaceID := launchTemporaryWorkspace(t, state, 0, 1)
	state.managedWorkspaceLayouts[workspaceID] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutTabs}
	state.Resize(gfx.Size{Width: 1400, Height: 900})
	first, second := &state.sessions[0], &state.sessions[1]
	first.Title, second.Title = "first tab", "second tab"
	state.ActivatePane(first.ID)
	return state, first, second
}

// paneTab is the painted tab of a tabbed workspace labelled title.
func paneTab(t *testing.T, state *State, title string) (*gfx.Canvas, gfx.Hit) {
	t.Helper()
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && hit.Label == title {
			return canvas, hit
		}
	}
	t.Fatalf("no pane tab is labelled %q", title)
	return nil, gfx.Hit{}
}

func TestWorkspacePaneTabRightClickTargetsItsConnection(t *testing.T) {
	state, _, second := paneTabsWorkspace(t)
	canvas, tab := paneTab(t, state, second.Title)
	result := pressAt(t, state, canvas, tab.Bounds.X+tab.Bounds.Width/2, tab.Bounds.Y+tab.Bounds.Height/2, gfx.PointerButtonSecondary, 1)
	if !result.Handled || !state.terminalMenu.open || state.terminalMenu.session != second.ID || state.activeSessionID != second.ID {
		t.Fatalf("pane tab menu=%+v, active=%d, want %d", state.terminalMenu, state.activeSessionID, second.ID)
	}
	if typed := state.terminalPageSession(result.Focus); typed == nil || typed.ID != second.ID {
		t.Fatalf("pane tab focused %v, want the terminal of session %d", result.Focus, second.ID)
	}
}

// A tab holding a split stands for the pane it last focused, not its first.
func TestWorkspacePaneTabRightClickTargetsTheTabFocus(t *testing.T) {
	state, first, second := paneTabsWorkspace(t)
	openHostInSplit(t, state, 3, layoutcore.Horizontal)
	focused := state.activeSessionID
	if focused == first.ID || focused == second.ID {
		t.Fatal("the split did not open a third connection")
	}
	state.ActivatePane(second.ID)
	canvas, tab := paneTab(t, state, first.Title)
	pressAt(t, state, canvas, tab.Bounds.X+tab.Bounds.Width/2, tab.Bounds.Y+tab.Bounds.Height/2, gfx.PointerButtonSecondary, 1)
	if !state.terminalMenu.open || state.terminalMenu.session != focused || state.activeSessionID != focused {
		t.Fatalf("split tab menu=%+v, active=%d, want its focus %d", state.terminalMenu, state.activeSessionID, focused)
	}
}

// Tabs the workbench declares itself name their position in their own scope;
// any other control over the strip is not a tab, whatever its item number.
func TestWorkspacePaneTabRightClickTakesOnlyTabHits(t *testing.T) {
	state, _, second := paneTabsWorkspace(t)
	_, tab := paneTab(t, state, second.Title)
	press := func(target gfx.ID) {
		state.terminalMenu.open = false
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, ClickCount: 1, Target: target,
			X: tab.Bounds.X + tab.Bounds.Width/2, Y: tab.Bounds.Y + tab.Bounds.Height/2, Viewport: state.viewport,
		})
	}
	press(hitPaneBarCloseList.At(1))
	if state.terminalMenu.open {
		t.Fatalf("another control over the strip opened the menu for %d", state.terminalMenu.session)
	}
	press(hitWorkspacePaneTabs.At(1))
	if !state.terminalMenu.open || state.terminalMenu.session != second.ID {
		t.Fatalf("a workbench tab hit opened menu=%+v, want %d", state.terminalMenu, second.ID)
	}
}

func TestMaximizedPaneTabRightClickTargetsItsConnection(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := state.sessions[0].ID
	active, ok := state.paneForSession(state.activeSessionID)
	if !ok {
		t.Fatal("the active session has no pane")
	}
	state.togglePaneMaximized(active.ID)
	pane, ok := state.paneForSession(background)
	if !ok {
		t.Fatal("the background session has no pane")
	}
	result := pressHit(t, state, hitWorkspaceFocusTab.At(int(pane.ID)), gfx.PointerButtonSecondary)
	if !result.Handled || !state.terminalMenu.open || state.terminalMenu.session != background || state.activeSessionID != background {
		t.Fatalf("maximized tab menu=%+v, active=%d, want %d", state.terminalMenu, state.activeSessionID, background)
	}
	if typed := state.terminalPageSession(result.Focus); typed == nil || typed.ID != background {
		t.Fatalf("maximized tab focused %v, want the terminal of session %d", result.Focus, background)
	}
}

// The right-click menu must leave the bar's primary press to the pane drag and
// the double-click rename it had before.
func TestPaneBarStillDragsAndRenames(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := state.sessions[0].ID
	pressPaneBar(t, state, background, gfx.PointerButtonPrimary, 1)
	if !state.tabDrag.pressed || state.tabDrag.pane == 0 {
		t.Fatalf("pressing a pane bar did not start a pane drag: %+v", state.tabDrag)
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Viewport: state.viewport})
	pressPaneBar(t, state, background, gfx.PointerButtonPrimary, 2)
	if state.modal != modalRenameTab || state.tabRename.session != background {
		t.Fatalf("double-clicking a pane bar did not rename it: modal=%v rename=%d", state.modal, state.tabRename.session)
	}
}

// A button in the bar keeps its own press: a right click on it is not the
// bar's menu.
func TestPaneBarButtonRightClickIsNotTheMenu(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := state.sessions[0].ID
	pressHit(t, state, hitPaneBarCloseList.At(int(background)), gfx.PointerButtonSecondary)
	if state.terminalMenu.open {
		t.Fatalf("a right click on a bar button opened the menu for %d", state.terminalMenu.session)
	}
}

// A remote desktop session owns a hidden terminal for its pane; a right click
// on its title must not offer the terminal menu that acts on that hidden screen.
func TestPaneTitleRightClickIgnoresDesktopPanes(t *testing.T) {
	state := threeVisiblePaneState(t)
	desktop := &state.sessions[0]
	desktop.desk = newDesktopView(&desktopNotesRecorder{followingDesktop: newFollowingDesktop(800, 600, false)}, false)
	pressPaneBar(t, state, desktop.ID, gfx.PointerButtonSecondary, 1)
	if state.terminalMenu.open {
		t.Fatalf("a desktop pane's title opened the terminal menu for %d", state.terminalMenu.session)
	}
}
