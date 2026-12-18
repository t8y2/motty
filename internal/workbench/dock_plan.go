package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	layoutcore "motty/internal/workspace"
)

// The panels beside the content stand on the edge the user put them on, and
// that edge is the panel's own: the tool that opens a panel does not decide where
// it opens (ADR 0036). Viva's Dock divides the room between them; every panel
// reads its area from the plan, so nothing here is written once for the left and
// again for the right.

const (
	dockGap = float32(1) // the divider line between a panel and what is toward the content

	// A panel at the bottom takes this height until the user drags it, and no
	// less than the minimum; each panel in the bottom band needs the span to
	// stay usable.
	dockBottomDefault = float32(260)
	dockBottomMin     = float32(140)
	aiBottomDefault   = float32(340)
	dockBottomSpan    = float32(320)
	dockBottomShare   = float32(0.6) // of the room, at most
)

// panelDock is where one panel stands.
type panelDock struct {
	// edge is the edge the panel is docked to; it counts only once set, and until
	// then the panel stands where it stood by default (leftByDefault).
	edge components.DockEdge
	set  bool
	// height is the panel's height at the bottom, zero for the default.
	height float32
}

// panelEdge is the edge the panel is docked to.
func (state *State) panelEdge(panel sidePanel) components.DockEdge {
	if dock := state.panelDocks[panel]; dock.set {
		return dock.edge
	}
	if panel.leftByDefault() {
		return components.DockLeft
	}
	return components.DockRight
}

// panelOnLeft reports whether the panel is docked at the left.
func (state *State) panelOnLeft(panel sidePanel) bool {
	return state.panelEdge(panel) == components.DockLeft
}

// dockPlan is where Dock put the panels of one level.
type dockPlan struct {
	content gfx.Rect
	at      [sidePanelCount]components.DockPlacement
}

// docked reports whether the panel has its place beside the content.
func (plan dockPlan) docked(panel sidePanel) bool { return plan.at[panel].Docked }

// rect is the panel's area, empty when it is not docked.
func (plan dockPlan) rect(panel sidePanel) gfx.Rect { return plan.at[panel].Panel }

// dockLevel collects the panels of one Dock call, and which panel each is.
type dockLevel struct {
	specs  [sidePanelCount]components.DockPanel
	panels [sidePanelCount]sidePanel
	n      int
}

func (level *dockLevel) add(panel sidePanel, spec components.DockPanel) {
	level.specs[level.n], level.panels[level.n] = spec, panel
	level.n++
}

// solve runs DockScaled over the level's panels inside bounds.
func (level *dockLevel) solve(bounds gfx.Rect, minContent gfx.Size, scale float32) dockPlan {
	var plan dockPlan
	var placements [sidePanelCount]components.DockPlacement
	plan.content = components.DockScaled(bounds, minContent, dockGap, scale, level.specs[:level.n], placements[:level.n])
	for i := range level.n {
		plan.at[level.panels[i]] = placements[i]
	}
	return plan
}

// dockSpec is the panel's declaration for Dock: the width its own state asks for
// at a side, or the height it was dragged to at the bottom. room is the area the
// panel divides, which caps the height it may ask for.
func (state *State) dockSpec(panel sidePanel, width float32, room gfx.Rect) components.DockPanel {
	spec := components.DockPanel{Edge: state.panelEdge(panel), Extent: width}
	if spec.Edge == components.DockBottom {
		spec.Extent = state.panelBottomHeight(panel, room.Height)
		spec.Min = min(dockBottomMin, spec.Extent)
		spec.Span = dockBottomSpan
	}
	return spec
}

// panelBottomHeight is the height the panel asks for at the bottom of room.
func (state *State) panelBottomHeight(panel sidePanel, room float32) float32 {
	height := state.panelDocks[panel].height
	if height <= 0 {
		height = dockBottomDefault
		if panel == sidePanelAssistant {
			// The title row, the message box and a few lines of the conversation.
			height = aiBottomDefault
		}
	}
	return min(max(height, dockBottomMin), max(room*dockBottomShare, dockBottomMin))
}

// setPanelEdge docks the panel to the edge and refits what its room changed.
func (state *State) setPanelEdge(panel sidePanel, edge components.DockEdge) {
	dock := &state.panelDocks[panel]
	if dock.set && dock.edge == edge {
		return
	}
	dock.edge, dock.set = edge, true
	state.reconcileWorkspacePanels(state.viewport, panel)
	state.panelDockChanged()
}

