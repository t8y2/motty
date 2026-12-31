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
	// partner is the panel stacked with this one in the same left or right
	// column, as sidePanel+1; zero when it stands alone. top and share say which
	// of the pair is above and the top panel's fraction of the column height.
	partner uint8
	top     bool
	share   float32
	// anchor keeps the stacked column in this panel's place in the dock order;
	// dropping another panel onto it keeps the target's column where it stood.
	anchor bool
}

// panelEdge is the edge the panel is docked to.
func (state *State) panelEdge(panel sidePanel) components.DockEdge {
	if dock := state.panelDocks[panel]; dock.set {
		return dock.edge
	}
	return panel.defaultEdge()
}

// panelStackPartner reports the panel stacked with panel in the same column.
// A stack is valid only when both panels name each other and share a side edge.
func (state *State) panelStackPartner(panel sidePanel) (sidePanel, bool) {
	dock := state.panelDocks[panel]
	if dock.partner == 0 {
		return 0, false
	}
	other := sidePanel(dock.partner - 1)
	if other == panel || int(other) >= int(sidePanelCount) {
		return 0, false
	}
	if state.panelDocks[other].partner != uint8(panel)+1 {
		return 0, false
	}
	edge := state.panelEdge(panel)
	if edge == components.DockBottom || state.panelEdge(other) != edge {
		return 0, false
	}
	return other, true
}

// panelStackShare is the top panel's fraction of its column, between the
// limits that keep both halves usable.
func (state *State) panelStackShare(panel sidePanel) float32 {
	share := state.panelDocks[panel].share
	if partner, ok := state.panelStackPartner(panel); ok {
		if other := state.panelDocks[partner].share; other > 0 {
			share = other
		}
	}
	if share <= 0 {
		return 0.5
	}
	return min(max(share, 0.15), 0.85)
}

func (state *State) setPanelStackShare(panel sidePanel, share float32) {
	share = min(max(share, 0.15), 0.85)
	state.panelDocks[panel].share = share
	if partner, ok := state.panelStackPartner(panel); ok {
		state.panelDocks[partner].share = share
	}
}

// clearPanelStack breaks the stack panel stands in, keeping both panels' edges
// and sizes.
func (state *State) clearPanelStack(panel sidePanel) {
	clearPanelStackIn(&state.panelDocks, panel)
}

func clearPanelStackIn(docks *[sidePanelCount]panelDock, panel sidePanel) {
	dock := &docks[panel]
	if dock.partner == 0 {
		return
	}
	other := sidePanel(dock.partner - 1)
	dock.partner, dock.top, dock.share, dock.anchor = 0, false, 0, false
	if other != panel && int(other) < int(sidePanelCount) {
		od := &docks[other]
		if od.partner == uint8(panel)+1 {
			od.partner, od.top, od.share, od.anchor = 0, false, 0, false
		}
	}
}

// setPanelStack stacks panel with target in target's column, panel above when
// above is true. An existing stack either panel stood in is broken first.
func (state *State) setPanelStack(panel, target sidePanel, above bool) {
	if panel == target {
		return
	}
	edge := state.panelEdge(target)
	if edge == components.DockBottom {
		return
	}
	state.clearPanelStack(panel)
	state.clearPanelStack(target)
	pd, td := &state.panelDocks[panel], &state.panelDocks[target]
	pd.edge, pd.set = edge, true
	td.edge, td.set = edge, true
	pd.partner, pd.top, pd.share, pd.anchor = uint8(target)+1, above, 0.5, false
	td.partner, td.top, td.share, td.anchor = uint8(panel)+1, !above, 0.5, true
	state.reconcileWorkspacePanels(state.viewport, panel)
	state.reconcileWorkspacePanels(state.viewport, target)
	state.panelDockChanged()
}

