package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

// Dragging a tab. Pressed on a tab and moved past a few pixels, a tab follows
// the pointer: over the tab strip it can be dropped between two tabs to move it;
// over the terminals of the tab on show it can be dropped on one side of a pane,
// which docks all of the dragged tab's panes beside that pane and removes the
// tab. A press that does not travel is the click it always was, and Escape
// cancels a drag. The drag changes nothing until it is dropped.
//
// The bar of a pane in a split tab can be dragged too, and dropped among the
// tabs: the pane leaves the split and becomes a tab of its own, its session and
// everything on its screen carried along, the reverse of docking a tab.

const (
	tabDragThreshold = float32(6)
	// dockZone is how far in from a pane's edge a pointer still chooses that edge.
	dockZone = float32(0.30)
)

type dockEdge uint8

const (
	dockNone dockEdge = iota
	dockLeft
	dockRight
	dockTop
	dockBottom
	// dockCenter is the middle of a pane: a drop there swaps two panes of one
	// workspace, and is no dock for a tab.
	dockCenter
)

func (edge dockEdge) axis() layoutcore.Axis {
	if edge == dockTop || edge == dockBottom {
		return layoutcore.Vertical
	}
	return layoutcore.Horizontal
}

func (edge dockEdge) placement() layoutcore.Placement {
	if edge == dockLeft || edge == dockTop {
		return layoutcore.Before
	}
	return layoutcore.After
}

// tabDrop is where a drag would land if it were dropped now.
type tabDrop struct {
	kind tabDropKind
	// boundary is the deck index a reorder drop goes into.
	boundary int
	// slot is the gap among the bar's tabs, settings included, the insertion
	// bar is drawn in; hasSlot reports whether the drop targets a strip gap.
	slot    int
	hasSlot bool
	pane    layoutcore.PaneID
	edge    dockEdge
	// moveUnit says the drop moves the dragged tab, or the whole group of tabs
	// it stands for, to stand before the tab at the deck index boundary, rather
	// than reordering it among tabs of its own group.
	moveUnit bool
	// hasGroupTarget says a horizontal tab reorder also assigns targetGroup
	// (0 for ungrouped). intoCollapsedGroup highlights a collapsed pill target.
	hasGroupTarget     bool
	targetGroup        layoutcore.TabGroupID
	intoCollapsedGroup layoutcore.TabGroupID
	// zone is what to highlight: the strip's insertion bar or the half of the
	// pane a dock would take.
	zone gfx.Rect
}

type tabDropKind uint8

const (
	dropNone tabDropKind = iota
	dropReorder
	dropDock
)

type tabDrag struct {
	pressed bool
	active  bool
	// settings says the drag carries the settings page's tab, which only moves
	// along this window's bar.
	settings bool
	// pinnedSFTP says the drag carries the pinned SFTP workspace tab, which can
	// be torn out into its own system window.
	pinnedSFTP bool
	// documentTab is the ID of a main-window document/note tab being dragged out.
	documentTab uint32
	workspace   layoutcore.WorkspaceID
	// pane is the pane of workspace being pulled out of its split; zero when the
	// drag carries a whole tab.
	pane layoutcore.PaneID
	// group is every tab of a server group dragged by its header; the first is
	// workspace. A group only moves among the groups of this window.
	group      []layoutcore.WorkspaceID
	tabGroupID layoutcore.TabGroupID
	title      string
	// color holds the tab's colour at the moment the drag began, so the preview
	// does not fall back to inheriting the connection's colour.
	color string
	// host is the connection the dragged tab shows, so its picture can follow
	// the pointer as it does on the tab; hasHost is false for a tab without one.
	host      Host
	hasHost   bool
	start, at gfx.Point
	drop      tabDrop
	// panes is how many panes the dragged tab brings.
	panes int
	// peer is the other window the pointer is over, if any; elsewhere outside
	// every window is a tear-off.
	peer *State
	// outside says the pointer is out of this window; screen is where it was
	// let go, for a tear-off.
	outside bool
	screen  gfx.Point
}