// panelDockChanged refits the window after a panel moved or was sized, and saves.
func (state *State) panelDockChanged() {
	state.chrome.geometry.valid = false
	state.dockDragPanel = 0
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	state.save()
}

// windowDockPlan divides the room the toolbar docks leave between the panels of
// the window: the session manager and the multiplexer panel, which stand
// outside every workspace. What they leave is the content of the terminal page.
func (state *State) windowDockPlan(size gfx.Size) dockPlan {
	frame := state.toolbarDockFrame(size, true)
	var level dockLevel
	hosts := state.hostsPanel.open && frame.Width >= hostsPanelMinFrame
	floating := hosts && state.rdpWorkspaceHostsOverlay()
	if hosts && !floating {
		level.add(sidePanelHosts, state.dockSpec(sidePanelHosts, state.hostsPanelWidth(frame.Width), frame))
	}
	muxFrame := frame.Width
	if hosts && !floating {
		muxFrame -= state.hostsPanelWidth(frame.Width) + dockGap
	}
	if state.mux.open && !state.terminalOnly && muxFrame >= muxPanelMinFrame {
		level.add(sidePanelMux, state.dockSpec(sidePanelMux, state.muxPanelWidth(muxFrame), frame))
	}
	plan := level.solve(frame, gfx.Size{Width: minPaneWidth, Height: minPaneHeight}, state.snapScale)
	if floating {
		var overlay dockLevel
		room := plan.content
		overlay.add(sidePanelHosts, state.dockSpec(sidePanelHosts, state.hostsPanelWidth(room.Width), room))
		plan.at[sidePanelHosts] = overlay.solve(room, gfx.Size{}, state.snapScale).at[sidePanelHosts]
	}
	return plan
}

// savedPanelDock is one panel's place in the saved state: its edge ("left",
// "right" or "bottom"; empty while it stands at its default) and its height at
// the bottom.
type savedPanelDock struct {
	Edge   string  `json:"edge,omitempty"`
	Height float32 `json:"height,omitempty"`
}

// savedPanelDocks names the panels one by one, so a panel added later is a new
// field rather than a changed meaning.
type savedPanelDocks struct {
	Hosts     savedPanelDock `json:"hosts,omitzero"`
	Files     savedPanelDock `json:"files,omitzero"`
	Monitor   savedPanelDock `json:"monitor,omitzero"`
	Notes     savedPanelDock `json:"notes,omitzero"`
	Assistant savedPanelDock `json:"assistant,omitzero"`
	Mux       savedPanelDock `json:"mux,omitzero"`
	Drawer    savedPanelDock `json:"drawer,omitzero"`
}

func (docks *savedPanelDocks) panel(panel sidePanel) *savedPanelDock {
	switch panel {
	case sidePanelHosts:
		return &docks.Hosts
	case sidePanelFiles:
		return &docks.Files
	case sidePanelMonitor:
		return &docks.Monitor
	case sidePanelNotes:
		return &docks.Notes
	case sidePanelAssistant:
		return &docks.Assistant
	case sidePanelDrawer:
		return &docks.Drawer
	}
	return &docks.Mux
}

var dockEdgeNames = [...]string{components.DockLeft: "left", components.DockRight: "right", components.DockBottom: "bottom"}

func (state *State) savedPanelDocks() *savedPanelDocks {
	var docks savedPanelDocks
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		dock := state.panelDocks[panel]
		out := docks.panel(panel)
		if dock.set {
			out.Edge = dockEdgeNames[dock.edge]
		}
		out.Height = dock.height
	}
	return &docks
}

func (state *State) restorePanelDocks(saved *savedPanelDocks) {
	if saved == nil {
		return
	}
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		in := saved.panel(panel)
		dock := panelDock{height: max(in.Height, 0)}
		for edge, name := range dockEdgeNames {
			if in.Edge == name {
				dock.edge, dock.set = components.DockEdge(edge), true
			}
		}
		state.panelDocks[panel] = dock
	}
}

// dockDividerIDs are the identities of the dividers, by panel.
var dockDividerIDs = [sidePanelCount]gfx.ID{
	sidePanelHosts:     hitHostsPanelDivider,
	sidePanelFiles:     hitContextDivider,
	sidePanelMonitor:   hitMonitorDivider,
	sidePanelNotes:     hitNoteSidebarDivider,
	sidePanelAssistant: hitAIDivider,
	sidePanelMux:       hitMuxDivider,
	sidePanelDrawer:    hitSideDrawerDivider,
}

