//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"
)

func marqueeFolder(count int) *sftpFolder {
	folder := &sftpFolder{selected: -1, anchor: -1}
	folder.rows = make([]sftpRow, count)
	for i := range folder.rows {
		folder.rows[i].entry.Name = fmt.Sprintf("item-%02d", i)
	}
	return folder
}

func marqueeSelected(folder *sftpFolder) []int {
	var picked []int
	for i := range folder.rows {
		if folder.rows[i].selected {
			picked = append(picked, i)
		}
	}
	return picked
}

func marqueeSelectedString(folder *sftpFolder) string {
	picked := marqueeSelected(folder)
	text := ""
	for i, row := range picked {
		if i > 0 {
			text += ","
		}
		text += fmt.Sprint(row)
	}
	return text
}

func marqueeList() gfx.Rect {
	return gfx.Rect{Y: 100, Width: 360, Height: 300}
}

// openSFTPMarqueePreview opens the workbench over state, with the docked file
// panel showing, laid out as the marquee's end-to-end tests press it.
func openSFTPMarqueePreview(t *testing.T, state *State) *headless.Session {
	t.Helper()
	preview, err := headless.Open(app.Config{
		Title: "File panel marquee", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnResize: state.Resize,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(preview.Close)
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	return preview
}

func TestSFTPMarqueeSelectsTheDraggedRange(t *testing.T) {
	folder := marqueeFolder(10)
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 112}, 0)
	m.armed = true
	if m.startRow != 0 {
		t.Fatalf("the press started on row %d, want 0", m.startRow)
	}
	if !m.settle(gfx.Point{X: 40, Y: 100 + sftpRowHeight*2 + 5}) {
		t.Fatal("the drag did not start")
	}
	if m.row != 2 {
		t.Fatalf("the drag ended on row %d, want 2", m.row)
	}
	if got := marqueeSelectedString(folder); got != "0,1,2" {
		t.Fatalf("drag covered %q, want 0,1,2", got)
	}
	if !folder.rows[0].selected || folder.rows[0].cells[0] != sftpSelectionCell(true) ||
		folder.rows[1].cells[0] != sftpSelectionCell(true) {
		t.Fatal("the dragged rows are not marked selected for painting")
	}
	if folder.selected != 2 || folder.anchor != 0 || !folder.listNeedsSeed {
		t.Fatalf("marquee left selected=%d anchor=%d needsSeed=%v", folder.selected, folder.anchor, folder.listNeedsSeed)
	}
	if !m.finish() || m.armed || m.active {
		t.Fatal("the gesture did not end as a drag")
	}
}

func TestSFTPMarqueeDragsUpwardsFromBlankSpace(t *testing.T) {
	folder := marqueeFolder(10)
	var m sftpMarquee
	// The press is below the last row: the drag starts from the empty row past
	// it, so it covers no file until it reaches one.
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*12}, 0)
	m.armed = true
	if m.startRow != 12 {
		t.Fatalf("a press below the rows started on row %d, want 12", m.startRow)
	}
	m.settle(gfx.Point{X: 40, Y: 100 + sftpRowHeight*3 + 5})
	if got := marqueeSelectedString(folder); got != "3,4,5,6,7,8,9" {
		t.Fatalf("upward drag selected %q, want 3..9", got)
	}
}

func TestSFTPMarqueeLeavesTheRowsAloneUntilThePointerReachesThem(t *testing.T) {
	folder := marqueeFolder(10)
	folder.rows[5].selected = true
	folder.rows[5].cells[0] = sftpSelectionCell(true)
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*14}, 0)
	m.armed = true
	// A drag that stays in the empty space below the last row selects nothing,
	// even though it passed the threshold.
	if !m.settle(gfx.Point{X: 40, Y: 100 + sftpRowHeight*14 + 20}) {
		t.Fatal("the drag did not start")
	}
	if got := marqueeSelectedString(folder); got != "" {
		t.Fatalf("a drag in the empty space selected %q", got)
	}
	// The rows join the selection once the pointer reaches them.
	m.settle(gfx.Point{X: 40, Y: 100 + sftpRowHeight*8 + 5})
	if got := marqueeSelectedString(folder); got != "8,9" {
		t.Fatalf("the drag reaching row 8 selected %q, want 8,9", got)
	}
}

