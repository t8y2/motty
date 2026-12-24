package workbench

import (
	"strconv"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// ungroupedTreeState is a catalog of the kind the issue's reporter saved: named
// groups the user has ordered by hand, and two hosts filed in no folder at all.
// The order is manual with every group's Order set, which is what used to sort
// the unnamed bucket last, right below the group list (see #3526).
func ungroupedTreeState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_u1", Label: "IP1", Address: "10.0.0.1", Protocol: protocolSSH, Port: 22},
		{ID: 2, CatalogID: "host_u2", Label: "IP2", Address: "10.0.0.2", Protocol: protocolSSH, Port: 22},
		{ID: 3, CatalogID: "host_a1", Label: "a1", Address: "10.0.0.3", Group: "A", Protocol: protocolSSH, Port: 22},
		{ID: 4, CatalogID: "host_b1", Label: "b1", Address: "10.0.0.4", Group: "A/B", Protocol: protocolSSH, Port: 22},
		{ID: 5, CatalogID: "host_c1", Label: "c1", Address: "10.0.0.5", Group: "B", Protocol: protocolSSH, Port: 22},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.hostGroups = nil
	state.hostDataChanged()
	for _, name := range []string{"A", "A/B", "B"} {
		index := state.hostGroupIndex(name)
		if index < 0 {
			t.Fatalf("the hosts did not imply group %q", name)
		}
		state.hostGroups[index].Explicit = true
	}
	for index := range state.hostGroups {
		state.hostGroups[index].Order = index + 1
	}
	state.hostOrder = hostOrderManual
	state.hostSide.open = true
	state.hostSide.width = 240
	state.refreshHostGroups()
	paintAt(state, hostSideFoldWindow)
	if !state.hostSide.visible {
		t.Fatal("the group tree is not beside the list")
	}
	return state
}

// hostRowOf names the tree row of a host by its label, or -1.
func hostRowOf(state *State, label string) int {
	for index, row := range state.hostTreeRows {
		if row.Kind == hostTreeHost && state.hosts[row.HostIndex].Label == label {
			return index
		}
	}
	return -1
}

// hostSideUngroupedRow names the tree's filter row for the ungrouped hosts, or
// -1 when the catalog holds none and the row is not listed.
func hostSideUngroupedRow(state *State) int {
	for index, row := range state.hostSideRows {
		if row.Kind == hostSideRowUngrouped {
			return index
		}
	}
	return -1
}

// clickHostSideTreeRow presses a row of the group tree the way the page reads
// it: the paint's event pass reports the row chosen, and the page's own actions
// run after it.
func clickHostSideTreeRow(t *testing.T, state *State, row int) {
	t.Helper()
	var first gfx.Canvas
	state.Paint(&first, hostSideFoldWindow)
	id := state.hostSide.tree.RowID(row)
	if id.IsZero() {
		t.Fatalf("tree row %d has no identity: %+v", row, state.hostSideRows)
	}
	var click gfx.Canvas
	click.BeginEventPass(id, gfx.ClickInfo{Clicks: 1})
	state.Paint(&click, hostSideFoldWindow)
	click.EndEventPass()
	click.RunAfterPaint()
	paintAt(state, hostSideFoldWindow)
}

// hostSideRowPoint is the middle of a row's painted hit, where a pointer press
// on the row lands.
func hostSideRowPoint(t *testing.T, state *State, row int) (gfx.ID, gfx.Point) {
	t.Helper()
	canvas, _ := paintAt(state, hostSideFoldWindow)
	id := state.hostSide.tree.RowID(row)
	if id.IsZero() {
		t.Fatalf("tree row %d has no identity: %+v", row, state.hostSideRows)
	}
	hit, ok := hitByID(canvas, id)
	if !ok {
		t.Fatalf("tree row %d is not painted: %+v", row, state.hostSideRows)
	}
	return id, gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
}

// countText counts the painted texts equal to value.
func countText(canvas *gfx.Canvas, value string) int {
	count := 0
	for _, text := range canvas.Texts() {
		if text.Value == value {
			count++
		}
	}
	return count
}

