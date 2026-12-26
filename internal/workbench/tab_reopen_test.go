package workbench

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReopenLocalTabFromPalette(t *testing.T) {
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	tab, panes := createEmptyWorkspace(t, state, 1)
	session := state.bindWorkspaceSession(tab, panes[0], localHost("Local"), "")
	dir := realTempDir(t)
	session.setStartDirectory(dir)
	state.applyTabRename(tab, "Frontend")
	state.requestCloseSession(session.ID)
	if len(state.sessions) != 0 {
		t.Fatal("last pane did not close")
	}
	state.openCommandPalette()
	state.executeCommandPalette(commandPaletteRow(t, state, hitReopenLocalTab))
	if len(state.sessions) != 1 || localDirOf(t, &state.sessions[0]) != dir || state.sessions[0].Title != "Frontend" {
		t.Fatal("reopen did not restore the closed local tab")
	}
	state.openCommandPalette()
	if paletteLists(state, state.messages.ReopenLocalTab) {
		t.Fatal("offered to reopen the same tab twice")
	}
}

func TestReopenLocalTabSplit(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.localStart = localStartRemember
	closeShells(t, state)
	other, otherPanes := createEmptyWorkspace(t, state, 1)
	state.bindWorkspaceSession(other, otherPanes[0], localHost("Other"), "").setStartDirectory(realTempDir(t))
	tab, panes := createEmptyWorkspace(t, state, 2)
	dir := filepath.Join(realTempDir(t), "frontend app")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(realTempDir(t), "gone")
	state.bindWorkspaceSession(tab, panes[0], localHost("Local"), "").setStartDirectory(dir)
	state.bindWorkspaceSession(tab, panes[1], localHost("Local"), "").setStartDirectory(missing)
	state.rebuildTabOptions()
	state.closeWorkspace(tab)
	state.tabMenu = tabMenu{workspace: other}
	state.chooseTabMenu(hitReopenLocalTab)
	reopened := state.deck.Panes(state.deck.ActiveWorkspace(), nil)
	if len(reopened) != 2 || len(state.sessions) != 3 {
		t.Fatal("expected one new split tab")
	}
	for i, want := range []string{dir, ""} {
		session, ok := state.sessionByIDPointer(uint32(reopened[i].SessionID))
		if !ok || localDirOf(t, session) != want {
			t.Errorf("pane %d did not start in %q", i, want)
		}
	}
}

func TestReopenLocalTabOnlyAfterManualClose(t *testing.T) {
	state := newTestState(t, testOptions(t))
	tab, panes := createEmptyWorkspace(t, state, 2)
	state.bindWorkspaceSession(tab, panes[0], localHost("Local"), "")
	remote := state.bindWorkspaceSession(tab, panes[1], testWorkspaceHost("Remote", "example.com"), "")
	state.rebuildTabOptions()
	state.rememberClosedLocalTab(tab)
	state.requestCloseSession(remote.ID)
	if err := state.deck.SetLocked(tab, true); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	state.closeWorkspace(tab)
	state.clickCloseTabsDialog(hitTabsCloseCancel)
	if len(state.closedLocalTabs) != 0 {
		t.Fatal("recorded a mixed tab, individual split or canceled close")
	}
	state.closeWorkspace(tab)
	state.clickCloseTabsDialog(hitTabsCloseConfirm)
	if len(state.closedLocalTabs) != 1 {
		t.Fatal("confirmed close did not record exactly one local tab")
	}
}

func TestReopenLocalTabsInReverseOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	first, second := realTempDir(t), realTempDir(t)
	for _, dir := range []string{first, second} {
		tab, panes := createEmptyWorkspace(t, state, 1)
		state.bindWorkspaceSession(tab, panes[0], localHost("Local"), "").setStartDirectory(dir)
		state.rebuildTabOptions()
		state.closeWorkspace(tab)
	}
	for _, want := range []string{second, first} {
		state.reopenLocalTab()
		session, ok := state.sessionByIDPointer(state.activeSessionID)
		if !ok || localDirOf(t, session) != want {
			t.Fatalf("expected the next closed tab in %q", want)
		}
	}
}
