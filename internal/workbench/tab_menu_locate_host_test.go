package workbench

import (
	"fmt"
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

	// Hide the host on the hosts page behind its search, protocol and tag
	// filters, group filter and a closed folder.
	state.search.Insert("Production")
	state.hostSearchType = connectionTelnet
	state.hostSearchTag = "prod"
	state.syncVisible()
	if state.hostIsVisible(host.ID) {
		t.Fatal("the host is visible before locating")
	}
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
	if state.search.String() != "" || state.hostFilterOn || state.hostSearchType != connectionAll || state.hostSearchTag != "" {
		t.Fatalf("hosts page search = %q filter on = %v type = %d tag = %q, want cleared",
			state.search.String(), state.hostFilterOn, state.hostSearchType, state.hostSearchTag)
	}
	if !state.hostIsVisible(host.ID) {
		t.Fatal("the host is not visible after locating")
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

func TestTabMenuLocateHostDistinguishesTypedAndSavedAcrossWindows(t *testing.T) {
	source := newTestState(t, testOptions(t))
	dest := newTestState(t, testOptions(t))
	// Editing a saved address keeps the catalog ID derived from the old
	// address. Typing that old address now opens an unrelated session.
	for i, state := range []*State{source, dest} {
		state.hosts, state.nextHostID = decodeHosts(sampleHosts, nil, uint32(1+i))
		before := state.hosts[0]
		after := before
		after.Address = "moved.example.com"
		after.finish()
		state.replaceHost(0, before, after)
		state.hostDataChanged()
	}
	old := sampleHosts[0]
	source.connectParsedInNewTab(connection{target: target{host: old.Address, port: old.Port, user: old.User}})
	checkTyped := func(state *State) {
		t.Helper()
		session, ok := state.sessionByIDPointer(state.activeSessionID)
		if !ok || session.host.ID != 0 || session.host.CatalogID != state.hosts[0].CatalogID {
			t.Fatal("expected a typed target sharing the moved host's catalog ID")
		}
		if !locateHostTabMenu(t, state).Disabled {
			t.Error("locate-host offered the moved host for a typed target")
		}
		state.chooseTabMenu(hitTabMenuLocateHost)
		if state.hostsPanel.open || state.activeSection != sectionTerminal {
			t.Error("locating a typed target opened host management")
		}
	}
	move := func() {
		t.Helper()
		payload, ok := source.detachWorkspace(source.deck.ActiveWorkspace())
		if !ok || !dest.attachPayload(payload, tabDrop{kind: dropReorder}) {
			t.Fatal("the tab did not move")
		}
	}
	checkTyped(source)
	move()
	checkTyped(dest)

	// A real saved session must still locate the destination window's row,
	// even though the windows number the same host differently.
	source.newHostSession(source.hosts[0])
	move()
	if locateHostTabMenu(t, dest).Disabled {
		t.Fatal("locate-host disabled for the moved saved tab")
	}
	dest.chooseTabMenu(hitTabMenuLocateHost)
	if dest.hostsPanel.selected != dest.hosts[0].ID {
		t.Fatalf("located host %d, want %d", dest.hostsPanel.selected, dest.hosts[0].ID)
	}
}

func TestTabMenuLocateHostRespectsTerminalOnly(t *testing.T) {
	for _, width := range []float32{1400, 600} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostSession(state.hosts[0])
			state.search.Insert("Router")
			state.hostsPanel.search.SetText("Router")
			state.setTerminalOnly(true)
			state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: width, Height: 900})
			if _, ok := hitByID(&canvas, hitTabMenuRename); !ok {
				t.Fatal("missing tab menu")
			}
			if _, ok := hitByID(&canvas, hitTabMenuLocateHost); ok {
				t.Error("terminal-only menu offers locate-host")
			}
			state.chooseTabMenu(hitTabMenuLocateHost)
			if state.hostsPanel.open || state.hostsPanel.search.Text() != "Router" || state.search.String() != "Router" || state.hostRevealID != 0 {
				t.Fatal("locate-host changed hidden host management in terminal-only mode")
			}
		})
	}
}

// locateHostScrollState is a catalog with more hosts and folders than a short
// window shows, so revealing a host below the fold has to scroll to it.
func locateHostScrollState(t *testing.T) (*State, Host) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	names := []string{"alpha", "beta", "epsilon", "gamma", "delta", "zeta", "eta", "theta", "iota", "kappa", "lambda", "mu", "nu", "xi"}
	groups := []string{"prod/nas", "prod/nas", "prod/nas", "office", "office/lab", "office", "office/lab", "lab", "lab", "lab", "archive", "archive", "archive", "prod"}
	state.hosts = nil
	for index, name := range names {
		state.hosts = append(state.hosts, Host{
			ID: uint32(index + 1), CatalogID: "host_" + name, Label: name,
			Address: fmt.Sprintf("10.0.0.%d", index+1), User: "root", Port: 22, Group: groups[index],
		})
	}
	state.nextHostID = uint32(len(state.hosts) + 1)
	for index := range state.hosts {
		state.hosts[index].normalizeEndpoint()
		state.hosts[index].finish()
	}
	state.hostDataChanged()
	return state, state.hosts[0] // alpha, in the last folder, below the fold
}

