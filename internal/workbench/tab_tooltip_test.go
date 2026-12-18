package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestTabTooltipStopsAtGapBeforeClose(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Invalidate = func() {}
	state.setHorizontalTabWidthMode(tabWidthUniform)
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		t.Fatal("no workspace tab")
	}
	doc := &fileDocument{owner: state, cacheKey: "notes", name: "notes.txt"}
	state.openDocumentInMainTab(doc)
	state.openSettings()
	size := gfx.Size{Width: 1400, Height: 900}
	cases := []struct {
		name     string
		activate func() bool
		match    func(barTab) bool
	}{
		{"workspace", func() bool { return state.activateWorkspace(workspace) }, func(tab barTab) bool {
			return !tab.document && !tab.settings && tab.workspace.ID == workspace
		}},
		{"document", func() bool { return state.activateDocumentTab(doc.tabID) }, func(tab barTab) bool { return tab.document }},
		{"settings", state.activateSettingsTab, func(tab barTab) bool { return tab.settings }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.activate() {
				t.Fatal("could not activate the tab")
			}
			var initial gfx.Canvas
			state.Paint(&initial, size)
			var tab barTab
			found := false
			for _, candidate := range state.chrome.bar.tabs {
				if tc.match(candidate) {
					tab, found = candidate, true
					break
				}
			}
			if !found {
				t.Fatal("tab not in window bar")
			}
			var content gfx.Rect
			switch {
			case tab.light.Valid():
				content = tab.light.Rect()
			case tab.title.Valid():
				content = tab.title.Rect()
			default:
				t.Fatal("tab has no content to place the pointer on")
			}
			closeHit, ok := hitByID(&initial, tab.closeID)
			if !ok || closeHit.Bounds.X <= content.X+content.Width {
				t.Fatalf("need space before close: content=%v close=%v", content, closeHit.Bounds)
			}
			var now time.Duration
			hover := func(x float32) gfx.ID {
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Device: gfx.PointerMouse, Target: tab.id, X: x, Y: content.Y + content.Height/2})
				for range 2 {
					now += time.Second
					var canvas gfx.Canvas
					canvas.SetClock(func() time.Duration { return now })
					canvas.SetInteraction(tab.id, gfx.ID{}, gfx.ID{}, false)
					state.Paint(&canvas, size)
				}
				return state.tooltip.Showing()
			}
			gapX := closeHit.Bounds.X - 1
			if got := hover(gapX); !got.IsZero() {
				t.Errorf("tooltip shown in the gap before close: %v", got)
			}
			if got := hover(content.X); got != tab.id {
				t.Fatalf("tab content lost its tooltip: %v", got)
			}
			if got := hover(gapX); !got.IsZero() {
				t.Error("moving toward close left the tooltip visible")
			}
			// Crossing into the gap repaints, a press in the gap keeps the
			// tooltip hidden, and leaving the window clears the state.
			event := func(kind gfx.PointerEventKind, x float32) gfx.PointerEvent {
				return gfx.PointerEvent{Kind: kind, Device: gfx.PointerMouse, Target: tab.id, X: x, Y: content.Y + content.Height/2}
			}
			if state.chrome.bar.tooltipGapTab != tab.id {
				t.Fatalf("gap state = %v, want %v", state.chrome.bar.tooltipGapTab, tab.id)
			}
			if !state.trackTabHover(event(gfx.PointerMove, content.X)) {
				t.Error("leaving the gap did not request a repaint")
			}
			if !state.trackTabHover(event(gfx.PointerMove, gapX)) {
				t.Error("entering the gap did not request a repaint")
			}
			if state.trackTabHover(event(gfx.PointerMove, gapX)) {
				t.Error("staying in the gap requested a repaint")
			}
			state.trackTabHover(event(gfx.PointerDown, gapX))
			if state.chrome.bar.tooltipGapTab != tab.id {
				t.Error("a press in the gap restored the tooltip")
			}
			if !state.trackTabHover(event(gfx.PointerExit, gapX)) || !state.chrome.bar.tooltipGapTab.IsZero() {
				t.Errorf("pointer exit did not clear the gap: %v", state.chrome.bar.tooltipGapTab)
			}
		})
	}
}
