//go:build darwin || windows || linux

package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func hostGridTestState(t *testing.T) *State {
	t.Helper()
	state := manyHostsState(t, 6)
	state.hostView = hostViewGrid
	state.hosts[0].Group = "SSH"
	state.hosts[1].Group = "SSH"
	state.hosts[2].Group = "SSH"
	state.hosts[3].Group = "SSH"
	state.hosts[4].Group = "Other"
	state.hosts[5].Group = "Other"
	state.hostDataChanged()
	return state
}

func hostGridFrame(state *State, canvas *gfx.Canvas, size gfx.Size, now *time.Duration, at time.Duration) {
	*now = at
	canvas.Reset()
	canvas.BeginFrame()
	state.Paint(canvas, size)
	canvas.EndFrame()
}

func hostGridHitBounds(canvas *gfx.Canvas, id gfx.ID) (gfx.Rect, bool) {
	for _, hit := range canvas.Hits() {
		if hit.ID == id {
			return hit.Bounds, true
		}
	}
	return gfx.Rect{}, false
}

func assertHostGridNoOverlap(t *testing.T, state *State, canvas *gfx.Canvas, context string) {
	t.Helper()
	var cards []gfx.Hit
	for _, host := range state.hosts {
		id := hitHostList.At(int(host.ID))
		if bounds, ok := hostGridHitBounds(canvas, id); ok {
			cards = append(cards, gfx.Hit{ID: id, Bounds: bounds})
		}
	}
	if len(cards) == 0 {
		t.Fatalf("%s: no host cards painted", context)
	}
	for i := range cards {
		for j := i + 1; j < len(cards); j++ {
			a, b := cards[i].Bounds, cards[j].Bounds
			if a.X < b.Right() && b.X < a.Right() && a.Y < b.Bottom() && b.Y < a.Bottom() {
				t.Fatalf("%s: cards overlap: %+v and %+v", context, a, b)
			}
		}
	}
	for i := range state.hostGroups {
		if bounds, ok := hostGridHitBounds(canvas, hitHostGroupOpenList.At(i)); ok {
			if bounds.Y < state.chrome.hostList.Y-0.5 {
				t.Fatalf("%s: group header %d escaped above grid viewport: header=%+v list=%+v", context, i, bounds, state.chrome.hostList)
			}
		}
	}
}

func TestHostGridDoesNotAnimateAtRest(t *testing.T) {
	state := hostGridTestState(t)
	size := gfx.Size{Width: 1200, Height: 900}
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })
	hostGridFrame(state, &canvas, size, &now, 0)
	hostGridFrame(state, &canvas, size, &now, 50*time.Millisecond)
	if canvas.Animating() {
		t.Fatal("the grid animates though nothing moved")
	}
}

func TestHostGridDoesNotGlideWhenResized(t *testing.T) {
	state := hostGridTestState(t)
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })

	sizes := []struct {
		name string
		size gfx.Size
	}{
		{name: "initial wide", size: gfx.Size{Width: 1200, Height: 900}},
		// Same column count, narrower cardWidth shifts column 1+ X coordinates.
		{name: "narrower same column count", size: gfx.Size{Width: 1120, Height: 900}},
		// Crosses down to fewer columns.
		{name: "fewer columns", size: gfx.Size{Width: 820, Height: 900}},
		// Crosses compact header threshold (layout.main.Width < 450) and 1 column.
		{name: "narrow compact single column", size: gfx.Size{Width: 520, Height: 900}},
		// Crosses back up out of compact header and adds columns again.
		{name: "wider multi column", size: gfx.Size{Width: 960, Height: 900}},
	}

	at := time.Duration(0)
	for i, step := range sizes {
		hostGridFrame(state, &canvas, step.size, &now, at)
		if i > 0 && canvas.Animating() {
			t.Fatalf("%s (%v): resize started a glide animation", step.name, step.size)
		}
		assertHostGridNoOverlap(t, state, &canvas, step.name)

		snapshot := make(map[gfx.ID]gfx.Rect, len(state.hosts)+len(state.hostGroups))
		for _, host := range state.hosts {
			id := hitHostList.At(int(host.ID))
			if bounds, ok := hostGridHitBounds(&canvas, id); ok {
				snapshot[id] = bounds
			}
		}
		for g := range state.hostGroups {
			id := hitHostGroupOpenList.At(g)
			if bounds, ok := hostGridHitBounds(&canvas, id); ok {
				snapshot[id] = bounds
			}
		}

		hostGridFrame(state, &canvas, step.size, &now, at+700*time.Millisecond)
		if canvas.Animating() {
			t.Fatalf("%s (%v): still animating after settling", step.name, step.size)
		}
		for id, got := range snapshot {
			want, ok := hostGridHitBounds(&canvas, id)
			if !ok {
				t.Fatalf("%s: control disappeared after settling", step.name)
			}
			if got != want {
				t.Fatalf("%s: control was offset mid-glide on resize frame: got=%+v want=%+v", step.name, got, want)
			}
		}
		at += time.Second
	}
}