func paintStateAt(state *State, size gfx.Size) {
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
}

func TestTabMenuLocateHostScrollsThePanelToTheHost(t *testing.T) {
	state, host := locateHostScrollState(t)
	size := gfx.Size{Width: 1280, Height: 620}
	state.openHostSession(host)
	state.hostsPanel.open = true
	state.hostsPanel.stale = true
	paintStateAt(state, size)
	// Filter the panel to another host, so the row is out of the tree and the
	// list the tree laid out before locating is shorter than its window.
	state.hostsPanel.search.SetText("beta")
	state.hostsPanel.stale = true
	paintStateAt(state, size)

	if hit := locateHostTabMenuIn(t, state, size); hit.Disabled {
		t.Fatal("locate-host is disabled for a saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)
	state.tabMenu.open = false
	// The scroll is asked for after the paint that declares the rows; the
	// paints that follow settle it.
	for range 4 {
		paintStateAt(state, size)
	}

	row := state.hostsPanelRowIndex(host.ID)
	if row < 0 {
		t.Fatal("the host row is not in the panel's rows after locating")
	}
	scroll := state.hostsPanel.tree.Scroll
	if scroll == nil {
		t.Fatal("the panel tree has no scroll state")
	}
	top := state.hostsPanel.tree.RowOffset(row)
	bottom := top + state.hostsPanel.tree.RowHeightAt(row)
	if top < scroll.Offset-0.5 || bottom > scroll.Offset+scroll.Viewport+0.5 {
		t.Fatalf("the host row is not in view: row %d at %v..%v, viewport %v..%v", row, top, bottom, scroll.Offset, scroll.Offset+scroll.Viewport)
	}
}

func TestTabMenuLocateHostScrollsTheHostsPageToTheHost(t *testing.T) {
	state, host := locateHostScrollState(t)
	size := gfx.Size{Width: 1280, Height: 620}
	state.openHostSession(host)
	state.setActiveSection(sectionHosts)
	// Hide the host behind the hosts page search and leave the list short.
	state.search.Insert("beta")
	state.syncVisible()
	paintStateAt(state, size)
	if state.hostListRowIndex(host.ID) >= 0 {
		t.Fatal("the host row is visible before locating")
	}

	if hit := locateHostTabMenuIn(t, state, size); hit.Disabled {
		t.Fatal("locate-host is disabled for a saved host")
	}
	state.chooseTabMenu(hitTabMenuLocateHost)
	state.tabMenu.open = false
	for range 4 {
		paintStateAt(state, size)
	}

	row := state.hostListRowIndex(host.ID)
	if row < 0 {
		t.Fatal("the host row is not in the hosts page rows after locating")
	}
	scroll := state.hostList.tree.Scroll
	if scroll == nil {
		t.Fatal("the hosts page tree has no scroll state")
	}
	top := state.hostList.tree.RowOffset(row)
	bottom := top + state.hostList.tree.RowHeightAt(row)
	if top < scroll.Offset-0.5 || bottom > scroll.Offset+scroll.Viewport+0.5 {
		t.Fatalf("the host row is not in view: row %d at %v..%v, viewport %v..%v", row, top, bottom, scroll.Offset, scroll.Offset+scroll.Viewport)
	}
}

func TestTabMenuSaveQuickConnectHost(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	typeSearch(state, "alice@build.example.org:2222")
	state.Click(hitConnect)
	workspace := state.deck.ActiveWorkspace()
	state.sessions[0].host.linkPassword = "one-time"
	// The menu can belong to a background tab.
	state.newHostSession(state.hosts[0])
	before := len(state.hosts)
	state.tabMenu = tabMenu{open: true, workspace: workspace}
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByLabelRole(canvas, state.messages.SaveHost, gfx.RoleMenuItem); !ok || hit.Disabled {
		t.Fatal("missing Save Host on the quick connection")
	}
	state.chooseTabMenu(hitTabMenuSaveHost)
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogAdd || len(state.hosts) != before {
		t.Fatal("Save Host should ask for confirmation in the new host form")
	}
	if state.editor.address.String() != "build.example.org" || state.editor.user.String() != "alice" || state.editor.port.String() != "2222" {
		t.Fatal("form did not use the selected tab's endpoint")
	}
	if state.editor.password.String() != "" || state.editor.passwordSaved {
		t.Fatal("copied a one-time password into the form")
	}
	state.editor.label.Insert("Build")
	state.Click(hitDialogSubmit)
	if len(state.hosts) != before+1 || len(state.sessions) != 2 {
		t.Fatalf("save: hosts=%d sessions=%d error=%q", len(state.hosts), len(state.sessions), state.dialogError)
	}
	state.Close()
	restored := newTestState(t, options)
	for _, host := range restored.hosts {
		if host.Address == "build.example.org" && host.User == "alice" && host.Port == 2222 && host.Label == "Build" {
			return
		}
	}
	t.Fatal("saved quick connection missing after restart")
}

func TestTabMenuSaveQuickConnectHostAfterRestart(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	typeSearch(state, "alice@build.example.org:2222")
	state.Click(hitConnect)
	if len(state.sessions) != 1 || !state.canSaveTabHost(&state.sessions[0]) {
		t.Fatal("connected quick connection cannot be saved before restart")
	}
	state.Close()

	restored := newTestState(t, options)
	if len(restored.sessions) != 1 {
		t.Fatalf("restored %d tabs", len(restored.sessions))
	}
	session := &restored.sessions[0]
	if session.HostID != 0 || session.host.ID != 0 || !session.host.quickConnect {
		t.Fatalf("restored tab = HostID %d host %+v", session.HostID, session.host)
	}
	if !restored.canSaveTabHost(session) {
		t.Fatal("restarted quick connection lost Save Host")
	}
	restored.tabMenu = tabMenu{open: true, workspace: restored.deck.ActiveWorkspace()}
	canvas, _ := paintedTexts(restored)
	if hit, ok := hitByLabelRole(canvas, restored.messages.SaveHost, gfx.RoleMenuItem); !ok || hit.Disabled {
		t.Fatal("missing Save Host on the restarted quick connection")
	}
	before := len(restored.hosts)
	restored.chooseTabMenu(hitTabMenuSaveHost)
	if restored.modal != modalNewHost || restored.hostDialogMode != hostDialogAdd || len(restored.hosts) != before {
		t.Fatal("Save Host should ask for confirmation in the new host form")
	}
	if restored.editor.address.String() != "build.example.org" || restored.editor.user.String() != "alice" || restored.editor.port.String() != "2222" {
		t.Fatal("form did not use the restored tab's endpoint")
	}
	restored.editor.label.Insert("Build")
	restored.Click(hitDialogSubmit)
	if len(restored.hosts) != before+1 {
		t.Fatalf("save: hosts=%d error=%q", len(restored.hosts), restored.dialogError)
	}
	restored.Close()
	again := newTestState(t, options)
	for _, host := range again.hosts {
		if host.Address == "build.example.org" && host.User == "alice" && host.Port == 2222 && host.Label == "Build" {
			return
		}
	}
	t.Fatal("saved quick connection missing after restart")
}

func TestTabMenuSaveHostOnlyForQuickConnections(t *testing.T) {
	state := newTestState(t, testOptions(t))
	checkHidden := func() {
		t.Helper()
		state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
		canvas, _ := paintedTexts(state)
		if _, ok := hitByLabelRole(canvas, state.messages.SaveHost, gfx.RoleMenuItem); ok {
			t.Error("unexpected Save Host row")
		}
		state.chooseTabMenu(hitTabMenuSaveHost)
		if state.modal == modalNewHost {
			t.Error("unexpected host dialog")
		}
	}
	state.openHostSession(state.hosts[0])
	checkHidden()
	state.connectParsedInNewTab(connection{target: target{host: "external.example.org", port: 22}})
	checkHidden()
	state.connectParsedInNewTab(connection{target: target{host: "quick.example.org", port: 22}, quickConnect: true})
	state.setTerminalOnly(true)
	checkHidden()
}

func TestTabMenuSaveHostHiddenAfterRestartForNonQuickConnect(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.connectParsedInNewTab(connection{target: target{host: "external.example.org", port: 22}})
	state.Close()

	restored := newTestState(t, options)
	if len(restored.sessions) != 1 {
		t.Fatalf("restored %d tabs", len(restored.sessions))
	}
	session := &restored.sessions[0]
	if session.HostID != 0 || session.host.quickConnect || restored.canSaveTabHost(session) {
		t.Fatalf("external launch restored as a quick connection: HostID %d host %+v", session.HostID, session.host)
	}
	restored.tabMenu = tabMenu{open: true, workspace: restored.deck.ActiveWorkspace()}
	canvas, _ := paintedTexts(restored)
	if _, ok := hitByLabelRole(canvas, restored.messages.SaveHost, gfx.RoleMenuItem); ok {
		t.Fatal("restarted external launch offered Save Host")
	}
}