// tabDragPointer follows a press on a tab. It leaves the press alone until the
// pointer has moved, so a click still activates the tab.
func (state *State) tabDragPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	drag := &state.tabDrag
	switch event.Kind {
	case gfx.PointerDown:
		state.closeTabPreview()
		*drag = tabDrag{}
		if state.modal == modalNone && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
			event.Target == hitSettingsTab {
			*drag = tabDrag{pressed: true, settings: true, title: state.messages.NavSettings, start: gfx.Point{X: event.X, Y: event.Y}}
		} else if state.modal == modalNone && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
			event.Target == hitPinnedSFTP && !state.terminalOnly && state.options.OpenContentWindow != nil && !state.sftpWorkspaceDetached() {
			*drag = tabDrag{pressed: true, pinnedSFTP: true, title: state.messages.SFTPWindow.TabTitle, start: gfx.Point{X: event.X, Y: event.Y}}
		} else if state.modal == modalNone && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
			event.Target.Scope() == docTabList && !state.terminalOnly && state.options.OpenContentWindow != nil {
			docID := uint32(item(event.Target))
			if doc := state.documentTabByID(docID); doc != nil {
				*drag = tabDrag{pressed: true, documentTab: docID, title: state.documentTabTitle(doc), start: gfx.Point{X: event.X, Y: event.Y}}
			}
		} else if state.modal == modalNone && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
			event.Target.Scope() == hitTabList {
			id := layoutcore.WorkspaceID(item(event.Target))
			if event.ClickCount == 2 {
				if _, ok := state.workspaceTab(id); !ok {
					// A stale hit from before the tab closed is nobody's.
					return gfx.EventResult{}, false
				}
				switch state.tabDoubleClick {
				case tabDoubleClickTerminal:
					session, _ := state.tabSessionForWorkspace(id)
					return state.duplicateTerminalSession(session), true
				case tabDoubleClickRename:
					// A double click names the tab in place, as it does on a
					// split pane's bar below; the first click has already made
					// the tab the active one. The field's hit is declared by the
					// repaint this asks for, so focus is handed to it in the same
					// event rather than requested against a hit that does not
					// exist yet.
					state.beginTabInline(id)
					if state.tabInlineActive() {
						return gfx.EventResult{Handled: true, Repaint: true, Focus: hitTabInline}, true
					}
					return gfx.EventResult{Repaint: true}, true
				case tabDoubleClickClose:
					// Closing takes the close button's path, so a locked tab and
					// a session still running are asked about the same way.
					state.closeWorkspace(id)
					return gfx.EventResult{Handled: true, Repaint: true}, true
				case tabDoubleClickNone:
					return gfx.EventResult{Handled: true}, true
				default:
					if state.duplicateTab(id) {
						return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
					}
					return gfx.EventResult{Handled: true}, true
				}
			}
			for _, tab := range state.workspaceTabs {
				if tab.ID == id {
					*drag = tabDrag{pressed: true, workspace: id, title: state.tabLabel(tab), color: state.tabColor(tab), panes: tab.PaneCount, start: gfx.Point{X: event.X, Y: event.Y}}
					if session := state.tabSession(tab); session != nil {
						drag.host, drag.hasHost = session.host, true
					}
				}
			}
		} else if state.modal == modalNone && state.activeSection == sectionTerminal &&
			state.deck.PaneMaximized(state.deck.ActiveWorkspace()) &&
			(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
			event.ClickCount == 2 && event.Target.Scope() == hitWorkspaceFocusTab {
			pane, ok := state.deck.Pane(state.deck.ActiveWorkspace(), layoutcore.PaneID(item(event.Target)))
			if ok {
				if session, exists := state.sessionByIDPointer(uint32(pane.SessionID)); exists {
					state.openTerminalRename(session)
					return gfx.EventResult{Handled: true, Repaint: true}, true
				}
			}
		} else if pane, session, ok := state.paneBarAt(event); ok {
			if event.ClickCount == 2 && (session.term == nil || !session.term.find.open) {
				// A double click on the bar names the pane, as it does in a tab
				// strip or a file manager; the context menu is not the only way.
				state.openTerminalRename(session)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
			*drag = tabDrag{pressed: true, workspace: state.deck.ActiveWorkspace(), pane: pane, title: session.Title, panes: 1, start: gfx.Point{X: event.X, Y: event.Y}, host: session.host, hasHost: true, color: session.host.Color}
			if drag.title == "" {
				drag.title = session.Address
			}
		} else if state.modal == modalNone && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) &&
			state.tabOrientation == tabsHorizontal && event.Target.Scope() == hitTabGroupList {
			gid := layoutcore.TabGroupID(item(event.Target))
			if group, ok := state.deck.TabGroup(gid); ok {
				if members := state.deck.TabGroupMembers(gid, nil); len(members) > 0 {
					*drag = tabDrag{
						pressed:    true,
						workspace:  members[0],
						group:      members,
						tabGroupID: gid,
						title:      state.tabGroupDisplayName(group),
						color:      group.Color,
						start:      gfx.Point{X: event.X, Y: event.Y},
					}
				}
			}
		} else if state.modal == modalNone && (event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
			if members, title, ok := state.verticalTabGroupMembers(event.Target); ok {
				*drag = tabDrag{pressed: true, workspace: members[0], group: members, title: title, start: gfx.Point{X: event.X, Y: event.Y}}
			}
		}
		return gfx.EventResult{}, false
	case gfx.PointerMove:
		if !drag.pressed {
			return gfx.EventResult{}, false
		}
		at := gfx.Point{X: event.X, Y: event.Y}
		if !drag.active {
			dx, dy := at.X-drag.start.X, at.Y-drag.start.Y
			if dx*dx+dy*dy < tabDragThreshold*tabDragThreshold {
				return gfx.EventResult{}, false
			}
			drag.active = true
		}
		drag.at = at
		state.trackTabDrag(drag, event)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerUp:
		if !drag.pressed {
			return gfx.EventResult{}, false
		}
		finished := *drag
		*drag = tabDrag{}
		state.closeTabPreview()
		state.clearForeign(finished.peer)
		if !finished.active {
			return gfx.EventResult{}, false
		}
		state.trackTabDragEnd(&finished, event)
		state.dropTab(finished)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// trackTabDrag follows the pointer to a new place: it works out the drop in
// this window, or hands the drag to the window it is over, or notes that it has
// left every window.
func (state *State) trackTabDrag(drag *tabDrag, event gfx.PointerEvent) {
	if drag.settings {
		drag.outside, drag.peer = false, nil
		state.closeTabPreview()
		drag.drop = state.settingsTabDropAt(drag.at)
		return
	}
	if drag.pinnedSFTP || drag.documentTab != 0 {
		drag.outside = event.X < 0 || event.Y < 0 || event.X >= state.viewport.Width || event.Y >= state.viewport.Height
		drag.peer, drag.drop = nil, tabDrop{}
		drag.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
		if drag.outside {
			icon := moduleSFTPWorkspace.icon()
			if drag.documentTab != 0 {
				icon = moduleDocuments.icon()
			}
			state.followModuleDragPreview(icon, drag.title, state.messages.ModuleWindows.DragOutHint, drag.screen)
		} else {
			state.closeModuleDragPreview()
		}
		return
	}
	if drag.pane != 0 {
		// A pane only ever lands among this window's tabs.
		drag.outside, drag.peer = false, nil
		state.closeTabPreview()
		drag.drop = state.paneDropAt(drag.workspace, drag.pane, drag.at)
		return
	}
	drag.outside = event.X < 0 || event.Y < 0 || event.X >= state.viewport.Width || event.Y >= state.viewport.Height
	if len(drag.group) > 0 {
		drag.outside = false // a group of connections is never torn off or sent to another window
	}
	var peer *State
	if drag.outside && state.options.Group != nil {
		peer = state.options.Group.windowAt(state, gfx.Point{X: event.ScreenX, Y: event.ScreenY})
	}
	if peer != drag.peer {
		state.clearForeign(drag.peer)
		drag.peer = peer
	}
	state.followTabPreview(drag, gfx.Point{X: event.ScreenX, Y: event.ScreenY})
	switch {
	case peer != nil:
		drag.drop = tabDrop{}
		peer.showForeignDrag(drag, gfx.Point{X: event.ScreenX, Y: event.ScreenY})
	case drag.outside:
		drag.drop = tabDrop{}
	default:
		drag.drop = state.tabDropAt(drag.at, drag.workspace, drag.panes, drag.group)
	}
}

// tabPreview is the picture that follows a tab dragged out of every window.
type tabPreview struct {
	handle DragPreview
	// width is the width the tab ghost was last painted at, so the picture is
	// opened as wide as the one the drag has been showing inside the window.
	width float32
	// refused says the platform cannot show one, so the drag does not ask again.
	refused bool
}

// followTabPreview keeps the picture under the pointer while the drag is out of
// every window, and takes it away when the drag is back in one, since a window
// then draws the tab itself.
func (state *State) followTabPreview(drag *tabDrag, screen gfx.Point) {
	if !drag.outside || drag.peer != nil || len(drag.group) > 0 {
		state.closeTabPreview()
		return
	}
	preview := &state.tabPreview
	if state.options.OpenDragPreview == nil || preview.refused {
		return
	}
	width := preview.width
	if width == 0 {
		width = barTabMax
	}
	origin := gfx.Point{X: screen.X - width/2, Y: screen.Y - barTabHeight/2}
	if preview.handle != nil {
		preview.handle.MoveTo(origin)
		return
	}
	title, host, hasHost, color := drag.title, drag.host, drag.hasHost, drag.color
	handle, err := state.options.OpenDragPreview(gfx.Size{Width: width, Height: barTabHeight}, origin, func(canvas *gfx.Canvas, size gfx.Size) {
		state.drawTabGhost(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, title, host, hasHost, color)
	})
	if err != nil || handle == nil {
		preview.refused = true
		return
	}
	preview.handle = handle
}

func (state *State) closeTabPreview() {
	if state.tabPreview.handle != nil {
		state.tabPreview.handle.Close()
		state.tabPreview.handle = nil
	}
	state.closeModuleDragPreview()
}

// trackTabDragEnd settles the drop at the point of the release.
func (state *State) trackTabDragEnd(drag *tabDrag, event gfx.PointerEvent) {
	drag.at = gfx.Point{X: event.X, Y: event.Y}
	if drag.settings {
		drag.outside, drag.peer = false, nil
		drag.drop = state.settingsTabDropAt(drag.at)
		return
	}
	if drag.pinnedSFTP || drag.documentTab != 0 {
		drag.outside = event.X < 0 || event.Y < 0 || event.X >= state.viewport.Width || event.Y >= state.viewport.Height
		drag.peer, drag.drop = nil, tabDrop{}
		drag.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
		return
	}
	if drag.pane != 0 {
		drag.outside, drag.peer = false, nil
		drag.drop = state.paneDropAt(drag.workspace, drag.pane, drag.at)
		return
	}
	drag.outside = event.X < 0 || event.Y < 0 || event.X >= state.viewport.Width || event.Y >= state.viewport.Height
	if len(drag.group) > 0 {
		drag.outside = false
	}
	drag.peer = nil
	switch {
	case drag.outside && state.options.Group != nil:
		drag.peer = state.options.Group.windowAt(state, gfx.Point{X: event.ScreenX, Y: event.ScreenY})
		if drag.peer != nil {
			drag.drop = drag.peer.foreignDropAt(gfx.Point{X: event.ScreenX, Y: event.ScreenY}, drag.panes)
		}
		drag.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
	case drag.outside:
		drag.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
	default:
		drag.drop = state.tabDropAt(drag.at, drag.workspace, drag.panes, drag.group)
	}
}

// showForeignDrag marks this window as the one another window's tab is over.
func (state *State) showForeignDrag(from *tabDrag, screen gfx.Point) {
	state.foreign = tabDrag{active: true, title: from.title, color: from.color, host: from.host, hasHost: from.hasHost, panes: from.panes, outside: true}
	state.foreign.drop = state.foreignDropAt(screen, from.panes)
	if frame, ok := state.frame(); ok {
		state.foreign.at = gfx.Point{X: screen.X - frame.X, Y: screen.Y - frame.Y}
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) clearForeign(peer *State) {
	if peer != nil && peer.foreign.active {
		peer.foreign = tabDrag{}
		if peer.options.Invalidate != nil {
			peer.options.Invalidate()
		}
	}
}

func (state *State) horizontalTabSlot(position float32, limit int) int {
	strip := &state.tabStrip
	geometry := state.chrome.geometry
	if len(geometry.layoutWidths) == 0 {
		return min(max(int((position-strip.origin+strip.offset)/strip.pitch+0.5), 0), limit)
	}
	position += strip.offset - strip.origin
	for slot := 0; slot < limit; slot++ {
		if position < geometry.startAt(slot)+geometry.widthAt(slot)/2 {
			return slot
		}
	}
	return limit
}

func (state *State) horizontalTabBoundary(slot int) float32 {
	strip := &state.tabStrip
	return strip.origin - strip.offset + state.chrome.geometry.startAt(slot) - barGap/2
}

// foreignDropAt is where a tab of panes panes would land here if dropped at the
// screen point: docked beside a pane, among the tabs, or at the end of them.
func (state *State) foreignDropAt(screen gfx.Point, panes int) tabDrop {
	frame, ok := state.frame()
	if !ok {
		return tabDrop{}
	}
	at := gfx.Point{X: screen.X - frame.X, Y: screen.Y - frame.Y}
	if drop := state.tabDropAt(at, 0, panes, nil); drop.kind != dropNone {
		return drop
	}
	count := len(state.workspaceTabs)
	rows := count
	if state.verticalTabsGrouped() {
		rows = len(state.verticalTabs.grouped.rows)
	}
	x := state.tabStrip.origin - state.tabStrip.offset + float32(rows)*state.tabStrip.pitch - barGap/2
	if !state.tabStrip.vertical {
		x = state.horizontalTabBoundary(rows)
	}
	return tabDrop{kind: dropReorder, boundary: count, zone: state.tabInsertion(x)}
}

// tabInsertion is the bar that marks a gap among the tabs, centered on x and as
// tall as a tab.
func (state *State) tabInsertion(x float32) gfx.Rect {
	if state.tabStrip.vertical {
		area := state.tabStrip.area
		return gfx.Rect{X: area.X, Y: x - 1, Width: area.Width, Height: 2}
	}
	bar := state.chrome.geometry.row
	bar.X, bar.Width, bar.Height = x-1, 2, barTabHeight
	return bar
}

// tabDropArea is where a drop among the tabs is taken. Across the top the tabs
// span the width of the strip but any height of the window bar, so a drag that
// strays a few pixels above or below the row still reorders instead of tearing
// the tab out; in the sidebar it is the whole sidebar, header and footer included.
func (state *State) tabDropArea() gfx.Rect {
	if state.tabStrip.vertical {
		return state.verticalTabs.bounds
	}
	area := state.tabStrip.area
	return gfx.Rect{X: area.X, Width: area.Width, Height: windowBarHeight}
}

// tabDropAt works out where a drop at window point at would land. source is the
// tab being dragged within this window, or zero for one that comes from another
// window with panes panes. A non-empty unit is a whole server group, which can
// only be dropped among the tabs.
func (state *State) tabDropAt(at gfx.Point, source layoutcore.WorkspaceID, panes int, unit []layoutcore.WorkspaceID) tabDrop {
	strip := &state.tabStrip
	if pointInRect(at.X, at.Y, state.tabDropArea()) && strip.pitch > 0 {
		if state.verticalTabsGrouped() {
			return state.groupedVerticalTabDrop(at, source, unit)
		}
		positionOnAxis := at.X
		if strip.vertical {
			positionOnAxis = at.Y
		}
		if !strip.vertical {
			if state.hasHorizontalTabGroups() {
				return state.groupedHorizontalTabDrop(at, source, unit)
			}
			// The top strip carries workspace, file-manager and settings tabs in
			// one row, and workspaces always stand ahead of file managers. Clamp
			// the gap to the workspace prefix (including settings when it stands
			// there) so the drop mark matches where the tab actually lands.
			maxSlot := len(state.workspaceTabs)
			if place := state.settingsTabPlace(); place >= 0 && place <= maxSlot {
				maxSlot++
			}
			slot := state.horizontalTabSlot(positionOnAxis, maxSlot)
			if source != 0 {
				sourceSlot := state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(source)})
				if sourceSlot < 0 || slot == sourceSlot || slot == sourceSlot+1 {
					return tabDrop{}
				}
			}
			boundary := state.workspaceInsertIndex(slot, 0)
			x := state.horizontalTabBoundary(slot)
			return tabDrop{kind: dropReorder, boundary: boundary, slot: slot, hasSlot: true, zone: state.tabInsertion(x)}
		}
		count := len(state.workspaceTabs)
		boundary := min(max(int((positionOnAxis-strip.origin+strip.offset)/strip.pitch+0.5), 0), count)
		position := -1
		for index, tab := range state.workspaceTabs {
			if tab.ID == source {
				position = index
			}
		}
		if source != 0 && (position < 0 || boundary == position || boundary == position+1) {
			return tabDrop{}
		}
		x := strip.origin - strip.offset + float32(boundary)*strip.pitch - barGap/2
		return tabDrop{kind: dropReorder, boundary: boundary, zone: state.tabInsertion(x)}
	}
	if len(unit) > 0 {
		return tabDrop{}
	}
	workspaceID := state.deck.ActiveWorkspace()
	if state.activeSection != sectionTerminal || workspaceID == 0 || workspaceID == source {
		return tabDrop{}
	}
	if source != 0 && !state.deck.CanDock(workspaceID, source) ||
		source == 0 && len(state.deck.Panes(workspaceID, nil))+panes > state.workspacePanes() {
		return tabDrop{}
	}
	state.refreshWorkspaceViews()
	frame := state.workspacePixelBounds(state.viewport)
	for index := range state.panes {
		bounds := pixelBounds(frame, state.panes[index].Bounds)
		if !pointInRect(at.X, at.Y, bounds) {
			continue
		}
		edge, zone := dockZoneAt(at, bounds)
		if edge == dockNone {
			return tabDrop{}
		}
		return tabDrop{kind: dropDock, pane: state.panes[index].ID, edge: edge, zone: zone}
	}
	return tabDrop{}
}

// dockZoneAt picks the pane edge nearest to at, if at is within dockZone of it,
// and the half of bounds on that side.
func dockZoneAt(at gfx.Point, bounds gfx.Rect) (dockEdge, gfx.Rect) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return dockNone, gfx.Rect{}
	}
	fx, fy := (at.X-bounds.X)/bounds.Width, (at.Y-bounds.Y)/bounds.Height
	best, nearest := dockNone, dockZone
	for _, candidate := range [...]struct {
		edge     dockEdge
		distance float32
	}{{dockLeft, fx}, {dockRight, 1 - fx}, {dockTop, fy}, {dockBottom, 1 - fy}} {
		if candidate.distance < nearest {
			best, nearest = candidate.edge, candidate.distance
		}
	}
	half := gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width / 2, Height: bounds.Height / 2}
	switch best {
	case dockLeft:
		half.Height = bounds.Height
	case dockRight:
		half.X, half.Height = bounds.X+bounds.Width/2, bounds.Height
	case dockTop:
		half.Width = bounds.Width
	case dockBottom:
		half.Y, half.Width = bounds.Y+bounds.Height/2, bounds.Width
	default:
		return dockNone, gfx.Rect{}
	}
	return best, half
}

