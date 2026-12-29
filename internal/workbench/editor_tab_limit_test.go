package workbench

import (
	"fmt"
	"testing"
)

func TestEditorTabLimitSharesCapacityWithNotesAndPendingReads(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.notes.list = append(state.notes.list, savedNote{ID: "a", Title: "First"}, savedNote{ID: "b", Title: "Second"})
	state.restoreSFTPSettings(savedState{EditorTabLimit: 2})
	state.openNoteWindow("a")
	note := state.activeDocumentTabWindow()
	if note == nil || note.note == nil {
		t.Fatal("first note did not open")
	}

	view := session.files
	location := view.path + "/notes.txt"
	state.openFileWindow(view, location, false)
	// The read has not been pumped yet. It already occupies the last slot.
	state.openNoteWindow("b")
	notices := state.fileNotices.items
	if len(notices) != 1 || notices[0].detail != fmt.Sprintf(state.messages.FileWindow.TooManyFmt, 2) {
		t.Fatalf("expected the shared limit while a file loads, got %+v", notices)
	}
	waitSFTP(t, state, session, func(*sftpView) bool {
		return len(state.documentTabs) == 2 && state.documentTabs[1].ready
	})
	file := state.documentTabs[1]
	if file.location != location {
		t.Fatalf("second tab = %q, want %q", file.location, location)
	}

	state.clickFilesSettings(hitSettingsEditorTabLimitMinus)
	state.openNoteWindow("a")
	if state.activeDocumentTabWindow() != note {
		t.Fatal("could not revisit the note above the new limit")
	}
	state.openFileWindow(view, location, false)
	if state.activeDocumentTabWindow() != file || len(state.documentTabs) != 2 || len(state.fileNotices.items) != len(notices) {
		t.Fatal("lowering the limit must preserve existing tabs and allow reuse without warning")
	}
	state.requestCloseDocumentTab(file)
	state.openFileWindow(view, location, false)
	if len(state.fileWindows.documents) != 1 || len(state.fileNotices.items) != len(notices)+1 {
		t.Fatal("the remaining note should fill the reduced limit")
	}
	state.requestCloseDocumentTab(note)
	state.openNoteWindow("b")
	if d := state.activeDocumentTabWindow(); d == nil || d.note == nil || d.note.id != "b" {
		t.Fatal("closing the last tab did not release capacity")
	}
}

func TestEditorTabLimitCanExceedDefaultAndResetWithoutClosingTabs(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.restoreSFTPSettings(savedState{})
	for i := range defaultEditorTabLimit + 1 {
		id := fmt.Sprintf("note-%d", i)
		state.notes.list = append(state.notes.list, savedNote{ID: id, Title: id})
		state.openNoteWindow(id)
	}
	if len(state.documentTabs) != defaultEditorTabLimit {
		t.Fatalf("old settings opened %d tabs, want the default limit", len(state.documentTabs))
	}
	state.clickFilesSettings(hitSettingsEditorTabLimitPlus)
	state.openNoteWindow(fmt.Sprintf("note-%d", defaultEditorTabLimit))
	if len(state.documentTabs) != defaultEditorTabLimit+1 {
		t.Fatal("raising the limit did not allow the next tab")
	}
	state.restoreSettingsDefaults(settingsFiles, settingsTabNone)
	if len(state.documentTabs) != defaultEditorTabLimit+1 || state.snapshot().EditorTabLimit != defaultEditorTabLimit {
		t.Fatal("reset should restore the default and leave existing tabs open")
	}
}
