package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// hostGridFrame paints the card grid once at a controlled clock time, the way the
// runtime's frame loop does, so the canvas's glide transition can be observed.
func hostGridFrame(state *State, canvas *gfx.Canvas, size gfx.Size, now *time.Duration, at time.Duration) {
	*now = at
	canvas.Reset()
	canvas.BeginFrame()
	state.Paint(canvas, size)
	canvas.EndFrame()
}

func hostGridHitY(canvas *gfx.Canvas, id gfx.ID) (float32, bool) {
	for _, hit := range canvas.Hits() {
		if hit.ID == id {
			return hit.Bounds.Y, true
		}
	}
	return 0, false
}

// A grid that nothing moves does not animate: the place each card glides to is
// its place in the scrolled content, so a still frame leaves the canvas at rest.
func TestHostGridDoesNotAnimateAtRest(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })
	hostGridFrame(state, &canvas, size, &now, 0)
	hostGridFrame(state, &canvas, size, &now, 50*time.Millisecond)
	if canvas.Animating() {
		t.Fatal("the grid animates though nothing moved")
	}
}

// Moving a host into another group changes the card layout; the moved card is
// glided to its new place instead of jumping, and the glide settles.
func TestHostGridCardGlidesWhenMovedToAnotherGroup(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })
	hostGridFrame(state, &canvas, size, &now, 0)

	hostID := state.hosts[0].ID
	id := hitHostList.At(int(hostID))
	start, ok := hostGridHitY(&canvas, id)
	if !ok {
		t.Fatal("the source card is not painted")
	}
	if !state.moveHostToGroup(hostID, "Team2") {
		t.Fatal("the host did not move to Team2")
	}
	state.hostRevealID = 0 // read only by the page paint, not by Paint here

	hostGridFrame(state, &canvas, size, &now, 1*time.Millisecond)
	hostGridFrame(state, &canvas, size, &now, 110*time.Millisecond)
	mid, ok := hostGridHitY(&canvas, id)
	if !ok {
		t.Fatal("the moved card is not painted")
	}
	if !canvas.Animating() {
		t.Fatal("the move did not start a glide")
	}
	hostGridFrame(state, &canvas, size, &now, 700*time.Millisecond)
	end, ok := hostGridHitY(&canvas, id)
	if !ok {
		t.Fatal("the moved card is not painted after settling")
	}
	if canvas.Animating() {
		t.Fatal("the glide did not settle")
	}
	if end == start {
		t.Fatalf("moving the host did not change the card's place (y=%v)", end)
	}
	if mid == start || mid == end {
		t.Fatalf("the card was not mid-glide: start=%v mid=%v end=%v", start, mid, end)
	}
}