// dockPanelOfDivider is the panel whose divider the target is.
func dockPanelOfDivider(target gfx.ID) (sidePanel, bool) {
	if target.IsZero() {
		return 0, false
	}
	for panel, id := range dockDividerIDs {
		if id == target {
			return sidePanel(panel), true
		}
	}
	return 0, false
}

// windowLevel reports whether the panel stands outside every workspace.
func (panel sidePanel) windowLevel() bool {
	return panel == sidePanelHosts || panel == sidePanelMux
}

// panelPlan is the plan of the level the panel stands in, and the room that
// level divides.
func (state *State) panelPlan(panel sidePanel, size gfx.Size) (dockPlan, gfx.Rect) {
	if panel == sidePanelAssistant && !state.terminalPage() {
		section := state.aiSection(size)
		return section.plan, section.area
	}
	if panel.windowLevel() {
		return state.windowDockPlan(size), state.toolbarDockFrame(size, true)
	}
	room := state.baseWorkspacePixelBounds(size)
	return state.workspaceDockPlanIn(state.deck.ActiveWorkspace(), size, room), room
}

// setPanelExtent sizes the panel to extent across its edge, within the limits
// its own kind keeps, and refits what its room changed. The size it keeps is
// never more than the room gives it, so a drag past the room does not leave a
// larger size behind that appears when the window grows. It reports whether
// the size changed.
func (state *State) setPanelExtent(panel sidePanel, extent float32, size gfx.Size) bool {
	plan, room := state.panelPlan(panel, size)
	changed := false
	if state.panelEdge(panel) == components.DockBottom {
		extent = min(max(extent, dockBottomMin), max(room.Height*dockBottomShare, dockBottomMin))
		if placement := plan.at[panel]; placement.Docked {
			extent = min(extent, placement.Panel.Height+max(plan.content.Height-minPaneHeight, 0))
		}
		dock := &state.panelDocks[panel]
		changed = dock.height != extent
		dock.height = extent
	} else {
		extent = state.setSidePanelWidth(panel, extent, room, plan)
		changed = extent >= 0
	}
	if changed {
		state.reconcileWorkspacePanels(size, panel)
		state.refitDockedPanels()
	}
	return changed
}

