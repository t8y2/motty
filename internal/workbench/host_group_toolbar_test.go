package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func groupToolbarHit(name string) gfx.ID {
	return tree.ID(tree.Feature("host-group-toolbar"), name)
}

func TestHostGroupToolbarExpandCollapseAllPersistsNestedGroups(t *testing.T) {
	for _, mode := range []hostViewMode{hostViewList, hostViewGrid} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			state := nestedHostGroupState(t)
			state.hostView = mode
			state.toggleHostGroup(state.hostGroupIndex("Team/Prod"))
			state.Click(groupToolbarHit("collapse-all"))
			for _, group := range state.hostGroups {
				if group.Expanded {
					t.Fatalf("collapse all left %q expanded", group.Name)
				}
			}
			if len(state.hostTreeRows) != 2 {
				t.Fatalf("collapsed tree has %d rows, want two roots", len(state.hostTreeRows))
			}
			restored := newTestState(t, state.options)
			for _, group := range restored.hostGroups {
				if group.Expanded {
					t.Fatal("collapse all was not persisted")
				}
			}
			state.Click(groupToolbarHit("expand-all"))
			for _, group := range state.hostGroups {
				if !group.Expanded {
					t.Fatalf("expand all left %q collapsed", group.Name)
				}
			}
			if len(state.hostTreeRows) != 8 {
				t.Fatalf("expanded tree has %d rows, want five groups and three hosts", len(state.hostTreeRows))
			}
			state.Click(groupToolbarHit("expand-all"))
			if len(state.hostTreeRows) != 8 {
				t.Fatal("repeated expand changed the tree")
			}
		})
	}
}

func TestHostGroupToolbarSearchAndAvailability(t *testing.T) {
	state := nestedHostGroupState(t)
	typeSearch(state, state.hosts[0].Label)
	state.Click(groupToolbarHit("collapse-all"))
	if len(state.hostTreeRows) != 4 {
		t.Fatal("bulk collapse hid the search match or its ancestors")
	}
	state.search = text.Editor{}
	state.syncVisible()
	if len(state.hostTreeRows) != 2 {
		t.Fatal("clearing search did not restore bulk-collapsed state")
	}
	state.setHostFilter(true, "Team")
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, groupToolbarHit("expand-all")); ok {
		t.Fatal("flat group filter offers group-tree controls")
	}
	state.Click(groupToolbarHit("expand-all"))
	for _, group := range state.hostGroups {
		if group.Expanded {
			t.Fatal("hidden expand action changed filtered group state")
		}
	}
	state.setHostFilter(false, "")
	for index := range state.hosts {
		state.hosts[index].Group = ""
	}
	state.hostDataChanged()
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, groupToolbarHit("collapse-all")); ok {
		t.Fatal("unnamed-only hosts offer group controls")
	}
}

func TestHostGroupToolbarSelectionKeepsFiltersAndAddsOnlyOneRow(t *testing.T) {
	for _, mode := range []hostViewMode{hostViewList, hostViewGrid} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.hostView = mode
			size := gfx.Size{Width: 960, Height: 600}
			paintAt(state, size)
			listTop := state.chrome.hostList.Y
			first, second := state.hosts[0].ID, state.hosts[1].ID
			state.Click(hitHostCheckList.At(int(first)))
			for _, count := range []int{1, 2} {
				if count == 2 {
					state.Click(hitHostCheckList.At(int(second)))
				}
				canvas, texts := paintAt(state, size)
				if _, ok := hitByID(canvas, hitHostFilterAll); ok {
					t.Fatal("checking hosts left the group filters visible")
				}
				if !contains(texts, state.hostSelectionText) {
					t.Fatal("selection count is absent")
				}
				if state.chrome.hostList.Y != listTop {
					t.Fatalf("selection toolbar moved the host list: got %v, want %v", state.chrome.hostList.Y, listTop)
				}
				for _, id := range []gfx.ID{hitExportHosts, hitEditHost, hitCopyHost, hitMoveHostGroup, hitDashboardAddHosts, hitDeleteHost} {
					hit, ok := hitByID(canvas, id)
					if !ok || hit.Bounds.Y < 0 || hit.Bounds.Y+hit.Bounds.Height > state.chrome.hostList.Y {
						t.Fatalf("batch action %s is missing or overlaps host list: %+v", tree.Text(id), hit)
					}
					if id == hitEditHost && hit.Disabled {
						t.Fatal("editing several checked hosts is offered by the session manager too")
					}
					if id == hitCopyHost && hit.Disabled != (count > 1) {
						t.Fatal("single-host action enablement regressed")
					}
				}
				if count == 1 {
					state.Click(hitHostCheckList.At(int(second)))
					paintAt(state, size)
					if state.chrome.hostList.Y != listTop {
						t.Fatal("another check moved the host list")
					}
					state.Click(hitHostCheckList.At(int(second)))
				}
			}
			state.Click(hitHostCheckList.At(int(first)))
			state.Click(hitHostCheckList.At(int(second)))
			canvas, _ := paintAt(state, size)
			if state.chrome.hostList.Y != listTop {
				t.Fatal("clearing checks did not restore the list viewport")
			}
			if _, ok := hitByID(canvas, hitDeleteHost); ok {
				t.Fatal("empty selection still shows batch actions")
			}
			if _, ok := hitByID(canvas, hitHostFilterAll); !ok {
				t.Fatal("clearing checks did not restore the group filters")
			}
		})
	}
}

