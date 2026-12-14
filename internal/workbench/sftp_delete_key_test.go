package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The detached file window has offered Delete on a selected row for a long
// time; the docked panel must not send the user back to the toolbar. A plain
// press opens the same confirmed delete the toolbar button opens.
func TestDockedSFTPPanelDeletesTheSelectedRowWithDelete(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	view.sftpFolder.listRowsScope = hitSFTPEntryList
	index := sftpRowIndex(t, view, "docs")
	row := hitSFTPEntryList.At(index)
	clickSFTPRow(t, state, view, "docs")

	result, handled := state.sftpKey(gfx.KeyEvent{Target: row, Key: gfx.KeyDelete})
	if !handled || !result.Handled {
		t.Fatal("Delete on a selected SFTP row was not handled")
	}
	if view.dialog != sftpDialogDelete {
		t.Fatalf("Delete did not open the delete dialog: dialog=%v", view.dialog)
	}
	if len(view.dialogEntries) == 0 || view.dialogEntries[0].Name != "docs" {
		t.Fatalf("delete dialog targets %+v, want docs", view.dialogEntries)
	}

	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "docs") < 0
	})
}

// Delete keeps its text-editing meaning off the file list: a press in the
// path field must neither open a delete dialog nor swallow the key.
func TestDockedSFTPPanelDeleteDoesNotActOutsideTheFileList(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	view.sftpFolder.listRowsScope = hitSFTPEntryList
	clickSFTPRow(t, state, view, "docs")

	result, handled := state.sftpKey(gfx.KeyEvent{Target: hitSFTPPathEdit, Key: gfx.KeyDelete})
	if handled || result.Handled {
		t.Fatal("Delete in the path field was claimed by the file panel")
	}
	if view.dialog != sftpDialogNone {
		t.Fatalf("Delete in the path field opened a dialog: %v", view.dialog)
	}

	// A modified press on a row is not a plain Delete either.
	result, handled = state.sftpKey(gfx.KeyEvent{Target: hitSFTPEntryList.At(0), Key: gfx.KeyDelete, Modifiers: gfx.ModifierShift})
	if handled || result.Handled {
		t.Fatal("Shift+Delete on a row was claimed by the file panel")
	}
	if view.dialog != sftpDialogNone {
		t.Fatalf("Shift+Delete opened a dialog: %v", view.dialog)
	}
}