// dropTab carries out a drop.
func (state *State) dropTab(drag tabDrag) {
	if drag.settings {
		if drag.drop.kind == dropReorder && state.moveSettingsTab(drag.drop.slot) {
			state.activateSettingsTab()
		}
		return
	}
	if drag.pinnedSFTP {
		if drag.outside {
			drop := drag.screen
			state.detachSFTPWorkspaceAt(&drop)
		}
		return
	}
	if drag.documentTab != 0 {
		if drag.outside {
			if doc := state.documentTabByID(drag.documentTab); doc != nil {
				drop := drag.screen
				state.popOutDocumentTabAt(doc, &drop)
			}
		}
		return
	}
	if drag.pane != 0 {
		switch drag.drop.kind {
		case dropReorder:
			newPlace, hasNewPlace := state.settingsPlaceAfterWorkspaceDrop(drag.drop, 0)
			if state.undockPane(drag.workspace, drag.pane, drag.drop.boundary) && hasNewPlace {
				state.placeSettingsTab(newPlace)
			}
		case dropDock:
			state.movePaneBeside(drag.workspace, drag.pane, drag.drop)
		}
		return
	}
	if drag.outside {
		state.moveTabOut(drag)
		return
	}
	switch drag.drop.kind {
	case dropReorder:
		if drag.tabGroupID != 0 {
			if state.deck.MoveTabGroup(drag.tabGroupID, drag.drop.boundary) == nil {
				state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
				state.chrome.geometry.valid = false
				state.rebuildTabOptions()
				state.save()
			}
			return
		}
		if drag.drop.hasGroupTarget {
			wasActive := state.activeSection == sectionTerminal && state.deck.ActiveWorkspace() == drag.workspace
			if state.deck.MoveWorkspaceToSlot(drag.workspace, drag.drop.boundary, drag.drop.targetGroup) == nil {
				state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
				state.chrome.geometry.valid = false
				if state.tabOrientation == tabsHorizontal && !drag.outside {
					state.tabLanding = hitTabList.At(int(drag.workspace))
				}
				state.rebuildTabOptions()
				if drag.drop.intoCollapsedGroup != 0 {
					if wasActive {
						if neighbor := state.nearestVisibleWorkspaceOutsideGroup(drag.drop.intoCollapsedGroup); neighbor != 0 {
							state.activateWorkspace(neighbor)
						}
					}
				} else {
					state.activateWorkspace(drag.workspace)
				}
				state.save()
			}
			return
		}
		if state.verticalTabsGrouped() {
			if drag.drop.moveUnit {
				unit := drag.group
				if len(unit) == 0 {
					unit = []layoutcore.WorkspaceID{drag.workspace}
				}
				state.moveWorkspaceUnit(unit, drag.drop.boundary)
				state.rebuildTabOptions()
				if len(drag.group) == 0 {
					state.activateWorkspace(drag.workspace)
				}
				state.save()
				return
			}
			if state.reorderVerticalTabGroup(drag.workspace, drag.drop.boundary) {
				state.rebuildTabOptions()
				state.activateWorkspace(drag.workspace)
				state.save()
				return
			}
		}
		position := -1
		for index, tab := range state.workspaceTabs {
			if tab.ID == drag.workspace {
				position = index
			}
		}
		if position < 0 {
			return
		}
		final := drag.drop.boundary
		if final > position {
			final--
		}
		newPlace, hasNewPlace := state.settingsPlaceAfterWorkspaceDrop(drag.drop, drag.workspace)
		if state.deck.MoveWorkspace(drag.workspace, final) == nil {
			state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
			state.chrome.geometry.valid = false
			if state.tabOrientation == tabsHorizontal && !drag.outside {
				state.tabLanding = hitTabList.At(int(drag.workspace))
			}
			state.rebuildTabOptions()
			if hasNewPlace {
				state.placeSettingsTab(newPlace)
			}
			state.activateWorkspace(drag.workspace)
			state.save()
		}
	case dropDock:
		state.dockWorkspace(drag.workspace, drag.drop.pane, drag.drop.edge)
	}
}