func TestSFTPMarqueeAddsToTheSelectionWithControl(t *testing.T) {
	folder := marqueeFolder(10)
	folder.rows[1].selected = true
	folder.rows[1].cells[0] = sftpSelectionCell(true)
	folder.rows[4].selected = true
	folder.rows[4].cells[0] = sftpSelectionCell(true)
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*5 + 5}, gfx.ModifierControl)
	m.armed = true
	m.settle(gfx.Point{X: 40, Y: 100 + sftpRowHeight*6 + 5})
	if got := marqueeSelectedString(folder); got != "1,4,5,6" {
		t.Fatalf("additive drag selected %q, want 1,4,5,6", got)
	}
}

func TestSFTPMarqueeShiftDragRangesFromTheAnchor(t *testing.T) {
	folder := marqueeFolder(10)
	folder.anchor = 7
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*2 + 5}, gfx.ModifierShift)
	m.armed = true
	m.settle(gfx.Point{X: 40, Y: 100 + sftpRowHeight*4 + 5})
	if got := marqueeSelectedString(folder); got != "4,5,6,7" {
		t.Fatalf("shift drag selected %q, want 4..7", got)
	}
	if folder.anchor != 7 {
		t.Fatalf("shift drag moved the anchor to %d", folder.anchor)
	}
}

func TestSFTPMarqueeScrollsTheListAtItsEdges(t *testing.T) {
	folder := marqueeFolder(30)
	scroll := &ui.ScrollState{Viewport: 4 * sftpRowHeight}
	folder.listScroll = scroll
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 105}, 0)
	m.armed = true
	// The pointer is a row past the bottom of the viewport: the list scrolls so
	// that row shows, and the drag follows it.
	m.settle(gfx.Point{X: 40, Y: 100 + 5*sftpRowHeight})
	if scroll.Offset != 2*sftpRowHeight {
		t.Fatalf("edge drag scrolled to %v, want %v", scroll.Offset, 2*sftpRowHeight)
	}
	if m.row != 7 || folder.rows[7].selected != true || folder.rows[8].selected {
		t.Fatalf("edge drag ended on row %d with 7 selected=%v, 8 selected=%v", m.row, folder.rows[7].selected, folder.rows[8].selected)
	}
}

func TestSFTPMarqueeClickClearsTheSelection(t *testing.T) {
	folder := marqueeFolder(5)
	folder.rows[1].selected = true
	folder.rows[1].cells[0] = sftpSelectionCell(true)
	folder.rows[3].selected = true
	folder.rows[3].cells[0] = sftpSelectionCell(true)
	folder.selected, folder.anchor = 3, 1
	var m sftpMarquee
	// The press is on the blank space below the last row.
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*7}, 0)
	m.armed = true
	if !m.click() {
		t.Fatal("the background click did not clear the selection")
	}
	if got := marqueeSelectedString(folder); got != "" {
		t.Fatalf("the click left %q selected", got)
	}
	if folder.selected != -1 || folder.anchor != -1 || !folder.listNeedsSeed {
		t.Fatalf("click left selected=%d anchor=%d needsSeed=%v", folder.selected, folder.anchor, folder.listNeedsSeed)
	}
	if m.finish() {
		t.Fatal("a click reported itself as a drag")
	}
}

func TestSFTPMarqueeControlClickKeepsTheSelection(t *testing.T) {
	folder := marqueeFolder(5)
	folder.rows[2].selected = true
	folder.rows[2].cells[0] = sftpSelectionCell(true)
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*7}, gfx.ModifierControl)
	m.armed = true
	if m.click() {
		t.Fatal("a control click changed the selection")
	}
	if got := marqueeSelectedString(folder); got != "2" {
		t.Fatalf("control click left %q selected, want 2", got)
	}
}

