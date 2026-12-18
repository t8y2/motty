package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func openAllGroupState(t *testing.T) (*State, *[]string) {
	t.Helper()
	_, options := newWorld(t)
	opened := &[]string{}
	options.OpenURL = func(url string) error {
		*opened = append(*opened, url)
		return nil
	}
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_web_one", Label: "Web one", Address: "https://one.example", Protocol: protocolWeb, Group: "AA"},
		{ID: 2, CatalogID: "host_web_two", Label: "Web two", Address: "https://two.example", Protocol: protocolWeb, Group: "AA/sub"},
		{ID: 3, CatalogID: "host_ssh", Label: "SSH", Address: "ssh.example", User: "deploy", Port: 22, Group: "AA"},
		{ID: 4, CatalogID: "host_other", Label: "Other", Address: "https://other.example", Protocol: protocolWeb, Group: "AB"},
	}
	state.nextHostID = 5
	for index := range state.hosts {
		state.hosts[index].normalizeEndpoint()
		state.hosts[index].finish()
	}
	state.hostDataChanged()
	return state, opened
}

func TestHostGroupOpenAllOpensTheGroupAndItsSubgroups(t *testing.T) {
	state, opened := openAllGroupState(t)
	state.openHostGroupActions("AA", gfx.Point{X: 120, Y: 80})
	canvas, _ := paintedTexts(state)
	if hit, ok := menuHit(canvas, state, hitGroupOpenAll); !ok || hit.Disabled {
		t.Fatalf("group open all row = %+v found=%v", hit, ok)
	}
	chooseMenu(t, state, hitGroupOpenAll)

	wantURLs := []string{"https://one.example", "https://two.example"}
	slices.Sort(*opened)
	if !slices.Equal(*opened, wantURLs) {
		t.Fatalf("opened URLs = %q, want %q", *opened, wantURLs)
	}
	if len(state.sessions) != 1 || state.sessions[0].host.CatalogID != "host_ssh" {
		t.Fatalf("opened sessions = %+v", state.sessions)
	}
}

func TestHostGroupOpenAllFollowsTheCurrentSearch(t *testing.T) {
	state, opened := openAllGroupState(t)
	state.search.Insert("two")
	state.syncVisible()

	state.openHostGroupActions("AA", gfx.Point{X: 120, Y: 80})
	chooseMenu(t, state, hitGroupOpenAll)

	if !slices.Equal(*opened, []string{"https://two.example"}) {
		t.Fatalf("opened URLs = %q", *opened)
	}
	if len(state.sessions) != 0 {
		t.Fatalf("opened sessions = %+v", state.sessions)
	}
}

func TestHostGroupOpenAllIsDisabledWithoutMatchingHosts(t *testing.T) {
	state, opened := openAllGroupState(t)
	state.hostGroups = append(state.hostGroups, hostGroup{Name: "Empty", Explicit: true})
	state.refreshHostGroups()

	state.openHostGroupActions("Empty", gfx.Point{X: 120, Y: 80})
	canvas, _ := paintedTexts(state)
	if hit, ok := menuHit(canvas, state, hitGroupOpenAll); !ok || !hit.Disabled {
		t.Fatalf("group open all row = %+v found=%v", hit, ok)
	}
	state.chooseHostGroupAction(hitGroupOpenAll)
	if len(*opened) != 0 || len(state.sessions) != 0 {
		t.Fatalf("empty group opened URLs=%q sessions=%+v", *opened, state.sessions)
	}
}

func TestHostGroupOpenAllInPanelUsesThePanelSearch(t *testing.T) {
	state, _ := openAllGroupState(t)
	state.hostsPanel.search.SetText("two")

	ids := state.hostGroupOpenHostIDs("AA", true)
	if !slices.Equal(ids, []uint32{2}) {
		t.Fatalf("panel open all hosts = %v", ids)
	}
	state.selectHostsPanelGroup("AA")
	if !slices.Equal(state.hostsPanel.batch.ids, ids) {
		t.Fatalf("panel select group hosts = %v, want %v", state.hostsPanel.batch.ids, ids)
	}
}

func TestHostsHeaderCreatesAGroup(t *testing.T) {
	state := newTestState(t, testOptions(t))
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitAddHostGroup); !ok || hit.Disabled {
		t.Fatalf("hosts toolbar new group = %+v, found=%v", hit, ok)
	}
	state.Click(hitAddHostGroup)
	if state.modal != modalMoveHostGroup || state.groupActions.op != hostGroupCreateRoot {
		t.Fatalf("new group opened modal=%d op=%d", state.modal, state.groupActions.op)
	}
	typeInto(state, hitMoveGroupField, "Lab")
	state.Click(hitMoveGroupSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("create group left modal=%d error=%q", state.modal, state.dialogError)
	}
	if state.hostGroupIndex("Lab") < 0 {
		t.Fatalf("created group not in %+v", state.hostGroups)
	}
}
