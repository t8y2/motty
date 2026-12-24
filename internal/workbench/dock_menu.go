package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// A panel is moved by dragging its header to the edge it should stand on, or by
// the secondary press on its header, which offers the three edges. Both end in
// setPanelEdge, and neither adds a button to a header.

var panelDockHits = tree.Feature("panel-dock")

var (
	hitPanelDockDismiss = tree.ID(panelDockHits, "dismiss")
	hitPanelDockLeft    = tree.ID(panelDockHits, "left")
	hitPanelDockRight   = tree.ID(panelDockHits, "right")
	hitPanelDockBottom  = tree.ID(panelDockHits, "bottom")
	hitPanelDockPopOut  = tree.ID(panelDockHits, "pop-out")
)

// panelDockHandles are the identities of the panel headers.
var panelDockHandles = [sidePanelCount]gfx.ID{
	sidePanelHosts:      tree.ID(panelDockHits, "handle-hosts"),
	sidePanelFiles:      tree.ID(panelDockHits, "handle-files"),
	sidePanelMonitor:    tree.ID(panelDockHits, "handle-monitor"),
	sidePanelNotes:      tree.ID(panelDockHits, "handle-notes"),
	sidePanelAssistant:  tree.ID(panelDockHits, "handle-assistant"),
	sidePanelMux:        tree.ID(panelDockHits, "handle-mux"),
	sidePanelDrawer:     tree.ID(panelDockHits, "handle-drawer"),
	sidePanelHistory:    tree.ID(panelDockHits, "handle-history"),
	sidePanelProcesses:  tree.ID(panelDockHits, "handle-processes"),
	sidePanelContainers: tree.ID(panelDockHits, "handle-containers"),
}

// panelDockMenu is the menu a secondary press on a panel header opens.
type panelDockMenu struct {
	open  bool
	panel sidePanel
	at    gfx.Point
}

// panelDockDrag is a header being dragged toward an edge or out of the window.
type panelDockDrag struct {
	pressed, active, cancelled bool
	panel                      sidePanel
	start, at                  gfx.Point
	// edge is the edge the pointer is within reach of, and over whether it is.
	edge components.DockEdge
	over bool
	// outside reports that a detachable panel header has left the main window.
	outside bool
	screen  gfx.Point
	// stackPanel, stackAbove and stackOver describe a drop that would split the
	// target panel's column top/bottom with the dragged panel.
	stackPanel sidePanel
	stackAbove bool
	stackOver  bool
}

// panelOfDockHandle is the panel whose header the target is.
func panelOfDockHandle(target gfx.ID) (sidePanel, bool) {
	if target.IsZero() {
		return 0, false
	}
	for panel, id := range panelDockHandles {
		if id == target {
			return sidePanel(panel), true
		}
	}
	return 0, false
}

// declareDockHandle declares the header of a docked panel, the height of its
// title row at the top of its area, as the place the panel is moved by. It is
// declared before the panel itself, whose controls come after it and take the
// presses that fall on them.
func (state *State) declareDockHandle(panel sidePanel, area gfx.Rect, height float32) {
	if area.Width <= 0 || height <= 0 {
		return
	}
	ui.Slot().Absolute().Left(area.X).Top(area.Y).Size(area.Width, height).
		HitWith(panelDockHandles[panel], "", gfx.HitOptions{SkipFocus: true, SkipTab: true})
}

// panelDockArea is the room a panel can be docked in: what the toolbar docks
// leave.
func (state *State) panelDockArea(panel sidePanel) gfx.Rect {
	return state.toolbarDockFrame(state.viewport, panel != sidePanelAssistant || state.terminalPage())
}

// panelDockZone is how near an edge the pointer must be for a dragged header to
// dock there.
func panelDockZone(area gfx.Rect) float32 {
	return min(max(min(area.Width, area.Height)*0.2, 96), 200)
}

