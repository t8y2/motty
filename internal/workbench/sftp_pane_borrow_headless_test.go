//go:build darwin || linux || windows

package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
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
