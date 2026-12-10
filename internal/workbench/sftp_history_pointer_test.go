//go:build darwin || linux || windows

package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

// pressSideButton presses and releases one of the mouse's side buttons over the
// hit with that identity, as the window's pointer route delivers it.
func pressSideButton(t *testing.T, driver *app.Driver, id gfx.ID, button gfx.PointerButton) {
	t.Helper()
	hit := hitOf(t, driver, id)
	x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := driver.Press(x, y, button); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x, y, button); err != nil {
		t.Fatal(err)
	}
}

// The mouse's Back and Forward side buttons navigate the docked file panel the
// way its own Back and Forward do.
func TestSFTPHistoryMouseSideButtonsGoBackAndForward(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.navigateSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	row := func() gfx.ID { return sftpListRowID(t, view.active(), 0) }

	pressSideButton(t, driver, row(), gfx.PointerButtonBack)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	pressSideButton(t, driver, row(), gfx.PointerButtonForward)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
}

// A side button is not a click on the row it lands on: with no history to go
// back to it leaves that row alone rather than selecting it.
func TestSFTPHistoryMouseBackWithoutHistoryKeepsTheRowsAlone(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	pressSideButton(t, driver, sftpListRowID(t, view.active(), sftpRowIndex(t, view, "docs")), gfx.PointerButtonBack)
	state.Wake()
	if view.path != "/home/test" || selectedSFTPCount(view) != 0 {
		t.Fatalf("Back with no history navigated or selected: path=%q selected=%d", view.path, selectedSFTPCount(view))
	}
}

// The side buttons belong to the file panel; a press over the terminal keeps
// the terminal's own behavior and leaves the browsing history where it was.
func TestSFTPHistoryMouseBackOverTheTerminalStaysOut(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.navigateSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	cursor := view.history.cursor
	pressSideButton(t, driver, terminalTestHit(state, session), gfx.PointerButtonBack)
	if view.path != "/home/test/docs" || view.history.cursor != cursor {
		t.Fatalf("Back over the terminal navigated the file panel: path=%q cursor=%d", view.path, view.history.cursor)
	}
}

// The file manager window is all panes, so a side button navigates the pane
// under the pointer: the same rule its Alt+Left and Alt+Right follow.
func TestSFTPHistoryMouseSideButtonsInTheFileManagerWindow(t *testing.T) {
	state, _, w, _, root := openSFTPTabFixture(t)
	w.navigate(false, "/home/test/docs")
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })

	index := rowIndexByName(t, w, false, "guide.md")
	if result := w.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonBack, Target: w.rowID(1, index)}); !result.Handled {
		t.Fatal("the file manager window did not take Back")
	}
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.path == "/home/test" })

	index = rowIndexByName(t, w, false, "docs")
	if result := w.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonForward, Target: w.rowID(1, index)}); !result.Handled {
		t.Fatal("the file manager window did not take Forward")
	}
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.path == "/home/test/docs" })

	// The pane under the pointer navigates: Back over this computer's files
	// leaves the server's folder where it is.
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.navigate(true, filepath.Join(root, "sub"))
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.lfolder.path == filepath.Join(root, "sub") })
	if result := w.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonBack, Target: sftpWindowList[0]}); !result.Handled {
		t.Fatal("the local pane did not take Back")
	}
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && w.view.lfolder.path == root })
	if w.view.path != "/home/test/docs" {
		t.Fatalf("Back over the local pane navigated the server's folder to %q", w.view.path)
	}
}

// TestSFTPHistoryMouseBackShot writes the docked panel before and after a
// mouse Back press over its list. The command is opt-in because it writes
// files:
//
//	MOTTY_SFTP_HISTORY_SHOT=/tmp/motty-2637 go test -tags vivahead \
//	    ./internal/workbench -run '^TestSFTPHistoryMouseBackShot$' -count=1
func TestSFTPHistoryMouseBackShot(t *testing.T) {
	dir := os.Getenv("MOTTY_SFTP_HISTORY_SHOT")
	if dir == "" {
		t.Skip("set MOTTY_SFTP_HISTORY_SHOT to write the mouse Back screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	state, session, _, _ := openTestSFTP(t)
	state.setLanguage(i18n.Chinese)
	view := session.files
	state.navigateSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	window, err := headless.Open(state.WindowConfig(app.Config{Title: "Motty", Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize}), nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	defer window.Close()
	if err := window.Rest(); err != nil {
		t.Fatal(err)
	}
	shot := func(name string) {
		t.Helper()
		if err := window.Screenshot(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	shot("before.png")
	row := sftpListRowID(t, view.active(), 0)
	var hit gfx.Hit
	for _, candidate := range window.Snapshot().Hits {
		if candidate.ID == row {
			hit = candidate
			break
		}
	}
	if hit.ID != row {
		t.Fatalf("row %v was not painted", row)
	}
	x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := window.Driver().Press(x, y, gfx.PointerButtonBack); err != nil {
		t.Fatal(err)
	}
	if err := window.Driver().Release(x, y, gfx.PointerButtonBack); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	if err := window.Rest(); err != nil {
		t.Fatal(err)
	}
	shot("after.png")
}