// panelStackColumnRect is the whole column a panel stands in: its partner's
// rect too when they share a stack. The partner comes from the plan's own solve,
// not the live dock state, so a preview plan reports the column it will make.
func (state *State) panelStackColumnRect(plan dockPlan, panel sidePanel) gfx.Rect {
	rect := plan.rect(panel)
	encoded := plan.stackPartner[panel]
	if encoded == 0 {
		return rect
	}
	partner := sidePanel(encoded - 1)
	if partner == panel || int(partner) >= int(sidePanelCount) || !plan.docked(partner) {
		return rect
	}
	other := plan.rect(partner)
	x, y := min(rect.X, other.X), min(rect.Y, other.Y)
	right, bottom := max(rect.Right(), other.Right()), max(rect.Bottom(), other.Bottom())
	return gfx.Rect{X: x, Y: y, Width: right - x, Height: bottom - y}
}

// panelStackOuterGrip reports whether at is in the outer strip of area where a
// drag makes a new column instead of splitting a panel it is over.
func panelStackOuterGrip(area gfx.Rect, at gfx.Point) bool {
	const grip = float32(24)
	return at.X-area.X <= grip || area.Right()-at.X <= grip
}

// panelStackDropAt reports the docked panel at the pointer the dragged panel
// can stack with, and whether it would stand above it.
func (state *State) panelStackDropAt(panel sidePanel, at gfx.Point) (sidePanel, bool, bool) {
	if panel.windowLevel() && state.rdpWorkspaceHostsOverlay() {
		return 0, false, false
	}
	plan, _ := state.panelPlan(panel, state.viewport)
	for other := sidePanel(0); other < sidePanelCount; other++ {
		if other == panel || !plan.docked(other) || state.panelEdge(other) == components.DockBottom {
			continue
		}
		if other.windowLevel() != panel.windowLevel() {
			continue
		}
		if !pointInRect(at.X, at.Y, plan.rect(other)) {
			continue
		}
		column := state.panelStackColumnRect(plan, other)
		return other, at.Y < column.Y+column.Height/2, true
	}
	return 0, false, false
}

// panelOnLeft reports whether the panel is docked at the left.
func (state *State) panelOnLeft(panel sidePanel) bool {
	return state.panelEdge(panel) == components.DockLeft
}

