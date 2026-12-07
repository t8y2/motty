package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPColumnMetricsFollowTheRoomUntilChosen(t *testing.T) {
	state := newTestState(t, testOptions(t))
	metrics := state.sftpColumnMetrics(500, 0)
	if metrics[sftpColumnSize] != 64 || metrics[sftpColumnModified] != 108 || metrics[sftpColumnName] != 328 {
		t.Fatalf("default metrics = %+v, want 328/64/108", metrics)
	}
	if state.sftpColumnWidthsChosen {
		t.Fatal("reading the defaults marked the widths chosen")
	}
	withGap := state.sftpColumnMetrics(500, sftpColumnNameGap)
	if withGap[sftpColumnName] != 312 {
		t.Fatalf("gapped name = %v, want 312", withGap[sftpColumnName])
	}
	state.sftpColumnDraggedWidths[sftpColumnSize] = 120
	state.sftpColumnWidthsChosen = true
	narrow := state.sftpColumnMetrics(360, 0)
	if narrow[sftpColumnSize] != 120 || narrow[sftpColumnName] != 132 {
		t.Fatalf("chosen metrics = %+v, want 132/120", narrow)
	}
}

func TestSFTPColumnFitTakesTheDifferenceFromTheNeighbour(t *testing.T) {
	state := newTestState(t, testOptions(t))
	metrics := sftpColumnMetrics{sftpColumnName: 328, sftpColumnSize: 64, sftpColumnModified: 108}
	metrics = state.applySFTPColumnFit(metrics, 0, 160)
	if metrics[sftpColumnName] != 160 || metrics[sftpColumnSize] != 232 || metrics[sftpColumnModified] != 108 {
		t.Fatalf("fit name = %+v, want 160/232/108", metrics)
	}
	if !state.sftpColumnWidthsChosen || state.sftpColumnDraggedWidths[sftpColumnSize] != 232 {
		t.Fatalf("chosen widths = %v chosen=%v", state.sftpColumnDraggedWidths[sftpColumnSize], state.sftpColumnWidthsChosen)
	}
	metrics = sftpColumnMetrics{sftpColumnName: 312, sftpColumnSize: 64, sftpColumnModified: 108}
	metrics = state.applySFTPColumnFit(metrics, 1, 70)
	if metrics[sftpColumnSize] != 70 || metrics[sftpColumnModified] != 102 {
		t.Fatalf("fit size = %+v, want 70/102", metrics)
	}
	metrics = state.applySFTPColumnFit(sftpColumnMetrics{sftpColumnName: 328, sftpColumnSize: 64, sftpColumnModified: 108}, 0, 1000)
	if metrics[sftpColumnSize] != sftpColumnMinSize || metrics[sftpColumnName] != 338 {
		t.Fatalf("oversized fit = %+v, want the size minimum", metrics)
	}
	metrics = state.applySFTPColumnFit(sftpColumnMetrics{sftpColumnName: 328, sftpColumnSize: 64, sftpColumnModified: 108}, 1, 1)
	if metrics[sftpColumnSize] != sftpColumnMinSize || metrics[sftpColumnModified] != 118 {
		t.Fatalf("undersized fit = %+v, want the size minimum", metrics)
	}
}

