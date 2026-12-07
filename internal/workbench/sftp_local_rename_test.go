package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// beginLocalRename opens the inline name field on a local row, the way the
// panel's rename press does.
func beginLocalRename(t *testing.T, state *State, view *sftpView, name string) {
	t.Helper()
	clickSFTPLocalRow(t, state, view, name)
	state.Click(hitSFTPRename)
	if view.rename == nil || view.rename.editor.String() != name || !view.rename.local {
		t.Fatalf("local rename did not open the inline name field: %+v", view.rename)
	}
}

// submitLocalRenameField types name into the open field and presses Enter.
func submitLocalRenameField(t *testing.T, state *State, view *sftpView, name string) {
	t.Helper()
	view.rename.field.SetText(name)
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSFTPInlineRename}); !result.Handled {
		t.Fatal("Enter in the local name field was not handled")
	}
}

func localRowSelected(view *sftpView, name string) bool {
	index := sftpLocalRowIndexOrNegative(view, name)
	return index >= 0 && view.lfolder.rows[index].selected
}

func TestLocalRenameRenamesAFileAndSelectsItsNewName(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	notices := len(state.fileNotices.items)

	beginLocalRename(t, state, view, "report.txt")
	submitLocalRenameField(t, state, view, "summary.txt")

	if view.rename != nil {
		t.Fatal("the name field stayed open after a local rename")
	}
	if _, err := os.Stat(filepath.Join(dir, "summary.txt")); err != nil {
		t.Fatalf("the renamed file is not on disk: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("the old name is still on disk: %v", err)
	}
	if !localRowSelected(view, "summary.txt") {
		t.Fatalf("the new name is not the selected row: %q", view.status)
	}
	if sftpLocalRowIndexOrNegative(view, "report.txt") >= 0 {
		t.Fatal("the old name is still listed")
	}
	if !strings.Contains(view.status, "summary.txt") {
		t.Fatalf("rename status = %q", view.status)
	}
	if len(state.fileNotices.items) != notices+1 {
		t.Fatalf("a local rename did not announce its result: %d notices", len(state.fileNotices.items))
	}
	if last := state.fileNotices.items[len(state.fileNotices.items)-1]; last.kind != components.ToastSuccess {
		t.Fatalf("rename notice = %+v", last)
	}
}

func TestLocalRenameRenamesAFolder(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)

	beginLocalRename(t, state, view, "photos")
	submitLocalRenameField(t, state, view, "pictures")

	info, err := os.Stat(filepath.Join(dir, "pictures", "a.jpg"))
	if err != nil || info.IsDir() {
		t.Fatalf("the folder's contents did not move with it: %v", err)
	}
	if !localRowSelected(view, "pictures") {
		t.Fatal("the renamed folder is not the selected row")
	}
}

func TestLocalRenameWithOutsideClick(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	state.sftpRenameOnClick = true
	click := gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary}

	beginLocalRename(t, state, view, "report.txt")
	view.rename.field.SetText("Zeta.txt")
	if result := state.Pointer(click); !result.Handled || result.Focus != hitSFTPInlineRename || view.rename == nil {
		t.Fatal("an existing destination did not keep the name field focused")
	}
	view.rename.field.SetText("summary.txt")
	if result := state.Pointer(click); result.Handled || view.rename != nil {
		t.Fatal("a successful rename consumed the outside click or kept the field open")
	}
	if _, err := os.Stat(filepath.Join(dir, "summary.txt")); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSFTPRename)
	if view.rename == nil || view.rename.original != "summary.txt" {
		t.Fatal("could not start editing the renamed file")
	}
	view.rename.field.SetText("finished.txt")
	click.Target = hitSFTPListBackground
	state.Pointer(click)
	if view.rename != nil || selectedSFTPCount(view) != 0 || sftpRowNameIndex(view.lfolder.rows, "finished.txt") < 0 {
		t.Fatal("clicking the empty list did not confirm the name and clear the selection")
	}
}

// A name that is already there is refused before the filesystem is asked:
// os.Rename would replace a file instead of reporting the conflict.
func TestLocalRenameRefusesATakenName(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	notices := len(state.fileNotices.items)

	beginLocalRename(t, state, view, "report.txt")
	submitLocalRenameField(t, state, view, "Zeta.txt")

	if view.rename == nil || !view.rename.field.Invalid {
		t.Fatal("a taken name closed the field instead of explaining it")
	}
	if _, err := os.Stat(filepath.Join(dir, "report.txt")); err != nil {
		t.Fatalf("the refused rename moved the file: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir, "Zeta.txt")); err != nil || info.Size() != 1 {
		t.Fatalf("the refused rename changed the existing file: %+v, %v", info, err)
	}
	if len(state.fileNotices.items) != notices+1 {
		t.Fatalf("the conflict was not announced: %d notices", len(state.fileNotices.items))
	}
	if last := state.fileNotices.items[len(state.fileNotices.items)-1]; last.kind != components.ToastError ||
		!strings.Contains(last.detail, state.messages.SFTPErrDirectoryExists) {
		t.Fatalf("conflict notice = %+v", last)
	}
}

// A path in the name escapes the folder the entry lives in, so it is the same
// refusal the server-side field gives.
func TestLocalRenameRefusesAPathInsteadOfAName(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)

	beginLocalRename(t, state, view, "report.txt")
	submitLocalRenameField(t, state, view, "photos/report.txt")

	if view.rename == nil || !view.rename.field.Invalid {
		t.Fatal("a path was accepted as a local name")
	}
	if _, err := os.Stat(filepath.Join(dir, "photos", "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("the refused name moved the file: %v", err)
	}
}

// The local panel offers rename where the server's does: in its menu, in its
// action bar for one entry, and on F2 over a row.
func TestLocalRenameIsOfferedByTheMenuTheBarAndF2(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")

	if rows := sftpMenuRowIDs(state.sftpMenuRows(session, view)); !rows[hitSFTPMenuRename] {
		t.Fatal("a local selection has no rename action in its menu")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, contextID(hitSFTPRename)); !ok {
		t.Fatal("the local panel's rename button is not painted")
	}
	view.rename = nil
	index := sftpLocalRowIndexOrNegative(view, "report.txt")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: sftpListRowID(t, &view.lfolder, index)}); !result.Handled {
		t.Fatal("F2 did not reach the local row")
	}
	if view.rename == nil || view.rename.editor.String() != "report.txt" {
		t.Fatalf("F2 did not open the local name field: %+v", view.rename)
	}
	// A local terminal's panel has no worker of the server's at all, and this
	// computer's files are still renamed there.
	view.rename = nil
	worker := view.worker
	view.worker = nil
	defer func() { view.worker = worker }()
	if !state.beginSFTPRename(view) {
		t.Fatal("a local rename needed the server's worker")
	}
}

// The draft belongs to the side it was opened on: the server holds a row of the
// same name here, and it must not wear the local field.
func TestLocalRenameDraftStaysOnItsSide(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, dir)
	beginLocalRename(t, state, view, "notes.txt")

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitSFTPInlineRename); !ok {
		t.Fatal("the local row did not paint the name field")
	}
	state.Click(hitSFTPPaneToggle)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitSFTPInlineRename); ok {
		t.Fatal("the server's row of the same name painted the local draft")
	}
	if view.rename != nil {
		t.Fatal("the local draft survived the panel leaving its side")
	}
}