// dragHostSideTreeRow starts a primary drag on row and moves it dx to the right,
// returning the canvas of the move paint, where the drag ghost is drawn.
func dragHostSideTreeRow(t *testing.T, state *State, row int, dx float32) *gfx.Canvas {
	t.Helper()
	id, start := hostSideRowPoint(t, state, row)
	canvas, _ := paintAt(state, hostSideFoldWindow)
	canvas.DeliverPointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
		Target: id, X: start.X, Y: start.Y, Viewport: hostSideFoldWindow,
	}, hostSideFoldWindow, state.Paint)
	canvas.DeliverPointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Captured: true,
		Target: id, X: start.X + dx, Y: start.Y, Viewport: hostSideFoldWindow,
	}, hostSideFoldWindow, state.Paint)
	if !state.hostSide.tree.Dragging() {
		t.Fatalf("row %d did not start dragging", row)
	}
	return canvas
}

// treePaintsText says whether a text equal to value is painted inside bounds.
func treePaintsText(canvas *gfx.Canvas, bounds gfx.Rect, value string) bool {
	for _, text := range canvas.Texts() {
		if text.Value == value && text.Bounds.X >= bounds.X && text.Bounds.X < bounds.X+bounds.Width &&
			text.Bounds.Y >= bounds.Y && text.Bounds.Y < bounds.Y+bounds.Height {
			return true
		}
	}
	return false
}

// The hosts page's group tree lists the groups the user made. The unnamed bucket
// is not one of them, so ungrouped hosts do not show up there as a group row,
// however the manual order has them sorted (issue #3526).
func TestHostSideTreeListsNamedGroupsOnly(t *testing.T) {
	state := ungroupedTreeState(t)
	if row := hostSideRowOf(state, ""); row >= 0 {
		t.Fatalf("the tree lists the unnamed bucket at row %d: %+v", row, state.hostSideRows)
	}
	for _, row := range state.hostSideRows {
		if row.Kind != hostSideRowGroup {
			continue
		}
		if hostGroupIsBucket(state.hostGroups[row.GroupIndex].Name) {
			t.Fatalf("the tree lists the bucket as group row %d", row.GroupIndex)
		}
	}
	for _, name := range []string{"A", "A/B", "B"} {
		if hostSideRowOf(state, name) < 0 {
			t.Errorf("the tree does not list group %q: %+v", name, state.hostSideRows)
		}
	}
	canvas, _ := paintAt(state, hostSideFoldWindow)
	if tree := state.hostSide.area.Rect(); treePaintsText(canvas, tree, state.messages.HostGroupDefault) {
		t.Fatalf("the tree paints the ungrouped bucket label %q", state.messages.HostGroupDefault)
	}
}

// The ungrouped hosts stay where they are in the list: at the top level, outside
// every group's subtree, while the grouped hosts stay under their own group.
func TestUngroupedHostsStayOutsideGroupsInTheList(t *testing.T) {
	state := ungroupedTreeState(t)
	bucket := state.hostGroupIndex("")
	if bucket < 0 {
		t.Fatal("the catalog has no unnamed bucket for the ungrouped hosts")
	}
	for _, label := range []string{"IP1", "IP2"} {
		row := hostRowOf(state, label)
		if row < 0 {
			t.Fatalf("the list does not show %s: %+v", label, state.hostTreeRows)
		}
		entry := state.hostTreeRows[row]
		if entry.GroupIndex != bucket {
			t.Errorf("%s is emitted under group %q, its own group is empty", label, state.hostGroups[entry.GroupIndex].Name)
		}
		if entry.Depth != 0 {
			t.Errorf("%s is indented to depth %d as if it were inside a group", label, entry.Depth)
		}
	}
	grouped := map[string]string{"a1": "A", "b1": "A/B", "c1": "B"}
	for label, group := range grouped {
		row := hostRowOf(state, label)
		if row < 0 {
			t.Fatalf("the list does not show %s", label)
		}
		entry := state.hostTreeRows[row]
		name := state.hostGroups[entry.GroupIndex].Name
		if name != group {
			t.Errorf("%s is emitted under group %q, want %q", label, name, group)
		}
		if want := int(state.hostGroups[entry.GroupIndex].Depth) + 1; int(entry.Depth) != want {
			t.Errorf("%s is drawn at depth %d, want %d under %q", label, entry.Depth, want, group)
		}
	}
}

