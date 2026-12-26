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

func TestReopenLocalTabWorkspaceIdentity(t *testing.T) {
	for _, kind := range []string{"template", "temporary"} {
		t.Run(kind, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			closeShells(t, state)
			tab, panes := createEmptyWorkspace(t, state, 2)
			layout := DefaultWorkspaceLayout(2)
			state.managedWorkspaceLayouts[tab] = layout
			temporary := kind == "temporary"
			if temporary {
				state.temporaryWorkspaceLayouts[tab] = layout
			}
			for _, pane := range panes {
				state.bindWorkspaceSession(tab, pane, localHost("Local"), "")
			}
			state.rebuildTabOptions()
			state.closeWorkspace(tab)
			state.reopenLocalTab()

			id := state.deck.ActiveWorkspace()
			identity := state.workspaceIdentity(id)
			if !identity.managed || !identity.managedLayout.Equal(layout) || identity.temporary != temporary ||
				temporary && !identity.temporaryLayout.Equal(layout) {
				t.Errorf("lost %s workspace identity: %+v", kind, identity)
			}
			if len(state.workspaceTabs) != 1 || state.workspaceTabs[0].Title != "Workspace" || state.workspaceTabs[0].Named {
				t.Errorf("workspace title changed: %+v", state.workspaceTabs)
			}
			if state.canSaveWorkspace(id) != temporary {
				t.Error("wrong save-as-template availability")
			}
		})
	}
}

func TestReopenLocalTabTerminalNames(t *testing.T) {
	for _, tc := range []struct {
		title string
		names []string
	}{
		{"Frontend", []string{"Frontend"}},
		{"Project", []string{"Server", "Worker", ""}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			names := tc.names
			state := newTestState(t, testOptions(t))
			closeShells(t, state)
			tab, panes := createEmptyWorkspace(t, state, len(names))
			for i, pane := range panes {
				session := state.bindWorkspaceSession(tab, pane, localHost("Local"), "")
				if names[i] != "" {
					state.openTerminalRename(session)
					state.tabRename.editor.Insert(names[i])
					state.clickTabRenameDialog(hitTabRenameSubmit)
				}
			}
			if len(panes) > 1 {
				state.applyTabRename(tab, tc.title)
			}
			state.closeWorkspace(tab)
			state.reopenLocalTab()
			reopened := state.deck.Panes(state.deck.ActiveWorkspace(), nil)
			if len(reopened) != len(names) {
				t.Fatalf("reopened %d panes, want %d", len(reopened), len(names))
			}
			for i, pane := range reopened {
				session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
				if !ok || session.customTitle != (names[i] != "") || names[i] != "" && session.Title != names[i] {
					t.Errorf("pane %d did not preserve custom title %q", i, names[i])
				}
			}
			if got := state.workspaceTabs[0].Title; got != tc.title {
				t.Errorf("tab title = %q, want %q", got, tc.title)
			}
		})
	}
}
