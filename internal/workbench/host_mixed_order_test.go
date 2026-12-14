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

func (state *State) setGroupHostGap(name string, gap int) {
	if index := state.hostGroupIndex(name); index >= 0 {
		state.hostGroups[index].HostGap = gap
	}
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

// The manual mixed order places each group at its HostGap among the ungrouped
// hosts of the top level, so the numbered cabinets read 01, 02, 03, 04, 05.
func TestHostTreeRowsMixGroupsWithUngroupedHosts(t *testing.T) {
	state := mixedOrderState(t)
	state.setGroupHostGap("02-rack", 1) // after 01
	state.setGroupHostGap("04-rack", 2) // after 03
	state.refreshHostGroups()
	state.rebuildHostTreeRows()

	want := []string{"01", "group:02-rack", "02a", "02b", "03", "group:04-rack", "04", "05"}
	if got := rowLabels(state); !equalLabels(got, want) {
		t.Fatalf("mixed order = %v, want %v", got, want)
	}
}

// Without a stored gap the tree's folders-before-files order stays: every
// top-level group is above the ungrouped hosts.
func TestHostTreeRowsDefaultKeepsGroupsAboveHosts(t *testing.T) {
	state := mixedOrderState(t)
	state.refreshHostGroups()
	state.rebuildHostTreeRows()

	got := rowLabels(state)
	firstHost := -1
	for i, label := range got {
		if label == "01" {
			firstHost = i
			break
		}
	}
	for i, label := range got {
		if len(label) > 6 && label[:6] == "group:" && i > firstHost {
			t.Fatalf("group %q painted below a host by default: %v", label, got)
		}
	}
}

// Sorting by name mixes the two kinds by display name, the way Finder sorts a
// folder's files and subfolders together.
func TestHostTreeRowsNameOrderMixesGroupsAndHosts(t *testing.T) {
	state := mixedOrderState(t)
	state.hostOrder = hostOrderName
	state.refreshHostGroups()
	state.rebuildHostTreeRows()

	want := []string{"01", "group:02-rack", "02a", "02b", "03", "group:04-rack", "04", "05"}
	if got := rowLabels(state); !equalLabels(got, want) {
		t.Fatalf("name order = %v, want %v", got, want)
	}
}

// A stored gap survives a save and reload.
func TestHostGroupHostGapPersists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 21, CatalogID: "h02a", Label: "02a", Address: "10.0.0.21", Port: 22, User: "u", Protocol: protocolSSH, Group: "02-rack"},
		{ID: 41, CatalogID: "h04", Label: "04", Address: "10.0.0.41", Port: 22, User: "u", Protocol: protocolSSH, Group: "04-rack"},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.hostDataChanged()
	state.setGroupHostGap("02-rack", 2)
	state.setGroupHostGap("04-rack", 1)
	state.save()

	restarted := newTestState(t, options)
	if got := restarted.hostGroups[restarted.hostGroupIndex("02-rack")].HostGap; got != 2 {
		t.Fatalf("02-rack gap after reload = %d, want 2", got)
	}
	if got := restarted.hostGroups[restarted.hostGroupIndex("04-rack")].HostGap; got != 1 {
		t.Fatalf("04-rack gap after reload = %d, want 1", got)
	}
}

// Dropping a group just below a host stores the gap that places it there, the
// path the list's drag takes.
func TestPlaceHostGroupBesideHostMixesIntoRoot(t *testing.T) {
	state := mixedOrderState(t)
	if !state.placeHostGroupBesideHost(state.hostGroupIndex("02-rack"), state.hostIndex(1), true) {
		t.Fatal("dropping 02-rack below 01 was rejected")
	}
	if !state.placeHostGroupBesideHost(state.hostGroupIndex("04-rack"), state.hostIndex(3), true) {
		t.Fatal("dropping 04-rack below 03 was rejected")
	}
	state.rebuildHostTreeRows()

	want := []string{"01", "group:02-rack", "02a", "02b", "03", "group:04-rack", "04", "05"}
	if got := rowLabels(state); !equalLabels(got, want) {
		t.Fatalf("after drops = %v, want %v", got, want)
	}
}