// moveTabOut carries a tab dropped outside this window to the window under it,
// or to a window of its own where nothing is.
func (state *State) moveTabOut(drag tabDrag) {
	if drag.peer != nil {
		payload, ok := state.detachWorkspace(drag.workspace)
		if !ok {
			return
		}
		if drag.peer.attachPayload(payload, drag.drop) {
			if drag.peer.options.Raise != nil {
				drag.peer.options.Raise()
			}
			state.closeIfEmptied()
			return
		}
		state.attachPayload(payload, tabDrop{kind: dropReorder, boundary: len(state.workspaceTabs)})
		return
	}
	// The new window's top-left puts its tab strip under the pointer.
	state.tearOffTab(drag.workspace, gfx.Point{X: drag.screen.X - 120, Y: drag.screen.Y - windowBarHeight/2})
}

// tearOffCascade is how far a window opened from the menu sits from the one it
// came from, so the two do not lie exactly over each other.
const tearOffCascade = 32

// canTearOffTab says whether a tab can be moved to a window of its own from the
// menu. A window's only tab stays, since moving it would only swap one window
// for another.
func (state *State) canTearOffTab() bool {
	_, placed := state.windowFrameOnScreen()
	return state.options.TearOff != nil && state.options.Group != nil && placed && len(state.workspaceTabs) > 1
}

