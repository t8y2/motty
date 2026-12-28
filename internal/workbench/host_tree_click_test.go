package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func hostTreeClickFixture(t *testing.T, window gfx.Size) *State {
	t.Helper()
	_, options := newWorld(t)
	groups := []savedHostGroup{
		{Name: "Servers", Collapsed: true},
		{Name: "Network", Collapsed: true},
	}
	if err := saveState(options.StatePath, savedState{Hosts: sampleHosts, HostGroups: groups}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	paintAt(state, window)
	return state
}

// A group row folds on a click, so the second press of a double click must not
// fold it straight back: a macOS user who double-clicks folders, as in Finder,
// saw every folder ignore the gesture. The chevron follows the same rule.
func TestHostListGroupDoubleClickTogglesOnce(t *testing.T) {
	_, options := newWorld(t)
	groups := []savedHostGroup{
		{Name: "Servers", Collapsed: true},
		{Name: "Network", Collapsed: true},
	}
	if err := saveState(options.StatePath, savedState{Hosts: sampleHosts, HostGroups: groups}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	driver := modalEventDriverSize(t, state, 1400, 900)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	groupRow := func(name string) int {
		for i, entry := range state.hostTreeRows {
			if entry.Kind == hostTreeGroup && state.hostGroups[entry.GroupIndex].Name == name {
				return i
			}
		}
		t.Fatalf("group %q has no visible row: %+v", name, state.hostTreeRows)
		return -1
	}
	expanded := func(name string) bool {
		return state.hostGroups[state.hostGroupIndex(name)].Expanded
	}
	savedExpanded := func(t *testing.T, name string) bool {
		t.Helper()
		saved, _, err := loadState(options.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, group := range saved.HostGroups {
			if group.Name == name {
				return !group.Collapsed
			}
		}
		t.Fatalf("group %q is not saved", name)
		return false
	}
	doubleClick := func(id gfx.ID) {
		t.Helper()
		hit := paintedHit(t, driver, id)
		if err := driver.DoubleClick(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	if expanded("Servers") {
		t.Fatal("Servers starts expanded, want the saved collapsed state")
	}
	doubleClick(state.hostList.tree.RowID(groupRow("Servers")))
	if !expanded("Servers") {
		t.Fatal("double-clicking a collapsed group row did not expand it once")
	}
	if hostRowOf(state, "Production") < 0 || hostRowOf(state, "Staging") < 0 {
		t.Fatalf("the expanded group did not show its hosts: %+v", state.hostTreeRows)
	}
	if !savedExpanded(t, "Servers") {
		t.Fatal("expanding by double click was not saved")
	}
	doubleClick(state.hostList.tree.RowID(groupRow("Servers")))
	if expanded("Servers") {
		t.Fatal("double-clicking an expanded group row did not collapse it once")
	}
	if savedExpanded(t, "Servers") {
		t.Fatal("collapsing by double click was not saved")
	}
	doubleClick(state.hostList.tree.DisclosureID(groupRow("Servers")))
	if !expanded("Servers") {
		t.Fatal("double-clicking the chevron did not expand the group once")
	}
	if !savedExpanded(t, "Servers") {
		t.Fatal("expanding by double-clicking the chevron was not saved")
	}
}

func TestHostsPanelGroupDoubleClickTogglesOnce(t *testing.T) {
	state := hostTreeClickFixture(t, gfx.Size{Width: 1400, Height: 900})
	openHostsPanelForTest(t, state)
	if state.hostGroups[state.hostGroupIndex("Servers")].Expanded {
		state.hostGroups[state.hostGroupIndex("Servers")].Expanded = false
		state.hostsPanel.stale = true
	}
	size := gfx.Size{Width: 1400, Height: 900}
	paintAt(state, size)
	panelGroupRow := func(name string) int {
		for i := range state.hostsPanel.rows {
			entry, ok := state.hostsPanelEntry(i)
			if ok && entry.Kind == hostTreeGroup && state.hostGroups[entry.GroupIndex].Name == name {
				return i
			}
		}
		t.Fatalf("group %q has no visible panel row", name)
		return -1
	}
	click := func(row, count int) {
		t.Helper()
		var canvas gfx.Canvas
		canvas.BeginEventPass(state.hostsPanel.tree.RowID(row), gfx.ClickInfo{Clicks: count})
		state.Paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		paintAt(state, size)
	}
	group := state.hostGroupIndex("Servers")
	row := panelGroupRow("Servers")
	click(row, 1)
	if !state.hostGroups[group].Expanded {
		t.Fatal("a single click on the panel group row did not expand it")
	}
	row = panelGroupRow("Servers")
	click(row, 2)
	if !state.hostGroups[group].Expanded {
		t.Fatal("the second press of a double click collapsed the panel group again")
	}
	click(row, 1)
	if state.hostGroups[group].Expanded {
		t.Fatal("a plain click on the expanded panel group did not collapse it")
	}
}
