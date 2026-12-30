package workbench

import (
	"slices"
	"testing"

	"motty/internal/sshconn"
)

func connectHostsPanelSession(state *State, session *Session) {
	session.phase = sshconn.PhaseConnected
	if session.term != nil {
		session.term.live = true
	}
}

func hostsPanelHostLabels(state *State) []string {
	labels := make([]string, 0, len(state.hostsPanel.rows))
	for _, row := range state.hostsPanel.rows {
		if row.Kind == hostTreeHost {
			labels = append(labels, state.hosts[row.HostIndex].Label)
		}
	}
	return labels
}

func hostsPanelHasGroupRow(state *State, name string) bool {
	for _, row := range state.hostsPanel.rows {
		if row.Kind == hostTreeGroup && state.hostGroups[row.GroupIndex].Name == name {
			return true
		}
	}
	return false
}

func TestHostsPanelConnectedOnlyShowsOnlyConnectedHosts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)
	connectHostsPanelSession(state, &state.sessions[0])

	state.hostsPanel.connectedOnly = true
	state.hostsPanel.stale = true
	state.rebuildHostsPanelRows()

	if got := hostsPanelHostLabels(state); !slices.Equal(got, []string{state.hosts[0].Label}) {
		t.Fatalf("connected-only rows = %v, want only %q", got, state.hosts[0].Label)
	}
	if hostsPanelHasGroupRow(state, "Network") {
		t.Fatal("connected-only rows kept a group with no connected host")
	}
	if !hostsPanelHasGroupRow(state, "Servers") {
		t.Fatal("connected-only rows dropped the group holding the connected host")
	}
}

func TestHostsPanelConnectedOnlyButtonTogglesFilter(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)
	connectHostsPanelSession(state, &state.sessions[0])

	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostsPanelConnected); !ok {
		t.Fatal("the session manager has no connected-only button")
	}
	state.Click(hitHostsPanelConnected)
	if !state.hostsPanel.connectedOnly {
		t.Fatal("clicking the button did not turn connected-only filtering on")
	}
	state.hostsPanel.stale = true
	state.rebuildHostsPanelRows()
	if got := hostsPanelHostLabels(state); len(got) != 1 {
		t.Fatalf("connected-only rows after click = %v, want one connected host", got)
	}

	state.Click(hitHostsPanelConnected)
	if state.hostsPanel.connectedOnly {
		t.Fatal("clicking the button again did not turn connected-only filtering off")
	}
	state.hostsPanel.stale = true
	state.rebuildHostsPanelRows()
	if got := len(hostsPanelHostLabels(state)); got != len(state.hosts) {
		t.Fatalf("rows after clearing connected-only = %d, want %d", got, len(state.hosts))
	}
}

func TestHostsPanelConnectedOnlyRefreshesWhenSessionDisconnects(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)
	session := &state.sessions[0]
	connectHostsPanelSession(state, session)

	state.hostsPanel.connectedOnly = true
	state.hostsPanel.stale = true
	paintedTexts(state)
	if len(hostsPanelHostLabels(state)) != 1 {
		t.Fatal("connected host missing before disconnect")
	}

	state.disconnect(session)
	paintedTexts(state)
	if got := hostsPanelHostLabels(state); len(got) != 0 {
		t.Fatalf("connected-only rows after disconnect = %v, want none", got)
	}
}

func TestHostsPanelConnectedOnlyTracksStandaloneSFTP(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)

	host := state.hosts[1]
	workspace := state.ensureSFTPWorkspaceOnEntry(false)
	tab := workspace.openRemoteTabFromHost(1, host, "", false)
	if tab == nil || !tab.ownsConnection || len(world.conns) != 2 {
		t.Fatal("expected a standalone SFTP connection")
	}
	conn := world.conns[1]
	conn.sftp = testSFTPRemote()
	state.Click(hitHostsPanelConnected)

	expectHost := func(want bool) {
		t.Helper()
		state.Wake()
		paintedTexts(state)
		if got := hostsPanelHostLabels(state); slices.Contains(got, host.Label) != want {
			t.Fatalf("hosts %v, want %q visible = %t", got, host.Label, want)
		}
	}

	expectHost(false)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	expectHost(true)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	expectHost(false)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	expectHost(true)
	workspace.removePaneTab(tab, false)
	expectHost(false)
}

func TestHostsPanelConnectedOnlyNarrowsGroupsAndQuickConnect(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)
	connectHostsPanelSession(state, &state.sessions[0])

	state.hostsPanel.connectedOnly = true
	state.hostsPanel.stale = true
	state.rebuildHostsPanelRows()

	if !state.hostsPanelGroupHasMatches("Servers") {
		t.Fatal("group with a connected host reported no matches")
	}
	if state.hostsPanelGroupHasMatches("Network") {
		t.Fatal("group without a connected host reported matches")
	}
	if got := state.hostsPanelGroupIDs("Servers"); !slices.Equal(got, []uint32{state.hosts[0].ID}) {
		t.Fatalf("connected-only group ids = %v, want only the connected host", got)
	}

	state.hostsPanel.search.SetText(state.hosts[1].Label)
	state.hostsPanel.stale = true
	if preview := state.hostsPanelQuickConnectPreview(); preview.canConnect {
		t.Fatalf("disconnected saved host %q previewed as connectable: %+v", state.hosts[1].Label, preview)
	}
	state.hostsPanel.search.SetText(state.hosts[0].Label)
	state.hostsPanel.stale = true
	if preview := state.hostsPanelQuickConnectPreview(); !preview.canConnect {
		t.Fatal("connected saved host did not preview as connectable")
	}
}

func TestHostsPanelConnectedOnlyEmptyStateNamesNoConnected(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)

	state.hostsPanel.connectedOnly = true
	state.hostsPanel.stale = true
	_, texts := paintedTexts(state)
	if !slices.Contains(texts, state.messages.HostsPanel.NoConnected) {
		t.Fatalf("empty connected-only panel texts = %v, want %q", texts, state.messages.HostsPanel.NoConnected)
	}
}

func TestRevealHostInHostsPanelClearsConnectedOnly(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hostsPanel.connectedOnly = true
	state.hostsPanel.search.SetText("Radio")
	state.hostsPanel.kind = connectionTelnet

	state.revealHostInHostsPanel(state.hosts[0])
	if state.hostsPanel.connectedOnly {
		t.Fatal("revealing a host kept the connected-only filter")
	}
	if state.hostsPanel.search.Text() != "" || state.hostsPanel.kind != connectionAll {
		t.Fatal("revealing a host kept the search or connection-type filter")
	}
}
