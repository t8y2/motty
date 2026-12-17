package workbench

import (
	"slices"
	"testing"

	"motty/internal/i18n"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
)

func hostTagFilterState() *State {
	state := &State{messages: i18n.For(i18n.English), activeSection: sectionHosts}
	state.hosts = []Host{
		{ID: 1, Label: "Gateway", Group: "West/Edge", Tags: "Prod, On call", Address: "192.0.2.1", Port: 22},
		{ID: 2, Label: "Staging", Group: "West", Tags: "preprod", Address: "192.0.2.2", User: "ops", Port: 22},
		{ID: 3, Label: "Switch", Group: "West", Tags: "prod", Protocol: protocolTelnet},
		{ID: 4, Label: "Worker", Group: "East", Tags: "PROD"},
		{ID: 5, Label: "Archive", Group: "East", Notes: "Former prod host"},
	}
	state.indexHosts()
	state.refreshHostGroups()
	state.syncVisible()
	return state
}

func TestHostTagFilterCombinesWithSearchAndGroups(t *testing.T) {
	s := hostTagFilterState()
	if len(s.hostTagChoices) != 4 || s.hostTagChoices[0] != "" || !slices.Contains(s.hostTagChoices, "Prod") {
		t.Fatalf("choices = %q", s.hostTagChoices)
	}
	s.search.Insert("prod")
	s.syncVisible()
	if len(s.visible) != 5 {
		t.Fatalf("keyword search lost matches: %v", s.visible)
	}
	s.hostSelections, s.selectedHostID = []uint32{2, 5}, 2
	s.hostSearchTag = "Prod"
	s.syncVisible()
	if !slices.Equal(s.visible, []int{0, 2, 3}) || len(s.hostSelections) != 0 || s.selectedHostID != 0 {
		t.Fatalf("visible=%v checked=%v selected=%v", s.visible, s.hostSelections, s.selectedHostID)
	}
	s.hostSearchType = connectionSSH
	s.syncVisible()
	s.setHostFilter(true, "West")
	s.toggleHostScope("", false)
	if !slices.Equal(s.hostSelections, []uint32{1}) || !slices.Equal(s.hostGroupOpenHostIDs("West", false), s.hostSelections) {
		t.Fatalf("batch actions escaped the filter: %v", s.hostSelections)
	}
	s.clearSearch()
	s.hostSearchTag = "On call"
	s.syncVisible()
	if !slices.Equal(s.visible, []int{0}) {
		t.Fatalf("multiword tag: %v", s.visible)
	}
}

func TestHostTagFilterTracksEdits(t *testing.T) {
	s := hostTagFilterState()
	s.hostSearchTag = "Prod"
	s.syncVisible()
	s.hostSelections, s.selectedHostID = []uint32{1, 4}, 1
	s.hosts[0].Tags = "On call"
	s.hostDataChanged()
	if s.hostSearchTag != "prod" || s.hostIsVisible(1) || s.selectedHostID != 0 || !slices.Equal(s.hostSelections, []uint32{4}) {
		t.Fatal("removing the first spelling left a hidden target")
	}
	if msg := s.renameHostTag("prod", "Live"); msg != "" {
		t.Fatal(msg)
	}
	if s.hostSearchTag != "Live" || !slices.Equal(s.visible, []int{2, 3}) {
		t.Fatalf("renamed filter %q: %v", s.hostSearchTag, s.visible)
	}
	s.deleteHostTag("Live")
	if s.hostSearchTag != "" || len(s.visible) != len(s.hosts) {
		t.Fatal("deleted tag left the filter active")
	}
}

func TestHostTagFilterFollowsLanguage(t *testing.T) {
	s := &State{language: i18n.Chinese, messages: i18n.For(i18n.Chinese), hostSearchTag: "福州"}
	s.hosts = []Host{{ID: 1, Tags: "福州"}, {ID: 2, Tags: "泉州"}}
	s.hostDataChanged()
	if !slices.Equal(s.hostTagChoices, []string{"", "福州", "泉州"}) {
		t.Fatalf("pinyin order: %q", s.hostTagChoices)
	}
	s.setLanguage(i18n.TraditionalChinese)
	s.syncVisible()
	if !slices.Equal(s.hostTagChoices, []string{"", "泉州", "福州"}) {
		t.Fatalf("stroke order: %q", s.hostTagChoices)
	}
	if s.hostSearchTag != "福州" || !slices.Equal(s.visible, []int{0}) {
		t.Fatalf("selected %q, visible %v", s.hostSearchTag, s.visible)
	}
}

func TestHostTagFilterFoldsStayInTheView(t *testing.T) {
	s := hostTagFilterState()
	west := s.hostGroupIndex("West")
	s.hostSearchTag = "Prod"
	s.syncVisible()
	s.setHostGroupFolds(false)
	if s.hostSearchGroups.expanded(s.hostGroups[west]) || !s.hostGroups[west].Expanded {
		t.Fatal("filtered collapse changed saved folds")
	}
	s.hostSearchTag = "preprod"
	s.syncVisible()
	if !s.hostSearchGroups.expanded(s.hostGroups[west]) {
		t.Fatal("new filter inherited a fold")
	}
}

func TestHostTagFilterDoesNotOpenHiddenHosts(t *testing.T) {
	s := hostTagFilterState()
	s.options.Dial = func(sshconn.Config) Connection { t.Fatal("dialed hidden host"); return nil }
	s.hostSearchTag = "Prod"
	for _, q := range []string{"Staging", "192.0.2.2", "ops@192.0.2.2", "ssh://ops@192.0.2.2"} {
		s.status = ""
		s.clearSearch()
		s.search.Insert(q)
		s.syncVisible()
		s.connectTyped()
		if s.status != s.messages.NoMatches || len(s.sessions) != 0 {
			t.Fatalf("query %q: %q", q, s.status)
		}
	}
}

func TestHostTagFilterUsesAssignedTagsAndFitsNarrowToolbars(t *testing.T) {
	s := &State{pal: &darkPalette, theme: darkPalette.theme(), messages: i18n.For(i18n.English)}
	s.customHostTags = []string{"unused"}
	s.hosts = []Host{{ID: 1}, {ID: 2}}
	s.syncVisible()
	toolbar := func(width float32) gfx.Rect {
		var canvas gfx.Canvas
		canvas.SetTree(&tree)
		plan := s.hostsHeaderPlan(&canvas, s.hostsLayout(width, 400))
		s.windowPage().Draw(&canvas, gfx.Rect{Width: width, Height: 400}, func() { s.declareHostsToolbar(width, plan) })
		for _, h := range canvas.Hits() {
			if h.Label == s.messages.HostTags.Filter {
				return h.Bounds
			}
		}
		return gfx.Rect{}
	}
	if toolbar(535).Width != 0 {
		t.Fatal("unused suggestions added a filter")
	}
	s.hosts[0].Tags, s.hosts[1].Tags = "σ", "ς"
	s.hostDataChanged()
	if !slices.Equal(s.hostTagChoices, []string{"", "σ"}) {
		t.Fatalf("choices = %q", s.hostTagChoices)
	}
	narrow, wide := toolbar(535), toolbar(1060)
	if narrow.Width <= 0 || wide.Width <= 0 || narrow.Y < wide.Y+wide.Height || narrow.Y+narrow.Height > s.hostsToolbarHeight(535) {
		t.Fatalf("filter does not fit: narrow=%v wide=%v", narrow, wide)
	}
}