// dockPlan is where Dock put the panels of one level.
type dockPlan struct {
	content gfx.Rect
	at      [sidePanelCount]components.DockPlacement
	// stackPartner is the panel sharing this panel's column, as sidePanel+1;
	// zero when the panel is not stacked. It comes from the plan's own solve so
	// a preview plan can be read without consulting the live dock state.
	stackPartner [sidePanelCount]uint8
	// stackAt is the horizontal gap between a stacked pair, stored on the lower
	// panel; zero when the panel is not the lower half of a stack.
	stackAt [sidePanelCount]gfx.Rect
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

// solve runs DockScaled over the level's panels inside bounds. Panels stacked
// in one column share a single Dock column: the top panel's width decides the
// column, and the column's height is divided between the pair.
func (level *dockLevel) solve(state *State, bounds gfx.Rect, minContent gfx.Size, scale float32) dockPlan {
	var plan dockPlan
	type dockGroup struct {
		top, bottom sidePanel
		stacked     bool
	}
	var specs [sidePanelCount]components.DockPanel
	var groups [sidePanelCount]dockGroup
	groupCount := 0
	var used [sidePanelCount]bool
	var present [sidePanelCount]bool
	var order [sidePanelCount]int
	specFor := func(panel sidePanel) components.DockPanel {
		for i := 0; i < level.n; i++ {
			if level.panels[i] == panel {
				return level.specs[i]
			}
		}
		return components.DockPanel{}
	}
	for i := 0; i < level.n; i++ {
		present[level.panels[i]] = true
		order[level.panels[i]] = i
	}
	for i := 0; i < level.n; i++ {
		panel := level.panels[i]
		if used[panel] {
			continue
		}
		if partner, ok := state.panelStackPartner(panel); ok && present[partner] && !used[partner] {
			anchor := panel
			pa, pb := state.panelDocks[panel].anchor, state.panelDocks[partner].anchor
			switch {
			case pb && !pa:
				anchor = partner
			case pa && !pb:
				anchor = panel
			case order[partner] < order[panel]:
				anchor = partner
			}
			if anchor == partner {
				// The target's slot comes later in the level; leave both panels for
				// that slot so the shared column stays where the target stood.
				continue
			}
			used[panel] = true
			used[partner] = true
			top, bottom := panel, partner
			if !state.panelDocks[panel].top {
				top, bottom = partner, panel
			}
			specs[groupCount] = stackDockSpec(specFor(top), specFor(bottom))
			groups[groupCount] = dockGroup{top: top, bottom: bottom, stacked: true}
			groupCount++
			continue
		}
		used[panel] = true
		specs[groupCount] = specFor(panel)
		groups[groupCount] = dockGroup{top: panel}
		groupCount++
	}
	var placements [sidePanelCount]components.DockPlacement
	plan.content = components.DockScaled(bounds, minContent, dockGap, scale, specs[:groupCount], placements[:groupCount])
	for i := 0; i < groupCount; i++ {
		group, placement := groups[i], placements[i]
		if placement.Docked {
			placement.Panel = placement.Panel.Inset(gfx.Insets{Top: state.borderlessBarOverlap(placement.Panel.Y)})
		}
		if !group.stacked {
			plan.at[group.top] = placement
			continue
		}
		if !placement.Docked {
			plan.at[group.top] = placement
			continue
		}
		column := placement.Panel
		gap := dockGap
		if scale > 0 {
			gap = gfx.SnapBorderWidth(dockGap, scale)
		}
		usable := max(column.Height-gap, 0)
		topHeight := usable * state.panelStackShare(group.top)
		if scale > 0 {
			topHeight = gfx.SnapEdge(topHeight, scale)
		}
		topHeight = min(max(topHeight, 0), usable)
		topPlacement := placement
		topPlacement.Panel = gfx.Rect{X: column.X, Y: column.Y, Width: column.Width, Height: topHeight}
		bottomPlacement := components.DockPlacement{Docked: true}
		bottomPlacement.Panel = gfx.Rect{X: column.X, Y: column.Y + topHeight + gap, Width: column.Width, Height: max(usable-topHeight, 0)}
		plan.at[group.top] = topPlacement
		plan.at[group.bottom] = bottomPlacement
		plan.stackPartner[group.top] = uint8(group.bottom) + 1
		plan.stackPartner[group.bottom] = uint8(group.top) + 1
		plan.stackAt[group.bottom] = gfx.Rect{X: column.X, Y: column.Y + topHeight, Width: column.Width, Height: gap}
	}
	return plan
}

// stackDockSpec merges the dock constraints of two panels sharing one column:
// the column is as wide as either asks for, as narrow as either may become,
// keeps the stronger priority and the larger content reserve.
func stackDockSpec(top, bottom components.DockPanel) components.DockPanel {
	out := top
	out.Extent = max(top.Extent, bottom.Extent)
	out.Min = max(stackDockMin(top), stackDockMin(bottom))
	out.Span = max(top.Span, bottom.Span)
	out.Keep = max(top.Keep, bottom.Keep)
	out.Rank = min(top.Rank, bottom.Rank)
	return out
}

func stackDockMin(panel components.DockPanel) float32 {
	if panel.Min > 0 {
		return min(panel.Min, panel.Extent)
	}
	return panel.Extent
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
		if panel == sidePanelAssistant || panel == sidePanelProcesses || panel == sidePanelContainers {
			// The title row and enough vertical space for tables or conversation.
			height = aiBottomDefault
		}
	}
	return min(max(height, dockBottomMin), max(room*dockBottomShare, dockBottomMin))
}

// setPanelEdge docks the panel to the edge and refits what its room changed.
func (state *State) setPanelEdge(panel sidePanel, edge components.DockEdge) {
	dock := &state.panelDocks[panel]
	if dock.set && dock.edge == edge {
		if dock.partner != 0 {
			state.clearPanelStack(panel)
			state.reconcileWorkspacePanels(state.viewport, panel)
			state.panelDockChanged()
		}
		return
	}
	if dock.partner != 0 {
		state.clearPanelStack(panel)
	}
	dock = &state.panelDocks[panel]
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
	return state.windowDockPlanIn(state.toolbarDockFrame(size, true))
}

