package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

// The pinned ".." row is not part of the sortable list, but a drag from the
// list onto it moves the selection into the parent folder like onto any folder
// row.
func TestLocalSFTPPanelDragSelectionToParentRow(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	base := t.TempDir()
	parent := filepath.Join(base, "folder")
	child := filepath.Join(parent, "photos")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jpg", "b.jpg"} {
		if err := os.WriteFile(filepath.Join(child, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	view := openLocalPane(t, state, session, child)
	waitLocalRows(t, state, view, 2)

	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	parentHit, ok := hitByID(&canvas, hitSFTPParentRow)
	if !ok || parentHit.Disabled {
		t.Fatalf("expected an enabled parent row, got %+v (found %v)", parentHit, ok)
	}
	firstID := sftpListRowID(t, &view.lfolder, 0)
	firstHit, ok := hitByID(&canvas, firstID)
	if !ok {
		t.Fatal("the first local row was not painted")
	}
	center := func(hit gfx.Hit) (float32, float32) {
		return hit.Bounds.X + hit.Bounds.Width/2, hit.Bounds.Y + hit.Bounds.Height/2
	}
	press := func(target gfx.ID, hit gfx.Hit, modifiers gfx.Modifiers) {
		x, y := center(hit)
		event := gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Modifiers: modifiers,
			Target: target, X: x, Y: y, Viewport: size,
		}
		state.windowPage().Pointer(event)
		state.Pointer(event)
	}
	// Select both rows, then press one of them so the drag carries the pair.
	press(firstID, firstHit, 0)
	secondID := sftpListRowID(t, &view.lfolder, 1)
	secondHit, ok := hitByID(&canvas, secondID)
	if !ok {
		t.Fatal("the second local row was not painted")
	}
	press(secondID, secondHit, gfx.ModifierShift)
	if count, _ := selectedSFTP(view); count != 2 {
		t.Fatalf("expected both rows selected, got %d", count)
	}
	press(firstID, firstHit, 0)

	px, py := center(parentHit)
	state.windowPage().Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: px, Y: py, ScreenX: px, ScreenY: py, Viewport: size,
	})
	if !view.panelDrag.state.Dragging() || view.panelDrag.state.Target() != hitSFTPParentRow {
		t.Fatalf("drag state dragging=%v target=%v, want the parent row", view.panelDrag.state.Dragging(), view.panelDrag.state.Target())
	}
	var dragCanvas gfx.Canvas
	state.Paint(&dragCanvas, size)
	hinted := false
	for _, text := range dragCanvas.Texts() {
		if text.Value == state.messages.SFTPWindow.DropMoveHint {
			hinted = true
		}
	}
	if !hinted {
		t.Fatal("dragging over the parent row painted no move hint")
	}
	state.windowPage().Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: px, Y: py, ScreenX: px, ScreenY: py, Viewport: size,
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		_, firstErr := os.Stat(filepath.Join(parent, "a.jpg"))
		_, secondErr := os.Stat(filepath.Join(parent, "b.jpg"))
		if firstErr == nil && secondErr == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for _, name := range []string{"a.jpg", "b.jpg"} {
		if _, err := os.Stat(filepath.Join(parent, name)); err != nil {
			t.Fatalf("moving onto the parent row did not place %s in %s: %v", name, parent, err)
		}
		if _, err := os.Stat(filepath.Join(child, name)); !os.IsNotExist(err) {
			t.Fatalf("%s stayed in the source folder after the move", name)
		}
	}
}

func TestSFTPWorkspaceDragSelectionToParentRow(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1)
	remote.mu.Lock()
	remote.entries["/home"] = []os.FileInfo{}
	remote.mu.Unlock()

	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	row := w.ui.parentRow[sideIndex(false)]
	if row.Width <= 0 || row.Height <= 0 {
		t.Fatalf("remote parent row rect = %+v, want laid out", row)
	}
	tab := w.visibleTabOn(sideIndex(false))
	if tab == nil || tab.folder() == nil || tab.folder().path != "/home/test" {
		t.Fatalf("remote tab folder is not /home/test")
	}
	entries := make([]sftpclient.Entry, 0, 2)
	for _, name := range []string{"notes.txt", "docs"} {
		index := rowIndexOnSide(t, w, sideIndex(false), name)
		entries = append(entries, tab.folder().rows[index].entry)
	}
	w.drag = sftpWindowDrag{
		active: true, fromLocal: false, fromSide: sideIndex(false), fromTabID: tab.id,
		sourceDir: tab.folder().path, entries: entries,
	}
	point := gfx.Point{X: row.X + row.Width/2, Y: row.Y + row.Height/2}
	w.trackFileDrag(gfx.PointerEvent{Kind: gfx.PointerMove, X: point.X, Y: point.Y, Viewport: size})
	if w.drag.target.kind != sftpDragMove || w.drag.target.move.kind != sftpMoveTargetParent || w.drag.target.dir != "/home" {
		t.Fatalf("drag target = %+v, want a move onto the /home parent row", w.drag.target)
	}
	var dragCanvas gfx.Canvas
	state.Paint(&dragCanvas, size)
	hinted := false
	for _, text := range dragCanvas.Texts() {
		if text.Value == state.messages.SFTPWindow.DropMoveHint {
			hinted = true
		}
	}
	if !hinted {
		t.Fatal("dragging over the parent row painted no move hint")
	}
	w.dropFileDrag()
	w.cancelDrag()

	dualWait(t, state, w, host.windows[0].view, func() bool {
		remote.mu.Lock()
		names := map[string]bool{}
		for _, item := range remote.entries["/home"] {
			names[item.Name()] = true
		}
		remote.mu.Unlock()
		view := w.testRemoteView()
		return names["notes.txt"] && names["docs"] && view != nil && !view.busy
	})
	remote.mu.Lock()
	for _, name := range []string{"notes.txt", "docs"} {
		found := false
		for _, item := range remote.entries["/home/test"] {
			if item.Name() == name {
				found = true
			}
		}
		remote.mu.Unlock()
		if found {
			t.Fatalf("%s stayed in /home/test after the move", name)
		}
		remote.mu.Lock()
	}
	remote.mu.Unlock()
}
