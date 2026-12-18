package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func TestPanelStackDragSplitsColumnTopBottom(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelNotes, components.DockRight)

	plan := state.workspaceDockPlan(ws, state.viewport)
	if !plan.docked(sidePanelMonitor) || !plan.docked(sidePanelNotes) {
		t.Fatalf("monitor docked=%v notes docked=%v, want both", plan.docked(sidePanelMonitor), plan.docked(sidePanelNotes))
	}
	monitor := plan.rect(sidePanelMonitor)
	center := gfx.Point{X: monitor.X + monitor.Width/2, Y: monitor.Y + monitor.Height/2}

	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelNotes], X: monitor.X + monitor.Width/2, Y: monitor.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: center.X, Y: center.Y,
	})
	if !state.panelDockDrag.stackOver || state.panelDockDrag.stackPanel != sidePanelMonitor {
		t.Fatalf("stack preview = over %v target %v, want monitor", state.panelDockDrag.stackOver, state.panelDockDrag.stackPanel)
	}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: center.X, Y: center.Y,
	})

	partner, ok := state.panelStackPartner(sidePanelNotes)
	if !ok || partner != sidePanelMonitor {
		t.Fatalf("notes partner = %v ok=%v, want monitor", partner, ok)
	}
	if got := state.panelEdge(sidePanelNotes); got != components.DockLeft {
		t.Fatalf("notes edge = %v, want left", got)
	}
	plan = state.workspaceDockPlan(ws, state.viewport)
	top, bottom := plan.rect(sidePanelMonitor), plan.rect(sidePanelNotes)
	if top.X != bottom.X || top.Width != bottom.Width {
		t.Fatalf("stacked column rects differ: top=%+v bottom=%+v", top, bottom)
	}
	if top.Bottom() >= bottom.Y || plan.stackAt[sidePanelNotes].Height <= 0 {
		t.Fatalf("stacked halves do not split the column: top=%+v bottom=%+v gap=%+v", top, bottom, plan.stackAt[sidePanelNotes])
	}

	saved := state.savedPanelDocks()
	if saved.Notes.Stack != "monitor" || saved.Monitor.Stack != "notes" {
		t.Fatalf("saved stacks = notes %q monitor %q", saved.Notes.Stack, saved.Monitor.Stack)
	}
}

func TestPanelStackDividerResizesShares(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelStack(sidePanelNotes, sidePanelMonitor, false)

	plan := state.workspaceDockPlan(ws, state.viewport)
	gap := plan.stackAt[sidePanelNotes]
	if gap.Height <= 0 {
		t.Fatalf("stack gap = %+v, want a horizontal divider", gap)
	}
	before := plan.rect(sidePanelMonitor).Height
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: hitDockStackDivider.At(int(sidePanelNotes)), X: gap.X + gap.Width/2, Y: gap.Y + gap.Height/2, Viewport: state.viewport,
	})
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: gap.X + gap.Width/2, Y: gap.Y + 100, Viewport: state.viewport,
	})
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: gap.X + gap.Width/2, Y: gap.Y + 100, Viewport: state.viewport,
	})
	plan = state.workspaceDockPlan(ws, state.viewport)
	after := plan.rect(sidePanelMonitor).Height
	if after <= before {
		t.Fatalf("top panel height = %v after dragging divider down, want > %v", after, before)
	}
	if partner, ok := state.panelStackPartner(sidePanelNotes); !ok || partner != sidePanelMonitor {
		t.Fatalf("stack broke after resizing: partner=%v ok=%v", partner, ok)
	}
}
