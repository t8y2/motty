package workbench

import "testing"

// mixedOrderState builds a catalog like the issue's cabinets: ungrouped hosts
// numbered 01/03/05 and two numbered groups, each holding its own hosts.
func mixedOrderState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.hosts = []Host{
		{ID: 1, CatalogID: "h01", Label: "01", Address: "10.0.0.1", Port: 22, User: "u", Protocol: protocolSSH},
		{ID: 3, CatalogID: "h03", Label: "03", Address: "10.0.0.3", Port: 22, User: "u", Protocol: protocolSSH},
		{ID: 5, CatalogID: "h05", Label: "05", Address: "10.0.0.5", Port: 22, User: "u", Protocol: protocolSSH},
		{ID: 21, CatalogID: "h02a", Label: "02a", Address: "10.0.0.21", Port: 22, User: "u", Protocol: protocolSSH, Group: "02-rack"},
		{ID: 22, CatalogID: "h02b", Label: "02b", Address: "10.0.0.22", Port: 22, User: "u", Protocol: protocolSSH, Group: "02-rack"},
		{ID: 41, CatalogID: "h04", Label: "04", Address: "10.0.0.41", Port: 22, User: "u", Protocol: protocolSSH, Group: "04-rack"},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.hostGroups = nil
	state.hostDataChanged()
	return state
}

// rowLabels lists each painted row as "group:<name>" or the host label, so a
// test reads the order the user sees.
func rowLabels(state *State) []string {
	labels := make([]string, 0, len(state.hostTreeRows))
	for _, row := range state.hostTreeRows {
		if row.Kind == hostTreeGroup {
			labels = append(labels, "group:"+state.hostGroups[row.GroupIndex].Name)
			continue
		}
		labels = append(labels, state.hosts[row.HostIndex].Label)
	}
	return labels
}

func equalLabels(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestFilteredHostGroupMixesChildrenWithDirectHosts(t *testing.T) {
	state := mixedOrderState(t)
	state.hostView = hostViewList
	state.hostSide.open = true
	const parent = "Team/Lab"
	const rack = parent + "/04-rack"
	for _, id := range []uint32{1, 3, 5} {
		state.hosts[state.hostIndex(id)].Group = parent
	}
	state.hosts[state.hostIndex(41)].Group = rack
	state.hostDataChanged()
	state.setHostFilter(true, parent)

	checkRows := func(want ...string) {
		t.Helper()
		if got := rowLabels(state); !equalLabels(got, want) {
			t.Errorf("filtered rows = %v, want %v", got, want)
		}
	}
	if !state.placeHostGroupBesideHost(state.hostGroupIndex(rack), state.hostIndex(1), true) {
		t.Fatal("dropping 04-rack below 01 was rejected")
	}
	checkRows("01", "group:"+rack, "04", "03", "05")
	state.setHostOrder(hostOrderName)
	checkRows("01", "03", "group:"+rack, "04", "05")
	state.setHostOrder(hostOrderIP)
	checkRows("group:"+rack, "04", "01", "03", "05")
}
