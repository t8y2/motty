package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestWindowBarKeepsDragStripWithManyHorizontalTabs(t *testing.T) {
	for _, tc := range []struct {
		width float32
		tabs  int
	}{
		{1395, 12},
		{1200, 8},
	} {
		state := newTestState(t, testOptions(t))
		for i := 1; i <= tc.tabs; i++ {
			openNamedTestTab(t, state, fmt.Sprintf("host-%02d", i))
		}
		view := verticalTabsWindow(t, state, gfx.Size{Width: tc.width, Height: 680})
		hits := view.Snapshot().Hits
		add, ok := hitByIDSnapshot(hits, hitNewTab)
		if !ok {
			t.Fatalf("w=%.0f tabs=%d: no new-tab button", tc.width, tc.tabs)
		}
		picker, ok := hitByIDSnapshot(hits, hitWindowBarTabsList)
		if !ok {
			t.Fatalf("w=%.0f tabs=%d: expected the tab picker with the tabs overflowing", tc.width, tc.tabs)
		}
		var toolbar gfx.Hit
		hasToolbar := false
		for _, slot := range state.toolbarDock.topRight.slots {
			if hit, ok := hitByIDSnapshot(hits, slot.tool.id); ok {
				toolbar, hasToolbar = hit, true
				break
			}
		}
		if !hasToolbar {
			t.Fatalf("w=%.0f tabs=%d: no toolbar button in the bar", tc.width, tc.tabs)
		}
		if add.Bounds.X+add.Bounds.Width > picker.Bounds.X+0.5 {
			t.Fatalf("w=%.0f tabs=%d: the new-tab button overlaps the tab picker", tc.width, tc.tabs)
		}
		if picker.Bounds.X+picker.Bounds.Width > toolbar.Bounds.X+0.5 {
			t.Fatalf("w=%.0f tabs=%d: the tab picker overlaps the toolbar", tc.width, tc.tabs)
		}
		tabs := 0
		for _, entry := range state.chrome.bar.tabs {
			tab, ok := hitByIDSnapshot(hits, entry.id)
			if !ok {
				continue
			}
			tabs++
			if tab.Bounds.X+tab.Bounds.Width > add.Bounds.X+0.5 {
				t.Errorf("w=%.0f tabs=%d: tab %q overlaps the strip right of the new-tab button", tc.width, tc.tabs, entry.label)
			}
			// Tabs stay clickable from the window's top edge, as on a fresh bar.
			if tab.Bounds.Height < windowBarHeight-0.5 {
				t.Errorf("w=%.0f tabs=%d: tab %q is only %.0fpx tall", tc.width, tc.tabs, entry.label, tab.Bounds.Height)
			}
			x := tab.Bounds.X + tab.Bounds.Width/2
			if kind := view.PressAt(x, 1); kind != app.PressControl {
				t.Errorf("w=%.0f tabs=%d: press on tab %q at the top edge = %v, want a control", tc.width, tc.tabs, entry.label, kind)
			}
		}
		if tabs == 0 {
			t.Fatalf("w=%.0f tabs=%d: no tabs in the bar", tc.width, tc.tabs)
		}
		for _, control := range []struct {
			name string
			hit  gfx.Hit
		}{{"new-tab button", add}, {"tab picker", picker}, {"toolbar button", toolbar}} {
			x, y := control.hit.Bounds.X+control.hit.Bounds.Width/2, control.hit.Bounds.Y+control.hit.Bounds.Height/2
			if kind := view.PressAt(x, y); kind != app.PressControl {
				t.Errorf("w=%.0f tabs=%d: press on the %s = %v, want a control", tc.width, tc.tabs, control.name, kind)
			}
		}
		// The bar is the custom titlebar's move region; right of the new-tab
		// button it must keep a strip wide enough to grab the window from.
		for _, y := range []float32{1, windowBarHeight / 2, windowBarHeight - 1} {
			run, longest, start := 0, 0, float32(0)
			for x := int(add.Bounds.X + add.Bounds.Width); x < int(picker.Bounds.X); x++ {
				if view.PressAt(float32(x), y) != app.PressMove {
					run = 0
					continue
				}
				run++
				if run > longest {
					longest, start = run, float32(x)-float32(run)+1
				}
			}
			if longest < 28 {
				t.Errorf("w=%.0f tabs=%d y=%.0f: longest drag strip right of the new-tab button is %dpx (x=%.0f), want at least 28px", tc.width, tc.tabs, y, longest, start)
			}
		}
	}
}