// Deleting a group moves its own hosts, and leaves the ungrouped ones exactly
// where they were: still ungrouped, still outside the group tree.
func TestDeletingAHostGroupKeepsUngroupedHosts(t *testing.T) {
	for _, ungroup := range []bool{true, false} {
		state := ungroupedTreeState(t)
		if !state.deleteHostGroup("A", ungroup) {
			t.Fatalf("deleting A (ungroup=%v) was refused: %s", ungroup, state.dialogError)
		}
		for _, index := range []int{0, 1} {
			if group := state.hosts[index].Group; group != "" {
				t.Errorf("ungrouped host %s was filed under %q by deleting a group", state.hosts[index].Label, group)
			}
			if row := hostRowOf(state, state.hosts[index].Label); row < 0 {
				t.Errorf("ungrouped host %s left the list when a group was deleted", state.hosts[index].Label)
			}
		}
		if row := hostSideRowOf(state, ""); row >= 0 {
			t.Errorf("deleting a group brought the bucket row into the tree: %+v", state.hostSideRows)
		}
		for _, name := range []string{"A", "A/B"} {
			if hostSideRowOf(state, name) >= 0 {
				t.Errorf("deleting A left group %q in the tree", name)
			}
		}
	}
}

// Renaming a group renames its own path and leaves the ungrouped hosts outside
// it, so the tree still has no bucket row and the list still has no group for
// them.
func TestRenamingAHostGroupKeepsUngroupedHosts(t *testing.T) {
	state := ungroupedTreeState(t)
	if !state.renameHostGroup("A", "Z") {
		t.Fatalf("renaming A was refused: %s", state.dialogError)
	}
	for _, label := range []string{"IP1", "IP2"} {
		row := hostRowOf(state, label)
		if row < 0 {
			t.Fatalf("the list lost ungrouped host %s", label)
		}
		if group := state.hosts[state.hostTreeRows[row].HostIndex].Group; group != "" {
			t.Errorf("renaming A filed ungrouped host %s under %q", label, group)
		}
		if depth := state.hostTreeRows[row].Depth; depth != 0 {
			t.Errorf("renaming A indented ungrouped host %s to depth %d", label, depth)
		}
	}
	if hostSideRowOf(state, "A") >= 0 {
		t.Error("the tree still lists A after the rename")
	}
	if hostSideRowOf(state, "Z") < 0 || hostSideRowOf(state, "Z/B") < 0 {
		t.Errorf("the tree does not list the renamed groups: %+v", state.hostSideRows)
	}
	if row := hostSideRowOf(state, ""); row >= 0 {
		t.Error("the renamed tree lists the unnamed bucket")
	}
}

// A view that lists the hosts themselves keeps the bucket, because it is where
// the ungrouped hosts live; only the group-only tree leaves it out.
func TestHostsPanelKeepsTheBucketForItsUngroupedHosts(t *testing.T) {
	state := ungroupedTreeState(t)
	state.rebuildHostsPanelRows()
	bucket := state.hostGroupIndex("")
	found := false
	for _, row := range state.hostsPanel.rows {
		if row.Kind != hostTreeGroup || state.hostGroups[row.GroupIndex].Name != "" {
			continue
		}
		found = true
	}
	if !found {
		t.Fatalf("the session manager lost the bucket its ungrouped hosts live under: %+v", state.hostsPanel.rows)
	}
	for _, label := range []string{"IP1", "IP2"} {
		found = false
		for _, row := range state.hostsPanel.rows {
			if row.Kind == hostTreeHost && state.hosts[row.HostIndex].Label == label {
				found = row.GroupIndex == bucket
			}
		}
		if !found {
			t.Errorf("the session manager does not keep %s under the bucket", label)
		}
	}
}

// Filtering the list to the bucket still shows the ungrouped hosts, and only
// them, after the group tree stopped listing the bucket as a group.
func TestFilteringToUngroupedHostsStillWorks(t *testing.T) {
	state := ungroupedTreeState(t)
	state.setHostFilter(true, "")
	for _, label := range []string{"IP1", "IP2"} {
		if hostRowOf(state, label) < 0 {
			t.Errorf("the ungrouped filter lost host %s: %+v", label, state.hostTreeRows)
		}
	}
	for _, label := range []string{"a1", "b1", "c1"} {
		if hostRowOf(state, label) >= 0 {
			t.Errorf("the ungrouped filter shows grouped host %s", label)
		}
	}
}