// windowFrameOnScreen is where this window is, in screen coordinates.
func (state *State) windowFrameOnScreen() (gfx.Rect, bool) {
	if state.frame == nil {
		return gfx.Rect{}, false
	}
	return state.frame()
}

// tearOffTab moves a tab into a window of its own whose top-left is at origin
// (screen coordinates). The sessions go on; if the window cannot be opened the
// tab goes back where it was.
func (state *State) tearOffTab(workspace layoutcore.WorkspaceID, origin gfx.Point) {
	if state.options.TearOff == nil || state.options.Group == nil {
		return
	}
	position, ok := state.workspaceTab(workspace)
	if !ok {
		return
	}
	payload, ok := state.detachWorkspace(workspace)
	if !ok {
		return
	}
	err := state.options.TearOff(origin, func(window *State) {
		window.attachPayload(payload, tabDrop{kind: dropReorder})
	})
	if err != nil {
		state.attachPayload(payload, tabDrop{kind: dropReorder, boundary: position})
		state.status = err.Error()
		return
	}
	state.closeIfEmptied()
}

// closeIfEmptied closes a window whose last tab was carried away, as a browser
// does, so that moving a tab never leaves an empty window behind.
func (state *State) closeIfEmptied() {
	if len(state.deck.Workspaces(nil)) == 0 && len(state.sessions) == 0 && state.options.CloseWindow != nil {
		state.options.CloseWindow()
	}
}

// dockWorkspace moves every pane of the src tab beside a pane of the tab on
// show, on the side edge names, and removes the src tab.
func (state *State) dockWorkspace(src layoutcore.WorkspaceID, target layoutcore.PaneID, edge dockEdge) bool {
	dst := state.deck.ActiveWorkspace()
	if dst == 0 || edge == dockNone {
		return false
	}
	sourceIdentity := state.workspaceIdentity(src)
	wasSingle := len(state.deck.Panes(dst, nil)) == 1 && !state.workspacePreservesTitle(dst)
	if _, err := state.deck.Dock(dst, src, target, edge.axis(), edge.placement()); err != nil {
		state.status = err.Error()
		return false
	}
	state.restoreWorkspaceIdentity(src, workspaceIdentity{})
	state.restoreWorkspaceIdentity(dst, mergeWorkspaceIdentities(state.workspaceIdentity(dst), sourceIdentity))
	if wasSingle && !state.workspacePreservesTitle(dst) {
		_ = state.deck.SetNamed(dst, false)
	}
	state.syncWorkspaceAutoTitle(dst)
	state.syncActiveSession()
	state.setActiveSection(sectionTerminal)
	state.rebuildTabOptions()
	state.refreshWorkspaceViews()
	state.fitWorkspaceTerminals(dst)
	state.fitSFTP(state.viewport)
	state.save()
	return true
}

// tabDragTearOff reports whether drag is a tab held outside every window, with
// nothing to join: letting go opens a window of its own.
func tabDragTearOff(drag *tabDrag) bool {
	return drag.active && !drag.settings && drag.outside && drag.peer == nil && len(drag.group) == 0
}

// tabDragEffective is the drag this window draws: its own while the pointer is
// inside it, else the drag another window handed over.
func (state *State) tabDragEffective() *tabDrag {
	drag := &state.tabDrag
	if tabDragTearOff(drag) {
		return drag
	}
	if !drag.active || drag.outside {
		drag = &state.foreign
	}
	if !drag.active {
		return nil
	}
	return drag
}

// cancelTabDrag lets go of a tab drag without dropping it. The existing Escape
// path and the paint guard that runs when a dialog or menu opens both use it.
func (state *State) cancelTabDrag() {
	state.closeTabPreview()
	state.tabDrag = tabDrag{}
}