// dockHandlePointer moves a panel by its header: a primary press starts a drag
// that docks the panel to the edge it ends beside, and a secondary press offers
// the edges in a menu.
func (state *State) dockHandlePointer(event gfx.PointerEvent) gfx.EventResult {
	drag := &state.panelDockDrag
	if state.modal != modalNone {
		*drag = panelDockDrag{}
		return gfx.EventResult{}
	}
	at := gfx.Point{X: event.X, Y: event.Y}
	switch event.Kind {
	case gfx.PointerDown:
		*drag = panelDockDrag{}
		panel, ok := panelOfDockHandle(event.Target)
		if !ok {
			return gfx.EventResult{}
		}
		switch event.Button {
		case gfx.PointerButtonSecondary:
			state.panelDockMenu = panelDockMenu{open: true, panel: panel, at: at}
			return gfx.EventResult{Handled: true, Repaint: true}
		case gfx.PointerButtonPrimary:
			*drag = panelDockDrag{pressed: true, panel: panel, start: at, at: at}
		}
	case gfx.PointerMove:
		if !drag.pressed || drag.cancelled {
			return gfx.EventResult{}
		}
		drag.at = at
		dx, dy := at.X-drag.start.X, at.Y-drag.start.Y
		if !drag.active && dx*dx+dy*dy < tabDragThreshold*tabDragThreshold {
			return gfx.EventResult{}
		}
		drag.active = true
		mod, detachable := sidePanelDetachable(drag.panel)
		detachable = detachable && state.options.OpenContentWindow != nil && !state.terminalOnly
		outside := event.X < 0 || event.Y < 0 || event.X >= state.viewport.Width || event.Y >= state.viewport.Height
		if detachable && outside {
			drag.outside, drag.over, drag.stackOver = true, false, false
			drag.stackPanel, drag.stackAbove = 0, false
			drag.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
			state.followModuleDragPreview(mod.icon(), state.moduleLabel(mod), state.messages.ModuleWindows.DragOutHint, drag.screen)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		drag.outside = false
		state.closeModuleDragPreview()
		drag.edge, drag.over, drag.stackPanel, drag.stackAbove, drag.stackOver = state.panelDockDropTarget(drag.panel, at)
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.PointerExit:
		if drag.pressed {
			if _, detachable := sidePanelDetachable(drag.panel); detachable && state.options.OpenContentWindow != nil && !state.terminalOnly {
				drag.over, drag.stackOver = false, false
				drag.stackPanel, drag.stackAbove = 0, false
				return gfx.EventResult{}
			}
			state.closeModuleDragPreview()
			*drag = panelDockDrag{cancelled: true}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerUp:
		finished := *drag
		*drag = panelDockDrag{}
		state.closeModuleDragPreview()
		if !finished.active || finished.cancelled {
			return gfx.EventResult{}
		}
		_, detachable := sidePanelDetachable(finished.panel)
		detachable = detachable && state.options.OpenContentWindow != nil && !state.terminalOnly
		outside := event.X < 0 || event.Y < 0 || event.X >= state.viewport.Width || event.Y >= state.viewport.Height
		if detachable && outside {
			drop := gfx.Point{X: event.ScreenX, Y: event.ScreenY}
			if drop.X == 0 && drop.Y == 0 {
				drop = finished.screen
			}
			state.detachSidePanelAt(finished.panel, &drop)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		edge, over, stackPanel, stackAbove, stackOver := state.panelDockDropTarget(finished.panel, at)
		if stackOver {
			state.setPanelStack(finished.panel, stackPanel, stackAbove)
		} else if over {
			state.setPanelEdge(finished.panel, edge)
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// panelStackPreviewPlan lays out the panels as they will be after dropping
// panel onto target, without changing the live dock state, so the drag preview
// reflects breaking an existing stack and the target's anchored column.
func (state *State) panelStackPreviewPlan(panel, target sidePanel, above bool) (plan dockPlan) {
	saved := state.panelDocks
	defer func() { state.panelDocks = saved }()
	clearPanelStackIn(&state.panelDocks, panel)
	clearPanelStackIn(&state.panelDocks, target)
	edge := state.panelEdge(target)
	pd, td := &state.panelDocks[panel], &state.panelDocks[target]
	pd.edge, pd.set = edge, true
	td.edge, td.set = edge, true
	pd.partner, pd.top, pd.share, pd.anchor = uint8(target)+1, above, 0.5, false
	td.partner, td.top, td.share, td.anchor = uint8(panel)+1, !above, 0.5, true
	plan, _ = state.panelPlan(panel, state.viewport)
	return plan
}

// panelDockDropTarget resolves where a header drop at at lands: an edge dock
// wins at the bottom zone and the outer grip, otherwise a panel under the
// pointer becomes a stack target. It is shared by the drag preview and release
// so both use the pointer's final position.
func (state *State) panelDockDropTarget(panel sidePanel, at gfx.Point) (edge components.DockEdge, over bool, stackPanel sidePanel, stackAbove, stackOver bool) {
	area := state.panelDockArea(panel)
	edge, over = components.DockDropAt(area, at, panelDockZone(area))
	if (over && edge == components.DockBottom) || panelStackOuterGrip(area, at) {
		return edge, over, 0, false, false
	}
	if target, above, ok := state.panelStackDropAt(panel, at); ok {
		return edge, false, target, above, true
	}
	return edge, over, 0, false, false
}

// cancelPanelDockDrag lets go of a header drag, as Escape does.
func (state *State) cancelPanelDockDrag() bool {
	drag := &state.panelDockDrag
	if !drag.pressed {
		return false
	}
	state.closeModuleDragPreview()
	*drag = panelDockDrag{cancelled: true}
	return true
}

// declarePanelDockDragOverlay declares the drag's feedback on the drag layer, over
// the page and below every menu and dialog: the area the panel would take at the
// edge the pointer is beside.
func (state *State) declarePanelDockDragOverlay() {
	if !state.panelDockDrag.active {
		return
	}
	if state.panelDockDraw == nil {
		state.panelDockDraw = state.drawPanelDockDrag
	}
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerDrag, Bounds: state.windowRect()}).Children(func() {
		ui.Slot().Absolute().Inset(0).Draw(state.panelDockDraw)
	})
}

// drawPanelDockDrag paints the drag: the three edges the panel can dock to, the
// one the pointer is beside brighter and outlined with the area the panel would
// take, and the panel's tool under the pointer, as the toolbar's drag shows.
func (state *State) drawPanelDockDrag(d *ui.DrawContext) {
	drag := &state.panelDockDrag
	if !drag.active {
		return
	}
	if drag.outside {
		state.drawTabDragEdge(d)
		return
	}
	canvas, area := d.Canvas, state.panelDockArea(drag.panel)
	zone := panelDockZone(area)
	if drag.stackOver {
		plan := state.panelStackPreviewPlan(drag.panel, drag.stackPanel, drag.stackAbove)
		column := state.panelStackColumnRect(plan, drag.stackPanel)
		if column.Width > 0 && column.Height > 0 {
			gap := dockGap
			usable := max(column.Height-gap, 0)
			topHeight := usable / 2
			top := gfx.Rect{X: column.X, Y: column.Y, Width: column.Width, Height: topHeight}
			bottom := gfx.Rect{X: column.X, Y: column.Y + topHeight + gap, Width: column.Width, Height: max(usable-topHeight, 0)}
			canvas.Rounded(column.Inset(gfx.All(2)), cornerPx(6), withAlpha(state.pal.accent, 0.06))
			preview := bottom
			if drag.stackAbove {
				preview = top
			}
			canvas.Rounded(preview.Inset(gfx.All(2)), cornerPx(6), withAlpha(state.pal.accent, 0.12))
			canvas.RoundedBorder(preview.Inset(gfx.All(2)), cornerPx(6), 2, state.pal.accent, gfx.Color{})
		}
	} else {
		for _, edge := range [...]components.DockEdge{components.DockLeft, components.DockRight, components.DockBottom} {
			if drag.over && edge == drag.edge {
				continue
			}
			candidate := components.DockPreview(area, edge, zone)
			canvas.Rounded(candidate.Inset(gfx.All(2)), cornerPx(6), withAlpha(state.pal.accent, 0.06))
		}
		if drag.over {
			extent := state.panelExtent(drag.panel, state.viewport)
			if drag.edge == components.DockBottom {
				extent = state.panelBottomHeight(drag.panel, area.Height)
			} else if extent <= 0 {
				extent = dockBottomDefault
			}
			preview := components.DockPreview(area, drag.edge, extent)
			canvas.Rounded(preview.Inset(gfx.All(2)), cornerPx(6), withAlpha(state.pal.accent, 0.12))
			canvas.RoundedBorder(preview.Inset(gfx.All(2)), cornerPx(6), 2, state.pal.accent, gfx.Color{})
		}
	}
	group, key := drag.panel.tool()
	if spec, ok := toolbarSpecFor(group, key); ok {
		box := gfx.Rect{X: drag.at.X + 12, Y: drag.at.Y + 12, Width: 36, Height: 36}
		box.X = min(box.X, state.viewport.Width-box.Width-4)
		box.Y = min(box.Y, state.viewport.Height-box.Height-4)
		canvas.RoundedBorder(box, cornerPx(7), 1, state.pal.accent, state.pal.workspace)
		canvas.DrawIcon(lucideIcons[spec.icon], box.Inset(gfx.All(9)), state.pal.text)
	}
}

// declarePanelDockMenu declares the menu a header's secondary press opened.
func (state *State) declarePanelDockMenu() {
	menu := &state.panelDockMenu
	if !menu.open {
		return
	}
	if state.modal != modalNone {
		menu.open = false
		return
	}
	m := state.messages.Tools
	edge := state.panelEdge(menu.panel)
	var rows menuRows
	for _, entry := range [...]struct {
		id    gfx.ID
		label string
		edge  components.DockEdge
	}{
		{hitPanelDockLeft, m.PanelMoveLeft, components.DockLeft},
		{hitPanelDockRight, m.PanelMoveRight, components.DockRight},
		{hitPanelDockBottom, m.PanelMoveBottom, components.DockBottom},
	} {
		rows.add(components.ContextMenuItem{ID: entry.id, Label: entry.label, Kind: components.ContextMenuRadio, Checked: edge == entry.edge})
	}
	if _, detachable := sidePanelDetachable(menu.panel); detachable && state.options.OpenContentWindow != nil && !state.terminalOnly {
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitPanelDockPopOut, Label: state.messages.ModuleWindows.PopOut})
	}
	state.declareRowsMenu(&menu.open, menu.at, hitPanelDockDismiss, &rows, state.choosePanelDockMenu)
}

// choosePanelDockMenu runs a choice of the menu, which closed with it.
func (state *State) choosePanelDockMenu(id gfx.ID) {
	panel := state.panelDockMenu.panel
	switch id {
	case hitPanelDockLeft:
		state.setPanelEdge(panel, components.DockLeft)
	case hitPanelDockRight:
		state.setPanelEdge(panel, components.DockRight)
	case hitPanelDockBottom:
		state.setPanelEdge(panel, components.DockBottom)
	case hitPanelDockPopOut:
		state.detachSidePanelAt(panel, nil)
	}
}