// The tree has no bucket folder row, so it offers the ungrouped hosts a filter
// row of their own above the folders: the chips that used to carry that filter
// are hidden while the tree stands in for them (see paint.go's hostsHeaderPlan).
func TestHostSideTreeOffersTheUngroupedFilter(t *testing.T) {
	state := ungroupedTreeState(t)
	bucket := state.hostGroupIndex("")
	if bucket < 0 {
		t.Fatal("the catalog has no unnamed bucket for the ungrouped hosts")
	}
	row := hostSideUngroupedRow(state)
	if row < 0 {
		t.Fatalf("the tree offers no way to the ungrouped hosts: %+v", state.hostSideRows)
	}
	entry := state.hostSideRows[row]
	if entry.GroupIndex != bucket {
		t.Errorf("the ungrouped row names group %q, want the bucket", state.hostGroups[entry.GroupIndex].Name)
	}
	if entry.Depth != 0 || entry.Branch {
		t.Errorf("the ungrouped row is drawn as a folder: %+v", entry)
	}
	if hostSideRowOf(state, "") >= 0 {
		t.Errorf("the tree still lists the bucket as a group row: %+v", state.hostSideRows)
	}
	canvas, _ := paintAt(state, hostSideFoldWindow)
	tree := state.hostSide.area.Rect()
	if !treePaintsText(canvas, tree, state.messages.HostFilterUngrouped) {
		t.Errorf("the tree does not paint the ungrouped filter label %q", state.messages.HostFilterUngrouped)
	}
	if !treePaintsText(canvas, tree, state.hostGroups[bucket].Digits) {
		t.Errorf("the tree does not paint the ungrouped hosts' count %q", state.hostGroups[bucket].Digits)
	}
}

// A protocol filter that matches only grouped hosts leaves the ungrouped filter
// row out, as it leaves out group rows with no matching hosts; the row comes
// back when the filter lets the ungrouped hosts through.
func TestHostSideUngroupedFilterFollowsAProtocolFilter(t *testing.T) {
	state := ungroupedTreeState(t)
	state.setHostFilter(true, "A")
	// The one telnet host sits in a group, so the filter has a group to show
	// while every ungrouped host stays out of it.
	state.hosts[2].Protocol = protocolTelnet
	state.hosts[2].Port = defaultTelnetPort
	state.hostSearchType = connectionTelnet
	state.syncVisible()
	paintAt(state, hostSideFoldWindow)
	if row := hostSideUngroupedRow(state); row >= 0 {
		t.Fatalf("the telnet filter lists the ungrouped row: %+v", state.hostSideRows)
	}
	if hostRowOf(state, "a1") < 0 {
		t.Fatalf("the telnet filter does not show its grouped host: %+v", state.hostTreeRows)
	}

	state.hostSearchType = connectionSSH
	state.syncVisible()
	paintAt(state, hostSideFoldWindow)
	row := hostSideUngroupedRow(state)
	if row < 0 {
		t.Fatalf("the SSH filter hides the ungrouped row: %+v", state.hostSideRows)
	}
	if got := state.hostSideRows[row].Count; got != 2 {
		t.Errorf("the ungrouped row counts %d hosts under the SSH filter, want 2", got)
	}
}

// A search that matches only grouped hosts leaves the ungrouped filter row out;
// one that matches an ungrouped host keeps the row and counts only the hosts the
// search shows, as the list beside the tree draws them.
func TestHostSideUngroupedFilterFollowsASearch(t *testing.T) {
	state := ungroupedTreeState(t)
	state.setHostFilter(true, "A")
	typeSearch(state, "a1")
	paintAt(state, hostSideFoldWindow)
	if row := hostSideUngroupedRow(state); row >= 0 {
		t.Fatalf("a search matching only grouped hosts lists the ungrouped row: %+v", state.hostSideRows)
	}

	state.clearSearch()
	typeSearch(state, "IP1")
	canvas, _ := paintAt(state, hostSideFoldWindow)
	row := hostSideUngroupedRow(state)
	if row < 0 {
		t.Fatalf("a search matching an ungrouped host hides its row: %+v", state.hostSideRows)
	}
	entry := state.hostSideRows[row]
	if entry.Count != 1 {
		t.Errorf("the ungrouped row counts %d hosts, want the 1 the search shows", entry.Count)
	}
	if !treePaintsText(canvas, state.hostSide.area.Rect(), strconv.Itoa(entry.Count)) {
		t.Errorf("the tree does not paint the ungrouped hosts' visible count %d", entry.Count)
	}
}

