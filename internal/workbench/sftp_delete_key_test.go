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

// A marquee drag starts on the list background, which keeps the keyboard:
// Delete must act on the rows the drag selected the same way it does after a
// click on a row.
func TestDockedSFTPPanelDeletesMarqueeSelectionWithDelete(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	driver := sftpPathFocusDriver(t, state)
	list := hitOf(t, driver, hitSFTPListBackground)
	view.clearSelection()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	x := list.Bounds.X + 40
	bottom := list.Bounds.Y + list.Bounds.Height - 6
	firstRow := list.Bounds.Y + 8
	if err := driver.Press(x, bottom, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x, bottom-20); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x, firstRow); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x, firstRow, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if got := selectedSFTPCount(view); got != len(view.rows) {
		t.Fatalf("the marquee drag selected %d rows, want %d", got, len(view.rows))
	}
	if got := driver.Snapshot().Focused; got != hitSFTPListBackground {
		t.Fatalf("the marquee drag left the focus on %v, want the list background", got)
	}
	if err := driver.Key(gfx.KeyDelete, 0); err != nil {
		t.Fatal(err)
	}
	if view.dialog != sftpDialogDelete {
		t.Fatalf("Delete after a marquee selection did not open the delete dialog: dialog=%v", view.dialog)
	}
	if len(view.dialogEntries) != len(view.rows) {
		t.Fatalf("the delete dialog targets %d entries, want the %d dragged rows", len(view.dialogEntries), len(view.rows))
	}
}
