package workbench

import (
	"slices"
	"strings"
	"testing"

	"motty/internal/monitoring"
	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

// This computer is a dashboard target of its own: a reserved panel id, a Host
// built from the running program, and a local connection so no SSH server or
// terminal session is needed to read its counters.

func TestDashboardLocalHostIsEligibleAndNamed(t *testing.T) {
	state := newTestState(t, testOptions(t))
	local := state.dashboardLocalHost()
	if local.ID != localHostID || local.CatalogID != dashboardLocalHostID {
		t.Fatalf("local dashboard host identity = %+v", local)
	}
	if local.System != localSystem() {
		t.Fatalf("local dashboard host system = %v, want %v", local.System, localSystem())
	}
	if local.Address != "test-host.local" {
		t.Fatalf("local dashboard host address = %q", local.Address)
	}
	if !strings.Contains(local.Label, "test-host.local") {
		t.Fatalf("local dashboard host label %q does not name this computer", local.Label)
	}
	if !dashboardHostEligible(local) {
		t.Fatal("this computer is not an eligible panel host")
	}
	if dashboardHostEligible(Host{ID: 7, Protocol: protocolLocal, Address: "/bin/sh"}) {
		t.Fatal("a saved local shell host became a panel host")
	}
	if host, ok := state.dashboardHost(dashboardLocalHostID); !ok || host.ID != localHostID {
		t.Fatalf("dashboardHost(%q) = %+v, %v", dashboardLocalHostID, host, ok)
	}
}

func TestDashboardLocalHostControlsUseItemZero(t *testing.T) {
	state := newTestState(t, testOptions(t))
	local := state.dashboardLocalHost()
	if got := dashboardHostItem(local); got != 0 {
		t.Fatalf("local dashboard host item = %d, want 0", got)
	}
	if host, ok := state.dashboardHostByItem(0); !ok || host.ID != localHostID {
		t.Fatalf("dashboardHostByItem(0) = %+v, %v", host, ok)
	}
	saved := addStreamHost(state, Host{Label: "Saved", Address: "saved.example", Port: 22, Protocol: protocolSSH})
	if got := dashboardHostItem(saved); got != int(saved.ID) {
		t.Fatalf("saved host item = %d, want %d", got, saved.ID)
	}
	if host, ok := state.dashboardHostByItem(int(saved.ID)); !ok || host.CatalogID != saved.CatalogID {
		t.Fatalf("dashboardHostByItem(%d) = %+v, %v", saved.ID, host, ok)
	}
	// The view strips of this computer and the saved host must not collide.
	if hitDashboardViewList.At(0) == hitDashboardViewList.At(3) {
		t.Fatal("this computer and a saved host share a view tab identity")
	}
}

func TestDashboardPickerOffersThisComputer(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.modal = modalDashboard
	state.dashboard.editor = dashboardEditor{}
	groups, _, _ := state.dashboardPickerGroups()
	found := false
	for _, group := range groups {
		for _, host := range group.hosts {
			if host.CatalogID == dashboardLocalHostID {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the host picker does not offer this computer")
	}
	state.Click(hitDashboardHostList.At(0))
	if !slices.Contains(state.dashboard.editor.selected, dashboardLocalHostID) {
		t.Fatalf("selecting this computer left the draft as %v", state.dashboard.editor.selected)
	}
	state.Click(hitDashboardHostList.At(0))
	if slices.Contains(state.dashboard.editor.selected, dashboardLocalHostID) {
		t.Fatalf("selecting this computer again left the draft as %v", state.dashboard.editor.selected)
	}
}

func TestDashboardLocalPanelConnectsWithoutSSH(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	panel := monitoring.Panel{ID: "panel-local", Name: "Local", Hosts: []string{dashboardLocalHostID}, Interval: 5, Retention: 60}
	state.dashboard.panels = append(state.dashboard.panels, panel)
	state.dashboard.active = panel.ID
	state.dashboard.engine.Set(panel, true)
	if interval := state.dashboard.engine.Wanted()[dashboardLocalHostID]; interval != 5 {
		t.Fatalf("engine wants %q every %d seconds, want 5", dashboardLocalHostID, interval)
	}
	state.dashboard.sources = map[string]*dashboardSource{}
	source := &dashboardSource{
		session:  Session{ID: state.nextSessionID, HostID: localHostID, Title: state.messages.LocalTerminalTitle, Address: "test-host.local", host: state.dashboardLocalHost()},
		interval: 5, metrics: panel.Metrics(dashboardLocalHostID),
	}
	state.nextSessionID++
	state.dashboard.sources[dashboardLocalHostID] = source
	state.connectDashboardSource(source)
	if len(world.configs) != 0 {
		t.Fatalf("the local panel dialed SSH: %d configs", len(world.configs))
	}
	if source.session.conn == nil {
		t.Fatal("the local panel has no connection to sample through")
	}
	if _, ok := source.session.conn.(*localConn); !ok {
		t.Fatalf("the local panel's connection is %T, want *localConn", source.session.conn)
	}
	if source.session.host.ID != localHostID || source.session.host.CatalogID != dashboardLocalHostID {
		t.Fatalf("the local source carries %+v", source.session.host)
	}
	if status := source.session.conn.Status(); status.Phase != sshconn.PhaseConnected {
		t.Fatalf("the local connection phase = %v, want connected", status.Phase)
	}
	if !monitorSupported(source.session.host.System) {
		t.Fatalf("the monitor does not support %v", source.session.host.System)
	}
	if source.session.interactiveOnlySession() {
		t.Fatal("the local panel was treated as an interactive-only session")
	}
	if _, ok := commandRunnerFor(&source.session).(remotestats.Local); !ok {
		t.Fatalf("the local panel samples through %T, want remotestats.Local", commandRunnerFor(&source.session))
	}
}

func TestDashboardHostAddressNamesThisComputer(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if got := dashboardHostAddress(state.dashboardLocalHost()); got != "test-host.local" {
		t.Fatalf("local dashboard address = %q", got)
	}
	if got := dashboardHostAddress(Host{ID: 3, Address: "server.example", Port: 2222, Protocol: protocolSSH}); got != "server.example:2222" {
		t.Fatalf("saved host address = %q", got)
	}
	if got := dashboardHostAddress(Host{ID: 4, Address: "server.example", Protocol: protocolSSH}); got != "server.example:22" {
		t.Fatalf("default-port host address = %q", got)
	}
}

func TestDashboardPanelKeepsThisComputer(t *testing.T) {
	panel := monitoring.Panel{ID: "panel", Name: "Panel", Hosts: []string{dashboardLocalHostID, ""}, Interval: 5, Retention: 60}
	panel.Normalize()
	if !slices.Contains(panel.Hosts, dashboardLocalHostID) {
		t.Fatalf("normalizing a panel dropped this computer: %v", panel.Hosts)
	}
}

func TestDashboardLocalReferenceKeepsImportedSSHHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	document, err := parsePlainHostCatalog([]byte(`{"format":"motty-host-catalog","version":1,"hosts":[{"id":"local","label":"Existing","address":"ssh.example","port":22}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if added, _ := state.applyHostCatalog(document); added != 1 {
		t.Fatalf("added %d hosts, want 1", added)
	}
	if host, ok := state.dashboardHost("local"); !ok || host.ID == localHostID || host.Address != "ssh.example" {
		t.Fatalf("dashboard resolves imported host to %+v, found %v", host, ok)
	}
	if validCatalogID(dashboardLocalHostID) {
		t.Fatalf("local monitoring reference %q can be used as a saved host ID", dashboardLocalHostID)
	}
	local, ok := state.dashboardHost(dashboardLocalHostID)
	if !ok || local.ID != localHostID {
		t.Fatalf("dashboard resolves the local reference to %+v, found %v", local, ok)
	}
}