func TestSFTPMarqueeShiftClickWidensFromTheAnchor(t *testing.T) {
	folder := marqueeFolder(10)
	folder.anchor = 2
	var m sftpMarquee
	m.begin(folder, false, marqueeList(), gfx.Point{X: 40, Y: 100 + sftpRowHeight*5 + 5}, gfx.ModifierShift)
	m.armed = true
	if !m.click() {
		t.Fatal("the shift click did not change the selection")
	}
	if got := marqueeSelectedString(folder); got != "2,3,4,5" {
		t.Fatalf("shift click selected %q, want 2..5", got)
	}
	if folder.anchor != 2 {
		t.Fatalf("shift click moved the anchor to %d", folder.anchor)
	}
}

func TestSFTPPanelMarqueeDragSelectsRows(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	preview := openSFTPMarqueePreview(t, state)
	list, ok := hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPListBackground)
	if !ok {
		t.Fatal("missing file-list background")
	}
	view.clearSelection()
	if err := preview.Frame(); err != nil {
		t.Fatal(err)
	}
	x := list.Bounds.X + 40
	bottom := list.Bounds.Y + list.Bounds.Height - 6
	firstRow := list.Bounds.Y + 8
	if err := preview.Press(x, bottom); err != nil {
		t.Fatal(err)
	}
	if err := preview.Move(x, bottom-20); err != nil {
		t.Fatal(err)
	}
	if err := preview.Move(x, firstRow); err != nil {
		t.Fatal(err)
	}
	if err := preview.Release(x, firstRow); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	if view.marquee.armed || view.marquee.active {
		t.Fatal("the marquee gesture did not end")
	}
	if count := selectedSFTPCount(view); count != len(view.rows) {
		t.Fatalf("the drag selected %d of %d rows", count, len(view.rows))
	}
	status := state.messages.SFTPItemsFmt
	if want := fmt.Sprintf(status, len(view.rows)); view.status != want {
		t.Fatalf("status is %q, want %q", view.status, want)
	}
	// A click on the background clears the selection, as a file manager does.
	if err := preview.Click(x, bottom); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	if count := selectedSFTPCount(view); count != 0 {
		t.Fatalf("a background click left %d rows selected, want none", count)
	}
	if want := fmt.Sprintf(state.messages.SFTPItemsFmt, 0); view.status != want {
		t.Fatalf("status after a background click is %q, want %q", view.status, want)
	}
}

func TestSFTPWindowMarqueeDragSelectsRows(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	if w.view.busy || len(w.view.sftpFolder.rows) != 2 {
		t.Fatalf("fixture is not showing the server's rows: busy=%v rows=%d", w.view.busy, len(w.view.sftpFolder.rows))
	}
	list := dualHit(t, view, sftpWindowList[1])
	w.view.sftpFolder.clearSelection()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	x := list.X + 40
	bottom := list.Y + list.Height - 6
	firstRow := list.Y + 8
	if err := view.Press(x, bottom); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, bottom-20); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, firstRow); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, firstRow); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if w.marquee.armed || w.marquee.active {
		t.Fatal("the window's marquee gesture did not end")
	}
	folder := &w.view.sftpFolder
	if got := marqueeSelectedString(folder); got != "0,1" {
		t.Fatalf("the window drag selected %q, want 0,1", got)
	}
	if w.view.local || w.activeLocal {
		t.Fatalf("the drag did not keep the server's pane active: local=%v activeLocal=%v", w.view.local, w.activeLocal)
	}
	// A click on the pane's background clears the selection there too.
	if err := view.Click(x, bottom); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := marqueeSelectedString(folder); got != "" {
		t.Fatalf("a background click left %q selected", got)
	}
}