func TestResizeSFTPColumnsMovesTheDividers(t *testing.T) {
	state := newTestState(t, testOptions(t))
	area := gfx.Rect{X: 10, Width: 500}
	if !state.resizeSFTPColumns(0, 210, area, 0) {
		t.Fatal("the name divider refused the drag")
	}
	// Drag to x=210: the name becomes 200, its neighbour takes the rest of
	// their 392 pixels.
	if state.sftpColumnDraggedWidths[sftpColumnSize] != 192 || !state.sftpColumnWidthsChosen {
		t.Fatalf("size after dragging name = %v chosen=%v, want 192", state.sftpColumnDraggedWidths[sftpColumnSize], state.sftpColumnWidthsChosen)
	}
	state.sftpColumnWidthsChosen = false
	state.sftpColumnDraggedWidths[sftpColumnSize], state.sftpColumnDraggedWidths[sftpColumnModified] = 0, 0
	if !state.resizeSFTPColumns(1, 400, area, 0) {
		t.Fatal("the size divider refused the drag")
	}
	if state.sftpColumnDraggedWidths[sftpColumnSize] != 62 || state.sftpColumnDraggedWidths[sftpColumnModified] != 110 {
		t.Fatalf("widths after dragging size = %v/%v, want 62/110", state.sftpColumnDraggedWidths[sftpColumnSize], state.sftpColumnDraggedWidths[sftpColumnModified])
	}
	if state.resizeSFTPColumns(2, 400, area, 0) {
		t.Fatal("a divider past the last column was accepted")
	}
}

func TestSFTPColumnDragKeepsTheWidthItShows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	area := gfx.Rect{X: 10, Width: 500}
	if !state.resizeSFTPColumns(0, area.X-1000, area, 0) {
		t.Fatal("the name divider refused an over-drag")
	}
	shown := state.sftpColumnMetrics(area.Width, 0)[sftpColumnSize]
	if state.sftpColumnDraggedWidths[sftpColumnSize] != shown {
		t.Fatalf("stored size = %v, want the %v painted for this area", state.sftpColumnDraggedWidths[sftpColumnSize], shown)
	}
	// Widening the panel must not make the fixed column wider than the drag
	// left it; the stored width has to stay what the panel showed.
	if wider := state.sftpColumnMetrics(1000, 0)[sftpColumnSize]; wider != shown {
		t.Fatalf("size after widening = %v, want %v", wider, shown)
	}
}

func TestSFTPWindowColumnDividerRoutesItsDrag(t *testing.T) {
	state := newTestState(t, testOptions(t))
	w := &sftpWindow{owner: state}
	w.ui.columnArea[0] = gfx.Rect{X: 10, Width: 500}
	w.ui.columnWidths[0] = sftpColumnMetrics{328, 64, 108}
	press := gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
		Target: sftpWindowColumnDividers.At(0), X: 210,
	}
	if result, handled := w.columnResizePointer(press); !handled || !result.Handled {
		t.Fatal("the window's name divider did not take the press")
	}
	if !w.ui.columnDragging[0] || w.ui.columnDrag[0] != 0 {
		t.Fatalf("drag state = %v/%v, want side 0 divider 0", w.ui.columnDragging[0], w.ui.columnDrag[0])
	}
	move := press
	move.Kind, move.Captured = gfx.PointerMove, true
	move.X = 210
	if _, handled := w.columnResizePointer(move); !handled {
		t.Fatal("the window's drag did not take the move")
	}
	if state.sftpColumnDraggedWidths[sftpColumnSize] != 180 {
		t.Fatalf("size after the window drag = %v, want 180", state.sftpColumnDraggedWidths[sftpColumnSize])
	}
	up := press
	up.Kind = gfx.PointerUp
	if _, handled := w.columnResizePointer(up); !handled || w.ui.columnDragging[0] {
		t.Fatal("the window's drag did not end")
	}
	double := press
	double.ClickCount = 2
	if _, handled := w.columnResizePointer(double); !handled || !w.ui.columnFitPending[0] {
		t.Fatal("the window's double click did not ask for a fit")
	}
}

func TestSFTPColumnResizeNeedsBothFixedColumns(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if !state.sftpColumnResizeAvailable() {
		t.Fatal("the default columns are not resizable")
	}
	state.sftpColumns.setEnabled(sftpColumnSize, false)
	if state.sftpColumnResizeAvailable() {
		t.Fatal("a hidden size column left the dividers available")
	}
	state.sftpColumns.setEnabled(sftpColumnSize, true)
	state.sftpColumns.setEnabled(sftpColumnModified, false)
	if state.sftpColumnResizeAvailable() {
		t.Fatal("a hidden modified column left the dividers available")
	}
}