func (state *State) windowDockPlanIn(frame gfx.Rect) dockPlan {
	return state.windowDockPlanFor(state.deck.ActiveWorkspace(), frame)
}

func (state *State) windowDockPlanFor(workspace layoutcore.WorkspaceID, frame gfx.Rect) dockPlan {
	var level dockLevel
	hosts := state.hostsPanel.open && !state.panelHiddenFor(sidePanelHosts, workspace) && frame.Width >= hostsPanelMinFrame
	floating := hosts && state.rdpHostsOverlayFor(workspace)
	hostsDocked := hosts && !floating
	if hostsDocked {
		level.add(sidePanelHosts, state.dockSpec(sidePanelHosts, state.hostsPanelWidth(frame.Width), frame))
	}
	stackedHostsMux := false
	if partner, ok := state.panelStackPartner(sidePanelHosts); ok && partner == sidePanelMux {
		stackedHostsMux = hostsDocked
	}
	muxFrame := frame.Width
	if hostsDocked && !stackedHostsMux {
		muxFrame -= state.hostsPanelWidth(frame.Width) + dockGap
	}
	if state.mux.open && !state.panelHiddenFor(sidePanelMux, workspace) && !state.terminalOnly &&
		(stackedHostsMux || muxFrame >= muxPanelMinFrame || state.borderlessWorkspace(workspace) && muxFrame >= minPaneWidth+min(muxPanelMinWidth, muxPanelDefaultWidth/2)) {
		level.add(sidePanelMux, state.dockSpec(sidePanelMux, state.muxPanelWidth(muxFrame), frame))
	}
	plan := level.solve(state, frame, gfx.Size{Width: minPaneWidth, Height: minPaneHeight}, state.snapScale)
	if floating {
		var overlay dockLevel
		room := plan.content
		overlay.add(sidePanelHosts, state.dockSpec(sidePanelHosts, state.hostsPanelWidth(room.Width), room))
		plan.at[sidePanelHosts] = overlay.solve(state, room, gfx.Size{}, state.snapScale).at[sidePanelHosts]
	}
	return plan
}

// savedPanelDock is one panel's place in the saved state: its edge ("left",
// "right" or "bottom"; empty while it stands at its default) and its height at
// the bottom.
type savedPanelDock struct {
	Edge        string  `json:"edge,omitempty"`
	Height      float32 `json:"height,omitempty"`
	Width       float32 `json:"width,omitempty"`
	Stack       string  `json:"stack,omitempty"`
	StackTop    bool    `json:"stack_top,omitempty"`
	StackShare  float32 `json:"stack_share,omitempty"`
	StackAnchor bool    `json:"stack_anchor,omitempty"`
}

// savedPanelDocks names the panels one by one, so a panel added later is a new
// field rather than a changed meaning.
type savedPanelDocks struct {
	Hosts      savedPanelDock `json:"hosts,omitzero"`
	Files      savedPanelDock `json:"files,omitzero"`
	Monitor    savedPanelDock `json:"monitor,omitzero"`
	Notes      savedPanelDock `json:"notes,omitzero"`
	Assistant  savedPanelDock `json:"assistant,omitzero"`
	Mux        savedPanelDock `json:"mux,omitzero"`
	History    savedPanelDock `json:"history,omitzero"`
	Processes  savedPanelDock `json:"processes,omitzero"`
	Containers savedPanelDock `json:"containers,omitzero"`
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
	case sidePanelMux:
		return &docks.Mux
	case sidePanelHistory:
		return &docks.History
	case sidePanelProcesses:
		return &docks.Processes
	case sidePanelContainers:
		return &docks.Containers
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
		if other, ok := state.panelStackPartner(panel); ok {
			out.Stack = panelDockName(other)
			out.StackTop = dock.top
			out.StackShare = dock.share
			out.StackAnchor = dock.anchor
		}
		if panel == sidePanelProcesses || panel == sidePanelContainers {
			out.Width = state.remotePanelWidth[remotePanelSlot(panel)]
		}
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
		if in.Stack != "" {
			if other, ok := panelFromDockName(in.Stack); ok && other != panel {
				dock.partner = uint8(other) + 1
				dock.top = in.StackTop
				dock.share = in.StackShare
			}
		}
		state.panelDocks[panel] = dock
		if panel == sidePanelProcesses || panel == sidePanelContainers {
			state.remotePanelWidth[remotePanelSlot(panel)] = max(in.Width, 0)
		}
	}
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		dock := &state.panelDocks[panel]
		if dock.partner == 0 {
			continue
		}
		other := sidePanel(dock.partner - 1)
		if int(other) >= int(sidePanelCount) || other == panel || state.panelDocks[other].partner != uint8(panel)+1 ||
			state.panelEdge(panel) == components.DockBottom || state.panelEdge(other) != state.panelEdge(panel) {
			dock.partner, dock.top, dock.share, dock.anchor = 0, false, 0, false
			continue
		}
		if panel < other {
			od := &state.panelDocks[other]
			od.top = !dock.top
			if dock.anchor && od.anchor {
				od.anchor = false
			}
			share := state.panelStackShare(panel)
			dock.share, od.share = share, share
		}
	}
}