// popupMenuOpen reports whether a popup menu owns the pointer. The workspace
// layout editor's own popover is not one of these; it hosts card drags and is
// tracked by workspaceCardDragHostOpen.
func (state *State) popupMenuOpen() bool {
	return !state.popups.owner.IsZero() ||
		state.tabMenu.open || state.tabPickerOpen || state.terminalMenu.open || state.hostMenu.open ||
		state.snippetMenu.open || state.localShellPicker.open || state.chipMenu.open || state.panelDockMenu.open
}

// dialogOrMenuOpen reports whether a dialog or a popup menu owns the pointer, so
// a drag still in flight has to let go of it.
func (state *State) dialogOrMenuOpen() bool {
	return state.modal != modalNone || state.popupMenuOpen()
}

// reconcileDragHosts lets go of drags whose surface no longer owns the pointer:
// a tab drag under any dialog or menu (as Escape does), the host grid's page
// drag, a toolbar drag under a dialog or menu, and a workspace card drag whose
// editor closed. Nothing is dropped; only the feedback goes away.
func (state *State) reconcileDragHosts() {
	menuOpen := state.dialogOrMenuOpen()
	if menuOpen {
		if state.tabDrag.active {
			state.cancelTabDrag()
		}
		if state.hostGridDrag.state.Dragging() {
			state.hostGridDrag.state.Cancel()
		}
		if state.toolbarDock.drag.active {
			state.toolbarDock.drag = toolbarDockDrag{}
		}
		state.panelDockDrag = panelDockDrag{}
	}
	if state.workspaceCardDrag.active && !state.workspaceCardDragHostOpen() {
		state.workspaceCardDrag = workspaceCardDrag{}
	}
}

// workspaceCardDragHostOpen says whether the surface a card drag started in is
// still the one on show. Runtime cards live in the workspace layout editor,
// template cards in the workspaces page, draft cards in the draft dialog.
func (state *State) workspaceCardDragHostOpen() bool {
	switch state.workspaceCardDrag.region.view {
	case workspaceCardsRuntime:
		return state.workspaceHeaderMenu == workspaceHeaderMenuLayout && !state.dialogOrMenuOpen()
	case workspaceCardsTemplate:
		return !state.dialogOrMenuOpen()
	case workspaceCardsDraft:
		return state.modal == modalWorkspaceDraft && !state.popupMenuOpen()
	}
	return false
}

// declareTabDragOverlays declares the drop mark, the dragged tab and the
// tear-off hint, with the window's tear-off border when the drag has left it.
// They are hitless elements of a page overlay on ui.LayerDrag: painted over the
// page and its chrome, below every menu, dialog and popover, taking none of the
// page's pointer or Tab order.
func (state *State) declareTabDragOverlays() {
	chrome := &state.chrome
	if chrome.tabDragDropDraw == nil {
		chrome.tabDragDropDraw = state.drawTabDragDrop
		chrome.tabDragGhostDraw = state.drawTabDragGhost
		chrome.tabDragHintDraw = state.drawTabDragHint
		chrome.tabDragEdgeDraw = state.drawTabDragEdge
	}
	drag := state.tabDragEffective()
	if drag == nil {
		return
	}
	canvas := ui.Canvas()
	if canvas == nil {
		return
	}
	viewport := state.windowRect()
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerDrag, Bounds: viewport}).Children(func() {
		slot := func(bounds gfx.Rect, draw func(*ui.DrawContext)) {
			if bounds.Width <= 0 || bounds.Height <= 0 {
				return
			}
			ui.Slot().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).Draw(draw)
		}
		tearOff := tabDragTearOff(drag)
		if tearOff {
			slot(viewport, chrome.tabDragEdgeDraw)
		}
		switch drag.drop.kind {
		case dropReorder, dropDock:
			slot(drag.drop.zone, chrome.tabDragDropDraw)
		}
		// The native preview, where the platform draws one, is the picture under
		// the pointer; the window then draws neither the tab nor the hint.
		if tearOff && (state.tabPreview.handle != nil || state.moduleWindows.dragPreview != nil) {
			return
		}
		width := tabGhostWidth(canvas, drag.title)
		state.tabPreview.width = width
		ghost := state.popupAt(canvas, viewport, gfx.Point{X: drag.at.X - width/2, Y: drag.at.Y - barTabHeight/2}, width, barTabHeight, 0)
		state.tabGhost = gfx.Point{X: ghost.X, Y: ghost.Y}
		slot(ghost, chrome.tabDragGhostDraw)
		if tearOff {
			hint := state.messages.TabTearOffHint
			hintWidth := canvas.TextWidthWeight(hint, metrics.FontSizeS, gfx.WeightMedium) + 24
			below := gfx.Point{X: ghost.X + ghost.Width/2 - hintWidth/2, Y: ghost.Y + ghost.Height + 6}
			if below.Y+barTabHeight > viewport.Y+viewport.Height {
				below.Y = ghost.Y - barTabHeight - 6
			}
			slot(state.popupAt(canvas, viewport, below, hintWidth, barTabHeight, 0), chrome.tabDragHintDraw)
		}
	})
}

// drawTabDragDrop paints where the drag would land, over the content on the
// drag overlay's band.
func (state *State) drawTabDragDrop(d *ui.DrawContext) {
	drag := state.tabDragEffective()
	if drag == nil {
		return
	}
	canvas, pal := d.Canvas, state.pal
	r := d.Rect
	switch drag.drop.kind {
	case dropReorder:
		color := pal.accent
		if drag.drop.targetGroup != 0 {
			if group, ok := state.deck.TabGroup(drag.drop.targetGroup); ok {
				color = tabGroupAccentColor(group.Color)
			}
		}
		canvas.Rounded(r, 1, color)
	case dropDock:
		// A translucent wash with four thin edges: RoundedBorder paints its border
		// colour as a solid rectangle under the fill, which would hide the
		// terminal this marks.
		canvas.Fill(r, withAlpha(pal.accent, 0.18))
		canvas.Fill(gfx.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: 2}, pal.accent)
		canvas.Fill(gfx.Rect{X: r.X, Y: r.Y + r.Height - 2, Width: r.Width, Height: 2}, pal.accent)
		canvas.Fill(gfx.Rect{X: r.X, Y: r.Y, Width: 2, Height: r.Height}, pal.accent)
		canvas.Fill(gfx.Rect{X: r.X + r.Width - 2, Y: r.Y, Width: 2, Height: r.Height}, pal.accent)
	}
}