// refitDockedPanels gives every pane and file list the room the panels left.
func (state *State) refitDockedPanels() {
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

// setSidePanelWidth stores the width of a panel at the left or right, and
// returns it, or a negative number when nothing changed.
func (state *State) setSidePanelWidth(panel sidePanel, width float32, room gfx.Rect, plan dockPlan) float32 {
	fit := func(least, most float32) float32 {
		width = min(max(width, least), max(most, least))
		if placement := plan.at[panel]; placement.Docked {
			// What the room cannot give is not kept: the most the panel could
			// take is what it has now plus what the content could still spare.
			spare := max(plan.content.Width-minPaneWidth, 0)
			width = max(min(width, placement.Panel.Width+spare), least)
		}
		return width
	}
	switch panel {
	case sidePanelHosts:
		width = fit(hostsPanelMinWidth, min(hostsPanelMaxWidth, room.Width*hostsPanelMaxShare))
		if width == state.hostsPanel.width {
			return -1
		}
		state.hostsPanel.width = width
	case sidePanelMux:
		inner := room.Width
		if state.hostsPanel.open && room.Width >= hostsPanelMinFrame && !state.rdpWorkspaceHostsOverlay() {
			inner -= state.hostsPanelWidth(room.Width) + dockGap
		}
		width = fit(muxPanelMinWidth, min(muxPanelMaxWidth, inner*muxPanelMaxShare))
		if width == state.mux.width {
			return -1
		}
		state.mux.width = width
	case sidePanelNotes:
		v := state.noteSidebars[state.deck.ActiveWorkspace()]
		if v == nil {
			return -1
		}
		width = fit(min(280, room.Width*.7), room.Width*.7)
		if width == v.width {
			return -1
		}
		v.width = width
	case sidePanelAssistant:
		width = fit(aiPanelMin, room.Width)
		if width == state.ai.panelWidth {
			return -1
		}
		state.ai.panelWidth = width
	case sidePanelMonitor:
		id := state.deck.ActiveWorkspace()
		c, _ := state.deck.Context(id)
		width = fit(layoutcore.MinMonitorWidth, layoutcore.MaxMonitorWidth)
		if width == c.MonitorWidth {
			return -1
		}
		c.MonitorWidth = width
		state.monitorWidth = width
		if state.deck.SetContext(id, c) != nil {
			return -1
		}
		state.refreshWorkspaceViews()
	case sidePanelFiles:
		id := state.deck.ActiveWorkspace()
		c, _ := state.deck.Context(id)
		width = fit(state.contextPanelExtent(room, layoutcore.MinContextWidth), state.contextPanelExtent(room, layoutcore.MaxContextWidth))
		if width == c.Width {
			return -1
		}
		c.Width = min(max(width, layoutcore.MinContextWidth), layoutcore.MaxContextWidth)
		state.sftpPanelWidth = c.Width
		if state.deck.SetContext(id, c) != nil {
			return -1
		}
		state.refreshWorkspaceViews()
	case sidePanelDrawer:
		width = fit(sideDrawerMinWidth, min(sideDrawerMaxWidth, max(room.Width*sideDrawerMaxShare, sideDrawerMinWidth)))
		if width == state.sideDrawer.width {
			return -1
		}
		state.sideDrawer.width = width
	default:
		return -1
	}
	return width
}

// panelExtent is the size the panel has now across its edge: the width at a
// side, the height at the bottom.
func (state *State) panelExtent(panel sidePanel, size gfx.Size) float32 {
	plan, _ := state.panelPlan(panel, size)
	rect := plan.at[panel].Panel
	if !plan.docked(panel) && panel == sidePanelAssistant && state.aiPanelVisible() {
		// The assistant's drawer has a divider of its own to size it by.
		rect = state.ai.panel.rect
	}
	if !plan.docked(panel) && panel == sidePanelDrawer && state.sideDrawerOpen() {
		rect = state.sideDrawer.rect
	}
	if state.panelEdge(panel) == components.DockBottom {
		return rect.Height
	}
	return rect.Width
}

// dockPanelShown reports whether the panel can be on screen now: the assistant
// stands beside every section, the rest only beside the terminals.
func (state *State) dockPanelShown(panel sidePanel) bool {
	return state.modal == modalNone && (panel == sidePanelAssistant || state.activeSection == sectionTerminal)
}

// dockDividerPointer sizes a panel by its divider: the press on the divider
// takes the drag, and the panel follows the pointer from the size it had until
// it is released.
func (state *State) dockDividerPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.modal != modalNone {
		state.dockDragPanel = 0
		return gfx.EventResult{}, false
	}
	primary := event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone
	if event.Kind == gfx.PointerDown && primary {
		if panel, ok := dockPanelOfDivider(event.Target); ok && state.dockPanelShown(panel) {
			if state.panelExtent(panel, event.Viewport) <= 0 {
				return gfx.EventResult{}, false
			}
			state.dockDragPanel, state.dockDragWorkspace = uint8(panel)+1, state.deck.ActiveWorkspace()
			state.dockDragFrom, state.dockDragStart = state.dockAxis(panel, event.X, event.Y), state.panelExtent(panel, event.Viewport)
			return gfx.EventResult{Handled: true}, true
		}
	}
	if state.dockDragPanel == 0 {
		return gfx.EventResult{}, false
	}
	if state.dockDragWorkspace != state.deck.ActiveWorkspace() {
		state.dockDragPanel = 0
		return gfx.EventResult{}, false
	}
	panel := sidePanel(state.dockDragPanel - 1)
	switch event.Kind {
	case gfx.PointerMove, gfx.PointerUp:
		state.setPanelExtent(panel, state.dockDragStart+state.dockAxis(panel, event.X, event.Y)-state.dockDragFrom, event.Viewport)
	}
	if event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit {
		state.dockDragPanel = 0
		state.save()
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// dockAxis is the pointer's position along the direction in which dragging the
// panel's divider makes it larger: toward the content.
func (state *State) dockAxis(panel sidePanel, x, y float32) float32 {
	switch state.panelEdge(panel) {
	case components.DockLeft:
		return x
	case components.DockRight:
		return -x
	}
	return -y
}

// dockDividerKey sizes the panel whose divider has the keyboard: the arrows
// toward the content grow it, Home and End take it to its least and its most.
func (state *State) dockDividerKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Release || event.Modifiers != 0 {
		return gfx.EventResult{}, false
	}
	panel, ok := dockPanelOfDivider(event.Target)
	if !ok || !state.dockPanelShown(panel) {
		return gfx.EventResult{}, false
	}
	extent := state.panelExtent(panel, state.viewport)
	if extent <= 0 {
		return gfx.EventResult{}, false
	}
	const step = float32(16)
	var grow gfx.Key
	switch state.panelEdge(panel) {
	case components.DockLeft:
		grow = gfx.KeyRight
	case components.DockRight:
		grow = gfx.KeyLeft
	default:
		grow = gfx.KeyUp
	}
	switch event.Key {
	case grow:
		extent += step
	case dockShrinkKey(grow):
		extent -= step
	case gfx.KeyHome:
		extent = 0
	case gfx.KeyEnd:
		extent = 1 << 20
	default:
		return gfx.EventResult{}, false
	}
	state.setPanelExtent(panel, extent, state.viewport)
	state.save()
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// dockShrinkKey is the arrow that makes a panel smaller when grow makes it larger.
func dockShrinkKey(grow gfx.Key) gfx.Key {
	switch grow {
	case gfx.KeyRight:
		return gfx.KeyLeft
	case gfx.KeyLeft:
		return gfx.KeyRight
	}
	return gfx.KeyDown
}

// dockDividerHit is the thickness of the strip a divider can be grabbed by.
const dockDividerHit = float32(8)

// declareDockPlacement declares a docked panel's draggable divider and, when
// another panel stands to its right in the bottom band, the separator along the
// seam Dock left between them.
func (state *State) declareDockPlacement(panel sidePanel, label string, placement components.DockPlacement) {
	state.declareDockDivider(panel, label, placement.Divider, gfx.Point{}, true)
	if seam := placement.Seam; seam.Width > 0 && seam.Height > 0 {
		ui.Slot().Absolute().Left(seam.X).Top(seam.Y).Width(seam.Width).Height(seam.Height).Background(state.pal.line)
	}
}

// declareDockDivider declares the divider of a panel: the strip the user drags,
// centred on gap, the strip of room between the panel and what is toward the
// content, with the focus ring and the hover and press marks. A resting divider
// is a one-pixel line between the two; one between cards (resting false) has
// their borders instead, and takes the gap's own thickness. origin is where the
// parent box's coordinates start, in window pixels.
func (state *State) declareDockDivider(panel sidePanel, label string, gap gfx.Rect, origin gfx.Point, resting bool) {
	edge := state.panelEdge(panel)
	id := dockDividerIDs[panel]
	vertical := edge != components.DockBottom
	thickness := dockDividerHit
	if !resting {
		thickness = gap.Width
		if !vertical {
			thickness = gap.Height
		}
	}
	across := gap.Width
	if !vertical {
		across = gap.Height
	}
	// lead is how far the strip reaches beyond the gap on its content side, and
	// again on its panel side.
	lead := (thickness - across) / 2
	strip := gap
	cursor := gfx.PointerCursorResizeHorizontal
	if vertical {
		strip.X, strip.Width = gap.X-lead, thickness
	} else {
		cursor = gfx.PointerCursorResizeVertical
		strip.Y, strip.Height = gap.Y-lead, thickness
	}
	canvas := ui.Canvas()
	theme := state.Theme()
	focused := canvas != nil && canvas.FocusVisible() == id
	pressed := canvas != nil && canvas.Pressed() == id
	hovered := canvas != nil && canvas.Hovered() == id
	ui.Column().Absolute().Left(strip.X-origin.X).Top(strip.Y-origin.Y).Width(strip.Width).Height(strip.Height).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleSeparator, Cursor: cursor}).Children(func() {
		// mark places a bar across the divider: the whole length of the strip,
		// overshooting it by overshoot at both ends, and across it from offset,
		// thickness wide.
		mark := func(offset, across, overshoot float32) (x, y, w, h float32) {
			if vertical {
				return offset, -overshoot, across, strip.Height + 2*overshoot
			}
			return -overshoot, offset, strip.Width + 2*overshoot, across
		}
		if focused {
			ring := theme.Ring
			ring.Alpha *= 0.50
			x, y, w, h := mark(-1, thickness+2, 1)
			ui.Slot().Absolute().Left(x).Top(y).Width(w).Height(h).Radius(2).Background(ring)
		}
		if resting {
			x, y, w, h := mark(lead, across, 0)
			ui.Slot().Absolute().Left(x).Top(y).Width(w).Height(h).Background(state.pal.line)
		}
		if !focused && (hovered || pressed) {
			accent := theme.Ring
			if pressed {
				accent = theme.Primary
			}
			x, y, w, h := mark(lead+(across-3)/2, 3, 1)
			ui.Slot().Absolute().Left(x).Top(y).Width(w).Height(h).Radius(1).Background(accent)
		}
	})
}

