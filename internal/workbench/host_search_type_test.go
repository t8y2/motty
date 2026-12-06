//go:build darwin || linux || windows

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

func chooseHostSearchType(t *testing.T, view *headless.Session, state *State, option string) {
	t.Helper()
	if err := view.ClickLabel(state.messages.SessionLogs.FilterProtocol); err != nil {
		t.Fatalf("open protocol filter: %v", err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleOption && hit.Label == option {
			hostFilterContextClick(t, view, hit.ID, false)
			return
		}
	}
	t.Fatalf("missing filter option %q", option)
}

func TestHostSearchFiltersSameNamedHostsByConnectionType(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.hosts = []Host{
		{ID: 1, Label: "office RDP", Address: "ssh.example", Group: "production", Protocol: protocolSSH},
		{ID: 2, Label: "office RDP", Address: "win.example", Group: "production", Protocol: protocolRDP},
		{ID: 3, Label: "home", Address: "home.example", Group: "private", Protocol: protocolRDP},
	}
	state.hostDataChanged()
	// The open assistant can leave the catalog only about 345 pixels wide.
	state.ai.open, state.ai.panelWidth = true, 5000
	view := hostFilterContextView(t, state, gfx.Size{Width: 1262, Height: 900})
	state.Click(hitHostCheckList.At(1))
	chooseHostSearchType(t, view, state, "RDP")
	state.captureHostActionIDs()
	if len(state.hostActionIDs) > 0 {
		t.Fatalf("hidden checked SSH host was still a batch target: %v", state.hostActionIDs)
	}
	if len(state.visible) != 2 {
		t.Fatalf("RDP hosts = %v", state.visible)
	}
	hostFilterContextClick(t, view, hitSearch, false)
	if err := view.Type("office"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(state.visible) != 1 || state.hosts[state.visible[0]].ID != 2 {
		t.Fatalf("RDP and office should only match the Windows host: %v", state.visible)
	}
	chooseHostSearchType(t, view, state, state.messages.SessionLogs.ProtocolAll)
	if len(state.visible) != 2 || state.search.String() != "office" {
		t.Fatalf("clearing the type filter lost the text query: %q, %v", state.search.String(), state.visible)
	}
}

func TestHostSearchTypeKeepsThePanelAndItsCollapsedGroupsIndependent(t *testing.T) {
	state := hostsPanelFixture(t)
	state.setLanguage(i18n.English)
	state.hosts[0].Terminal = terminalMosh
	state.hosts[1].Terminal = terminalET
	state.hosts[2].Protocol = protocolWSL
	state.hostDataChanged()
	group := state.hostGroupIndex("prod")
	state.hostGroups[group].Expanded = false
	state.hostsPanel.width = hostsPanelMinWidth
	view := hostFilterContextView(t, state, gfx.Size{Width: 960, Height: 600})
	for _, test := range []struct {
		kind hostConnectionType
		want string
	}{{connectionMosh, "alpha"}, {connectionET, "beta"}, {connectionWSL, "gamma"}} {
		chooseHostSearchType(t, view, state, state.hostConnectionChoiceLabel(test.kind))
		indexes := state.hostsPanel.hosts
		if len(indexes) != 1 || state.hosts[indexes[0]].Label != test.want {
			t.Fatalf("panel filtered by %v: %v", test.kind, indexes)
		}
		if _, shown := hostsPanelRowOf(state, test.want); !shown {
			t.Fatalf("matched host %q was hidden", test.want)
		}
		if test.kind == connectionMosh {
			state.toggleHostGroupForSearch(group, &state.hostsPanel.groups)
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
			if _, shown := hostsPanelRowOf(state, test.want); shown {
				t.Fatal("filtered group did not collapse")
			}
		}
	}
	chooseHostSearchType(t, view, state, state.messages.SessionLogs.ProtocolAll)
	if state.hostGroups[group].Expanded || len(state.visible) != 3 {
		t.Fatal("filtering the panel changed the saved group or the hosts page")
	}
}

func TestHostSearchTypeBulkGroupControlsUseFilteredPanelState(t *testing.T) {
	state := hostsPanelFixture(t)
	state.setLanguage(i18n.English)
	state.hosts[0].Terminal = terminalMosh
	state.hosts[1].Terminal = terminalET
	state.hostDataChanged()
	group := state.hostGroupIndex("prod")
	state.hostGroups[group].Expanded = false
	view := hostFilterContextView(t, state, gfx.Size{Width: 1400, Height: 900})

	chooseHostSearchType(t, view, state, state.hostConnectionChoiceLabel(connectionMosh))
	if _, shown := hostsPanelRowOf(state, "alpha"); !shown {
		t.Fatal("the protocol filter did not reveal its matching host")
	}
	if hit := hostFilterContextHit(t, view, hitHostsPanelCollapse); hit.Disabled {
		t.Fatal("collapse-all is disabled after selecting a protocol")
	}
	hostFilterContextClick(t, view, hitHostsPanelCollapse, false)
	if _, shown := hostsPanelRowOf(state, "alpha"); shown {
		t.Fatal("collapse-all did not fold the protocol-filtered group")
	}
	if state.hostGroups[group].Expanded {
		t.Fatal("collapse-all changed the catalog's saved expansion")
	}
	if hit := hostFilterContextHit(t, view, hitHostsPanelExpand); hit.Disabled {
		t.Fatal("expand-all is disabled after collapsing the filtered group")
	}
	hostFilterContextClick(t, view, hitHostsPanelExpand, false)
	if _, shown := hostsPanelRowOf(state, "alpha"); !shown {
		t.Fatal("expand-all did not restore the protocol-filtered host")
	}

	chooseHostSearchType(t, view, state, state.hostConnectionChoiceLabel(connectionET))
	if _, shown := hostsPanelRowOf(state, "beta"); !shown {
		t.Fatal("changing protocol kept the previous temporary fold")
	}
	chooseHostSearchType(t, view, state, state.messages.SessionLogs.ProtocolAll)
	if _, shown := hostsPanelRowOf(state, "alpha"); shown {
		t.Fatal("clearing the protocol filter lost the catalog's saved collapse")
	}
	if state.hostGroups[group].Expanded {
		t.Fatal("filtered bulk controls changed the catalog's saved expansion")
	}
}

func TestHostSearchTypeConnectsOnlyAMatchingSavedHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.hosts = []Host{
		{ID: 1, Label: "office", User: "ops", Address: "windows.example", Port: 3389, Protocol: protocolRDP},
		{ID: 2, Label: "office", User: "ops", Address: "linux.example", Port: 22, Protocol: protocolSSH},
	}
	state.hostDataChanged()
	state.selectedHostID = 1
	view := hostFilterContextView(t, state, gfx.Size{Width: 960, Height: 600})
	chooseHostSearchType(t, view, state, "SSH")
	hostFilterContextClick(t, view, hitSearch, false)
	if err := view.Type("office"); err != nil {
		t.Fatal(err)
	}
	if err := view.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if len(world.configs) != 1 || world.configs[0].Host != "linux.example" {
		t.Fatalf("Enter connected to the wrong saved host: %+v", world.configs)
	}
}

func TestHostSearchTypeDoesNotReorderFilteredOutHosts(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts = []Host{
		{ID: 1, Label: "a", Protocol: protocolSSH},
		{ID: 2, Label: "b", Protocol: protocolRDP},
		{ID: 3, Label: "c", Protocol: protocolSSH},
	}
	state.hostView = hostViewGrid
	state.hostOrder = hostOrderManual
	state.hostSearchType = connectionSSH
	state.hostDataChanged()
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Modifiers: gfx.ModifierAlt, Target: hitHostList.At(1)})
	if state.hosts[0].ID != 1 || state.hosts[1].ID != 2 {
		t.Fatal("Alt+Down reordered a host that the filter hid")
	}
}

func TestHostSearchTypeUsesTheMatchingTransportForATypedEndpoint(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "mosh", User: "ops", Address: "server", Port: 22, Terminal: terminalMosh},
		{ID: 2, Label: "ssh", User: "ops", Address: "server", Port: 22},
	}
	state.hostSearchType = connectionSSH
	state.hostDataChanged()
	typeSearch(state, "ops@server:22")
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSearch})
	if len(state.sessions) != 1 || state.sessions[0].HostID != 2 {
		t.Fatalf("typed endpoint opened the wrong transport, selected host %d", state.selectedHostID)
	}
}
