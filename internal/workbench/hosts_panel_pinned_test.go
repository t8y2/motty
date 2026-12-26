package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// hostsPanelGroupedHosts fills the state with three groups of thirty hosts each,
// so the session manager scrolls well past a group, and opens the panel on one
// of them.
func hostsPanelGroupedHosts(t *testing.T) *State {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	for g := range 3 {
		for h := range 30 {
			state.hosts = append(state.hosts, Host{
				ID:        uint32(len(state.hosts) + 1),
				CatalogID: fmt.Sprintf("host_%d_%d", g, h),
				Label:     fmt.Sprintf("g%d-host-%02d", g, h),
				Address:   "10.0.0.1",
				User:      "root",
				Port:      22,
				Group:     fmt.Sprintf("Group %d", g),
			})
		}
	}
	state.nextHostID = uint32(len(state.hosts) + 1)
	for i := range state.hosts {
		state.hosts[i].normalizeEndpoint()
		state.hosts[i].finish()
	}
	state.hostDataChanged()
	state.setHostGroupsExpanded(true)
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = true
	state.hostsPanel.stale = true
	return state
}

// hostsPanelGroupRowOf is the visible row of the group named name, or -1.
func hostsPanelGroupRowOf(state *State, name string) int {
	for i, entry := range state.hostsPanel.rows {
		if entry.Kind == hostTreeGroup && state.hostGroups[entry.GroupIndex].Name == name {
			return i
		}
	}
	return -1
}

// The group row at the top of the session manager stays there while its hosts
// scroll under it, so the group can be closed without scrolling back up to it.
func TestHostsPanelGroupRowStaysAtTheTopWhileHostsScroll(t *testing.T) {
	state := hostsPanelGroupedHosts(t)
	panel := &state.hostsPanel
	paintedTexts(state)
	body := panel.body

	row := hostsPanelGroupRowOf(state, "Group 1")
	if row < 0 {
		t.Fatalf("Group 1 has no row in the session manager")
	}
	// Scroll into the middle of Group 1's hosts: its row is above the top of the
	// body and stays pinned there.
	offset := float32(0)
	for i := 0; i < row; i++ {
		offset += panel.tree.RowHeightAt(i)
	}
	offset += panel.tree.RowHeightAt(row) + 2*panel.tree.RowHeightAt(row+1)
	if panel.tree.Scroll == nil {
		t.Fatal("the session manager's tree has no scroll state")
	}
	panel.tree.Scroll.ScrollTo(offset)
	canvas, _ := paintedTexts(state)
	if got := panel.tree.PinnedRow(); got != row {
		t.Fatalf("PinnedRow = %d, want the Group 1 row %d", got, row)
	}
	pinned := false
	for _, text := range canvas.Texts() {
		if text.Value != "Group 1" {
			continue
		}
		if text.Bounds.Y < body.Y-1 || text.Bounds.Y > body.Y+hostsPanelGroupRow {
			t.Fatalf("Group 1 is painted at y=%v, not pinned at the top of the body %v", text.Bounds.Y, body.Y)
		}
		pinned = true
	}
	if !pinned {
		t.Fatal("Group 1 is not painted while its hosts scroll under it")
	}
	// The pinned group row is opaque, so the hosts under it are hidden; the host
	// rows are not painted over.
	if got := state.hostsPanelRowBackground(row); got != state.pal.workspace || got.Alpha == 0 {
		t.Fatalf("the pinned group row background = %v, want the opaque panel background", got)
	}
	if got := state.hostsPanelRowBackground(row + 1); got.Alpha != 0 {
		t.Fatalf("a host row background = %v, want none", got)
	}

	// A press on the pinned group row closes the group: the hosts under it go.
	var pass gfx.Canvas
	pass.BeginEventPass(panel.tree.RowID(row), gfx.ClickInfo{})
	state.Paint(&pass, gfx.Size{Width: 1400, Height: 900})
	pass.EndEventPass()
	pass.RunAfterPaint()
	if state.hostGroups[panel.rows[row].GroupIndex].Expanded {
		t.Fatal("a press on the pinned group row did not close the group")
	}
	paintedTexts(state)
	if got := hostsPanelGroupRowOf(state, "Group 1"); got >= 0 {
		if entry := panel.rows[got]; entry.Kind != hostTreeGroup {
			t.Fatalf("row %d of Group 1's group is %v, want the group row alone", got, entry.Kind)
		}
		if got+1 < len(panel.rows) && panel.rows[got+1].Kind == hostTreeHost && panel.rows[got+1].GroupIndex == panel.rows[got].GroupIndex {
			t.Fatalf("the closed group still lists hosts")
		}
	}
}

