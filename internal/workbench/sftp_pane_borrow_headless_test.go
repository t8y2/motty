//go:build darwin || linux || windows

package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
)

// TestSFTPPaneBorrowHeadlessKeepsRightPaneState borrows the second server into
// the left pane by pressing its workspace chip in the painted page, not by
// calling the command behind it, and checks the right pane is untouched.
func TestSFTPPaneBorrowHeadlessKeepsRightPaneState(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	// The second host's connection left the terminal section on show; the file
	// tab is what this test presses.
	state.activeSFTPTab = w.session.ID
	state.setActiveSection(sectionSFTP)

	preview, err := headless.Open(state.WindowConfig(app.Config{
		Title: "File manager borrow", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnFileDrop: state.FileDrop,
		OnResize: state.Resize, TextInput: state.SFTPTabInput, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if err := preview.Driver().Pump(); err != nil {
		t.Fatal(err)
	}

	rightView := w.view
	if rightView == nil || w.right.view != nil || !w.right.own {
		t.Fatalf("right pane did not open on the window's own server: view=%v own=%t", w.right.view != nil, w.right.own)
	}
	rightTexts := paneSnapshotTexts(preview.Snapshot(), w.ui.list[1])
	rightPath, rightRows := panePathText(rightView), paneRowNames(rightView)
	rightSelected, rightOffset := rightView.sftpFolder.selected, w.ui.offset[1]
	if len(rightTexts) == 0 {
		t.Fatal("the right pane painted no rows")
	}

	chip, ok := hitByIDFromSnapshot(preview.Snapshot(), sftpWindowWorkspaceTabs[0].At(int(workspace)))
	if !ok {
		t.Fatalf("the left pane has no workspace chip for workspace %d", workspace)
	}
	if err := preview.Click(chip.X+chip.Width/2, chip.Y+chip.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := preview.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	if w.left.view.sessionID != second.ID || w.left.session.ID != second.ID {
		t.Fatalf("left pane borrowed session %d, want %d", w.left.view.sessionID, second.ID)
	}
	if w.left.sourceConn != second.conn {
		t.Fatal("left pane did not open its worker on the borrowed transport")
	}
	if got := panePathText(w.left.view); got != "/home/test" {
		t.Fatalf("left pane folder = %q", got)
	}
	if got, want := paneRowNames(w.left.view), []string{"docs", "payload.txt"}; !samePaneRows(got, want) {
		t.Fatalf("left pane rows = %v", got)
	}

	if w.paneView(false) != rightView || w.right.view != nil || !w.right.own {
		t.Fatal("borrowing into the left pane replaced the right pane's view")
	}
	if got := panePathText(w.paneView(false)); got != rightPath {
		t.Fatalf("right pane folder = %q, want %q", got, rightPath)
	}
	if got := paneRowNames(w.paneView(false)); !slices.Equal(got, rightRows) {
		t.Fatalf("right pane rows = %v, want %v", got, rightRows)
	}
	if selected, offset := rightView.sftpFolder.selected, w.ui.offset[1]; selected != rightSelected || offset != rightOffset {
		t.Fatalf("right pane selection/offset changed: %d/%.1f -> %d/%.1f", rightSelected, rightOffset, selected, offset)
	}
	if err := preview.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if got := paneSnapshotTexts(preview.Snapshot(), w.ui.list[1]); !slices.Equal(got, rightTexts) {
		t.Fatalf("right pane painted rows changed: %v -> %v", rightTexts, got)
	}
}

// paneSnapshotTexts lists the texts painted inside a region, top to bottom as
// the page painted them.
func paneSnapshotTexts(snapshot app.Snapshot, bounds gfx.Rect) []string {
	var texts []string
	for _, text := range snapshot.Texts {
		if text.Value == "" || !pointInRect(text.Bounds.X+1, text.Bounds.Y+1, bounds) {
			continue
		}
		texts = append(texts, text.Value)
	}
	return texts
}

func samePaneRows(left, right []string) bool {
	left, right = slices.Clone(left), slices.Clone(right)
	slices.Sort(left)
	slices.Sort(right)
	return slices.Equal(left, right)
}

// hitByIDFromSnapshot returns the bounds of the last paint's non-blocking hit
// for id.
func hitByIDFromSnapshot(snapshot app.Snapshot, id gfx.ID) (gfx.Rect, bool) {
	for _, hit := range snapshot.Hits {
		if hit.ID == id && !hit.Block {
			return hit.Bounds, true
		}
	}
	return gfx.Rect{}, false
}

// snapshotHasText reports whether the last paint showed value.
func snapshotHasText(snapshot app.Snapshot, value string) bool {
	for _, text := range snapshot.Texts {
		if text.Value == value {
			return true
		}
	}
	return false
}

// snapshotHasTextPart reports whether the last paint showed a text containing
// part, for labels the painter may clip.
func snapshotHasTextPart(snapshot app.Snapshot, part string) bool {
	for _, text := range snapshot.Texts {
		if strings.Contains(text.Value, part) {
			return true
		}
	}
	return false
}

// openPaneBorrowHeadless shows the window's file tab in a headless page, so a
// test reads what the tab declaration paints.
func openPaneBorrowHeadless(t *testing.T, state *State, w *sftpWindow) *headless.Session {
	t.Helper()
	state.activeSFTPTab = w.session.ID
	state.setActiveSection(sectionSFTP)
	preview, err := headless.Open(state.WindowConfig(app.Config{
		Title: "File manager borrow", Width: 1200, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnFileDrop: state.FileDrop,
		OnResize: state.Resize, TextInput: state.SFTPTabInput, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(preview.Close)
	if err := preview.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	return preview
}

// A conflict on an upload into a borrowed pane is declared on the tab: its
// prompt belongs to the borrowed view, not to the window's empty one.
func TestSFTPPaneBorrowHeadlessUploadConflictPrompt(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	w.activateWorkspaceTab(false, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.right.view != nil && !w.right.view.busy })
	view := w.right.view
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "payload.txt"), []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.queueEntries(true, []sftpclient.Entry{{Name: "payload.txt"}}, local, view.sftpFolder.path)
	waitPaneSettled(t, w, func() bool { return state.transferConflictShowing(view) })
	preview := openPaneBorrowHeadless(t, state, w)

	snapshot := preview.Snapshot()
	if !snapshotHasText(snapshot, state.messages.Transfers.ConflictTitle) {
		t.Fatal("the borrowed pane's conflict prompt was not painted")
	}
	if _, ok := hitByIDFromSnapshot(snapshot, hitTransferConflictReplace); !ok {
		t.Fatal("the conflict prompt's Replace button is not in the page")
	}
}

// paintDragHint paints an active drag from the left pane onto the right pane
// and returns the texts the right pane shows, so a test reads the drop hint.
func paintDragHint(t *testing.T, w *sftpWindow, preview *headless.Session) []string {
	t.Helper()
	list := w.ui.list[1]
	w.drag = sftpWindowDrag{
		active:    true,
		fromLeft:  true,
		at:        gfx.Point{X: list.X + list.Width/2, Y: list.Y + list.Height/2},
		sourceDir: w.folder(true).path,
		entries:   []sftpclient.Entry{{Name: "payload.txt"}},
	}
	if err := preview.Frame(); err != nil {
		t.Fatal(err)
	}
	return paneSnapshotTexts(preview.Snapshot(), list)
}

// The hint follows the folders' kinds: a borrowed server dropped onto this
// computer asks to download, even though the source sits on the left.
func TestSFTPPaneBorrowHeadlessDragHintDownloadsOntoLocal(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	// Hand the right pane back to this computer: a server on the left, the
	// local folder on the right.
	w.showPaneLocal(false)
	waitPaneSettled(t, w, func() bool {
		return !w.paneRemote(false) && w.view.lfolder.path != "" && !w.view.localBusy
	})

	preview := openPaneBorrowHeadless(t, state, w)
	texts := paintDragHint(t, w, preview)
	if !snapshotHasTextPart(preview.Snapshot(), state.messages.SFTPWindow.DropDownloadHint) {
		t.Fatalf("a server dragged onto this computer painted %q, want the download hint", texts)
	}
}

// Two server panes ask to copy: the borrowed left server dropped onto the
// window's own right server is a server-to-server copy, not an upload.
func TestSFTPPaneBorrowHeadlessDragHintCopiesBetweenServers(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	waitPaneSettled(t, w, func() bool {
		return w.paneRemote(false) && !w.view.busy && w.view.sftpFolder.path != ""
	})

	preview := openPaneBorrowHeadless(t, state, w)
	texts := paintDragHint(t, w, preview)
	if !snapshotHasTextPart(preview.Snapshot(), state.messages.SFTPWindow.DropCopyHint) {
		t.Fatalf("a server dragged onto another server painted %q, want the copy hint", texts)
	}
}

// A delete dialog opened on a borrowed pane is declared on the tab, so the
// snapshot shows its buttons.
func TestSFTPPaneBorrowHeadlessBorrowedDeleteDialog(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	w.activateWorkspaceTab(false, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.right.view != nil && !w.right.view.busy })
	view := w.right.view
	view.sftpFolder.selectRow(sftpRowIndex(t, view, "payload.txt"), 0)
	state.openSFTPDialog(view, sftpDialogDelete)
	preview := openPaneBorrowHeadless(t, state, w)

	snapshot := preview.Snapshot()
	if !snapshotHasText(snapshot, state.messages.SFTPDeleteFileTitle) {
		t.Fatal("the borrowed pane's delete dialog was not painted")
	}
	if _, ok := hitByIDFromSnapshot(snapshot, hitSFTPDialogSubmit); !ok {
		t.Fatal("the delete dialog's submit is not in the page")
	}
}
