package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestTabTooltipStopsAtStatusLight(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setHorizontalTabWidthMode(tabWidthUniform)
	size := gfx.Size{Width: 1400, Height: 900}
	var initial gfx.Canvas
	state.Paint(&initial, size)
	tab := state.chrome.bar.tabs[0]
	light := tab.light.Rect()
	closeHit, ok := hitByID(&initial, tab.closeID)
	if !ok || closeHit.Bounds.X <= light.X+light.Width {
		t.Fatalf("need space before close: light=%v close=%v", light, closeHit.Bounds)
	}
	var now time.Duration
	hover := func(x float32) gfx.ID {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Device: gfx.PointerMouse, Target: tab.id, X: x, Y: light.Y + light.Height/2})
		for range 2 {
			now += time.Second
			var canvas gfx.Canvas
			canvas.SetClock(func() time.Duration { return now })
			canvas.SetInteraction(tab.id, gfx.ID{}, gfx.ID{}, false)
			state.Paint(&canvas, size)
		}
		return state.tooltip.Showing()
	}
	if got := hover(closeHit.Bounds.X - 1); !got.IsZero() {
		t.Errorf("tooltip shown in the gap before close: %v", got)
	}
	if got := hover(light.X); got != tab.id {
		t.Fatalf("tab content lost its tooltip: %v", got)
	}
	if got := hover(closeHit.Bounds.X - 1); !got.IsZero() {
		t.Error("moving toward close left the tooltip visible")
	}
}