func TestHostGridResizeCancelsActiveGlide(t *testing.T) {
	state := hostGridTestState(t)
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })

	size := gfx.Size{Width: 1200, Height: 900}
	hostGridFrame(state, &canvas, size, &now, 0)

	hostID := state.hosts[0].ID
	if !state.moveHostToGroup(hostID, "Other") {
		t.Fatal("the host did not move to Other")
	}
	state.hostRevealID = 0

	hostGridFrame(state, &canvas, size, &now, 1*time.Millisecond)
	hostGridFrame(state, &canvas, size, &now, 80*time.Millisecond)
	if !canvas.Animating() {
		t.Fatal("expected active glide after moving host between groups")
	}

	// Resizing while a move glide is in flight must snap cleanly and stop animating.
	resized := gfx.Size{Width: 820, Height: 900}
	hostGridFrame(state, &canvas, resized, &now, 100*time.Millisecond)
	if canvas.Animating() {
		t.Fatal("resize left a stale glide animating")
	}
	id := hitHostList.At(int(hostID))
	atResize, ok := hostGridHitBounds(&canvas, id)
	if !ok {
		t.Fatal("moved card missing after resize")
	}
	assertHostGridNoOverlap(t, state, &canvas, "resize during active glide")

	hostGridFrame(state, &canvas, resized, &now, 800*time.Millisecond)
	settled, ok := hostGridHitBounds(&canvas, id)
	if !ok {
		t.Fatal("moved card missing after settle")
	}
	if atResize != settled {
		t.Fatalf("moved card kept stale glide offset after resize: got=%+v want=%+v", atResize, settled)
	}
}

func TestHostGridDoesNotGlideWhenViewportOriginShifts(t *testing.T) {
	state := hostGridTestState(t)
	state.groupActions.rows = make([]gfx.Rect, len(state.hostGroups))
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })

	theme := state.Theme()
	page := ui.NewPage(ui.PageConfig{Theme: &theme})
	paint := state.ensureHostGridPaint()
	if state.hostGridHandlers.Pointer == nil {
		state.hostGridHandlers.Pointer = state.hostGridPointer
	}

	drawAt := func(at time.Duration, left, top float32) {
		now = at
		canvas.Reset()
		canvas.BeginFrame()
		page.Draw(&canvas, gfx.Rect{Width: 1200, Height: 900}, func() {
			ui.Control(state.messages.NavHosts, &state.hostGridHandlers).
				Absolute().Left(left).Top(top).Width(700).Height(600).Clip().
				Draw(paint.draw)
		})
		canvas.EndFrame()
	}

	drawAt(0, 20, 100)
	drawAt(100*time.Millisecond, 60, 140)
	if canvas.Animating() {
		t.Fatal("shifting viewport origin at constant width started a glide animation")
	}
}

func TestHostGridCardGlidesWhenMovedToAnotherGroup(t *testing.T) {
	state := hostGridTestState(t)
	var canvas gfx.Canvas
	now := time.Duration(0)
	canvas.SetClock(func() time.Duration { return now })

	// Resize first so we also confirm moves still glide after a resize settles.
	hostGridFrame(state, &canvas, gfx.Size{Width: 1200, Height: 900}, &now, 0)
	size := gfx.Size{Width: 820, Height: 900}
	hostGridFrame(state, &canvas, size, &now, 10*time.Millisecond)
	hostGridFrame(state, &canvas, size, &now, 20*time.Millisecond)

	hostID := state.hosts[0].ID
	id := hitHostList.At(int(hostID))
	start, ok := hostGridHitBounds(&canvas, id)
	if !ok {
		t.Fatal("the source card is not painted")
	}
	if !state.moveHostToGroup(hostID, "Other") {
		t.Fatal("the host did not move to Other")
	}
	state.hostRevealID = 0

	hostGridFrame(state, &canvas, size, &now, 21*time.Millisecond)
	hostGridFrame(state, &canvas, size, &now, 130*time.Millisecond)
	mid, ok := hostGridHitBounds(&canvas, id)
	if !ok {
		t.Fatal("the moved card is not painted")
	}
	if !canvas.Animating() {
		t.Fatal("the move did not start a glide")
	}
	hostGridFrame(state, &canvas, size, &now, 800*time.Millisecond)
	end, ok := hostGridHitBounds(&canvas, id)
	if !ok {
		t.Fatal("the moved card is not painted after settling")
	}
	if canvas.Animating() {
		t.Fatal("the glide did not settle")
	}
	if end.Y == start.Y {
		t.Fatalf("moving the host did not change the card's row (y=%v)", end.Y)
	}
	if mid.Y == start.Y || mid.Y == end.Y {
		t.Fatalf("the card was not mid-glide: start=%v mid=%v end=%v", start.Y, mid.Y, end.Y)
	}
}
