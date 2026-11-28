package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// localPermissionMode is the mode on disk of a file of the fixture.
func localPermissionMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("statistics of %q: %v", path, err)
	}
	return info.Mode().Perm()
}

func localChmodSettled(view *sftpView, mode os.FileMode, name string) func(*sftpView) bool {
	return func(view *sftpView) bool {
		index := sftpLocalRowIndexOrNegative(view, name)
		return !view.localBusy && index >= 0 && view.lfolder.rows[index].entry.Mode.Perm() == mode
	}
}

func TestLocalChmodAppliesTheDialogModeToOneEntry(t *testing.T) {
	if !localChmodEnabled() {
		t.Skip("this platform keeps permissions as access control lists")
	}
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")

	state.Click(hitSFTPChmod)
	if view.dialog != sftpDialogChmod || !view.local {
		t.Fatalf("local permissions dialog = %v, local %t", view.dialog, view.local)
	}
	if view.dialogEditor.String() != "644" {
		t.Fatalf("the local mode was not prefilled: %q", view.dialogEditor.String())
	}
	// The dialog is the server's dialog: a mode that is not octal is refused
	// before the filesystem is asked.
	replaceSFTPDialogText(t, state, "888")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogChmod || view.dialogError != state.messages.SFTPErrModeInvalid {
		t.Fatalf("invalid local mode: dialog %v, error %q", view.dialog, view.dialogError)
	}
	replaceSFTPDialogText(t, state, "600")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogNone || !view.localBusy {
		t.Fatalf("submitting closed nothing or started nothing: dialog %v, busy %t", view.dialog, view.localBusy)
	}
	waitSFTP(t, state, session, localChmodSettled(view, 0o600, "report.txt"))
	if mode := localPermissionMode(t, filepath.Join(dir, "report.txt")); mode != 0o600 {
		t.Fatalf("the file is %03o on disk, not 600", mode)
	}
	if !strings.Contains(view.status, "600") {
		t.Fatalf("local permission status = %q", view.status)
	}
	if mode := localPermissionMode(t, filepath.Join(dir, "Zeta.txt")); mode != 0o644 {
		t.Fatalf("an unselected file is now %03o", mode)
	}
}

func TestLocalChmodAppliesOneModeToEverySelectedEntry(t *testing.T) {
	if !localChmodEnabled() {
		t.Skip("this platform keeps permissions as access control lists")
	}
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")
	clickSFTPLocalRow(t, state, view, "Zeta.txt")

	state.Click(hitSFTPChmod)
	if len(view.dialogEntries) != 2 {
		t.Fatalf("local permissions dialog holds %d entries", len(view.dialogEntries))
	}
	replaceSFTPDialogText(t, state, "640")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.localBusy && localPermissionMode(t, filepath.Join(dir, "Zeta.txt")) == 0o640
	})
	for _, name := range []string{"report.txt", "Zeta.txt"} {
		if mode := localPermissionMode(t, filepath.Join(dir, name)); mode != 0o640 {
			t.Fatalf("%s is %03o on disk, not 640", name, mode)
		}
	}
	if !strings.Contains(view.status, "640") {
		t.Fatalf("counted permission status = %q", view.status)
	}
}

// A recursive change reaches the folder, everything in it, and nothing the
// link it holds points at, as a recursive change on the server does.
func TestLocalRecursiveChmodWalksTheFolderWithoutFollowingLinks(t *testing.T) {
	if !localChmodEnabled() {
		t.Skip("this platform keeps permissions as access control lists")
	}
	state, session, _, _ := openTestSFTP(t)
	dir := t.TempDir()
	nested := filepath.Join(dir, "tree", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "tree", "top.txt"), filepath.Join(nested, "deep.txt"), filepath.Join(dir, "outside.txt")} {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "outside.txt"), filepath.Join(nested, "link.txt")); err != nil {
		t.Skipf("this platform cannot make the fixture's symlink: %v", err)
	}
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "tree")

	state.Click(hitSFTPChmod)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, hitSFTPChmodRecursive); !ok || hit.Checked {
		t.Fatalf("recursive permission option = %+v, %t", hit, ok)
	}
	state.Click(hitSFTPChmodRecursive)
	if !view.chmodRecursive {
		t.Fatal("the recursive option did not take the press")
	}
	replaceSFTPDialogText(t, state, "700")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.localBusy && localPermissionMode(t, filepath.Join(nested, "deep.txt")) == 0o700
	})
	for _, path := range []string{
		filepath.Join(dir, "tree"), nested, filepath.Join(dir, "tree", "top.txt"), filepath.Join(nested, "deep.txt"),
	} {
		if mode := localPermissionMode(t, path); mode != 0o700 {
			t.Fatalf("%s is %03o, not 700", path, mode)
		}
	}
	if mode := localPermissionMode(t, filepath.Join(dir, "outside.txt")); mode != 0o644 {
		t.Fatalf("the recursive change followed the link: outside.txt is %03o", mode)
	}
}

// The permissions action is where a local selection is: in the panel's menu, in
// its action bar, and in the window's action bar for the local side.
func TestLocalPermissionActionsAreOfferedByTheMenuAndTheBar(t *testing.T) {
	if !localChmodEnabled() {
		t.Skip("this platform keeps permissions as access control lists")
	}
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")

	if rows := sftpMenuRowIDs(state.sftpMenuRows(session, view)); !rows[hitSFTPMenuChmod] {
		t.Fatal("a local selection has no permissions action in its menu")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, contextID(hitSFTPChmod)); !ok || hit.Disabled {
		t.Fatalf("the local panel's permissions button = %+v, %t", hit, ok)
	}
}

// A platform without a POSIX mode offers none of it: no menu row, no button,
// and a press of the control goes nowhere.
func TestLocalPermissionActionsAreHiddenWithoutAMode(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	previous := localChmodEnabled
	localChmodEnabled = func() bool { return false }
	t.Cleanup(func() { localChmodEnabled = previous })
	clickSFTPLocalRow(t, state, view, "report.txt")

	if rows := sftpMenuRowIDs(state.sftpMenuRows(session, view)); rows[hitSFTPMenuChmod] {
		t.Fatal("a platform without a mode offered the permissions menu row")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, contextID(hitSFTPChmod)); ok {
		t.Fatal("a platform without a mode painted the permissions button")
	}
	// Rename is not a permission change: it stays.
	if _, ok := hitByID(&canvas, contextID(hitSFTPRename)); !ok {
		t.Fatal("hiding permissions also hid rename")
	}
	state.Click(hitSFTPChmod)
	if view.dialog != sftpDialogNone {
		t.Fatalf("a press on the hidden permission action opened dialog %v", view.dialog)
	}
}
