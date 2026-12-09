package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// defaultBucketState is hosts with no group (the 「主机」 bucket) plus two named
// groups, the shape the card view shows when some hosts are ungrouped.
func defaultBucketState(t *testing.T) *State {
	t.Helper()
	state := nestedHostGroupState(t)
	state.hosts[0].Group = ""
	state.hosts[1].Group = "1212"
	state.hosts[2].Group = "1213"
	state.hostDataChanged()
	return state
}

// Dragging a named group onto the top strip of the 「主机」 bucket orders it above
// that bucket and paints it first, instead of the bucket being pinned first and
// refusing the drop.
func TestHostGridNamedGroupOrdersAboveDefaultBucket(t *testing.T) {
	state := defaultBucketState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	source := gridGroupHit(t, &canvas, state, "1212")
	target := gridGroupHit(t, &canvas, state, "") // the 主机 bucket
	config := gridDragConfig(state)
	strip := hostGridDropShare / 2
	dragGridGroupAt(t, state, &canvas, config, source, target, size, strip)
	releaseGridGroupAt(config, source, target, size, strip)

	// The painted order is what the user sees: read each header's place after the
	// move, not only the model's order.
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	headerY := func(path string) (float32, bool) {
		index := state.hostGroupIndex(path)
		if index < 0 {
			return 0, false
		}
		hit, ok := hitByID(&canvas, hitHostGroupOpenList.At(index))
		return hit.Bounds.Y, ok
	}
	movedY, okMoved := headerY("1212")
	bucketY, okBucket := headerY("")
	if !okMoved || !okBucket {
		t.Fatalf("a header is missing: 1212=%v 主机=%v", okMoved, okBucket)
	}
	if movedY >= bucketY {
		t.Fatalf("1212 is not painted above 主机: 1212 y=%v, 主机 y=%v", movedY, bucketY)
	}
}