// Choosing the ungrouped row narrows the list to the ungrouped hosts, as
// choosing the bucket row used to before the tree stopped listing the bucket as
// a group; choosing the all-hosts row above it lets every host back in.
func TestChoosingTheUngroupedRowNarrowsTheList(t *testing.T) {
	state := ungroupedTreeState(t)
	row := hostSideUngroupedRow(state)
	if row < 0 {
		t.Fatalf("the tree offers no way to the ungrouped hosts: %+v", state.hostSideRows)
	}
	clickHostSideTreeRow(t, state, row)
	if !state.hostFilterOn || !hostGroupIsBucket(state.hostFilter) {
		t.Fatalf("choosing the ungrouped row left the filter off the bucket: on=%v group=%q", state.hostFilterOn, state.hostFilter)
	}
	for _, label := range []string{"IP1", "IP2"} {
		if hostRowOf(state, label) < 0 {
			t.Errorf("the chosen ungrouped filter lost host %s: %+v", label, state.hostTreeRows)
		}
	}
	for _, label := range []string{"a1", "b1", "c1"} {
		if hostRowOf(state, label) >= 0 {
			t.Errorf("the chosen ungrouped filter shows grouped host %s", label)
		}
	}
	if selected := state.hostSideNode(row).Selected; !selected {
		t.Error("the tree does not mark the ungrouped row as the chosen one")
	}
	if state.hostSideNode(0).Selected {
		t.Error("the tree still marks the all-hosts row as chosen")
	}

	clickHostSideTreeRow(t, state, 0)
	if state.hostFilterOn || state.hostFilter != "" {
		t.Fatalf("choosing all hosts left a filter in force: on=%v group=%q", state.hostFilterOn, state.hostFilter)
	}
	for _, label := range []string{"IP1", "IP2", "a1", "b1", "c1"} {
		if hostRowOf(state, label) < 0 {
			t.Errorf("all hosts after the ungrouped filter lost %s", label)
		}
	}
}

// A catalog with every host filed in a folder has nothing to narrow to, so the
// tree lists no ungrouped row between the all-hosts row and the folders.
func TestHostSideTreeHasNoUngroupedRowWithoutUngroupedHosts(t *testing.T) {
	state := hostSideFoldState(t)
	if row := hostSideUngroupedRow(state); row >= 0 {
		t.Fatalf("the tree lists an ungrouped row %d with no ungrouped hosts: %+v", row, state.hostSideRows)
	}
}

// Selecting a folder narrows the list, but keeps the other destinations in
// the navigator available without a detour through All.
func TestHostSideCanChooseUngroupedFromNamedGroup(t *testing.T) {
	state := ungroupedTreeState(t)
	group := hostSideRowOf(state, "A")
	if group < 0 {
		t.Fatal("missing named group")
	}
	clickHostSideTreeRow(t, state, group)
	if !state.hostFilterOn || state.hostFilter != "A" {
		t.Fatal("named group was not selected")
	}
	row := hostSideUngroupedRow(state)
	if row < 0 {
		t.Fatal("selecting a named group hid the ungrouped destination")
	}
	if count := state.hostSideRows[row].Count; count != 2 {
		t.Fatalf("ungrouped count = %d, want 2", count)
	}
	clickHostSideTreeRow(t, state, row)
	if !state.hostFilterOn || state.hostFilter != "" {
		t.Fatal("could not navigate directly to ungrouped hosts")
	}
	for _, label := range []string{"IP1", "IP2"} {
		if hostRowOf(state, label) < 0 {
			t.Errorf("ungrouped destination lost %s", label)
		}
	}
	for _, label := range []string{"a1", "b1", "c1"} {
		if hostRowOf(state, label) >= 0 {
			t.Errorf("ungrouped destination retained %s", label)
		}
	}
}