// panelDrawerSide is the side a panel that does not fit beside the content opens
// from, over it.
func (state *State) panelDrawerSide(panel sidePanel) ui.DrawerSide {
	switch state.panelEdge(panel) {
	case components.DockLeft:
		return ui.DrawerLeft
	case components.DockRight:
		return ui.DrawerRight
	}
	return ui.DrawerBottom
}

// panelDrawerExtent is the size of the drawer a panel opens as: its width asked
// for, within most of the window, or its height at the bottom.
func (state *State) panelDrawerExtent(panel sidePanel, width float32, size gfx.Size) float32 {
	if state.panelEdge(panel) == components.DockBottom {
		return min(state.panelBottomHeight(panel, size.Height), size.Height*0.82)
	}
	return min(width, size.Width*0.82)
}

// panelOutermost reports whether no other docked panel stands between the
// panel and the window's edge it is docked to.
func (state *State) panelOutermost(panel sidePanel, size gfx.Size) bool {
	edge := state.panelEdge(panel)
	window := state.windowDockPlan(size)
	for other := sidePanel(0); other < sidePanelCount; other++ {
		if other != panel && other.windowLevel() && window.docked(other) && state.panelEdge(other) == edge && (!panel.windowLevel() || other == sidePanelHosts) {
			return false
		}
	}
	if panel.windowLevel() {
		return true
	}
	plan := state.workspaceDockPlan(state.deck.ActiveWorkspace(), size)
	for _, outer := range workspaceDockOrder {
		if outer == panel {
			return true
		}
		if plan.docked(outer) && state.panelEdge(outer) == edge {
			return false
		}
	}
	return true
}

