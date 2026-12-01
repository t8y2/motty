//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostsPanelHeaderCreatesARootGroup(t *testing.T) {
	state := manyHostsState(t, 40)
	openEmptyTab(state)
	state.Click(hitHostsPanel)
	state.hostsPanel.width = hostsPanelMinWidth
	size := gfx.Size{Width: 1000, Height: 600}
	view := gridPageWindow(t, state, size)

	button, ok := hitByLabelSnapshot(view.Snapshot().Hits, state.messages.NewGroup)
	if !ok {
		t.Fatal("the session manager has no New Group button")
	}
	panel := state.windowDockPlan(size).at[sidePanelHosts].Panel
	if button.Bounds.X < panel.X || button.Bounds.Right() > panel.Right() ||
		button.Bounds.Y < panel.Y || button.Bounds.Bottom() > panel.Y+hostsPanelHeader {
		t.Fatalf("New Group button %v is outside the panel header at %v", button.Bounds, panel)
	}
	if err := view.ClickLabel(state.messages.NewGroup); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalMoveHostGroup || state.groupActions.op != hostGroupCreateRoot {
		t.Fatal("New Group did not open the root group editor")
	}
	if err := view.Type("ops"); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(state.messages.HostGroupActions.Create); err != nil {
		t.Fatal(err)
	}
	if restarted := newTestState(t, state.options); restarted.hostGroupIndex("ops") < 0 {
		t.Fatal("the new root group was not saved")
	}
}