// The strips kept clear beside the rows are the list's background: a drag that
// starts there selects the rows on its line, so a list whose rows fill it can
// still be drag selected from its sides.
func TestSFTPPanelMarqueeStartsInTheSideGutters(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	preview := openSFTPMarqueePreview(t, state)
	list, ok := hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPListBackground)
	if !ok {
		t.Fatal("missing file-list background")
	}
	folder := view.active()
	if len(folder.rows) != 2 {
		t.Fatalf("fixture has %d rows, want 2", len(folder.rows))
	}
	top := list.Bounds.Y + sftpRowHeight/2
	bottom := top + sftpRowHeight
	strips := []struct {
		name string
		x    float32
	}{
		{"left", list.Bounds.X + sftpMarqueeGutter/2},
		{"right", list.Bounds.X + list.Bounds.Width - sftpMarqueeGutter/2},
	}
	for _, strip := range strips {
		view.clearSelection()
		if err := preview.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := preview.Press(strip.x, top); err != nil {
			t.Fatal(err)
		}
		if err := preview.Move(strip.x, bottom); err != nil {
			t.Fatal(err)
		}
		if err := preview.Release(strip.x, bottom); err != nil {
			t.Fatal(err)
		}
		if err := preview.Rest(); err != nil {
			t.Fatal(err)
		}
		if got := marqueeSelectedString(folder); got != "0,1" {
			t.Fatalf("a drag in the %s strip selected %q, want 0,1", strip.name, got)
		}
	}
	// A click in a strip is a click on the background: it clears the selection.
	if err := preview.Click(list.Bounds.X+sftpMarqueeGutter/2, top); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := marqueeSelectedString(folder); got != "" {
		t.Fatalf("a click in the left strip left %q selected", got)
	}
}

// The top gutter is kept when there is no parent row (for example at root).
func TestSFTPPanelMarqueeStartsInTheTopGutterAtRoot(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = remote.entries["/home/test"]
	remote.mu.Unlock()
	state.navigateSFTPDirectory(session.files, "/")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/" && len(v.rows) == 2 })
	preview := openSFTPMarqueePreview(t, state)
	list, ok := hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPListBackground)
	if !ok {
		t.Fatal("missing file-list background")
	}
	folder := session.files.active()
	x := list.Bounds.X + list.Bounds.Width/2
	topEdge := list.Bounds.Y + sftpMarqueeGutter/2
	if err := preview.Press(x, topEdge); err != nil {
		t.Fatal(err)
	}
	if err := preview.Move(x, topEdge+sftpMarqueeGutter+sftpRowHeight); err != nil {
		t.Fatal(err)
	}
	if err := preview.Release(x, topEdge+sftpMarqueeGutter+sftpRowHeight); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := marqueeSelectedString(folder); got != "0,1" {
		t.Fatalf("a drag from the top gutter selected %q, want 0,1", got)
	}
}

// The window's panes keep the same strips: a drag from either side of the rows
// selects them, and the pane the drag started in becomes the active one.
func TestSFTPWindowMarqueeStartsInTheSideGutters(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	folder := &w.view.sftpFolder
	if w.view.busy || len(folder.rows) != 2 {
		t.Fatalf("fixture is not showing the server's rows: busy=%v rows=%d", w.view.busy, len(folder.rows))
	}
	list := w.ui.list[1]
	if list.Width <= 2*sftpMarqueeGutter {
		t.Fatalf("the remote list is too narrow to keep side strips: %+v", list)
	}
	top := list.Y + sftpRowHeight/2
	bottom := top + sftpRowHeight
	strips := []struct {
		name string
		x    float32
	}{
		{"left", list.X + sftpMarqueeGutter/2},
		{"right", list.X + list.Width - sftpMarqueeGutter/2},
	}
	for _, strip := range strips {
		folder.clearSelection()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		if err := view.Press(strip.x, top); err != nil {
			t.Fatal(err)
		}
		if err := view.Move(strip.x, bottom); err != nil {
			t.Fatal(err)
		}
		if err := view.Release(strip.x, bottom); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if got := marqueeSelectedString(folder); got != "0,1" {
			t.Fatalf("a drag in the %s strip selected %q, want 0,1", strip.name, got)
		}
		if w.view.local || w.activeLocal {
			t.Fatalf("the drag in the %s strip did not make the server's pane active: local=%v activeLocal=%v", strip.name, w.view.local, w.activeLocal)
		}
	}
	// The gutter above the first row starts a drag on its line too.
	folder.clearSelection()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	x := list.X + list.Width/2
	topEdge := list.Y + sftpMarqueeGutter/2
	if err := view.Press(x, topEdge); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, topEdge+sftpMarqueeGutter+sftpRowHeight); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, topEdge+sftpMarqueeGutter+sftpRowHeight); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := marqueeSelectedString(folder); got != "0,1" {
		t.Fatalf("a drag from the top gutter selected %q, want 0,1", got)
	}
}
