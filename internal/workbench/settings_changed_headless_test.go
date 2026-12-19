//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// A page marks the rows whose option the saved state holds away from the
// defaults, and its Restore button says how many there are: changing one setting
// draws the mark on its row, and putting the page back to the defaults takes it
// away again.
func TestChangedSettingsCarryAMark(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1280, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	frame := func() {
		t.Helper()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	// marked are the rows the page says it marked, as the user sees them.
	marked := func() []gfx.Rect {
		t.Helper()
		rows := state.settings.declared.marked
		rects := make([]gfx.Rect, 0, len(rows))
		for _, row := range rows {
			rects = append(rects, row.Rect())
		}
		return rects
	}
	// stripe reports whether the row paints the stripe it is marked with.
	stripe := func(row gfx.Rect) bool {
		t.Helper()
		for _, primitive := range view.Snapshot().Primitives {
			bounds := primitive.Bounds
			if bounds.Width != settingsChangedMarkWidth || bounds.Height <= 0 {
				continue
			}
			if bounds.X < row.X || bounds.X > row.X+settingsChangedMarkInset+settingsChangedMarkWidth {
				continue
			}
			if bounds.Y+bounds.Height < row.Y || bounds.Y > row.Bottom() {
				continue
			}
			return true
		}
		return false
	}

	frame()
	if rows := marked(); len(rows) != 0 {
		t.Fatalf("a page nothing changed marks %d rows", len(rows))
	}

	// Turn one setting away from its default, through the page's own switch.
	state.Click(hitSettingsOutputAlerts)
	frame()
	rows := marked()
	if len(rows) != 1 {
		t.Fatalf("changing one setting marks %d rows, want 1", len(rows))
	}
	if !stripe(rows[0]) {
		t.Fatal("the changed row painted no stripe")
	}
	count := fmt.Sprintf(state.messages.SettingsRestoreDefaultsChangedFmt, 1)
	if !view.HasText(count) {
		t.Fatalf("the page's Restore button does not say %q", count)
	}

	// Putting the page back takes the mark away with the change.
	clickSnapshotHit(t, view, hitSettingsRestoreDefaults)
	clickSnapshotHit(t, view, hitFormSubmit)
	frame()
	if rows := marked(); len(rows) != 0 {
		t.Fatalf("restoring the page left %d rows marked", len(rows))
	}
	if view.HasText(count) {
		t.Fatal("the Restore button still says something changed")
	}
}
