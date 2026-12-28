package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/text"
)

func TestNestedHostGroupsKeepIndependentViews(t *testing.T) {
	s := ungroupedTreeState(t)
	s.hostGroups = append(s.hostGroups, hostGroup{Name: "A/empty/leaf", Explicit: true, Expanded: true})
	s.refreshHostGroups()
	s.hostSelections = []uint32{4, 5}
	s.refreshHostSelection()
	for name, want := range map[string][2]int{"": {2, 0}, "A": {2, 1}, "A/B": {1, 1}, "B": {1, 1}, "A/empty": {0, 0}} {
		c := s.hostScopeSelection.groups[s.hostGroupIndex(name)]
		if c.total != want[0] || c.selected != want[1] {
			t.Errorf("folder %q: %v", name, c)
		}
	}
	s.search.Insert("leaf")
	s.syncVisible()
	if got := rowLabels(s); !equalLabels(got, []string{"group:A", "group:A/empty", "group:A/empty/leaf"}) {
		t.Fatalf("empty folder lost its ancestors: %v", got)
	}
	s.toggleHostSideGroup(s.hostGroupIndex("A"))
	if len(s.hostTreeRows) != 3 || len(s.hostSideRows) != 2 || !s.hostSideRows[1].Branch {
		t.Fatal("navigation fold changed the main tree or lost its disclosure")
	}
}

func BenchmarkHostTreeQuery(b *testing.B) {
	s := newTestState(b, testOptions(b))
	s.hosts = make([]Host, 5000)
	for i := range s.hosts {
		s.hosts[i] = Host{ID: uint32(i + 1), Label: fmt.Sprintf("Host %04d", i), Group: fmt.Sprintf("Team %02d/Group %03d", i%10, i%100)}
	}
	s.hostGroups = nil
	s.hostDataChanged()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.search = text.Editor{}
		s.search.Insert([]string{"ho", "hos"}[i%2])
		s.syncVisible()
	}
}
