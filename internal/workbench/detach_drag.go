package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	moduleGhostMinWidth  = float32(168)
	moduleGhostMaxWidth  = float32(280)
	moduleGhostHeight    = float32(36)
	moduleGhostHeightSub = float32(46)
)

// foreignModuleDrag describes a detached module window's titlebar chip being
// dragged over a main workbench window to dock back into it.
type foreignModuleDrag struct {
	active  bool
	module  detachableModule
	title   string
	at      gfx.Point
	edge    components.DockEdge
	hasEdge bool
}

// detachedChipDrag tracks a pointer drag started on a detached window's
// titlebar module chip. Dragging over the owning main window previews where the
// module will re-dock (dock edge for side panels, top bar for tab modules) and
// releasing inside the main window docks it back seamlessly.
type detachedChipDrag struct {
	pressed        bool
	active         bool
	module         detachableModule
	start          gfx.Point
	screen         gfx.Point
	preview        DragPreview
	previewRefused bool
	target         *State
	edge           components.DockEdge
	hasEdge        bool
}

func (d *detachedChipDrag) closePreview() {
	if d.preview != nil {
		d.preview.Close()
		d.preview = nil
	}
}

func (d *detachedChipDrag) clearTarget() {
	if d.target != nil {
		d.target.clearForeignModuleDrag()
		d.target = nil
	}
	d.hasEdge = false
}

func (d *detachedChipDrag) cancel() {
	d.pressed, d.active = false, false
	d.closePreview()
	d.clearTarget()
}

