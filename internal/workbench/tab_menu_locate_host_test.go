package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// locateHostTabMenu opens the tab menu on the active tab, paints it, and
// returns the locate row's hit so a test can read whether it is offered.
func locateHostTabMenu(t testing.TB, state *State) gfx.Hit {
	t.Helper()
	return locateHostTabMenuIn(t, state, gfx.Size{Width: 1400, Height: 900})
}

// locateHostTabMenuIn is locateHostTabMenu in a window of the given size, so a
// test can ask for a window too narrow for the session manager panel.
func locateHostTabMenuIn(t testing.TB, state *State, size gfx.Size) gfx.Hit {
	t.Helper()
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	hit, ok := hitByID(&canvas, hitTabMenuLocateHost)
	if !ok {
		t.Fatal("the tab menu has no locate-host row")
	}
	return hit
}

func TestTabMenuLocateHostSelectsHostInPanel(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)
	paintedTexts(state) // measure the window so the panel is docked
	host := state.hosts[0]

	// Hide the host in the panel: its folder closed, the search naming another
	// host and the connection-type filter set to a protocol it is not.
	servers := state.hostGroupIndex("Servers")
	state.hostGroups[servers].Expanded = false
	state.hostsPanel.search.SetText("Router")
	state.hostsPanel.kind = connectionTelnet
	state.hostsPanel.stale = true
	state.rebuildHostsPanelRows()
	if state.hostsPanelRowIndex(host.ID) >= 0 {
		t.Fatal("the host row is visible before locating")
	}

	if hit := locateHostTabMenu(t, state); hit.Disabled {
		t.Fatal("locate-host is disabled for a saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)

	if state.activeSection != sectionTerminal {
		t.Fatalf("locating left the terminal page for section %d", state.activeSection)
	}
	if state.hostsPanel.selected != host.ID {
		t.Fatalf("panel selection = %d, want %d", state.hostsPanel.selected, host.ID)
	}
	if state.hostsPanel.search.Text() != "" || state.hostsPanel.kind != connectionAll {
		t.Fatalf("panel search = %q kind = %d, want cleared", state.hostsPanel.search.Text(), state.hostsPanel.kind)
	}
	if !state.hostGroups[servers].Expanded {
		t.Fatal("the host's group is still closed")
	}
	if state.hostsPanelRowIndex(host.ID) < 0 {
		t.Fatal("the host row is not in the panel's rows after locating")
	}
	paintedTexts(state)
	if state.hostsPanel.reveal != 0 {
		t.Fatal("the reveal request was not consumed by the paint")
	}
}

func TestTabMenuLocateHostOpensTheHostsPanel(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = false
	paintedTexts(state)
	if state.hostsPanelVisible() {
		t.Fatal("the panel is visible before it is opened")
	}

	if hit := locateHostTabMenu(t, state); hit.Disabled {
		t.Fatal("locate-host is disabled for a saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)

	if !state.hostsPanel.open {
		t.Fatal("locating did not open the session manager panel")
	}
	if state.hostsPanel.selected != state.hosts[0].ID {
		t.Fatalf("panel selection = %d, want %d", state.hostsPanel.selected, state.hosts[0].ID)
	}
	if state.hostsPanelRowIndex(state.hosts[0].ID) < 0 {
		t.Fatal("the host row is not in the panel's rows after locating")
	}
}

func TestTabMenuLocateHostFallsBackToHostsPage(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.openHostSession(state.hosts[2]) // Router, in Network
	host := state.hosts[2]
	state.setActiveSection(sectionHosts)

	// Hide the host on the hosts page behind its search, group filter and a
	// closed folder.
	state.search.Insert("Production")
	state.syncVisible()
	network := state.hostGroupIndex("Network")
	state.hostGroups[network].Expanded = false
	state.setHostFilter(true, "Servers")

	if hit := locateHostTabMenu(t, state); hit.Disabled {
		t.Fatal("locate-host is disabled for a saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)

	if state.activeSection != sectionHosts {
		t.Fatalf("locating stayed on section %d, want the hosts page", state.activeSection)
	}
	if state.selectedHostID != host.ID {
		t.Fatalf("hosts page selection = %d, want %d", state.selectedHostID, host.ID)
	}
	if state.search.String() != "" || state.hostFilterOn {
		t.Fatalf("hosts page search = %q filter on = %v, want cleared", state.search.String(), state.hostFilterOn)
	}
	if !state.hostGroups[network].Expanded {
		t.Fatal("the host's group is still closed")
	}
	if state.hostRevealID != host.ID {
		t.Fatalf("reveal host = %d, want %d", state.hostRevealID, host.ID)
	}
	if state.hostListRowIndex(host.ID) < 0 {
		t.Fatal("the host row is not in the hosts page rows after locating")
	}
}

func TestTabMenuLocateHostFallsBackWhenPanelCannotDock(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = false
	if hit := locateHostTabMenuIn(t, state, gfx.Size{Width: 600, Height: 800}); hit.Disabled {
		t.Fatal("locate-host is disabled for a saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)

	if state.hostsPanel.open {
		t.Fatal("locating opened the panel in a window too narrow for it")
	}
	if state.activeSection != sectionHosts || state.selectedHostID != state.hosts[0].ID {
		t.Fatalf("locating fell to section %d host %d, want the hosts page with %d", state.activeSection, state.selectedHostID, state.hosts[0].ID)
	}
}

func TestTabMenuLocateHostIsDisabledForUnsavedConnections(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.newHostSession(Host{Label: "Temp", Address: "temp.example.com", User: "root", Port: 22})

	if hit := locateHostTabMenu(t, state); !hit.Disabled {
		t.Fatal("locate-host is enabled for a connection with no saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)
	if state.hostsPanel.open || state.activeSection != sectionTerminal {
		t.Fatalf("choosing the disabled row changed panel open=%v section=%d", state.hostsPanel.open, state.activeSection)
	}
}