// workspaceDockOrder is the order the panels of a workspace stand in from their
// edge inward.
var workspaceDockOrder = [...]sidePanel{sidePanelDrawer, sidePanelAssistant, sidePanelMonitor, sidePanelFiles, sidePanelNotes}

// paintPanelOuterEdge draws a docked panel's 1px boundary on the side where a
// rail of the window frame stands. The frame takes the panel's own workspace
// surface, so without the line the panel and the rail read as one column; the
// divider draws the same line on the panel's other side, and an edge that ends at
// the window's own boundary keeps the window's edge. A panel with another docked
// nearer the edge has no outer edge of its own: that panel's divider is the line.
func (state *State) paintPanelOuterEdge(canvas *gfx.Canvas, panel sidePanel, rect gfx.Rect) {
	if canvas == nil || rect.Width <= 0 || rect.Height <= 0 || !state.panelOutermost(panel, state.viewport) {
		return
	}
	line := rect
	switch state.panelEdge(panel) {
	case components.DockLeft:
		if state.toolbarDockSideReserveFor(true, true) <= 0 {
			return
		}
		line.Width = 1
	case components.DockRight:
		if state.toolbarDockSideReserveFor(false, true) <= 0 {
			return
		}
		line.X += line.Width - 1
		line.Width = 1
	default:
		if state.toolbarDockBottomReserve(true) <= 0 {
			return
		}
		line.Y += line.Height - 1
		line.Height = 1
	}
	canvas.Fill(line, state.pal.line)
}

// workspaceDockPlan divides the room of the terminal page between the panels of
// one workspace: the assistant, the monitor, the files panel and the notes, from
// their edges inward in that order. Rank is who keeps a place in a narrow
// window: the files panel, then the assistant, the monitor and the notes. What
// the plan leaves is the room of the workspace's panes.
func (state *State) workspaceDockPlan(workspace layoutcore.WorkspaceID, size gfx.Size) dockPlan {
	return state.workspaceDockPlanIn(workspace, size, state.baseWorkspacePixelBounds(size))
}

