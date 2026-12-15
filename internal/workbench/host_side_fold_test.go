package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// hostSideRowOf names the row of a group in the tree, or -1.
func hostSideRowOf(state *State, name string) int {
	for i, row := range state.hostSideRows {
		if row.Kind == hostSideRowGroup && state.hostGroups[row.GroupIndex].Name == name {
			return i
		}
	}
	return -1
}

// Closing a folder in the tree folds the tree alone: the list beside it keeps
// the hosts the tree no longer shows, which is what the folder's chevron means
// there.
func TestHostSideFoldLeavesTheListOpen(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostSide.open = true
	size := gfx.Size{Width: 1400, Height: 900}
	paintAt(state, size)
	team := state.hostGroupIndex("Team")
	before := append([]hostTreeRow(nil), state.hostTreeRows...)
	expanded := state.hostGroups[team].Expanded
	row := hostSideRowOf(state, "Team")
	if row < 0 {
		t.Fatalf("Team is not a row of the tree: %+v", state.hostSideRows)
	}
	clickRow(state, size, state.hostSide.tree.DisclosureID(row))
	if hostSideRowOf(state, "Team/Dev") >= 0 || hostSideRowOf(state, "Team/Prod") >= 0 {
		t.Fatalf("the tree still shows Team's subgroups: %+v", state.hostSideRows)
	}
	if len(state.hostTreeRows) != len(before) {
		t.Fatalf("folding the tree changed the list: %+v, was %+v", state.hostTreeRows, before)
	}
	for i := range before {
		if state.hostTreeRows[i] != before[i] {
			t.Fatalf("folding the tree changed list row %d: %+v, was %+v", i, state.hostTreeRows[i], before[i])
		}
	}
	if state.hostGroups[team].Expanded != expanded {
		t.Fatal("folding the tree changed the list's expansion")
	}
}

// The list's own fold does not fold the tree's subgroups either: each view
// keeps the rows it shows.
func TestHostListFoldLeavesTheSideTreeOpen(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostSide.open = true
	paintAt(state, gfx.Size{Width: 1400, Height: 900})
	state.toggleHostGroup(state.hostGroupIndex("Team"))
	if row := hostSideRowOf(state, "Team/Dev"); row < 0 {
		t.Fatalf("folding the list hid Team/Dev in the tree: %+v", state.hostSideRows)
	}
	if row := hostSideRowOf(state, "Team/Prod"); row < 0 {
		t.Fatalf("folding the list hid Team/Prod in the tree: %+v", state.hostSideRows)
	}
}

// A folder of hosts alone has nothing to open in the tree, so it offers no
// chevron; a folder of folders does.
func TestHostSideTreeOffersAChevronOnlyForSubgroups(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostSide.open = true
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	team, leaf := hostSideRowOf(state, "Team"), hostSideRowOf(state, "Team/Dev")
	if team < 0 || leaf < 0 {
		t.Fatalf("the tree rows are %+v", state.hostSideRows)
	}
	if !state.hostSideRows[team].Branch {
		t.Fatal("Team holds subgroups but the tree gives it no chevron")
	}
	if state.hostSideRows[leaf].Branch {
		t.Fatal("Team/Dev holds no subgroups but the tree gives it a chevron")
	}
	if _, ok := hitByID(canvas, state.hostSide.tree.DisclosureID(team)); !ok {
		t.Fatal("Team's chevron is not painted")
	}
	if _, ok := hitByID(canvas, state.hostSide.tree.DisclosureID(leaf)); ok {
		t.Fatal("a leaf group's chevron is painted")
	}
}

// The tree's expand-all and collapse-all move the tree's folds, not the list's.
func TestHostSideFoldsAllLeaveTheListOpen(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostSide.open = true
	paintAt(state, gfx.Size{Width: 1400, Height: 900})
	before := append([]hostTreeRow(nil), state.hostTreeRows...)
	state.setHostGroupFolds(false)
	if row := hostSideRowOf(state, "Team/Dev"); row >= 0 {
		t.Fatalf("collapse-all left Team/Dev in the tree: %+v", state.hostSideRows)
	}
	if len(state.hostTreeRows) != len(before) {
		t.Fatalf("collapse-all changed the list: %+v, was %+v", state.hostTreeRows, before)
	}
	state.setHostGroupFolds(true)
	if row := hostSideRowOf(state, "Team/Dev"); row < 0 {
		t.Fatalf("expand-all did not bring Team/Dev back: %+v", state.hostSideRows)
	}
}
