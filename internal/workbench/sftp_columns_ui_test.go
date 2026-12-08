//go:build darwin || linux || windows

package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

// The columns editor keeps the painted reorder row: a 48px card with its 4px
// gap (52px row), a 28px six-dot handle at its start and the contents 40px in.
func TestSFTPColumnSettingsKeepsThePaintedReorderRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openSFTPColumnSettings()
	config := state.WindowConfig(app.Config{
		Width: 1200, Height: 900, Tree: Tree(), Paint: state.Paint,
		OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
	})
	view, err := headless.Open(config, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	var row, handle gfx.Rect
	for _, h := range view.Snapshot().Hits {
		if h.Role == gfx.RoleOption && h.Bounds.Height == sftpColumnRowHeight && row.Width == 0 {
			row = h.Bounds
		}
		if h.Role == gfx.RoleButton && h.Bounds.Width == 28 && h.Bounds.Height == 40 {
			handle = h.Bounds
		}
	}
	if row.Width == 0 || handle.Width == 0 {
		t.Fatalf("no %gpx row with a 28x40 handle: row=%+v handle=%+v", sftpColumnRowHeight, row, handle)
	}
	if handle.X != row.X+4 {
		t.Fatalf("handle x=%v, want the row's start at %v", handle.X, row.X+4)
	}
}

// All column rows and their switches fit inside the dialog list on a standard
// window without clipping the last column.
func TestSFTPColumnSettingsShowsAllRowsWithoutClipping(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.openSFTPColumnSettings()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1200, Height: 900})
	hits := canvas.Hits()
	rows := dialogRowHits(hits)
	if len(rows) != len(state.sftpColumns.entries) {
		t.Fatalf("painted %d rows, want all %d columns", len(rows), len(state.sftpColumns.entries))
	}
	list := state.sftpColumnEditor.list.Rect()
	for i, entry := range state.sftpColumns.entries {
		row := rows[i].Bounds
		if row.Y < list.Y-1 || row.Y+row.Height > list.Y+list.Height+1 {
			t.Fatalf("row %d (%q) %v overflows list %v", i, state.sftpColumnLabel(entry.Key), row, list)
		}
		sw, ok := switchHit(hits, state.sftpColumnLabel(entry.Key))
		if !ok {
			t.Fatalf("column %q painted no switch", state.sftpColumnLabel(entry.Key))
		}
		if sw.Bounds.Y < list.Y-1 || sw.Bounds.Y+sw.Bounds.Height > list.Y+list.Height+1 {
			t.Fatalf("switch for %q %v overflows list %v", state.sftpColumnLabel(entry.Key), sw.Bounds, list)
		}
	}
}

// On a short viewport the columns list shrinks to fit and wheel scrolling
// reaches the last column cleanly.
func TestSFTPColumnSettingsListScrollsToTheLastColumn(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.openSFTPColumnSettings()
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 640, Height: 480, Tree: Tree(), Invalidator: &invalidator, OnWake: state.Wake,
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1.25})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	view.Driver().Advance(250 * time.Millisecond)
	box := state.sftpColumnEditor.list.Rect()
	if box.Height >= float32(len(state.sftpColumns.entries))*sftpColumnRowHeight {
		t.Fatalf("expected short viewport to clamp list height below full content, got %v", box.Height)
	}
	if err := view.Scroll(gfx.ScrollEvent{X: box.X + box.Width/2, Y: box.Y + box.Height/2, DeltaY: 2000}); err != nil {
		t.Fatal(err)
	}
	view.Driver().Advance(250 * time.Millisecond)
	last := state.sftpColumns.entries[len(state.sftpColumns.entries)-1]
	hit, ok := switchHit(view.Snapshot().Hits, state.sftpColumnLabel(last.Key))
	if !ok {
		t.Fatalf("the last column %q was not painted at the end", state.sftpColumnLabel(last.Key))
	}
	list := state.sftpColumnEditor.list.Rect()
	if hit.Bounds.Y < list.Y-1 || hit.Bounds.Y+hit.Bounds.Height > list.Y+list.Height+1 {
		t.Fatalf("last switch %v is not inside list %v after scrolling to the end", hit.Bounds, list)
	}
	if !state.sftpColumnEditor.rows.AtEnd() {
		t.Fatal("the list did not report its end after scrolling to the bottom")
	}
}
