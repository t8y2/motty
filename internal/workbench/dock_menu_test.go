package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// The secondary press on a docked panel's header offers the three edges, and
// choosing one moves the panel there, on the terminal page as beside a section.
func TestASecondaryPressOnAPanelHeaderMovesThePanel(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	canvas, _ := paintAt(state, panelWide)
	handle, ok := hitByID(canvas, panelDockHandles[sidePanelAssistant])
	if !ok {
		t.Fatal("the assistant's header is not a place to move it by")
	}
	at := gfx.Point{X: handle.Bounds.X + 40, Y: handle.Bounds.Y + handle.Bounds.Height/2}
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: handle.ID, X: at.X, Y: at.Y, Viewport: panelWide})
	if !result.Handled || !state.panelDockMenu.open || state.panelDockMenu.panel != sidePanelAssistant {
		t.Fatalf("the secondary press did not open the menu: %+v %+v", result, state.panelDockMenu)
	}
	state.choosePanelDockMenu(hitPanelDockBottom)
	if state.panelEdge(sidePanelAssistant) != components.DockBottom {
		t.Fatal("choosing the bottom did not dock the panel there")
	}
	canvas, _ = paintAt(state, panelWide)
	panel := state.ai.panel.rect
	if panel.Bottom() < panelWide.Height-1 || panel.Width < panelWide.Width/2 {
		t.Fatalf("the panel is at %+v, not along the bottom", panel)
	}
}

// Dragging a header to an edge docks the panel there; letting go away from every
// edge leaves it where it was.
func TestDraggingAPanelHeaderToAnEdgeDocksIt(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	canvas, _ := paintAt(state, panelWide)
	handle, ok := hitByID(canvas, panelDockHandles[sidePanelAssistant])
	if !ok {
		t.Fatal("the assistant's header is not a place to move it by")
	}
	x, y := handle.Bounds.X+40, handle.Bounds.Y+handle.Bounds.Height/2
	pointer := func(kind gfx.PointerEventKind, px, py float32) gfx.EventResult {
		return state.Pointer(gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary, Target: handle.ID, X: px, Y: py, Viewport: panelWide, Captured: true})
	}
	pointer(gfx.PointerDown, x, y)
	pointer(gfx.PointerMove, panelWide.Width/2, panelWide.Height/2)
	pointer(gfx.PointerUp, panelWide.Width/2, panelWide.Height/2)
	if state.panelEdge(sidePanelAssistant) != components.DockRight {
		t.Fatal("a drop in the middle moved the panel")
	}
	pointer(gfx.PointerDown, x, y)
	pointer(gfx.PointerMove, 20, panelWide.Height/2)
	if !state.panelDockDrag.active || !state.panelDockDrag.over {
		t.Fatalf("the drag near the left edge is not over it: %+v", state.panelDockDrag)
	}
	pointer(gfx.PointerUp, 20, panelWide.Height/2)
	if state.panelEdge(sidePanelAssistant) != components.DockLeft {
		t.Fatal("a drop at the left edge did not dock the panel there")
	}
}

// The monitor's header is a place to move it by too.
func TestTheMonitorHeaderIsAPlaceToMoveItBy(t *testing.T) {
	state, _ := monitorFixture(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	handle, ok := hitByID(&canvas, panelDockHandles[sidePanelMonitor])
	if !ok {
		t.Fatal("the monitor's header is not a place to move it by")
	}
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: handle.ID, X: handle.Bounds.X + 20, Y: handle.Bounds.Y + 10, Viewport: size})
	if !result.Handled || !state.panelDockMenu.open || state.panelDockMenu.panel != sidePanelMonitor {
		t.Fatalf("no menu: %+v", state.panelDockMenu)
	}
}