// drawTabDragGhost paints the tab under the pointer, over the content on the
// drag overlay's band.
func (state *State) drawTabDragGhost(d *ui.DrawContext) {
	drag := state.tabDragEffective()
	if drag == nil {
		return
	}
	if drag.pinnedSFTP {
		state.drawModuleDragGhost(d.Canvas, d.Rect, moduleSFTPWorkspace.icon(), drag.title, "")
		return
	}
	if drag.documentTab != 0 {
		state.drawModuleDragGhost(d.Canvas, d.Rect, moduleDocuments.icon(), drag.title, "")
		return
	}
	if drag.tabGroupID != 0 {
		state.drawTabGroupGhost(d.Canvas, d.Rect, drag.title, drag.color, len(drag.group))
		return
	}
	state.drawTabGhost(d.Canvas, d.Rect, drag.title, drag.host, drag.hasHost, drag.color)
}

// drawTabDragHint paints what letting go does, under the dragged tab and over
// the content on the drag overlay's band.
func (state *State) drawTabDragHint(d *ui.DrawContext) {
	pal := state.pal
	d.Canvas.Rounded(d.Rect, radius.item, pal.accent)
	d.Canvas.LabelCenter(state.messages.TabTearOffHint, d.Rect,
		gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.onAccent})
}

// tabGhostWidth is how wide the dragged tab is drawn: the room a tab spends
// around its name (the picture, the close button and the padding between them)
// and the name itself.
func tabGhostWidth(canvas *gfx.Canvas, title string) float32 {
	return min(barTabMax, max(canvas.TextWidthWeight(title, metrics.FontSizeS, gfx.WeightMedium)+62, barTabMin))
}

// drawTabGhost draws a tab in bounds as the active tab of the bar looks.
func (state *State) drawTabGhost(canvas *gfx.Canvas, bounds gfx.Rect, title string, host Host, hasHost bool, color string) {
	pal := state.pal
	fill := tabFill(pal, pal.tabActive, color, true)
	canvas.RoundedBorder(bounds, radius.item, 1, tabBorderColor(pal, color, true), fill)
	badge := gfx.Rect{X: bounds.X + 4, Y: bounds.Y + (bounds.Height-20)/2, Width: 20, Height: 20}
	if hasHost {
		state.paintHostCatalogIcon(canvas, host, badge, fill)
	} else {
		canvas.DrawIcon(lucideIcons[iconTerminal], badge, pal.muted)
	}
	closeSide := float32(20)
	close := gfx.Rect{X: bounds.X + bounds.Width - 3 - closeSide, Y: bounds.Y + (bounds.Height-closeSide)/2, Width: closeSide, Height: closeSide}
	text := gfx.Rect{X: badge.X + badge.Width + 7, Y: bounds.Y, Width: max(close.X-4-(badge.X+badge.Width+7), 0), Height: bounds.Height}
	canvas.Label(canvas.FitLine(title, metrics.FontSizeS, gfx.WeightMedium, text.Width), text,
		gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.text})
	icon := gfx.Rect{X: close.X + 3, Y: close.Y + 3, Width: 14, Height: 14}
	canvas.DrawIcon(lucideIcons[iconClose], icon, pal.text)
}

// drawTabDragEdge tells a drag that has left every window that letting go opens
// a window of its own. The pointer is out of this window, where nothing can be
// drawn, so the window shows it at its edge: the border lights up. The tab and
// what releasing does are hitless page elements at the edge nearest the pointer.
func (state *State) drawTabDragEdge(d *ui.DrawContext) {
	canvas, viewport := d.Canvas, d.Rect
	pal := state.pal
	// The window's corners are round, so the line turns with them; four straight
	// sides would stop short of every corner.
	const width, overlap = tearOffEdge, float32(0.5)
	const r = windowCornerRadius
	x, y, right, bottom := viewport.X, viewport.Y, viewport.X+viewport.Width, viewport.Y+viewport.Height
	line := pal.accent
	canvas.Fill(gfx.Rect{X: x + r - overlap, Y: y, Width: max(viewport.Width-2*r+2*overlap, 0), Height: width}, line)
	canvas.Fill(gfx.Rect{X: x + r - overlap, Y: bottom - width, Width: max(viewport.Width-2*r+2*overlap, 0), Height: width}, line)
	canvas.Fill(gfx.Rect{X: x, Y: y + r - overlap, Width: width, Height: max(viewport.Height-2*r+2*overlap, 0)}, line)
	canvas.Fill(gfx.Rect{X: right - width, Y: y + r - overlap, Width: width, Height: max(viewport.Height-2*r+2*overlap, 0)}, line)
	style := gfx.PathStyle{Stroke: line, StrokeWidth: width}
	canvas.DrawPath(tearOffCorners[0], gfx.Rect{X: x, Y: y, Width: r, Height: r}, style)
	canvas.DrawPath(tearOffCorners[1], gfx.Rect{X: right - r, Y: y, Width: r, Height: r}, style)
	canvas.DrawPath(tearOffCorners[2], gfx.Rect{X: x, Y: bottom - r, Width: r, Height: r}, style)
	canvas.DrawPath(tearOffCorners[3], gfx.Rect{X: right - r, Y: bottom - r, Width: r, Height: r}, style)
}

const (
	tearOffEdge        = float32(2)
	windowCornerRadius = float32(10)
)

// tearOffCorners are the arcs that carry that line round the window's four
// corners (top-left, top-right, bottom-left, bottom-right), as strokes whose
// centerline runs half the line's width inside the window's edge. Built once:
// they are painted every frame and must not allocate.
var tearOffCorners = func() [4]gfx.Path {
	const r, k = windowCornerRadius, 0.5522847
	const c = r - tearOffEdge/2 // radius of the centerline
	return [4]gfx.Path{
		// Each box is r x r with the arc's circle centered on the corner of the box
		// that lies inside the window.
		gfx.NewPath(r, r, gfx.MoveTo(r, r-c), gfx.CubicTo(r-c*k, r-c, r-c, r-c*k, r-c, r)),
		gfx.NewPath(r, r, gfx.MoveTo(c, r), gfx.CubicTo(c, r-c*k, c*k, r-c, 0, r-c)),
		gfx.NewPath(r, r, gfx.MoveTo(r, c), gfx.CubicTo(r-c*k, c, r-c, c*k, r-c, 0)),
		gfx.NewPath(r, r, gfx.MoveTo(c, 0), gfx.CubicTo(c, c*k, c*k, c, 0, c)),
	}
}()

// paneBarAt finds the bar of a pane in a split tab under a press on the pane's
// own ground. Only the bar starts a drag; the terminal below it keeps selecting
// text.
func (state *State) paneBarAt(event gfx.PointerEvent) (layoutcore.PaneID, *Session, bool) {
	if (state.deck.PaneMaximized(state.deck.ActiveWorkspace()) && event.ClickCount != 2) ||
		(event.Button != gfx.PointerButtonPrimary && event.Button != gfx.PointerButtonNone) {
		return 0, nil, false
	}
	return state.paneBarUnder(event)
}

