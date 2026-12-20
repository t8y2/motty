package workbench

import (
	"github.com/vivaui/viva/gfx"
	"testing"
)

func proxySelectionState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, freshOptions(t))
	state.hosts = append(state.hosts,
		Host{ID: 101, Label: "jump-a", Protocol: protocolSSH, Address: "jump-a", Port: 22},
		Host{ID: 102, Label: "first", Protocol: protocolSSH, Address: "first", Port: 22},
		Host{ID: 103, Label: "second", Protocol: protocolSSH, Address: "second", Port: 22},
		Host{ID: 104, Label: "jump-b", Protocol: protocolSSH, Address: "jump-b", Port: 22},
		Host{ID: 105, Label: "third", Protocol: protocolSSH, Address: "third", Port: 22},
		Host{ID: 106, Label: "fourth", Protocol: protocolSSH, Address: "fourth", Port: 22})
	// Interleave hubs so deleting a selected row cannot simply select the next
	// global record: it may belong to a different, hidden hub.
	state.proxies = []proxyRecord{
		{ID: 1, JumpID: 101, TargetID: 102, Stopped: true},
		{ID: 2, JumpID: 104, TargetID: 103, Stopped: true},
		{ID: 3, JumpID: 101, TargetID: 105, Stopped: true},
	}
	state.nextProxyID = 4
	state.refreshProxies()
	state.setActiveSection(sectionProxies)
	return state
}

func checkProxySelectionPaint(t *testing.T, state *State, wantID uint32, wantRow int) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if state.selectedProxyID != wantID || state.proxyList.Selected() != wantRow {
		t.Fatalf("selection = route %d / row %d, want route %d / row %d", state.selectedProxyID, state.proxyList.Selected(), wantID, wantRow)
	}
	// Inspect the actual row surface, so a correct model with stale paint fails.
	for row := range state.visibleProxyCount() {
		bounds, ok := canvas.HitBounds(hitProxyRowList.At(row))
		if !ok {
			t.Fatalf("row %d missing", row)
		}
		selected := false
		for _, rect := range canvas.Rectangles() {
			if rect.Bounds == bounds && rect.Color == state.Theme().Muted {
				selected = true
			}
		}
		if selected != (row == wantRow) {
			t.Fatalf("row %d selected background = %v, selected row = %d", row, selected, wantRow)
		}
	}
}

func TestProxyListSelectionFollowsAddedRouteOnFirstPaint(t *testing.T) {
	state := proxySelectionState(t)
	state.selectProxy(1)
	checkProxySelectionPaint(t, state, 1, 0)
	state.proxyEditor = proxyEditor{jumpID: 101, targetID: 106}
	state.submitProxyDialog()
	if state.modal != modalNone || state.proxyDialogError != "" {
		t.Fatalf("add failed: %s", state.proxyDialogError)
	}
	checkProxySelectionPaint(t, state, 4, 3)
}

func TestProxyListSelectionFollowsHubAndDeletion(t *testing.T) {
	state := proxySelectionState(t)
	state.selectProxy(3)
	checkProxySelectionPaint(t, state, 3, 2)
	state.clickProxies(hitProxyHubTabList.At(1))
	checkProxySelectionPaint(t, state, 1, 0)
	state.clickProxies(hitProxyHubTabList.At(2))
	checkProxySelectionPaint(t, state, 2, 0)
	state.clickProxies(hitProxyHubTabList.At(0))
	checkProxySelectionPaint(t, state, 1, 0)
	state.selectProxy(3)
	checkProxySelectionPaint(t, state, 3, 2)
	state.removeProxyByID(1)
	checkProxySelectionPaint(t, state, 3, 1)
	state.removeProxyByID(3)
	checkProxySelectionPaint(t, state, 2, 0)
	state.removeProxyByID(2)
	checkProxySelectionPaint(t, state, 0, -1)
}

func TestProxyListDeletingSelectedRouteStaysInVisibleHub(t *testing.T) {
	state := proxySelectionState(t)
	state.clickProxies(hitProxyHubTabList.At(1))
	checkProxySelectionPaint(t, state, 1, 0)
	state.removeProxyByID(1)
	checkProxySelectionPaint(t, state, 3, 0)
	state.removeProxyByID(3)
	if state.selectedBastionJumpID != 0 {
		t.Fatal("hub with no routes did not return to all routes")
	}
	checkProxySelectionPaint(t, state, 2, 0)
}

func TestProxyListSelectionTracksKeyboardAndPointer(t *testing.T) {
	state := proxySelectionState(t)
	state.selectProxy(1)
	checkProxySelectionPaint(t, state, 1, 0)
	result, ok := state.proxyListKey(gfx.KeyEvent{Target: hitProxyRowList.At(0), Key: gfx.KeyDown})
	if !ok || !result.Handled || result.Focus != hitProxyRowList.At(1) {
		t.Fatal("Down did not move focus to the next route")
	}
	checkProxySelectionPaint(t, state, 2, 1)
	state.clickProxies(hitProxyRowList.At(2))
	checkProxySelectionPaint(t, state, 3, 2)
	state.clickProxies(hitProxyRowCheckList.At(1))
	checkProxySelectionPaint(t, state, 3, 2)
	if !state.proxyChecked[1] {
		t.Fatal("batch checkbox did not keep its independent state")
	}
}
