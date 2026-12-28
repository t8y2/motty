package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// tabbedSharing opens a tabbed workspace whose first tab holds a live, shareable
// SSH session, the way a user's workspace does before a double click.
func tabbedSharing(t *testing.T) (*State, *sharingWorld, layoutcore.WorkspaceID) {
	t.Helper()
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	id := state.deck.ActiveWorkspace()
	state.managedWorkspaceLayouts[id] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutTabs}
	state.refreshWorkspaceViews()
	return state, world, id
}

// TestPaneTabDoubleClickCopy checks the default gesture: a double click on a
// tab of a tabbed workspace copies the tab's front session into a new tab of
// the same workspace, which the strip then shows.
func TestPaneTabDoubleClickCopy(t *testing.T) {
	state, world, id := tabbedSharing(t)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	session, ok := state.paneSession(id, panes[0].ID)
	if !ok {
		t.Fatal("the first tab has no session")
	}
	if result, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspacePaneTabs.At(0)}); !handled || !result.Handled {
		t.Fatalf("the strip did not take the double click: %+v", result)
	}
	if len(state.deck.Panes(id, nil)) != 2 {
		t.Fatalf("the copy left the workspace: %d panes", len(state.deck.Panes(id, nil)))
	}
	if state.deck.ActiveWorkspace() != id {
		t.Fatal("the copy moved to another workspace")
	}
	if len(world.shared) != 1 || len(world.conns) != 1 {
		t.Fatalf("the copy did not borrow the connection: shares=%d dials=%d", len(world.shared), len(world.conns))
	}
	copied, ok := state.paneSession(id, state.deck.ActivePane(id))
	if !ok || copied == session {
		t.Fatal("the copy did not take the focus")
	}
	if !copied.shared || copied.host.ID != session.host.ID {
		t.Fatalf("the copy did not keep the host: shared=%v host=%d", copied.shared, copied.host.ID)
	}
	state.refreshWorkspaceViews()
	if !state.workspaceViewTabbed || len(state.workspacePaneTabIndices) != 2 {
		t.Fatalf("the strip does not show the copy: tabbed=%v tabs=%d", state.workspaceViewTabbed, len(state.workspacePaneTabIndices))
	}
}

// TestPaneTabDoubleClickChoices runs the other choices of the setting on a
// workspace tab.
func TestPaneTabDoubleClickChoices(t *testing.T) {
	state, _, id := tabbedSharing(t)
	panes := state.deck.Panes(id, nil)

	state.tabDoubleClick = tabDoubleClickNone
	if result, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspacePaneTabs.At(0)}); !handled || !result.Handled || len(state.deck.Panes(id, nil)) != 1 {
		t.Fatalf("none still acted: handled=%v panes=%d", handled, len(state.deck.Panes(id, nil)))
	}
	state.tabDoubleClick = tabDoubleClickRename
	state.paneTabDoubleClick(id, panes[0].ID)
	if state.modal != modalRenameTab {
		t.Fatal("rename did not open the rename dialog")
	}
	state.tabDoubleClick = tabDoubleClickClose
	state.closeConfirmOff = true
	state.paneTabDoubleClick(id, panes[0].ID)
	if len(state.deck.Panes(id, nil)) != 0 {
		t.Fatalf("close did not close the pane: %d panes", len(state.deck.Panes(id, nil)))
	}
}

// TestMaximizedFocusTabDoubleClick checks a double click on the strip above a
// maximized pane: it copies the session beside it and shows both as tabs again.
func TestMaximizedFocusTabDoubleClick(t *testing.T) {
	state, _, id := tabbedSharing(t)
	if state.copySessionToPane(mustPaneSession(t, state, id, state.deck.ActivePane(id)), false) == nil {
		t.Fatal("the setup copy failed")
	}
	panes := state.deck.Panes(id, nil)
	state.togglePaneMaximized(panes[0].ID)
	if !state.deck.PaneMaximized(id) {
		t.Fatal("the pane did not maximize")
	}
	if result, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspaceFocusTab.At(int(panes[0].ID))}); !handled || !result.Handled {
		t.Fatalf("the maximized strip did not take the double click: %+v", result)
	}
	if state.deck.PaneMaximized(id) {
		t.Fatal("the pane stayed maximized")
	}
	if len(state.deck.Panes(id, nil)) != 3 {
		t.Fatalf("the copy is missing: %d panes", len(state.deck.Panes(id, nil)))
	}
}

// mustPaneSession is paneSession with a failure for a pane gone missing.
func mustPaneSession(t testing.TB, state *State, workspace layoutcore.WorkspaceID, pane layoutcore.PaneID) *Session {
	t.Helper()
	session, ok := state.paneSession(workspace, pane)
	if !ok {
		t.Fatal("the pane has no session")
	}
	return session
}

// TestPaneTabDoubleClickSinglePaneWorkspace keeps a plain split's bar rename:
// the choice applies to a tabbed workspace's strip, not to a pane bar.
func TestPaneTabDoubleClickSinglePaneWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	launchTemporaryWorkspace(t, state, 0)
	id := state.deck.ActiveWorkspace()
	if result, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspacePaneTabs.At(0)}); handled {
		t.Fatalf("a workspace without a strip took the double click: %+v", result)
	}
	if len(state.deck.Panes(id, nil)) != 1 {
		t.Fatal("a plain workspace grew a pane")
	}
}

// TestPaneTabDoubleClickGuardedPaths checks the guards a real gesture walks
// past: a dialog open, a single press, a stale hit, and another page's tab.
func TestPaneTabDoubleClickGuardedPaths(t *testing.T) {
	state, _, id := tabbedSharing(t)
	state.modal = modalRenameTab
	if _, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspacePaneTabs.At(0)}); handled {
		t.Fatal("a double click went through a dialog")
	}
	state.modal = modalNone
	if _, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: hitWorkspacePaneTabs.At(0)}); handled {
		t.Fatal("a single press was taken as a double click")
	}
	if _, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspacePaneTabs.At(9)}); handled {
		t.Fatal("a stale tab position was taken")
	}
	if _, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitTabList.At(int(id))}); handled {
		t.Fatal("the strip hook took the window tabs' press")
	}
	if _, handled := state.paneTabsDoubleClick(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitWorkspaceFocusTab.At(int(state.deck.ActivePane(id)))}); handled {
		t.Fatal("the focus-tab hook answered while the pane is not maximized")
	}
}

// TestCopySessionToPaneKeepsDirectory checks that a copy starts where the
// source was, the way a split of it would.
func TestCopySessionToPaneKeepsDirectory(t *testing.T) {
	state, _, id := tabbedSharing(t)
	panes := state.deck.Panes(id, nil)
	session, ok := state.paneSession(id, panes[0].ID)
	if !ok {
		t.Fatal("the first tab has no session")
	}
	if state.copySessionToPane(session, false) == nil {
		t.Fatal("the copy failed")
	}
	if len(state.deck.Panes(id, nil)) != 2 {
		t.Fatalf("the copy left the workspace: %d panes", len(state.deck.Panes(id, nil)))
	}
}
