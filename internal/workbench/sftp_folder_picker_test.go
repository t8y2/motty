package workbench

import (
	"os"
	"path"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// sftpPickerFixtureRemote adds the folders the picker tests browse: a hidden
// destination, a file that must not be offered, and a folder inside docs, so a
// listing that drops or admits either is visible.
func sftpPickerFixtureRemote(t *testing.T, remote *workbenchSFTPRemote) {
	t.Helper()
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: ".config", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "archive.tar", size: 3, mode: 0o644},
	)
	remote.entries["/home/test/docs"] = append(remote.entries["/home/test/docs"],
		workbenchFileInfo{name: "deep", mode: os.ModeDir | 0o755},
	)
	remote.mu.Unlock()
}

func sftpPickerNames(view *sftpView) []string {
	names := make([]string, len(view.picker.rows))
	for index := range view.picker.rows {
		names[index] = view.picker.rows[index].Name
	}
	return names
}

func assertSFTPPickerNames(t *testing.T, view *sftpView, want ...string) {
	t.Helper()
	if len(view.picker.rows) != len(want) {
		t.Fatalf("picker rows = %v, want %v", sftpPickerNames(view), want)
	}
	for index := range want {
		if view.picker.rows[index].Name != want[index] {
			t.Fatalf("picker rows = %v, want %v", sftpPickerNames(view), want)
		}
	}
}

// waitSFTPPicker pumps until the picker's listing settles at path.
func waitSFTPPicker(t *testing.T, state *State, session *Session, at string) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		state.Wake()
		view := session.files
		if view != nil && view.dialog == sftpDialogPickFolder && !view.picker.loading && view.picker.path == at {
			return
		}
		time.Sleep(time.Millisecond)
	}
	view := session.files
	if view == nil {
		t.Fatal("picker did not settle: no file view")
	}
	t.Fatalf("picker did not settle at %q: dialog=%d path=%q loading=%t err=%q rows=%v listID=%#x",
		at, view.dialog, view.picker.path, view.picker.loading, view.picker.err, sftpPickerNames(view), view.picker.listID)
}

// enterSFTPPickerFolder double-clicks the named row through the real List
// route and waits for the folder it opens.
func enterSFTPPickerFolder(t *testing.T, state *State, session *Session, driver *app.Driver, target string) {
	t.Helper()
	view := session.files
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	index := -1
	for i := range view.picker.rows {
		if view.picker.rows[i].Name == target {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatalf("picker has no row %q: %v", target, sftpPickerNames(view))
	}
	rowID := view.picker.rowsScope.At(index)
	if rowID.IsZero() {
		t.Fatal("the picker did not paint its rows")
	}
	parent := view.picker.path
	hit := hitOf(t, driver, rowID)
	if err := driver.DoubleClick(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	waitSFTPPicker(t, state, session, path.Join(parent, target))
}

func TestMoveDialogBrowsesRemoteFoldersAndMovesIntoTheChosenOne(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	sftpPickerFixtureRemote(t, remote)

	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPMove)
	if view.dialog != sftpDialogMove || view.dialogEditor.String() != "/home/test" {
		t.Fatalf("move dialog = %d, field %q", view.dialog, view.dialogEditor.String())
	}
	state.Click(hitSFTPFolderBrowse)
	if view.dialog != sftpDialogPickFolder {
		t.Fatalf("Browse left the dialog at %d", view.dialog)
	}
	waitSFTPPicker(t, state, session, "/home/test")
	// Folders only, hidden ones included: a destination browser must reach
	// ~/.config, and a file is not a destination.
	assertSFTPPickerNames(t, view, ".config", "docs")
	if view.path != "/home/test" || sftpRowIndexOrNegative(view, "notes.txt") < 0 {
		t.Fatal("browsing moved the panel behind the dialog")
	}

	driver := sftpPathFocusDriver(t, state)
	enterSFTPPickerFolder(t, state, session, driver, "docs")
	assertSFTPPickerNames(t, view, "deep")

	// Up returns to the folder above.
	state.Click(hitSFTPPickerUp)
	waitSFTPPicker(t, state, session, "/home/test")
	// The breadcrumb for /home/test is the last one before docs.
	enterSFTPPickerFolder(t, state, session, driver, "docs")
	state.Click(hitSFTPPickerCrumbs.At(2))
	waitSFTPPicker(t, state, session, "/home/test")
	enterSFTPPickerFolder(t, state, session, driver, "docs")

	// Select puts the folder in the Move dialog; submit is unchanged.
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogMove || view.dialogEditor.String() != "/home/test/docs" {
		t.Fatalf("select returned dialog %d, field %q", view.dialog, view.dialogEditor.String())
	}
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "notes.txt") < 0
	})
	remote.mu.Lock()
	_, moved := remote.files["/home/test/docs/notes.txt"]
	remote.mu.Unlock()
	if !moved {
		t.Fatal("the chosen folder did not receive the moved file")
	}
}

func TestMoveDialogBrowseCancelAndEscapeKeepTheTypedPath(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	sftpPickerFixtureRemote(t, remote)

	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPMove)
	replaceSFTPDialogText(t, state, "docs")
	state.Click(hitSFTPFolderBrowse)
	waitSFTPPicker(t, state, session, "/home/test/docs")
	state.Click(hitSFTPDialogCancel)
	if view.dialog != sftpDialogMove || view.dialogEditor.String() != "docs" {
		t.Fatalf("cancel returned dialog %d, field %q", view.dialog, view.dialogEditor.String())
	}

	state.Click(hitSFTPFolderBrowse)
	waitSFTPPicker(t, state, session, "/home/test/docs")
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if view.dialog != sftpDialogMove || view.dialogEditor.String() != "docs" {
		t.Fatalf("escape returned dialog %d, field %q", view.dialog, view.dialogEditor.String())
	}
}

func TestDetachedMoveDialogBrowsesFolders(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1)
	preview := host.windows[0].view
	sftpPickerFixtureRemote(t, remote)

	w.refresh(false)
	dualWait(t, state, w, preview, func() bool { return !w.view.busy && len(w.view.rows) == 4 })
	w.view.sftpFolder.selectRow(sftpRowIndex(t, w.view, "notes.txt"), 0)
	w.selectionChanged(false)
	w.fileAction(false, hitSFTPMove)
	if w.view.dialog != sftpDialogMove {
		t.Fatalf("detached move dialog = %d", w.view.dialog)
	}
	w.click(hitSFTPFolderBrowse)
	if w.view.dialog != sftpDialogPickFolder {
		t.Fatalf("detached Browse left the dialog at %d", w.view.dialog)
	}
	dualWait(t, state, w, preview, func() bool {
		return w.view.dialog == sftpDialogPickFolder && !w.view.picker.loading && len(w.view.picker.rows) == 2
	})
	assertSFTPPickerNames(t, w.view, ".config", "docs")
	w.click(hitSFTPDialogCancel)
	if w.view.dialog != sftpDialogMove {
		t.Fatalf("detached cancel left the dialog at %d", w.view.dialog)
	}
}
