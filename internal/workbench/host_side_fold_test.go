package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

var hostSideFoldWindow = gfx.Size{Width: 1400, Height: 900}

// hostSideFoldState opens the hosts page with the group tree beside the list
// and every group of the list folded, as a catalog the user collapsed earlier
// is saved: two groups side by side and one that holds two subgroups.
func hostSideFoldState(t *testing.T) *State {
	t.Helper()
	_, options := newWorld(t)
	hosts := []savedHost{
		{Label: "Production", Group: "Servers", Address: "prod.example.com", User: "deploy", Port: 22},
		{Label: "Router", Group: "Network", Address: "192.168.1.1", User: "admin", Port: 22},
		{Label: "Dev box", Group: "Team/Dev", Address: "dev.example.com", User: "dev", Port: 22},
		{Label: "Prod box", Group: "Team/Prod", Address: "team.example.com", User: "ops", Port: 22},
		{Label: "Switch", Group: "Network", Address: "192.168.1.2", Port: 23, savedTransport: savedTransport{Protocol: "telnet"}},
	}
	groups := []savedHostGroup{
		{Name: "Servers", Collapsed: true},
		{Name: "Network", Collapsed: true},
		{Name: "Team", Collapsed: true},
		{Name: "Team/Dev", Collapsed: true},
		{Name: "Team/Prod", Collapsed: true},
	}
	if err := saveState(options.StatePath, savedState{Hosts: hosts, HostGroups: groups, HostTreeOpen: true}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	paintAt(state, hostSideFoldWindow)
	if !state.hostSide.visible {
		t.Fatal("the group tree is not beside the list")
	}
	return state
}

// hostSideRowOf names the row of a group in the tree, or -1.
func hostSideRowOf(state *State, name string) int {
	for i, row := range state.hostSideRows {
		if row.Kind == hostSideRowGroup && state.hostGroups[row.GroupIndex].Name == name {
			return i
		}
	}
	return -1
}

// hostListShowsHost says whether the list beside the tree has a row for the
// host with the label.
func hostListShowsHost(state *State, label string) bool {
	for _, row := range state.hostTreeRows {
		if row.Kind == hostTreeHost && state.hosts[row.HostIndex].Label == label {
			return true
		}
	}
	return false
}

// clickHostControl clicks a control of the hosts page as the user does: it must
// be painted and enabled first.
func clickHostControl(t *testing.T, state *State, id gfx.ID) gfx.Hit {
	t.Helper()
	canvas, _ := paintAt(state, hostSideFoldWindow)
	hit, ok := hitByID(canvas, id)
	if !ok {
		t.Fatalf("control %v is not painted", id)
	}
	if hit.Disabled {
		t.Fatalf("control %v is disabled", id)
	}
	state.Click(id)
	paintAt(state, hostSideFoldWindow)
	return hit
}

// The tree keeps its own folds, so the list beside it still needs the controls
// that open and close all of its groups: with the tree open they are the only
// way to unfold a list the user had collapsed (#3164).
func TestHostListGroupControlsBesideTheTree(t *testing.T) {
	state := hostSideFoldState(t)
	for _, label := range []string{"Production", "Router", "Dev box"} {
		if hostListShowsHost(state, label) {
			t.Fatalf("the folded list shows %s", label)
		}
	}
	hit := clickHostControl(t, state, hitHostGroupsExpandAll)
	if tree := state.hostSide.area.Rect(); hit.Bounds.X < tree.X+tree.Width {
		t.Fatalf("the list's expand-all sits over the tree at %+v, the tree is %+v", hit.Bounds, tree)
	}
	for _, group := range state.hostGroups {
		if !group.Expanded {
			t.Fatalf("expand-all left %q folded in the list", group.Name)
		}
	}
	for _, label := range []string{"Production", "Router", "Dev box", "Prod box"} {
		if !hostListShowsHost(state, label) {
			t.Fatalf("expand-all did not bring %s into the list: %+v", label, state.hostTreeRows)
		}
	}
	if len(state.hostSide.folded) != 0 {
		t.Fatalf("the list's expand-all moved the tree's folds: %v", state.hostSide.folded)
	}

	clickHostControl(t, state, hitHostGroupsCollapseAll)
	for _, group := range state.hostGroups {
		if group.Expanded {
			t.Fatalf("collapse-all left %q open in the list", group.Name)
		}
	}
	if hostSideRowOf(state, "Team/Dev") < 0 {
		t.Fatalf("the list's collapse-all folded the tree: %+v", state.hostSideRows)
	}
}

// A protocol filter keeps folds of its own in the list, and the list's
// controls move those beside the tree as they do with the tree away.
func TestHostListGroupControlsBesideTheTreeUnderAProtocolFilter(t *testing.T) {
	state := hostSideFoldState(t)
	state.hostSearchType = connectionTelnet
	state.syncVisible()
	paintAt(state, hostSideFoldWindow)
	if !hostListShowsHost(state, "Switch") {
		t.Fatalf("the filtered list does not show Switch: %+v", state.hostTreeRows)
	}
	clickHostControl(t, state, hitHostGroupsCollapseAll)
	if hostListShowsHost(state, "Switch") {
		t.Fatal("collapse-all left the filtered list open")
	}
	// The catalog's fold is the user's saved layout: the filter's controls
	// leave it as it was.
	if state.hostGroups[state.hostGroupIndex("Network")].Expanded {
		t.Fatal("the filter's collapse-all changed the catalog")
	}
	clickHostControl(t, state, hitHostGroupsExpandAll)
	if !hostListShowsHost(state, "Switch") {
		t.Fatal("expand-all did not open the filtered list")
	}
	if state.hostGroups[state.hostGroupIndex("Network")].Expanded {
		t.Fatal("the filter's expand-all changed the catalog")
	}
}

// A text search shows its matches whatever is folded; the list's controls move
// the catalog then, as they do with the tree away.
func TestHostListGroupControlsBesideTheTreeUnderASearch(t *testing.T) {
	state := hostSideFoldState(t)
	typeSearch(state, "box")
	paintAt(state, hostSideFoldWindow)
	clickHostControl(t, state, hitHostGroupsExpandAll)
	if !state.hostGroups[state.hostGroupIndex("Team")].Expanded {
		t.Fatal("expand-all under a search left the catalog folded")
	}
}

// The tree header's expand-all and collapse-all move the tree's folds, not the
// list's, as since the tree folds apart from the list (#3094).
func TestHostSideGroupControlsLeaveTheListAsItIs(t *testing.T) {
	state := hostSideFoldState(t)
	clickHostControl(t, state, hitHostGroupsExpandAll)
	before := append([]hostTreeRow(nil), state.hostTreeRows...)

	hit := clickHostControl(t, state, hitHostSideCollapseAll)
	if tree := state.hostSide.area.Rect(); hit.Bounds.X < tree.X || hit.Bounds.X >= tree.X+tree.Width {
		t.Fatalf("the tree's collapse-all is not over the tree: %+v, the tree is %+v", hit.Bounds, tree)
	}
	if hostSideRowOf(state, "Team/Dev") >= 0 {
		t.Fatalf("collapse-all left Team/Dev in the tree: %+v", state.hostSideRows)
	}
	if len(state.hostTreeRows) != len(before) {
		t.Fatalf("the tree's collapse-all changed the list: %+v, was %+v", state.hostTreeRows, before)
	}
	for _, group := range state.hostGroups {
		if !group.Expanded {
			t.Fatalf("the tree's collapse-all folded %q in the list", group.Name)
		}
	}

	clickHostControl(t, state, hitHostSideExpandAll)
	if hostSideRowOf(state, "Team/Dev") < 0 {
		t.Fatalf("expand-all did not bring Team/Dev back to the tree: %+v", state.hostSideRows)
	}
	if len(state.hostTreeRows) != len(before) {
		t.Fatalf("the tree's expand-all changed the list: %+v, was %+v", state.hostTreeRows, before)
	}
}

// With a group chosen in the tree the list shows that group alone, without the
// headers the list's controls fold, so they leave the header as with the tree
// away; the tree keeps its own pair.
func TestHostListGroupControlsLeaveWithAChosenGroup(t *testing.T) {
	state := hostSideFoldState(t)
	state.setHostFilter(true, "Servers")
	canvas, _ := paintAt(state, hostSideFoldWindow)
	if _, ok := hitByID(canvas, hitHostGroupsExpandAll); ok {
		t.Fatal("the list's expand-all is painted over a chosen group")
	}
	if _, ok := hitByID(canvas, hitHostSideExpandAll); !ok {
		t.Fatal("the tree's expand-all is gone with a chosen group")
	}
}

func TestHostSideDoubleClickTogglesSubgroupsOnce(t *testing.T) {
	state := hostSideFoldState(t)
	clickHostControl(t, state, hitHostSideCollapseAll)
	team := hostSideRowOf(state, "Team")
	if team < 0 {
		t.Fatal("missing Team group")
	}
	row := state.hostSide.tree.RowID(team)
	disclosure := state.hostSide.tree.DisclosureID(team)
	click := func(id gfx.ID, count int) {
		t.Helper()
		canvas, _ := paintAt(state, hostSideFoldWindow)
		if _, ok := hitByID(canvas, id); !ok {
			t.Fatalf("target %v is not painted", id)
		}
		canvas.BeginEventPass(id, gfx.ClickInfo{Clicks: count})
		state.Paint(canvas, hostSideFoldWindow)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
	}
	check := func(step string, expanded bool) {
		t.Helper()
		if got := hostSideRowOf(state, "Team/Dev") >= 0; got != expanded {
			t.Fatalf("%s: subtree expanded = %v, want %v", step, got, expanded)
		}
		if !state.hostFilterOn || state.hostFilter != "Team" {
			t.Fatalf("%s: selected group = %q, want Team", step, state.hostFilter)
		}
		if state.hostGroups[state.hostGroupIndex("Team")].Expanded {
			t.Fatalf("%s: sidebar gesture opened the group in the main list", step)
		}
	}

	click(row, 1)
	check("first click on the row", false)
	click(row, 2)
	check("second click on the row", true)
	click(row, 1)
	check("first click on an expanded row", true)
	click(row, 2)
	check("second click on an expanded row", false)
	click(disclosure, 1)
	check("first click on the disclosure", true)
	click(disclosure, 2)
	check("second click on the disclosure", true)
}
