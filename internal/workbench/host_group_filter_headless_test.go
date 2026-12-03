//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
)

func TestHostSearchGroupDisclosureIsTemporary(t *testing.T) {
	for _, mode := range []hostViewMode{hostViewList, hostViewGrid} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			state := nestedHostGroupState(t)
			state.hostView = mode
			host := state.hosts[0]
			group := state.hostGroupIndex("Team/Prod")
			state.toggleHostGroup(group) // Collapsed before starting the search.
			typeSearch(state, host.Label)
			view := hostFilterContextView(t, state, gfx.Size{Width: 1400, Height: 900})
			disclosure := func() gfx.Hit {
				t.Helper()
				hits := view.Snapshot().Hits
				var hit gfx.Hit
				var ok bool
				if mode == hostViewGrid {
					hit, ok = hitByIDSnapshot(hits, hitHostGroupOpenList.At(group))
				} else {
					hit, ok = hostListGroupChevronIn(hits, state, group)
				}
				if !ok {
					t.Fatal("missing nested group disclosure")
				}
				return hit
			}
			check := func(visible bool) {
				t.Helper()
				hits := view.Snapshot().Hits
				var found bool
				if mode == hostViewGrid {
					_, found = hitByIDSnapshot(hits, hitHostList.At(int(host.ID)))
				} else {
					_, found = hostListHostHitIn(hits, state, host.ID)
				}
				if found != visible || disclosure().Expanded != visible || state.hostGroups[group].Expanded {
					t.Fatalf("host visible=%v, group expanded=%v, saved expansion=%v; want %v, %v, false",
						found, disclosure().Expanded, state.hostGroups[group].Expanded, visible, visible)
				}
			}
			check(true)
			for _, visible := range []bool{false, true, false} {
				h := disclosure()
				if err := view.Click(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				check(visible)
			}
			state.search = text.Editor{}
			typeSearch(state, "Prod")
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
			check(true)
			state.clearSearch()
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
			check(false)
		})
	}
}

func TestHostsPanelSearchGroupDisclosureIsIndependent(t *testing.T) {
	state := hostsPanelFixture(t)
	state.search.Insert("alpha")
	state.syncVisible()
	state.hostsPanel.search.SetText("alpha")
	state.hostsPanel.stale = true
	view := hostFilterContextView(t, state, panelWide)
	row, ok := hostsPanelGroupRowOf(state, "prod")
	if !ok {
		t.Fatal("session manager did not show the matching group")
	}
	hostFilterContextClick(t, view, state.hostsPanel.tree.RowID(row), false)
	if _, visible := hostsPanelRowOf(state, "alpha"); visible {
		t.Fatal("clicking the group left its host visible in the session manager")
	}
	group := state.hostGroupIndex("prod")
	if !state.hostGroups[group].Expanded || !state.hostSearchGroups.expanded(state.hostGroups[group]) {
		t.Fatal("collapsing in the session manager changed the catalog's expansion")
	}
	state.hostsPanel.search.SetText("")
	state.hostsPanel.stale = true
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if _, visible := hostsPanelRowOf(state, "alpha"); !visible {
		t.Fatal("clearing the session manager search did not restore the open group")
	}
}

func TestFilteredHostGroupsNativeDisclosure(t *testing.T) {
	for _, mode := range []hostViewMode{hostViewList, hostViewGrid} {
		state := nestedHostGroupState(t)
		state.hostView = mode
		view, err := headless.Open(app.Config{Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll, OnResize: state.Resize}, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer view.Close()
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			clickHit := func(hit gfx.Hit) {
				t.Helper()
				if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
			}
			click := func(id gfx.ID) {
				t.Helper()
				hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
				if !ok {
					t.Fatalf("view %d missing %s", mode, tree.Text(id))
				}
				clickHit(hit)
			}
			hostPainted := func(hostID uint32) bool {
				hits := view.Snapshot().Hits
				if mode == hostViewGrid {
					_, ok := hitByIDSnapshot(hits, hitHostList.At(int(hostID)))
					return ok
				}
				_, ok := hostListHostHitIn(hits, state, hostID)
				return ok
			}
			child := func() gfx.Hit {
				t.Helper()
				hits := view.Snapshot().Hits
				if mode == hostViewGrid {
					hit, ok := hitByIDSnapshot(hits, hitHostGroupOpenList.At(state.hostGroupIndex("Team/Prod")))
					if !ok {
						t.Fatalf("view %d missing the group disclosure", mode)
					}
					return hit
				}
				hit, ok := hostListGroupChevronIn(hits, state, state.hostGroupIndex("Team/Prod"))
				if !ok {
					t.Fatalf("view %d missing the group disclosure", mode)
				}
				return hit
			}
			click(hitHostFilterList.At(state.hostGroupIndex("Team")))
			clickHit(child())
			if hostPainted(state.hosts[0].ID) {
				t.Fatalf("view %d did not hide collapsed descendant", mode)
			}
			clickHit(child())
			if !hostPainted(state.hosts[0].ID) {
				t.Fatalf("view %d did not restore expanded descendant", mode)
			}
		}()
	}
}