// workspaceDockPlanIn is workspaceDockPlan inside bounds, for the callers that
// already hold the window's content area.
func (state *State) workspaceDockPlanIn(workspace layoutcore.WorkspaceID, size gfx.Size, bounds gfx.Rect) dockPlan {
	context, _ := state.deck.Context(workspace)
	return state.workspaceDockPlanWith(workspace, size, bounds, state.aiPanelVisible(), context.MonitorOpen)
}

// workspaceDockPlanWith is workspaceDockPlan as if the assistant and the monitor
// were open or closed as asked, for the question whether opening one leaves room
// for the other.
func (state *State) workspaceDockPlanWith(workspace layoutcore.WorkspaceID, size gfx.Size, bounds gfx.Rect, assistant, monitor bool) dockPlan {
	var level dockLevel
	context, hasContext := state.deck.Context(workspace)
	// A panel at a side needs a window wide enough to share; at the bottom it
	// needs only the span the dock asks for.
	fits := func(panel sidePanel, wide bool) bool {
		return wide || state.panelEdge(panel) == components.DockBottom
	}
	if state.sideDrawer.enabled && !state.terminalOnly {
		if state.sideDrawerOpenFor(workspace) && fits(sidePanelDrawer, size.Width >= contextDrawerAt) {
			spec := state.dockSpec(sidePanelDrawer, state.sideDrawerPreferredWidth(bounds.Width), bounds)
			spec.Rank = 1
			if spec.Edge != components.DockBottom {
				spec.Min = sideDrawerMinWidth
			}
			level.add(sidePanelDrawer, spec)
		}
		return level.solve(bounds, gfx.Size{Width: minPaneWidth, Height: minPaneHeight}, state.snapScale)
	}
	if assistant && !state.sidePanelDetached(sidePanelAssistant) && fits(sidePanelAssistant, size.Width >= aiDockAt) {
		spec := state.dockSpec(sidePanelAssistant, state.aiPreferredWidth(size), bounds)
		spec.Rank = 1
		if spec.Edge != components.DockBottom {
			spec.Min, spec.Keep = aiPanelMin, aiMinTerminal
			spec.Extent = max(spec.Extent, aiPanelMin)
		}
		level.add(sidePanelAssistant, spec)
	}
	if hasContext && monitor && !state.sidePanelDetachedForWorkspace(sidePanelMonitor, workspace) && fits(sidePanelMonitor, size.Width >= contextDrawerAt) {
		spec := state.dockSpec(sidePanelMonitor, state.monitorPreferredWidth(context), bounds)
		if spec.Edge != components.DockBottom {
			spec.Min = layoutcore.MinMonitorWidth
		}
		spec.Rank = 2
		level.add(sidePanelMonitor, spec)
	}
	if hasContext && context.Open && !state.sidePanelDetachedForWorkspace(sidePanelFiles, workspace) && fits(sidePanelFiles, size.Width >= contextDrawerAt) {
		level.add(sidePanelFiles, state.dockSpec(sidePanelFiles, state.contextPanelExtent(bounds, context.Width), bounds))
	}
	if state.notesPanelOpenFor(workspace) && !state.sidePanelDetached(sidePanelNotes) {
		spec := state.dockSpec(sidePanelNotes, state.notesPreferredWidth(workspace, bounds.Width), bounds)
		if spec.Edge != components.DockBottom {
			spec.Min = min(280, spec.Extent)
		}
		spec.Rank = 3
		level.add(sidePanelNotes, spec)
	}
	return level.solve(bounds, gfx.Size{Width: minPaneWidth, Height: minPaneHeight}, state.snapScale)
}

// monitorPreferredWidth is the width the workspace's monitor asks for: what it
// was dragged to, or the width of the last monitor, or the default.
func (state *State) monitorPreferredWidth(context layoutcore.ContextState) float32 {
	width := context.MonitorWidth
	if width == 0 {
		if state.monitorWidth > 0 {
			width = state.monitorWidth
		} else {
			width = monitorWidth
		}
	}
	return min(max(width, layoutcore.MinMonitorWidth), layoutcore.MaxMonitorWidth)
}

// notesPreferredWidth is the width the workspace's notes panel asks for, within
// the share of the room it may take.
func (state *State) notesPreferredWidth(workspace layoutcore.WorkspaceID, room float32) float32 {
	width := float32(400)
	if v := state.noteSidebars[workspace]; v != nil && v.width > 0 {
		width = v.width
	}
	return min(width, max(room*.7, 0))
}
