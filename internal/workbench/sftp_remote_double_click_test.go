package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestRemoteDoubleClickExternal(t *testing.T) {
	check := func(t *testing.T, state *State, session *Session, view *sftpView) {
		t.Helper()
		if !state.edits.opening.active {
			t.Fatal("double click did not start an external edit")
		}
		waitSFTPWorkspace(t, state, func() bool { return state.editForRemoteView(view, session.ID, "/home/test/notes.txt") != nil })
		if len(state.fileWindows.documents) != 0 {
			t.Fatal("also opened a built-in editor")
		}
	}
	t.Run("panel", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		state.options.OpenPath = func(string) error { return nil }
		state.clickFilesSettings(hitSettingsRemoteExternal)
		view := session.files
		index := sftpRowIndex(t, view, "notes.txt")
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: contextID(hitSFTPEntryList.At(index - view.first))})
		check(t, state, session, view)
	})
	t.Run("workspace", func(t *testing.T) {
		state, _, w, _, tab, _, _ := openSFTPWorkspaceFixture(t)
		state.options.OpenPath = func(string) error { return nil }
		state.restoreSFTPSettings(savedState{SFTPRemoteExternal: true})
		w.activateEntry(1, rowIndexOnSide(t, w, 1, "notes.txt"), true)
		check(t, state, &tab.session, tab.view)
	})
}

func TestRemoteDoubleClickKeepsBuiltInOpen(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		external, doubleClick bool
	}{
		{"default double click", false, true},
		{"explicit open", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
			state.sftpRemoteExternal = tc.external
			w.activateEntry(1, rowIndexOnSide(t, w, 1, "notes.txt"), tc.doubleClick)
			if state.edits.opening.active || len(state.fileWindows.documents) != 1 {
				t.Fatal("expected only the built-in editor")
			}
		})
	}
}

func TestRemoteDoubleClickStillNavigatesDirectories(t *testing.T) {
	state, _, w, _, tab, _, _ := openSFTPWorkspaceFixture(t)
	state.sftpRemoteExternal = true
	w.activateEntry(1, rowIndexOnSide(t, w, 1, "docs"), true)
	waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && tab.folder().path == "/home/test/docs" })
}