// panelDockName is the saved-state name of a panel, the reverse of
// panelFromDockName.
func panelDockName(panel sidePanel) string {
	switch panel {
	case sidePanelHosts:
		return "hosts"
	case sidePanelFiles:
		return "files"
	case sidePanelMonitor:
		return "monitor"
	case sidePanelNotes:
		return "notes"
	case sidePanelAssistant:
		return "assistant"
	case sidePanelMux:
		return "mux"
	case sidePanelHistory:
		return "history"
	case sidePanelProcesses:
		return "processes"
	case sidePanelContainers:
		return "containers"
	}
	return ""
}

func panelFromDockName(name string) (sidePanel, bool) {
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if panelDockName(panel) == name {
			return panel, true
		}
	}
	return 0, false
}

// dockDividerIDs are the identities of the dividers, by panel.
var dockDividerIDs = [sidePanelCount]gfx.ID{
	sidePanelHosts:      hitHostsPanelDivider,
	sidePanelFiles:      hitContextDivider,
	sidePanelMonitor:    hitMonitorDivider,
	sidePanelNotes:      hitNoteSidebarDivider,
	sidePanelAssistant:  hitAIDivider,
	sidePanelMux:        hitMuxDivider,
	sidePanelHistory:    hitHistoryPanelDivider,
	sidePanelProcesses:  hitRemoteProcessesDivider,
	sidePanelContainers: hitRemoteContainersDivider,
}