// The ungrouped row is a filter destination, so a secondary press has no row
// actions to open: the page leaves it unhandled, as it leaves the all-hosts row.
func TestHostSidePointerLeavesFilterRowsUnhandled(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  func(*State) int
	}{
		{"all", func(*State) int { return 0 }},
		{"ungrouped", hostSideUngroupedRow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := ungroupedTreeState(t)
			row := tc.row(state)
			if row < 0 {
				t.Fatalf("the tree has no %s row: %+v", tc.name, state.hostSideRows)
			}
			id, at := hostSideRowPoint(t, state, row)
			result := state.Pointer(gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, ClickCount: 1,
				Target: id, X: at.X, Y: at.Y, Viewport: hostSideFoldWindow,
			})
			if result.Handled {
				t.Fatalf("%s row secondary press result=%+v, want unhandled", tc.name, result)
			}
			if state.groupActions.open || state.hostBlankMenu.open || state.hostMenu.open {
				t.Fatalf("%s row secondary press opened a menu: group=%v blank=%v host=%v", tc.name,
					state.groupActions.open, state.hostBlankMenu.open, state.hostMenu.open)
			}
		})
	}
}

// A group row keeps opening its actions on a secondary press.
func TestHostSidePointerStillOpensGroupActions(t *testing.T) {
	state := ungroupedTreeState(t)
	row := hostSideRowOf(state, "A")
	if row < 0 {
		t.Fatal("missing named group")
	}
	id, at := hostSideRowPoint(t, state, row)
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, ClickCount: 1,
		Target: id, X: at.X, Y: at.Y, Viewport: hostSideFoldWindow,
	})
	if !result.Handled {
		t.Fatalf("group secondary press result=%+v, want handled", result)
	}
	if !state.groupActions.open || state.groupActions.path != "A" {
		t.Fatalf("group secondary press opened actions=%v path=%q, want A", state.groupActions.open, state.groupActions.path)
	}
}

// Dragging the ungrouped row carries its own name, as the all-hosts row carries
// All, and never paints the other row's label over it.
func TestHostSideUngroupedDragGhostNamesItsRow(t *testing.T) {
	state := ungroupedTreeState(t)
	row := hostSideUngroupedRow(state)
	if row < 0 {
		t.Fatalf("the tree offers no ungrouped row: %+v", state.hostSideRows)
	}
	before, _ := paintAt(state, hostSideFoldWindow)
	allBefore, ungroupedBefore := countText(before, state.messages.HostFilterAll), countText(before, state.messages.HostFilterUngrouped)
	canvas := dragHostSideTreeRow(t, state, row, hostDragGhostOffsetX+8)
	label, _, ok := state.hostDragGhostSource()
	if !ok || label != state.messages.HostFilterUngrouped {
		t.Fatalf("ungrouped drag ghost label = %q (ok=%v), want %q", label, ok, state.messages.HostFilterUngrouped)
	}
	if got := countText(canvas, state.messages.HostFilterUngrouped); got != ungroupedBefore+1 {
		t.Fatalf("drag paints %d %q labels, want the row's %d plus the ghost", got, state.messages.HostFilterUngrouped, ungroupedBefore)
	}
	if got := countText(canvas, state.messages.HostFilterAll); got != allBefore {
		t.Fatalf("drag paints %d %q labels, want the %d before the drag", got, state.messages.HostFilterAll, allBefore)
	}
}

// Dragging a group row keeps its chip label.
func TestHostSideGroupDragGhostKeepsItsLabel(t *testing.T) {
	state := ungroupedTreeState(t)
	row := hostSideRowOf(state, "A")
	if row < 0 {
		t.Fatal("missing named group")
	}
	dragHostSideTreeRow(t, state, row, hostDragGhostOffsetX+8)
	want := state.hostGroupChipLabel(state.hostGroups[state.hostSideRows[row].GroupIndex])
	label, _, ok := state.hostDragGhostSource()
	if !ok || label != want {
		t.Fatalf("group drag ghost label = %q (ok=%v), want %q", label, ok, want)
	}
}
