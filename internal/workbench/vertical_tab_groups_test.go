package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// verticalTabGroups paints the grouped vertical tab list and returns its groups.
func verticalTabGroups(t testing.TB, state *State) []verticalTabGroup {
	t.Helper()
	state.setTabOrientation(tabsVertical)
	state.setVerticalTabsGrouping(true)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1200, Height: 760})
	return state.verticalTabs.grouped.groups
}

func TestVerticalTabGroupingSeparatesHostsThatShareAnAddress(t *testing.T) {
	_, options := newWorld(t)
	if err := saveState(options.StatePath, savedState{Hosts: []savedHost{
		{ID: "host_test", Label: "测试 2026", Address: "sg.example.com", User: "root", Port: 22},
		{ID: "host_ali", Label: "阿里-新加坡", Address: "sg.example.com", User: "root", Port: 22},
	}}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if len(state.hosts) != 2 {
		t.Fatalf("hosts = %d, want 2", len(state.hosts))
	}
	state.openHostSession(state.hosts[0])
	state.openHostSession(state.hosts[1])
	groups := verticalTabGroups(t, state)
	if len(groups) != 2 {
		t.Fatalf("saved hosts sharing an address were grouped together: %+v", groups)
	}
	for _, group := range groups {
		if group.count != 1 {
			t.Fatalf("every host sharing the address needs its own group: %+v", groups)
		}
	}
}

func TestVerticalTabGroupingKeepsTabsOfOneHostTogether(t *testing.T) {
	_, options := newWorld(t)
	if err := saveState(options.StatePath, savedState{Hosts: []savedHost{
		{ID: "host_one", Label: "Production", Address: "prod.example.com", User: "deploy", Port: 22},
	}}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	host := state.hosts[0]
	state.openHostSession(host)
	state.openHostSession(host)
	groups := verticalTabGroups(t, state)
	if len(groups) != 1 || groups[0].count != 2 || groups[0].title != host.Label {
		t.Fatalf("two tabs of one host did not stay in one group: %+v", groups)
	}
}

func TestVerticalTabGroupingGroupsTypedTargetsByServer(t *testing.T) {
	state := newTestState(t, testOptions(t))
	target := Host{Label: "sg.example.com", Address: "sg.example.com", User: "root", Port: 22, Protocol: protocolSSH}
	target.finish()
	state.openHostSession(target)
	state.openHostSession(target)
	groups := verticalTabGroups(t, state)
	if len(groups) != 1 || groups[0].count != 2 {
		t.Fatalf("two typed targets to one server did not group: %+v", groups)
	}
}

func TestVerticalGroupedCtrlTabFollowsDisplayedOrder(t *testing.T) {
	_, options := newWorld(t)
	if err := saveState(options.StatePath, savedState{Hosts: []savedHost{
		{ID: "host_one", Label: "One", Address: "one.example.com", User: "root", Port: 22},
		{ID: "host_two", Label: "Two", Address: "two.example.com", User: "root", Port: 22},
	}}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	state.openHostSession(state.hosts[0])
	state.openHostSession(state.hosts[1])
	state.openHostSession(state.hosts[0])
	verticalTabGroups(t, state)
	tabs := state.visualWorkspaceTabs()
	if len(tabs) != 3 || tabs[1].ID == state.workspaceTabs[1].ID {
		t.Fatalf("grouped visual order did not differ from insertion order: %+v", tabs)
	}
	state.activateWorkspace(tabs[0].ID)
	if !state.cycleWindowTabs(1) || state.deck.ActiveWorkspace() != tabs[1].ID {
		t.Fatalf("Ctrl+Tab activated %d, want next displayed workspace %d", state.deck.ActiveWorkspace(), tabs[1].ID)
	}
}