// paneBarUnder finds the pane whose bar event is over, whatever the button.
func (state *State) paneBarUnder(event gfx.PointerEvent) (layoutcore.PaneID, *Session, bool) {
	if state.modal != modalNone || state.activeSection != sectionTerminal || event.Target.Scope() != hitPaneActivateList {
		return 0, nil, false
	}
	state.refreshWorkspaceViews()
	index := item(event.Target)
	if len(state.panes) < 2 || index >= len(state.panes) {
		return 0, nil, false
	}
	pane := state.panes[index]
	bounds := pixelBounds(state.workspacePixelBounds(state.viewport), pane.Bounds)
	bounds.Height = min(bounds.Height, infoBarHeight)
	if !pointInRect(event.X, event.Y, bounds) {
		return 0, nil, false
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok {
		return 0, nil, false
	}
	return pane.ID, session, true
}

// paneDropAt is where a pane dragged to window point at would land: among the
// tabs, or beside another pane of its own workspace.
func (state *State) paneDropAt(workspace layoutcore.WorkspaceID, source layoutcore.PaneID, at gfx.Point) tabDrop {
	if drop := state.paneUndockDropAt(at); drop.kind != dropNone {
		return drop
	}
	if state.activeSection != sectionTerminal || state.workspaceSinglePaneView(workspace) || state.deck.ActiveWorkspace() != workspace {
		return tabDrop{}
	}
	state.refreshWorkspaceViews()
	frame := state.workspacePixelBounds(state.viewport)
	for index := range state.panes {
		pane := state.panes[index]
		bounds := pixelBounds(frame, pane.Bounds)
		if pane.ID == source || !pointInRect(at.X, at.Y, bounds) {
			continue
		}
		edge, zone := dockZoneAt(at, bounds)
		if edge == dockNone {
			edge, zone = dockCenter, bounds
		}
		return tabDrop{kind: dropDock, pane: pane.ID, edge: edge, zone: zone}
	}
	return tabDrop{}
}

// movePaneBeside docks a pane against another pane's edge. The pane keeps its
// session, connection and screen; only the split tree changes.
func (state *State) movePaneBeside(workspace layoutcore.WorkspaceID, paneID layoutcore.PaneID, drop tabDrop) {
	var err error
	if drop.edge == dockCenter {
		err = state.deck.SwapPanes(workspace, paneID, drop.pane)
	} else {
		err = state.deck.Move(workspace, paneID, drop.pane, drop.edge.axis(), defaultPaneRatio, drop.edge.placement())
	}
	if err != nil {
		state.status = err.Error()
		return
	}
	state.activatePane(workspace, paneID)
	state.workspaceViewCacheID = 0
	state.rebuildManagedWorkspace(workspace)
}

// paneUndockDropAt is where a pane dragged to window point at would become a
// tab: among the tabs, and nowhere else.
func (state *State) paneUndockDropAt(at gfx.Point) tabDrop {
	if state.tabStrip.pitch <= 0 || !pointInRect(at.X, at.Y, state.tabDropArea()) ||
		len(state.workspaceTabs) >= layoutcore.MaxWorkspaces {
		return tabDrop{}
	}
	drop := state.tabDropAt(at, 0, 1, nil)
	if drop.kind != dropReorder {
		return tabDrop{}
	}
	return drop
}

// undockPane makes a pane of a split tab a tab of its own at index among the
// tabs. The pane keeps its session, and with it the screen and scrollback.
func (state *State) undockPane(workspace layoutcore.WorkspaceID, paneID layoutcore.PaneID, index int) bool {
	pane, ok := state.deck.Pane(workspace, paneID)
	if !ok {
		return false
	}
	title := ""
	customTitle := false
	if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok {
		title = session.Title
		customTitle = session.customTitle
	}
	id, err := state.deck.Undock(workspace, paneID, title, index)
	if err != nil {
		state.status = err.Error()
		return false
	}
	if customTitle {
		_ = state.deck.SetNamed(id, true)
	}
	state.syncWorkspaceAutoTitle(workspace)
	state.nameCollapsedWorkspace(workspace)
	state.syncActiveSession()
	state.setActiveSection(sectionTerminal)
	state.rebuildTabOptions()
	state.refreshWorkspaceViews()
	state.fitWorkspaceTerminals(workspace)
	state.fitWorkspaceTerminals(id)
	state.fitSFTP(state.viewport)
	state.save()
	return true
}

// settingsTabDropAt is where the settings tab would land if it were let go at
// window point at: a gap among every tab of the top strip, settings included.
func (state *State) settingsTabDropAt(at gfx.Point) tabDrop {
	strip := &state.tabStrip
	if strip.pitch <= 0 || !pointInRect(at.X, at.Y, state.tabDropArea()) {
		return tabDrop{}
	}
	if state.hasHorizontalTabGroups() {
		items := state.horizontalBarItems()
		bestSlot := -1
		bestDist := float32(1e9)
		settingsVisual := -1
		for i, it := range items {
			if it.kind == barItemSettings {
				settingsVisual = i
				break
			}
		}
		if settingsVisual < 0 {
			return tabDrop{}
		}
		for s := 0; s <= len(items); s++ {
			if s > 0 && s < len(items) && items[s].kind == barItemWorkspace && items[s].workspace.GroupID != 0 {
				continue
			}
			x := state.horizontalTabBoundary(s)
			dist := at.X - x
			if dist < 0 {
				dist = -dist
			}
			if dist < bestDist {
				bestDist = dist
				bestSlot = s
			}
		}
		if bestSlot < 0 || bestSlot == settingsVisual || bestSlot == settingsVisual+1 {
			return tabDrop{}
		}
		// Map visual top-level slot to logical windowTab slot.
		logicalSlot := 0
		for i := 0; i < bestSlot; i++ {
			switch items[i].kind {
			case barItemGroupPill:
				if items[i].group.Collapsed {
					logicalSlot += items[i].groupCount
				}
			default:
				logicalSlot++
			}
		}
		return tabDrop{kind: dropReorder, slot: logicalSlot, zone: state.tabInsertion(state.horizontalTabBoundary(bestSlot))}
	}
	count := state.windowTabCount()
	slot := state.horizontalTabSlot(at.X, count)
	place := state.settingsTabPlace()
	if place < 0 || slot == place || slot == place+1 {
		return tabDrop{}
	}
	x := state.horizontalTabBoundary(slot)
	return tabDrop{kind: dropReorder, slot: slot, zone: state.tabInsertion(x)}
}
