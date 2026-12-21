package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestWindowBarTabArrowsDoNotOverlapOnNarrowResize(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for i := 1; i <= 10; i++ {
		openNamedTestTab(t, state, fmt.Sprintf("host-%02d", i))
	}
	state.sftpPinnedTab = true
	// Place many toolbar entries in the top zone so the toolbar hits its limit
	// and shows the overflow button, matching a crowded titlebar.
	state.toolbars.dock = state.toolbars.dock[:0]
	for group, specs := range toolbarCatalog {
		for _, spec := range specs {
			state.toolbars.dock = append(state.toolbars.dock, toolbarDockEntry{
				Group: toolbarGroup(group),
				Key:   spec.key,
				Zone:  toolbarDockTop,
			})
		}
	}
	state.activateTab(4)

	for _, width := range []float32{500, 800, MinimumWindowWidth, 1100, 1280, 1440} {
		view := verticalTabsWindow(t, state, gfx.Size{Width: width, Height: 680})
		strip := &state.tabStrip
		if strip.max > 0 {
			strip.offset = strip.max / 2
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
		}
		hits := view.Snapshot().Hits
		prev, hasPrev := hitByIDSnapshot(hits, hitWindowBarTabsPrevious)
		next, hasNext := hitByIDSnapshot(hits, hitWindowBarTabsNext)
		add, hasAdd := hitByIDSnapshot(hits, hitNewTab)
		picker, hasPicker := hitByIDSnapshot(hits, hitWindowBarTabsList)
		t.Logf("w=%.0f areaW=%.1f rowW=%.1f max=%.1f off=%.1f prev=%v(%.1f..%.1f) next=%v(%.1f..%.1f) add=%v(%.1f..%.1f) picker=%v(%.1f..%.1f)",
			width, strip.area.Width, state.chrome.geometry.row.Width, strip.max, strip.offset,
			hasPrev, prev.Bounds.X, prev.Bounds.X+prev.Bounds.Width,
			hasNext, next.Bounds.X, next.Bounds.X+next.Bounds.Width,
			hasAdd, add.Bounds.X, add.Bounds.X+add.Bounds.Width,
			hasPicker, picker.Bounds.X, picker.Bounds.X+picker.Bounds.Width)
		if hasPrev && hasNext && prev.Bounds.X+prev.Bounds.Width > next.Bounds.X+0.5 {
			t.Errorf("w=%.0f: prev overlaps next", width)
		}
		if hasNext && hasAdd && next.Bounds.X+next.Bounds.Width > add.Bounds.X+0.5 {
			t.Errorf("w=%.0f: next overlaps add (by %.1fpx)", width, next.Bounds.X+next.Bounds.Width-add.Bounds.X)
		}
		if hasNext && hasPicker && next.Bounds.X+next.Bounds.Width > picker.Bounds.X+0.5 {
			t.Errorf("w=%.0f: next overlaps picker (by %.1fpx)", width, next.Bounds.X+next.Bounds.Width-picker.Bounds.X)
		}
		if hasPrev && hasAdd && prev.Bounds.X+prev.Bounds.Width > add.Bounds.X+0.5 {
			t.Errorf("w=%.0f: prev overlaps add (by %.1fpx)", width, prev.Bounds.X+prev.Bounds.Width-add.Bounds.X)
		}
		if hasPrev && hasPicker && prev.Bounds.X+prev.Bounds.Width > picker.Bounds.X+0.5 {
			t.Errorf("w=%.0f: prev overlaps picker (by %.1fpx)", width, prev.Bounds.X+prev.Bounds.Width-picker.Bounds.X)
		}
		if hasAdd && hasPicker && add.Bounds.X+add.Bounds.Width > picker.Bounds.X+0.5 {
			t.Errorf("w=%.0f: add overlaps picker (by %.1fpx)", width, add.Bounds.X+add.Bounds.Width-picker.Bounds.X)
		}
	}
}