// A protocol filter shows the groups as that view has them open, so the bulk
// controls must move those folds. The catalog's own expansion belongs to the
// unfiltered view; the filtered tree never reads it.
func TestHostGroupToolbarBulkControlsReachTheProtocolFilteredTree(t *testing.T) {
	for _, mode := range []hostViewMode{hostViewList, hostViewGrid} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			state := nestedHostGroupState(t)
			state.hostView = mode
			state.hostSearchType = connectionSSH
			state.syncVisible()
			opened := len(state.hostTreeRows)
			if opened <= 2 {
				t.Fatalf("the filtered tree has %d rows, want the groups open", opened)
			}
			state.Click(groupToolbarHit("collapse-all"))
			if got := len(state.hostTreeRows); got != 2 {
				t.Fatalf("collapse all left %d rows in the filtered tree, want two roots", got)
			}
			for _, group := range state.hostGroups {
				if !group.Expanded {
					t.Fatalf("the filter's fold was written to the catalog (%q)", group.Name)
				}
			}
			state.Click(groupToolbarHit("expand-all"))
			if got := len(state.hostTreeRows); got != opened {
				t.Fatalf("expand all left %d rows in the filtered tree, want %d", got, opened)
			}
		})
	}
}

// The hosts panel shows the catalog's expansion and has its own protocol filter,
// so its bulk controls must keep moving the catalog even while the page is
// filtered: the page's view folds are not the panel's tree.
func TestHostsPanelBulkControlsKeepTheCatalogWhenThePageIsFiltered(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostSearchType = connectionSSH
	state.syncVisible()
	state.setHostsPanelGroupsExpanded(false)
	for _, group := range state.hostGroups {
		if group.Expanded {
			t.Fatalf("the panel's collapse left %q open in the catalog", group.Name)
		}
	}
	if len(state.hostSearchGroups.folded) != 0 {
		t.Fatal("the panel's collapse folded the page's filtered view")
	}
}

// Collapse all folds every group a protocol filter lists, and the hosts filed
// under no folder are a group there like any other: the single disclosure folds
// it, so the bulk control must too, or the control never finishes its job.
func TestBulkCollapseUnderAProtocolFilterFoldsTheUnnamedGroup(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hosts[0].Group = ""
	state.hostDataChanged()
	state.hostSearchType = connectionSSH
	state.syncVisible()
	state.Click(groupToolbarHit("collapse-all"))
	if !state.hostSearchGroups.folded[""] {
		t.Fatal("the hosts filed under no folder stayed open")
	}
}

// A group the protocol filter leaves out has no row to fold, so once every
// listed group is folded collapse-all has nothing left to do and must say so.
func TestBulkCollapseUnderAProtocolFilterIgnoresGroupsTheFilterLeavesOut(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hosts[2].Protocol = protocolRDP
	state.hostDataChanged()
	state.hostSearchType = connectionSSH
	state.syncVisible()
	if _, collapse := state.hostGroupsExpansionActions(); !collapse {
		t.Fatal("collapse all is off while the filtered groups are open")
	}
	state.Click(groupToolbarHit("collapse-all"))
	if expand, collapse := state.hostGroupsExpansionActions(); collapse || !expand {
		t.Fatalf("after folding every listed group, expand=%v collapse=%v, want expand only", expand, collapse)
	}
}