// hostsPanelNestedHosts fills the state with a group holding a child group of
// thirty hosts and three hosts of its own, below the child's rows, plus a group
// after it to scroll through.
func hostsPanelNestedHosts(t *testing.T) *State {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	add := func(group, label string) {
		state.hosts = append(state.hosts, Host{
			ID:        uint32(len(state.hosts) + 1),
			CatalogID: fmt.Sprintf("host_%d", len(state.hosts)),
			Label:     label,
			Address:   "10.0.0.1",
			User:      "root",
			Port:      22,
			Group:     group,
		})
	}
	for h := range 30 {
		add("Group A/Sub", fmt.Sprintf("sub-%02d", h))
	}
	for h := range 3 {
		add("Group A", fmt.Sprintf("own-%d", h))
	}
	for h := range 30 {
		add("Group C", fmt.Sprintf("c-%02d", h))
	}
	state.nextHostID = uint32(len(state.hosts) + 1)
	for i := range state.hosts {
		state.hosts[i].normalizeEndpoint()
		state.hosts[i].finish()
	}
	state.hostDataChanged()
	state.setHostGroupsExpanded(true)
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = true
	state.hostsPanel.stale = true
	return state
}

// A group nested in another heads its own rows only: a host filed in the parent,
// which the panel lists below the child's hosts, keeps the parent's row pinned
// rather than the child's row it comes after.
func TestHostsPanelPinnedGroupHeadsItsOwnHosts(t *testing.T) {
	state := hostsPanelNestedHosts(t)
	panel := &state.hostsPanel
	paintedTexts(state)

	parent := hostsPanelGroupRowOf(state, "Group A")
	child := hostsPanelGroupRowOf(state, "Group A/Sub")
	if parent < 0 || child < 0 {
		t.Fatalf("Group A has row %d and Group A/Sub row %d", parent, child)
	}
	own := -1
	for i, entry := range panel.rows {
		if entry.Kind == hostTreeHost && state.hosts[entry.HostIndex].Label == "own-0" {
			own = i
			break
		}
	}
	if own < 0 {
		t.Fatal("own-0 has no row in the session manager")
	}
	// Scroll so that own-0, a host of Group A, is the first row in the body.
	offset := float32(0)
	for i := 0; i < own; i++ {
		offset += panel.tree.RowHeightAt(i)
	}
	if panel.tree.Scroll == nil {
		t.Fatal("the session manager's tree has no scroll state")
	}
	panel.tree.Scroll.ScrollTo(offset)
	canvas, _ := paintedTexts(state)
	if got := panel.tree.PinnedRow(); got != parent {
		t.Fatalf("PinnedRow = %d, want the Group A row %d (Group A/Sub is row %d)", got, parent, child)
	}
	pinned := false
	for _, text := range canvas.Texts() {
		if text.Value == "Sub" {
			t.Fatalf("the child group's row is painted at y=%v over a host of Group A", text.Bounds.Y)
		}
		if text.Value == "Group A" {
			pinned = true
		}
	}
	if !pinned {
		t.Fatal("Group A is not painted while its own host is at the top")
	}
	// The press closes Group A, the group the pinned row belongs to.
	var pass gfx.Canvas
	pass.BeginEventPass(panel.tree.RowID(parent), gfx.ClickInfo{})
	state.Paint(&pass, gfx.Size{Width: 1400, Height: 900})
	pass.EndEventPass()
	pass.RunAfterPaint()
	if state.hostGroups[panel.rows[parent].GroupIndex].Expanded {
		t.Fatal("a press on the pinned row did not close Group A")
	}
	paintedTexts(state)
	for _, entry := range panel.rows {
		if entry.Kind == hostTreeHost && state.hosts[entry.HostIndex].Label == "own-0" {
			t.Fatal("Group A still lists its hosts after the press")
		}
	}
}
