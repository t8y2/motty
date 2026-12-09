package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// dragGridCardTo presses a host's card in the card grid, drags it past the start
// threshold and lets go over at. It repaints after the drag begins so the cards'
// and headers' geometry of this frame is what the drop reads, as the runtime does.
func dragGridCardTo(t *testing.T, state *State, size gfx.Size, hostID uint32, at gfx.Point) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	card, ok := hitByID(&canvas, hitHostList.At(int(hostID)))
	if !ok {
		t.Fatalf("host %d has no card", hostID)
	}
	start := gfx.Point{X: card.Bounds.X + card.Bounds.Width/2, Y: card.Bounds.Y + card.Bounds.Height/2}
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: card.ID, X: start.X, Y: start.Y, Viewport: size})
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: card.ID, Captured: true,
		X: start.X, Y: start.Y + hostDragSlop + 3, Viewport: size})
	if !state.hostSort.enabled {
		t.Fatal("dragging a card did not start a drag")
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size) // the handles and header rows this drag reads
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: card.ID, Captured: true, X: at.X, Y: at.Y, Viewport: size})
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: card.ID, Captured: true, X: at.X, Y: at.Y, Viewport: size})
}

// gridGroupCenter is the middle of a group's header row, where a card dropped is
// taken into that group.
func gridGroupCenter(t *testing.T, state *State, size gfx.Size, path string) gfx.Point {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	index := state.hostGroupIndex(path)
	if index < 0 {
		t.Fatalf("missing group %q", path)
	}
	hit, ok := hitByID(&canvas, hitHostGroupOpenList.At(index))
	if !ok {
		t.Fatalf("group %q has no header", path)
	}
	return gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
}

// A card dragged out of its group onto another group's header joins that group,
// as the list view's Tree moves a row onto a group.
func TestHostGridCardDroppedOnGroupHeaderMovesIntoThatGroup(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	sourceID := state.hosts[0].ID
	if state.hosts[0].Group != "Team/Prod/EU" {
		t.Fatalf("fixture host is in %q", state.hosts[0].Group)
	}
	at := gridGroupCenter(t, state, size, "Team2")
	dragGridCardTo(t, state, size, sourceID, at)

	moved, _ := state.hostByID(sourceID)
	if moved.Group != "Team2" {
		t.Fatalf("card dropped on Team2 landed in %q", moved.Group)
	}
}

// A card dragged onto a card in another group moves into that group and takes the
// place beside that card: the drop also reorders, as a drop beside a list row does.
func TestHostGridCardDroppedOnCardInOtherGroupMovesAndOrdersIt(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	sourceID, targetID := state.hosts[0].ID, state.hosts[2].ID
	target, ok := hitByID(&canvas, hitHostList.At(int(targetID)))
	if !ok {
		t.Fatal("target card is not painted")
	}
	// The right half drops after the target card.
	at := gfx.Point{X: target.Bounds.X + target.Bounds.Width - 4, Y: target.Bounds.Y + target.Bounds.Height/2}
	dragGridCardTo(t, state, size, sourceID, at)

	moved, _ := state.hostByID(sourceID)
	if moved.Group != "Team2" {
		t.Fatalf("card dropped beside a Team2 card landed in %q", moved.Group)
	}
	sourceAt, targetAt := -1, -1
	for index, host := range state.hosts {
		switch host.ID {
		case sourceID:
			sourceAt = index
		case targetID:
			targetAt = index
		}
	}
	if sourceAt < 0 || targetAt < 0 || sourceAt != targetAt+1 {
		t.Fatalf("the card landed at %d beside a target at %d", sourceAt, targetAt)
	}
}

// Dropping a card back on its own group's header is not a cross-group move: it
// leaves the host where it is and does not start a move into the group it is in.
func TestHostGridCardDroppedOnOwnGroupHeaderStays(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	sourceID := state.hosts[0].ID
	at := gridGroupCenter(t, state, size, "Team/Prod/EU")
	dragGridCardTo(t, state, size, sourceID, at)

	moved, _ := state.hostByID(sourceID)
	if moved.Group != "Team/Prod/EU" {
		t.Fatalf("dropping on its own group moved the card to %q", moved.Group)
	}
}