// dockStackHits names the horizontal dividers between stacked panels.
var dockStackHits = tree.Feature("dock-stack")
var hitDockStackDivider = tree.Sub(dockStackHits, tree.Name("divider"))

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
		stackedHosts := false
		if partner, ok := state.panelStackPartner(sidePanelMux); ok && partner == sidePanelHosts {
			stackedHosts = true
		}
		if state.hostsPanel.open && room.Width >= hostsPanelMinFrame && !state.rdpWorkspaceHostsOverlay() && !stackedHosts {
			inner -= state.hostsPanelWidth(room.Width) + dockGap
		}
		width = fit(muxPanelMinWidth, min(muxPanelMaxWidth, inner*muxPanelMaxShare))
		if width == state.mux.width {
			return -1
		}
		state.mux.width = width
	case sidePanelHistory:
		width = fit(historyPanelMinWidth, min(historyPanelMaxWidth, room.Width*historyPanelMaxShare))
		if width == state.history.panel.width {
			return -1
		}
		state.history.panel.width = width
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
	case sidePanelProcesses, sidePanelContainers:
		slot := remotePanelSlot(panel)
		width = fit(min(remotePanelMinWidth, room.Width*0.7), min(remotePanelMaxWidth, room.Width*0.75))
		if width == state.remotePanelWidth[slot] {
			return -1
		}
		state.remotePanelWidth[slot] = width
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
		state.dockStackDragPanel = 0
		return gfx.EventResult{}, false
	}
	if state.dockStackDragPanel != 0 {
		return state.dockStackDividerPointer(event)
	}
	primary := event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone
	if event.Kind == gfx.PointerDown && primary {
		if slot, ok := event.Target.In(hitDockStackDivider); ok && slot >= 0 && slot < int(sidePanelCount) {
			panel := sidePanel(slot)
			if _, stacked := state.panelStackPartner(panel); stacked && state.dockPanelShown(panel) {
				state.dockStackDragPanel, state.dockStackDragWorkspace = uint8(panel)+1, state.deck.ActiveWorkspace()
				state.dockStackDragFrom, state.dockStackDragStart = event.Y, state.panelStackShare(panel)
				return gfx.EventResult{Handled: true}, true
			}
		}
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

// dockStackDividerPointer follows the horizontal divider of a stacked column,
// changing the top panel's share of the column as the pointer moves.
func (state *State) dockStackDividerPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.dockStackDragPanel == 0 {
		return gfx.EventResult{}, false
	}
	if state.dockStackDragWorkspace != state.deck.ActiveWorkspace() {
		state.dockStackDragPanel = 0
		return gfx.EventResult{}, false
	}
	panel := sidePanel(state.dockStackDragPanel - 1)
	switch event.Kind {
	case gfx.PointerMove, gfx.PointerUp:
		plan, _ := state.panelPlan(panel, event.Viewport)
		top, bottom := panel, panel
		if partner, ok := state.panelStackPartner(panel); ok {
			if state.panelDocks[panel].top {
				top, bottom = panel, partner
			} else {
				top, bottom = partner, panel
			}
		}
		gap := plan.stackAt[bottom].Height
		usable := plan.at[top].Panel.Height + plan.at[bottom].Panel.Height
		if usable > 0 {
			share := state.dockStackDragStart + (event.Y-state.dockStackDragFrom)/usable
			state.setPanelStackShare(panel, share)
			state.chrome.geometry.valid = false
			state.refitDockedPanels()
		}
		_ = gap
	}
	if event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit {
		state.dockStackDragPanel = 0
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
	if slot, ok := event.Target.In(hitDockStackDivider); ok && slot >= 0 && slot < int(sidePanelCount) {
		return state.dockStackDividerKey(sidePanel(slot), event)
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

// dockStackDividerKey resizes a stacked column from its horizontal divider:
// Up moves the divider up (shrinking the top panel), Down moves it down, and
// Home and End take the top panel to its least and its most.
func (state *State) dockStackDividerKey(panel sidePanel, event gfx.KeyEvent) (gfx.EventResult, bool) {
	if _, ok := state.panelStackPartner(panel); !ok || !state.dockPanelShown(panel) {
		return gfx.EventResult{}, false
	}
	plan, _ := state.panelPlan(panel, state.viewport)
	if plan.stackAt[panel].Height <= 0 {
		return gfx.EventResult{}, false
	}
	share := state.panelStackShare(panel)
	const step = float32(0.05)
	switch event.Key {
	case gfx.KeyUp:
		share -= step
	case gfx.KeyDown:
		share += step
	case gfx.KeyHome:
		share = 0
	case gfx.KeyEnd:
		share = 1
	default:
		return gfx.EventResult{}, false
	}
	state.setPanelStackShare(panel, share)
	state.panelDockChanged()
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
	if placement.Divider.Width > 0 && placement.Divider.Height > 0 {
		state.declareDockDivider(panel, label, placement.Divider, gfx.Point{}, true)
	}
	if seam := placement.Seam; seam.Width > 0 && seam.Height > 0 {
		ui.Slot().Absolute().Left(seam.X).Top(seam.Y).Width(seam.Width).Height(seam.Height).Background(state.pal.line)
	}
	plan, _ := state.panelPlan(panel, state.viewport)
	if gap := plan.stackAt[panel]; gap.Width > 0 && gap.Height > 0 {
		state.declareStackDivider(panel, label, gap)
	}
}

// declareStackDivider declares the horizontal divider between two panels
// stacked in one column: the strip the user drags to change their shares.
func (state *State) declareStackDivider(panel sidePanel, label string, gap gfx.Rect) {
	id := hitDockStackDivider.At(int(panel))
	thickness := dockDividerHit
	across := gap.Height
	lead := (thickness - across) / 2
	strip := gap
	strip.Y, strip.Height = gap.Y-lead, thickness
	canvas := ui.Canvas()
	theme := state.Theme()
	focused := canvas != nil && canvas.FocusVisible() == id
	pressed := canvas != nil && canvas.Pressed() == id
	hovered := canvas != nil && canvas.Hovered() == id
	ui.Column().Absolute().Left(strip.X).Top(strip.Y).Width(strip.Width).Height(strip.Height).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleSeparator, Cursor: gfx.PointerCursorResizeVertical}).Children(func() {
		mark := func(offset, across, overshoot float32) (x, y, w, h float32) {
			return -overshoot, offset, strip.Width + 2*overshoot, across
		}
		if focused {
			ring := theme.Ring
			ring.Alpha *= 0.50
			x, y, w, h := mark(-1, thickness+2, 1)
			ui.Slot().Absolute().Left(x).Top(y).Width(w).Height(h).Radius(2).Background(ring)
		}
		x, y, w, h := mark(lead, across, 0)
		ui.Slot().Absolute().Left(x).Top(y).Width(w).Height(h).Background(state.pal.line)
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

// The drawer's content and its dismiss layer must leave the same top strip free.
func (state *State) panelDrawerInset() gfx.Insets {
	return gfx.Insets{Top: state.borderlessBarOverlap(0)}
}

func (state *State) panelDrawerBounds(panel sidePanel, extent float32, size gfx.Size) gfx.Rect {
	bounds := (gfx.Rect{Width: size.Width, Height: size.Height}).Inset(state.panelDrawerInset())
	switch state.panelEdge(panel) {
	case components.DockLeft:
		bounds.Width = extent
	case components.DockRight:
		bounds.X, bounds.Width = bounds.Width-extent, extent
	default:
		bounds.Height = min(extent, bounds.Height)
		bounds.Y = size.Height - bounds.Height
	}
	return bounds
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
	if edge == components.DockBottom {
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
	if !plan.docked(panel) {
		return false
	}
	column := state.panelStackColumnRect(plan, panel)
	partner, stacked := state.panelStackPartner(panel)
	for _, other := range workspaceDockOrder {
		if other == panel || !plan.docked(other) || state.panelEdge(other) != edge || (stacked && other == partner) {
			continue
		}
		otherColumn := state.panelStackColumnRect(plan, other)
		if edge == components.DockLeft && otherColumn.X < column.X-0.5 {
			return false
		}
		if edge == components.DockRight && otherColumn.Right() > column.Right()+0.5 {
			return false
		}
	}
	return true
}

// workspaceDockOrder is the order the panels of a workspace stand in from their
// edge inward.
var workspaceDockOrder = [...]sidePanel{
	sidePanelAssistant, sidePanelMonitor, sidePanelFiles, sidePanelNotes, sidePanelHistory, sidePanelProcesses, sidePanelContainers,
}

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
// one workspace: the assistant, the monitor, the files panel, the notes and the
// command history, from their edges inward in that order. Rank is who keeps a
// place in a narrow window: the files panel, then the assistant, the monitor,
// the notes and the history. What the plan leaves is the room of the
// workspace's panes.
func (state *State) workspaceDockPlan(workspace layoutcore.WorkspaceID, size gfx.Size) dockPlan {
	if state.borderless.enabled && workspace != 0 && (!state.terminalPage() || workspace != state.deck.ActiveWorkspace() || state.appLocked()) {
		// Size the covered terminal for its own chrome, not the covering page.
		borderless := state.borderlessWorkspace(workspace)
		frame := gfx.Rect{Width: size.Width, Height: size.Height}
		if state.terminalOnly {
			frame = (toolbarLayout{State: state}).fullWorkspacePixelBounds(size)
		}
		if !borderless {
			frame = frame.Inset(gfx.Insets{Left: state.verticalTabsColumn(size), Top: windowBarHeight})
		}
		session := state.workspaceActiveSessionID(workspace)
		available := state.commandsAvailableFor(session)
		commands := available && state.commands.shown && (!borderless || state.borderless.commands)
		if commands && state.commands.placement == commandsPlacementBottom {
			frame.Height -= commandsBottomHeight(state.commandsBottomRows(frame.Height))
		}
		if available && state.commands.composer.open && (!borderless || state.borderless.composer) && state.composerSessionFor(session) != nil {
			frame.Height -= state.commands.pins.reserve
			frame.Height -= state.commands.composer.heightForSpan(frame.Height * commandsMaxBarShare)
		}
		frame.Height = max(0, frame.Height)
		if !borderless {
			frame = (toolbarLayout{State: state, background: workspace}).withoutRails(frame, true)
		}
		room := state.windowDockPlanFor(workspace, frame).content
		if commands && state.commands.placement == commandsPlacementSide {
			room = state.withoutCommandsSidebar(room, state.commandsSidebarWidth(frame.Width, room.Width))
		}
		return state.workspaceDockPlanIn(workspace, size, room)
	}
	return state.workspaceDockPlanIn(workspace, size, state.baseWorkspacePixelBounds(size))
}

// workspaceDockPlanIn is workspaceDockPlan inside bounds, for the callers that
// already hold the window's content area.
func (state *State) workspaceDockPlanIn(workspace layoutcore.WorkspaceID, size gfx.Size, bounds gfx.Rect) dockPlan {
	context, _ := state.deck.Context(workspace)
	return state.workspaceDockPlanWith(workspace, size, bounds, state.ai.openWorkspaces[workspace] && !state.panelHiddenFor(sidePanelAssistant, workspace), context.MonitorOpen && !state.panelHiddenFor(sidePanelMonitor, workspace))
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
	if assistant && !state.sidePanelDetached(sidePanelAssistant) && !state.workspaceHasDesktop(workspace) && fits(sidePanelAssistant, size.Width >= aiDockAt) {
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
	if hasContext && context.Open && !state.panelHiddenFor(sidePanelFiles, workspace) && !state.sidePanelDetachedForWorkspace(sidePanelFiles, workspace) && fits(sidePanelFiles, size.Width >= contextDrawerAt) {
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
	if state.history.panel.open && !state.panelHiddenFor(sidePanelHistory, workspace) && fits(sidePanelHistory, bounds.Width >= historyPanelMinFrame || state.borderlessWorkspace(workspace)) && state.historyPanelAllowed(workspace) {
		spec := state.dockSpec(sidePanelHistory, state.historyPanelWidth(bounds.Width), bounds)
		if spec.Edge != components.DockBottom {
			spec.Min = min(historyPanelMinWidth, spec.Extent)
		}
		spec.Rank = 4
		level.add(sidePanelHistory, spec)
	}
	if state.dockedRemoteToolForWorkspace(workspace, remoteModeProcesses) != nil && !state.panelHiddenFor(sidePanelProcesses, workspace) && fits(sidePanelProcesses, size.Width >= contextDrawerAt) {
		spec := state.dockSpec(sidePanelProcesses, state.remotePanelPreferredWidth(sidePanelProcesses, bounds.Width), bounds)
		if spec.Edge != components.DockBottom {
			spec.Min = min(remotePanelMinWidth, spec.Extent)
		}
		spec.Rank = 5
		level.add(sidePanelProcesses, spec)
	}
	if state.dockedRemoteToolForWorkspace(workspace, remoteModeContainers) != nil && !state.panelHiddenFor(sidePanelContainers, workspace) && fits(sidePanelContainers, size.Width >= contextDrawerAt) {
		spec := state.dockSpec(sidePanelContainers, state.remotePanelPreferredWidth(sidePanelContainers, bounds.Width), bounds)
		if spec.Edge != components.DockBottom {
			spec.Min = min(remotePanelMinWidth, spec.Extent)
		}
		spec.Rank = 6
		level.add(sidePanelContainers, spec)
	}
	return level.solve(state, bounds, gfx.Size{Width: minPaneWidth, Height: minPaneHeight}, state.snapScale)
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
