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

// The card view paints the hosts page's mixed order: a group stored at a gap
// between ungrouped hosts is drawn below the host before it and above the one
// after. (The group is placed between hosts; a group can no longer be dragged
// onto the retired 「主机」 bucket header because the bucket is transparent there.)
func TestHostGridPaintsNamedGroupBetweenUngroupedHosts(t *testing.T) {
	state := defaultBucketState(t)
	state.hostView = hostViewGrid
	state.setGroupHostGap("1212", 1) // after the one ungrouped host
	state.setGroupHostGap("1213", 1) // after 1212's subtree in the group order
	state.refreshHostGroups()
	state.rebuildHostTreeRows()
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	headerY := func(path string) (float32, bool) {
		index := state.hostGroupIndex(path)
		if index < 0 {
			return 0, false
		}
		hit, ok := hitByID(&canvas, hitHostGroupOpenList.At(index))
		return hit.Bounds.Y, ok
	}
	hostHit, okHost := hitByID(&canvas, hitHostList.At(int(state.hosts[0].ID)))
	movedY, okMoved := headerY("1212")
	nextY, okNext := headerY("1213")
	if !okHost || !okMoved || !okNext {
		t.Fatalf("a row is missing: host=%v 1212=%v 1213=%v", okHost, okMoved, okNext)
	}
	if !(hostHit.Bounds.Y < movedY && movedY < nextY) {
		t.Fatalf("grid order not mixed: host y=%v, 1212 y=%v, 1213 y=%v", hostHit.Bounds.Y, movedY, nextY)
	}
}