// handlePointer runs the chip drag state machine for a detached window.
// When the chip is released over a main workbench window, dock is invoked with
// that target window and the chosen dock edge (nil for top-bar modules).
func (d *detachedChipDrag) handlePointer(owner *State, event gfx.PointerEvent, chipID gfx.ID, module detachableModule, title, subtitle string, dock func(target *State, edge *components.DockEdge)) (gfx.EventResult, bool) {
	switch event.Kind {
	case gfx.PointerDown:
		d.cancel()
		if (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) && event.Target == chipID {
			d.pressed = true
			d.module = module
			d.start = gfx.Point{X: event.X, Y: event.Y}
			d.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
			return gfx.EventResult{Handled: true}, true
		}
		return gfx.EventResult{}, false
	case gfx.PointerMove:
		if !d.pressed {
			return gfx.EventResult{}, false
		}
		if !d.active {
			dx, dy := event.X-d.start.X, event.Y-d.start.Y
			if dx*dx+dy*dy < tabDragThreshold*tabDragThreshold {
				return gfx.EventResult{Handled: true}, true
			}
			d.active = true
		}
		d.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
		d.updateTarget(owner, title, subtitle, d.screen)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerUp:
		if !d.pressed {
			return gfx.EventResult{}, false
		}
		wasActive := d.active
		d.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
		if wasActive {
			d.updateTarget(owner, title, subtitle, d.screen)
		}
		target := d.target
		edge := d.edge
		hasEdge := d.hasEdge
		d.cancel()
		if !wasActive {
			return gfx.EventResult{Handled: true}, true
		}
		if target != nil && dock != nil {
			var chosenEdge *components.DockEdge
			if hasEdge {
				e := edge
				chosenEdge = &e
			}
			dock(target, chosenEdge)
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (d *detachedChipDrag) updateTarget(owner *State, title, subtitle string, screen gfx.Point) {
	target := findDockTargetWindow(owner, screen)
	if target != d.target {
		d.clearTarget()
		d.target = target
	}
	d.hasEdge = false
	if target != nil {
		if frame, ok := target.frame(); ok {
			local := gfx.Point{X: screen.X - frame.X, Y: screen.Y - frame.Y}
			edge, hasEdge := target.foreignModuleDropAt(d.module, local)
			d.edge, d.hasEdge = edge, hasEdge
			target.showForeignModuleDrag(foreignModuleDrag{
				active:  true,
				module:  d.module,
				title:   title,
				at:      local,
				edge:    edge,
				hasEdge: hasEdge,
			})
		}
	}
	hint := subtitle
	if target != nil && owner != nil {
		hint = owner.messages.ModuleWindows.DragBackHint
	}
	d.followPreview(owner, title, hint, screen)
}

func (d *detachedChipDrag) followPreview(owner *State, title, hint string, screen gfx.Point) {
	if owner == nil || owner.options.OpenDragPreview == nil || d.previewRefused {
		return
	}
	width := float32(220)
	height := moduleGhostHeight
	if hint != "" {
		height = moduleGhostHeightSub
	}
	origin := gfx.Point{X: screen.X - width/2, Y: screen.Y - height/2}
	if d.preview != nil {
		d.preview.MoveTo(origin)
		return
	}
	mod := d.module
	handle, err := owner.options.OpenDragPreview(gfx.Size{Width: width, Height: height}, origin, func(canvas *gfx.Canvas, size gfx.Size) {
		owner.drawModuleDragGhost(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, mod.icon(), title, hint)
	})
	if err != nil || handle == nil {
		d.previewRefused = true
		return
	}
	d.preview = handle
}

// findDockTargetWindow reports owner when screen lies over that visible main
// workbench window. Each detached module belongs to its owning State's live
// sessions and workspace deck, so only owner is highlighted as a drop target.
func findDockTargetWindow(owner *State, screen gfx.Point) *State {
	if owner == nil || owner.closed || owner.terminalOnly || owner.frame == nil {
		return nil
	}
	if owner.windowVisible != nil && !owner.windowVisible() {
		return nil
	}
	if frame, ok := owner.frame(); ok && pointInRect(screen.X, screen.Y, frame) {
		return owner
	}
	return nil
}

// foreignModuleDropAt computes the dock edge for a dragged side panel inside
// this main window; tab-hosted modules return hasEdge=false (top bar target).
func (state *State) foreignModuleDropAt(module detachableModule, at gfx.Point) (components.DockEdge, bool) {
	panel, isPanel := module.sidePanel()
	if !isPanel {
		return 0, false
	}
	area := state.panelDockArea(panel)
	if edge, ok := components.DockDropAt(area, at, panelDockZone(area)); ok {
		return edge, true
	}
	// Dropping anywhere else in the main window docks at the panel's remembered edge.
	return state.panelEdge(panel), true
}

func (state *State) showForeignModuleDrag(drag foreignModuleDrag) {
	state.moduleWindows.foreign = drag
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) clearForeignModuleDrag() {
	if !state.moduleWindows.foreign.active {
		return
	}
	state.moduleWindows.foreign = foreignModuleDrag{}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// followModuleDragPreview shows a screen-space ghost window while a main-window
// panel header or pinned module tab is dragged outside the main window.
func (state *State) followModuleDragPreview(icon uint8, title, hint string, screen gfx.Point) {
	if state.options.OpenDragPreview == nil || state.moduleWindows.dragPreviewRefused {
		return
	}
	width := float32(220)
	height := moduleGhostHeight
	if hint != "" {
		height = moduleGhostHeightSub
	}
	origin := gfx.Point{X: screen.X - width/2, Y: screen.Y - height/2}
	if state.moduleWindows.dragPreview != nil {
		state.moduleWindows.dragPreview.MoveTo(origin)
		return
	}
	handle, err := state.options.OpenDragPreview(gfx.Size{Width: width, Height: height}, origin, func(canvas *gfx.Canvas, size gfx.Size) {
		state.drawModuleDragGhost(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, icon, title, hint)
	})
	if err != nil || handle == nil {
		state.moduleWindows.dragPreviewRefused = true
		return
	}
	state.moduleWindows.dragPreview = handle
}

func (state *State) closeModuleDragPreview() {
	if state.moduleWindows.dragPreview != nil {
		state.moduleWindows.dragPreview.Close()
		state.moduleWindows.dragPreview = nil
	}
}

// drawModuleDragGhost paints the floating drag card for a detached/detaching
// module: rounded surface with accent outline, module icon, title, and an
// optional muted action hint below it.
func (state *State) drawModuleDragGhost(canvas *gfx.Canvas, bounds gfx.Rect, icon uint8, title, hint string) {
	pal := state.pal
	paintRoundedBorder(canvas, bounds, radius.item, 1.5, pal.accent, pal.workspace)
	iconSize := float32(15)
	iconRect := gfx.Rect{X: bounds.X + 10, Y: bounds.Y + (bounds.Height-iconSize)/2, Width: iconSize, Height: iconSize}
	canvas.DrawIcon(lucideIcons[icon], iconRect, pal.accent)
	textX := iconRect.X + iconRect.Width + 8
	textW := max(bounds.Right()-10-textX, 0)
	if hint == "" {
		textRect := gfx.Rect{X: textX, Y: bounds.Y, Width: textW, Height: bounds.Height}
		canvas.Label(canvas.FitLine(title, metrics.FontSizeS, gfx.WeightMedium, textW), textRect,
			gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.text})
		return
	}
	titleRect := gfx.Rect{X: textX, Y: bounds.Y + 5, Width: textW, Height: 18}
	hintRect := gfx.Rect{X: textX, Y: bounds.Y + 23, Width: textW, Height: 16}
	canvas.Label(canvas.FitLine(title, metrics.FontSizeS, gfx.WeightMedium, textW), titleRect,
		gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.text})
	hintSize := max(metrics.FontSizeS-2, 10)
	canvas.Label(canvas.FitLine(hint, hintSize, gfx.WeightRegular, textW), hintRect,
		gfx.TextStyle{Size: hintSize, Weight: gfx.WeightRegular, Color: pal.muted})
}

// declareForeignModuleDragOverlay paints drop-zone feedback on the main window
// while a detached module window's chip is being dragged over it.
func (state *State) declareForeignModuleDragOverlay() {
	if !state.moduleWindows.foreign.active {
		return
	}
	if state.moduleWindows.foreignDraw == nil {
		state.moduleWindows.foreignDraw = state.drawForeignModuleDrag
	}
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerDrag, Bounds: state.windowRect()}).Children(func() {
		ui.Slot().Absolute().Inset(0).Draw(state.moduleWindows.foreignDraw)
	})
}

func (state *State) drawForeignModuleDrag(d *ui.DrawContext) {
	drag := &state.moduleWindows.foreign
	if !drag.active {
		return
	}
	canvas := d.Canvas
	if panel, isPanel := drag.module.sidePanel(); isPanel {
		area := state.panelDockArea(panel)
		zone := panelDockZone(area)
		for _, edge := range [...]components.DockEdge{components.DockLeft, components.DockRight, components.DockBottom} {
			if drag.hasEdge && edge == drag.edge {
				continue
			}
			candidate := components.DockPreview(area, edge, zone)
			canvas.Rounded(candidate.Inset(gfx.All(2)), cornerPx(6), withAlpha(state.pal.accent, 0.06))
		}
		if drag.hasEdge {
			extent := state.panelExtent(panel, state.viewport)
			if drag.edge == components.DockBottom {
				extent = state.panelBottomHeight(panel, area.Height)
			} else if extent <= 0 {
				if panel == sidePanelProcesses || panel == sidePanelContainers {
					extent = state.remotePanelPreferredWidth(panel, area.Width)
				} else {
					extent = dockBottomDefault
				}
			}
			preview := components.DockPreview(area, drag.edge, extent)
			canvas.Rounded(preview.Inset(gfx.All(2)), cornerPx(6), withAlpha(state.pal.accent, 0.14))
			paintRoundedBorder(canvas, preview.Inset(gfx.All(2)), cornerPx(6), 2, state.pal.accent, gfx.Color{})
		}
		return
	}
	// Tab-hosted modules highlight the top window bar drop strip.
	bar := gfx.Rect{X: 4, Y: 2, Width: max(state.viewport.Width-8, 0), Height: max(windowBarHeight-4, 24)}
	canvas.Rounded(bar, cornerPx(6), withAlpha(state.pal.accent, 0.14))
	paintRoundedBorder(canvas, bar, cornerPx(6), 2, state.pal.accent, gfx.Color{})
}
