package workbench

import (
	"slices"

	layoutcore "motty/internal/workspace"
)

const defaultPaneRatio = float32(0.5)

// FractionBounds describes a rectangle within the terminal content area. Every
// component is in the inclusive zero-to-one coordinate space; it is independent
// of pixels, DPI, and Viva geometry types.
type FractionBounds struct {
	X      float32
	Y      float32
	Width  float32
	Height float32
}

// Pane is one workspace leaf and its deterministic fractional bounds. A zero
// SessionID is an empty pane waiting for a host selection.
type Pane struct {
	ID        layoutcore.PaneID
	SessionID uint32
	Bounds    FractionBounds
	Active    bool
}

// PaneSplit is one divider and the full bounds it divides. NodeID is the stable
// event identity accepted by SetPaneRatio while the split remains live.
type PaneSplit struct {
	NodeID layoutcore.NodeID
	Axis   layoutcore.Axis
	Ratio  float32
	Bounds FractionBounds
}

// Panes appends panes from the active workspace in visual order.
func (state *State) Panes(dst []Pane) []Pane {
	workspaceID, layout := state.activeWorkspaceLayout()
	if layout == nil || layout.Root() == 0 {
		return dst
	}
	// Keep every leaf in reading order. Only the visible subtree starts
	// with non-empty bounds, so other tabs have no paint or hit targets.
	root := state.workspaceViewRoot(workspaceID, layout, state.deck.ActivePane(workspaceID))
	return state.appendWorkspacePanes(dst, workspaceID, layout, layout.Root(), root, FractionBounds{})
}

// workspaceViewRoot is the subtree that fills the content area for a pane.
func (state *State) workspaceViewRoot(id layoutcore.WorkspaceID, layout *layoutcore.Layout, pane layoutcore.PaneID) layoutcore.NodeID {
	if state.workspaceTabbed(id) {
		return layout.TabRoot(layoutcore.SessionID(pane))
	}
	return layout.Root()
}

// PaneSplits appends the dividers of the visible subtree in visual order.
func (state *State) PaneSplits(dst []PaneSplit) []PaneSplit {
	workspaceID, layout := state.activeWorkspaceLayout()
	if layout == nil || layout.Root() == 0 || state.deck.PaneMaximized(workspaceID) {
		return dst
	}
	root := state.workspaceViewRoot(workspaceID, layout, state.deck.ActivePane(workspaceID))
	return state.appendWorkspaceSplits(dst, layout, root, FractionBounds{Width: 1, Height: 1})
}

// SplitPane moves an existing session pane beside another existing session.
// New empty panes are created by splitActivePane.
func (state *State) SplitPane(target, session uint32, axis layoutcore.Axis, placement layoutcore.Placement) error {
	targetWorkspace, targetPane, targetOK := state.deck.PaneForSession(layoutcore.SessionID(target))
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(session))
	if !targetOK {
		return layoutcore.ErrTargetNotFound
	}
	if !ok {
		return layoutcore.ErrSessionNotFound
	}
	if targetWorkspace != workspaceID {
		return layoutcore.ErrInvalidPlacement
	}
	if err := state.deck.Move(workspaceID, paneID, targetPane, axis, defaultPaneRatio, placement); err != nil {
		return err
	}
	state.syncActiveSession()
	state.setActiveSection(sectionTerminal)
	state.syncMonitorTarget()
	return nil
}

// MovePane moves an existing session pane while preserving its Pane ID.
func (state *State) MovePane(session, target uint32, axis layoutcore.Axis, ratio float32, placement layoutcore.Placement) error {
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(session))
	targetWorkspace, targetPane, targetOK := state.deck.PaneForSession(layoutcore.SessionID(target))
	if !ok {
		return layoutcore.ErrSessionNotFound
	}
	if !targetOK {
		return layoutcore.ErrTargetNotFound
	}
	if workspaceID != targetWorkspace {
		return layoutcore.ErrInvalidPlacement
	}
	if err := state.deck.Move(workspaceID, paneID, targetPane, axis, ratio, placement); err != nil {
		return err
	}
	state.syncActiveSession()
	state.setActiveSection(sectionTerminal)
	state.syncMonitorTarget()
	return nil
}

// SetPaneRatio updates one active-workspace divider without rebuilding it.
func (state *State) SetPaneRatio(split layoutcore.NodeID, ratio float32) error {
	workspaceID := state.deck.ActiveWorkspace()
	if workspaceID == 0 {
		return layoutcore.ErrInvalidNode
	}
	var bounds FractionBounds
	cached := state.workspaceViewCacheID == workspaceID
	if cached {
		cached = false
		for index := range state.paneSplits {
			if state.paneSplits[index].NodeID == split {
				bounds = state.paneSplits[index].Bounds
				cached = true
				break
			}
		}
	}
	if err := state.deck.SetRatio(workspaceID, split, ratio); err != nil {
		return err
	}
	if !cached {
		return nil
	}
	layout, ok := state.deck.Layout(workspaceID)
	if !ok || !state.updateCachedPaneSubtree(layout, split, bounds) {
		return nil
	}
	if revision, ok := state.deck.Revision(workspaceID); ok {
		state.workspaceViewRevision = revision
	}
	return nil
}

func (state *State) updateCachedPaneSubtree(layout *layoutcore.Layout, nodeID layoutcore.NodeID, bounds FractionBounds) bool {
	node, ok := layout.Node(nodeID)
	if !ok {
		return false
	}
	if node.Kind == layoutcore.KindLeaf {
		paneID := layoutcore.PaneID(node.Session)
		for index := range state.panes {
			if state.panes[index].ID == paneID {
				state.panes[index].Bounds = bounds
				return true
			}
		}
		return false
	}
	for index := range state.paneSplits {
		if state.paneSplits[index].NodeID == nodeID {
			state.paneSplits[index].Axis = node.Axis
			state.paneSplits[index].Ratio = node.Ratio
			state.paneSplits[index].Bounds = bounds
			first, second := splitFractionBounds(bounds, node.Axis, node.Ratio)
			return state.updateCachedPaneSubtree(layout, node.First, first) &&
				state.updateCachedPaneSubtree(layout, node.Second, second)
		}
	}
	return false
}

// ActivatePane makes the pane containing session the workspace target.
func (state *State) ActivatePane(session uint32) bool {
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(session))
	if !ok || !state.activatePane(workspaceID, paneID) {
		return false
	}
	return true
}

// restoreEmptyPaneActive finds an empty pane (SessionID==0) in the active
// workspace and activates it. Called after the host-editor modal closes so
// the New-Tab-Page paint returns instead of only a small "New tab" label.
func (state *State) restoreEmptyPaneActive() {
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		return
	}
	var scratch [layoutcore.MaxPanes]layoutcore.Pane
	for _, p := range state.deck.Panes(workspace, scratch[:0]) {
		if p.SessionID == 0 {
			state.deck.ActivatePane(workspace, p.ID)
			state.syncActiveSession()
			return
		}
	}
}

// restoreAfterHostDialog closes the host-edit modal and restores whatever was
// open underneath it: a prompt that waited for the dialog, then the connect
// picker (command palette in connect mode), or nothing.
func (state *State) restoreAfterHostDialog() {
	if state.adoptNewProxyHost() {
		return
	}
	state.modal = modalNone
	// A prompt that arrived while the dialog was up could not open; it takes
	// precedence over the picker, which the answer may well replace.
	state.showNextPrompt()
	if state.modal == modalNone && state.commandPalette.connect {
		// Came from the new-tab connect picker: rebuild it so edited/added
		// hosts show up (refreshCommandPalette caches on search query). The
		// empty pane the picker was opened on stays active so the New-Tab page
		// still paints underneath it.
		state.modal = modalCommandPalette
		state.rebuildCommandPalette()
		state.restoreEmptyPaneActive()
	}
}

func (state *State) activatePane(workspaceID layoutcore.WorkspaceID, paneID layoutcore.PaneID) bool {
	previous := state.deck.ActivePane(workspaceID)
	previousSession := state.activeSessionID
	if !state.deck.ActivatePane(workspaceID, paneID) {
		return false
	}
	state.syncActiveSession()
	state.setActiveSection(sectionTerminal)
	state.syncMonitorTarget()
	if previous != paneID {
		// The candidate list belongs to the terminal that opened it.
		state.closeCompletionList()
		// So does find mode: the bar belongs to one pane, and a search left open
		// on a pane that lost focus would reappear on a session the user is no
		// longer searching.
		state.closePaneFind(workspaceID, previous)
	}
	if previous != paneID && state.viewport.Width > 0 && state.viewport.Height > 0 {
		state.fitWorkspaceTerminals(workspaceID)
		state.fitSFTP(state.viewport)
	}
	state.refreshActivatedFiles(previousSession)
	return true
}

func (state *State) activateWorkspace(id layoutcore.WorkspaceID) bool {
	previousSession := state.activeSessionID
	if !state.deck.ActivateWorkspace(id) {
		return false
	}
	if state.tabOrientation == tabsHorizontal {
		if gid := state.deck.WorkspaceGroup(id); gid != 0 {
			if group, ok := state.deck.TabGroup(gid); ok && group.Collapsed {
				_ = state.deck.SetTabGroupCollapsed(gid, false)
				state.chrome.geometry.valid = false
			}
		}
	}
	state.workspaceHeaderMenu = workspaceHeaderMenuNone
	state.workspaceCardDrag = workspaceCardDrag{}
	state.syncActiveSession()
	state.markWorkspaceProgramStatusSeen(id)
	state.setActiveSection(sectionTerminal)
	state.syncMonitorTarget()
	state.closeCompletionList()
	if state.viewport.Width > 0 && state.viewport.Height > 0 {
		state.reconcileWorkspacePanels(state.viewport, 0)
		state.fitWorkspaceTerminals(id)
		state.fitSFTP(state.viewport)
	}
	state.refreshActivatedFiles(previousSession)
	state.requestActiveWorkspaceFocus()
	return true
}

// requestActiveWorkspaceFocus returns keyboard focus to the active workspace's
// terminal or remote desktop after activating a workspace tab. Switching to
// another tab mounts a new terminal control that auto-focuses, whereas clicking
// the already-active tab moves focus to the tab hit without remounting the
// terminal; requesting focus here keeps both paths consistent.
func (state *State) requestActiveWorkspaceFocus() {
	if state.tabInlineActive() {
		return
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.restored || state.showsProgress(session) {
		return
	}
	if session.term != nil && session.term.find.open {
		return
	}
	if focus := state.activeTerminalFocusHit(); !focus.IsZero() {
		state.pendingFocus = focus
	}
}

// leaveTerminalSection stops broadcasting when the terminal page is left by a
// path that changes the section directly.
func (state *State) leaveTerminalSection() {
	state.clearBroadcast()
}

// cycleWorkspace moves to the tab delta places along the tab bar, wrapping at
// either end, and reports whether it moved. With one tab there is nowhere to go.
func (state *State) cycleWorkspace(delta int) bool {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	tabs := state.visualWorkspaceTabs()
	count := len(tabs)
	if count < 2 {
		return false
	}
	current := state.deck.ActiveWorkspace()
	index := slices.IndexFunc(tabs, func(workspace layoutcore.WorkspaceInfo) bool { return workspace.ID == current })
	if index < 0 {
		index = 0
	}
	return state.activateTab((index + delta%count + count) % count)
}

// activateTab makes the index-th tab of the tab bar the active one.
func (state *State) activateTab(index int) bool {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	tabs := state.visualWorkspaceTabs()
	if index < 0 || index >= len(tabs) || !state.activateWorkspace(tabs[index].ID) {
		return false
	}
	state.save()
	return true
}

func (state *State) syncActiveSession() {
	workspaceID := state.deck.ActiveWorkspace()
	if state.noteSidebarWorkspace != workspaceID {
		if v := state.noteSidebars[state.noteSidebarWorkspace]; v != nil {
			v.stopCapture()
			state.noteSidebarFocusBack = v.open
			v.content.query.Unmark()
		}
		state.noteSidebarWorkspace = workspaceID
	}
	paneID := state.deck.ActivePane(workspaceID)
	state.syncCachedWorkspacePane(workspaceID, paneID)
	pane, ok := state.deck.Pane(workspaceID, paneID)
	if !ok {
		state.activeSessionID = 0
		state.syncDetachedModules()
		state.syncTerminalFocus()
		return
	}
	previous := state.activeSessionID
	state.activeSessionID = uint32(pane.SessionID)
	state.ensureContextSFTP()
	if previous != state.activeSessionID {
		state.muxTerminalSwitched()
	}
	state.syncDetachedModules()
	state.syncTerminalFocus()
}

// syncCachedWorkspacePane keeps the tab strip's workspace snapshots aligned
// with the deck. Pane activation already repaints, but without this update tab
// labels and system badges keep reading the pane that was active when the tab
// list was last rebuilt.
func (state *State) syncCachedWorkspacePane(workspaceID layoutcore.WorkspaceID, paneID layoutcore.PaneID) {
	for index := range state.workspaceTabs {
		if state.workspaceTabs[index].ID == workspaceID {
			state.workspaceTabs[index].ActivePane = paneID
			return
		}
	}
}

// ensureContextSFTP opens the file list for the session the files panel follows
// when the panel is up but has no list yet: after a restart that reconnected the
// session, or after moving to a session that was connected without it.
func (state *State) ensureContextSFTP() {
	if !state.sidePanelDetached(sidePanelFiles) {
		context, ok := state.deck.Context(state.deck.ActiveWorkspace())
		if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
			return
		}
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		if view := session.files; view == nil || !view.local && view.worker == nil {
			state.openSFTP(session) // a session that is not connected is left alone
		}
	}
}

// refreshReturnedLocalFiles reads the folder of a local files panel again as
// the workspace comes back from another page. Nothing watches that folder, so
// what changed on disk while the panel was hidden shows up here once, on the
// way back, the way the remote side reads its folder again when it reattaches
// its worker. It must not run from syncActiveSession: that runs on every paint.
func (state *State) refreshReturnedLocalFiles() {
	context, ok := state.deck.Context(state.deck.ActiveWorkspace())
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		return
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil && session.files.local {
		_ = state.refreshLocalDirectory(session.files)
	}
}

// refreshActivatedFiles re-reads the folder of the files panel that starts
// following another terminal, as a tab or pane switch brings it back on
// screen. The panel was hidden while the other terminal was in front, so the
// rows it kept may name files the server, or this computer, no longer has. As
// on window activation, the shown rows, the selection and the scroll position
// stay until the newer listing lands. A switch that leaves the same terminal in
// front refreshes nothing, and so does one that lands on another page or on a
// panel an interaction owns.
func (state *State) refreshActivatedFiles(previousSession uint32) {
	if state.activeSection != sectionTerminal || state.modal != modalNone {
		return
	}
	if previousSession == state.activeSessionID {
		return
	}
	context, ok := state.deck.Context(state.deck.ActiveWorkspace())
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		return
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		state.refreshShownFiles(session)
	}
}

// refreshShownFiles reads again the side of the docked panel that is on screen.
func (state *State) refreshShownFiles(session *Session) {
	view := session.files
	if view == nil {
		return
	}
	if view.local {
		if state.canRefreshShownLocalFiles(session, view) {
			_ = state.refreshLocalDirectory(view)
		}
		return
	}
	if state.canRefreshDockedSFTPView(session, view) {
		state.refreshSFTPDirectory(view, view.path)
	}
}

// ensureSessionContextSFTP opens the file list for session when its workspace
// has the files panel open. This allows background tabs with an open file panel
// to load SFTP in the background upon connection instead of waiting for tab activation.
func (state *State) ensureSessionContextSFTP(session *Session) {
	if session == nil {
		return
	}
	if view := session.files; view != nil && (view.local || view.worker != nil) {
		return
	}
	if session.ID == state.activeSessionID {
		state.ensureContextSFTP()
		return
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		return
	}
	context, ok := state.deck.Context(workspaceID)
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		return
	}
	state.openSFTP(session)
}

func (state *State) activeWorkspaceLayout() (layoutcore.WorkspaceID, *layoutcore.Layout) {
	state.ensureWorkspaceDeck()
	workspaceID := state.deck.ActiveWorkspace()
	if workspaceID == 0 {
		return 0, nil
	}
	layout, ok := state.deck.Layout(workspaceID)
	if !ok {
		return 0, nil
	}
	return workspaceID, layout
}

// ensureWorkspaceDeck gives sessions that have no pane (a saved deck that is
// missing or does not restore, direct Session construction) one workspace.
// Normal connection creation binds sessions eagerly.
func (state *State) ensureWorkspaceDeck() {
	if len(state.sessions) == 0 {
		return
	}
	if state.deck.ActiveWorkspace() == 0 {
		workspaceID, paneID, err := state.deck.Create(state.sessions[0].Title)
		if err == nil {
			_ = state.deck.Bind(workspaceID, paneID, layoutcore.SessionID(state.sessions[0].ID))
			state.initializeSFTPPanel(workspaceID, false)
		}
	}
	wantedSession := state.activeSessionID
	for index := range state.sessions {
		sessionID := layoutcore.SessionID(state.sessions[index].ID)
		if _, _, ok := state.deck.PaneForSession(sessionID); ok {
			continue
		}
		workspaceID := state.deck.ActiveWorkspace()
		target := state.deck.ActivePane(workspaceID)
		paneID, err := state.deck.Split(workspaceID, target, layoutcore.Horizontal)
		if err != nil {
			continue
		}
		_ = state.deck.Bind(workspaceID, paneID, sessionID)
	}
	if wantedSession != 0 {
		if workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(wantedSession)); ok {
			state.deck.ActivatePane(workspaceID, paneID)
		}
	}
	state.syncActiveSession()
}

func (state *State) appendWorkspacePanes(dst []Pane, workspaceID layoutcore.WorkspaceID, layout *layoutcore.Layout, id, visible layoutcore.NodeID, bounds FractionBounds) []Pane {
	node, ok := layout.Node(id)
	if !ok {
		return dst
	}
	if id == visible {
		bounds = FractionBounds{Width: 1, Height: 1}
	}
	if node.Kind == layoutcore.KindLeaf {
		paneID := layoutcore.PaneID(node.Session)
		pane, _ := state.deck.Pane(workspaceID, paneID)
		active := paneID == state.deck.ActivePane(workspaceID)
		if state.deck.PaneMaximized(workspaceID) {
			bounds = FractionBounds{}
			if active {
				bounds = FractionBounds{Width: 1, Height: 1}
			}
		}
		return append(dst, Pane{
			ID: paneID, SessionID: uint32(pane.SessionID), Bounds: bounds,
			Active: active,
		})
	}
	first, second := splitFractionBounds(bounds, node.Axis, node.Ratio)
	dst = state.appendWorkspacePanes(dst, workspaceID, layout, node.First, visible, first)
	return state.appendWorkspacePanes(dst, workspaceID, layout, node.Second, visible, second)
}

func (state *State) appendWorkspaceSplits(dst []PaneSplit, layout *layoutcore.Layout, id layoutcore.NodeID, bounds FractionBounds) []PaneSplit {
	node, ok := layout.Node(id)
	if !ok || node.Kind == layoutcore.KindLeaf {
		return dst
	}
	dst = append(dst, PaneSplit{NodeID: id, Axis: node.Axis, Ratio: node.Ratio, Bounds: bounds})
	first, second := splitFractionBounds(bounds, node.Axis, node.Ratio)
	dst = state.appendWorkspaceSplits(dst, layout, node.First, first)
	return state.appendWorkspaceSplits(dst, layout, node.Second, second)
}

func splitFractionBounds(bounds FractionBounds, axis layoutcore.Axis, ratio float32) (FractionBounds, FractionBounds) {
	first := bounds
	second := bounds
	if axis == layoutcore.Horizontal {
		first.Width *= ratio
		second.X += first.Width
		second.Width -= first.Width
	} else {
		first.Height *= ratio
		second.Y += first.Height
		second.Height -= first.Height
	}
	return first, second
}

func (state *State) savedWorkspaceDeck() layoutcore.DeckDTO {
	dto := state.deck.DTO()
	persistedIDs := make(map[uint32]layoutcore.SessionID, len(state.sessions))
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.persisted() {
			persistedIDs[session.ID] = layoutcore.SessionID(len(persistedIDs) + 1)
		}
	}
	retained := dto.Workspaces[:0]
	for workspaceIndex := range dto.Workspaces {
		workspace := dto.Workspaces[workspaceIndex]
		hadTransient := false
		var firstPersistent layoutcore.PaneID
		for paneIndex := range workspace.Panes {
			pane := &workspace.Panes[paneIndex]
			if pane.SessionID == 0 {
				continue
			}
			persisted := persistedIDs[uint32(pane.SessionID)]
			if persisted == 0 {
				hadTransient = true
			} else if firstPersistent == 0 {
				firstPersistent = pane.ID
			}
			pane.SessionID = persisted
		}
		if hadTransient && firstPersistent == 0 {
			continue
		}
		if hadTransient {
			for _, pane := range workspace.Panes {
				if pane.ID == workspace.ActivePane && pane.SessionID == 0 {
					workspace.ActivePane = firstPersistent
				}
			}
		}
		retained = append(retained, workspace)
	}
	dto.Workspaces = retained
	activePresent := false
	for _, workspace := range dto.Workspaces {
		if workspace.ID == dto.ActiveWorkspace {
			activePresent = true
			break
		}
	}
	if !activePresent {
		dto.ActiveWorkspace = 0
		if len(dto.Workspaces) > 0 {
			dto.ActiveWorkspace = dto.Workspaces[0].ID
		}
	}
	return dto
}

func (state *State) restoreWorkspaceDeck(saved *layoutcore.DeckDTO, sourceSessions []uint32) {
	if saved != nil {
		dto := *saved
		dto.Workspaces = append([]layoutcore.WorkspaceDTO(nil), saved.Workspaces...)
		for workspaceIndex := range dto.Workspaces {
			workspace := &dto.Workspaces[workspaceIndex]
			workspace.Layout.Nodes = append([]layoutcore.NodeDTO(nil), workspace.Layout.Nodes...)
			workspace.Panes = append([]layoutcore.PaneDTO(nil), workspace.Panes...)
			for paneIndex := range workspace.Panes {
				pane := &workspace.Panes[paneIndex]
				if pane.SessionID == 0 {
					continue
				}
				index := int(pane.SessionID) - 1
				if index < 0 || index >= len(sourceSessions) {
					pane.SessionID = 0
					continue
				}
				pane.SessionID = layoutcore.SessionID(sourceSessions[index])
			}
		}
		if deck, err := layoutcore.RestoreDeckLimit(dto, state.workspacePanes()); err == nil {
			state.deck = deck
			for _, workspace := range state.deck.Workspaces(nil) {
				panes := state.deck.Panes(workspace.ID, nil)
				if len(panes) == 1 {
					if session, ok := state.sessionByIDPointer(uint32(panes[0].SessionID)); ok {
						state.renameSession(session, workspace.Title)
						session.customTitle = session.customTitle || workspace.Named
					}
				}
				state.initializeSFTPPanel(workspace.ID, true)
			}
			state.syncActiveSession()
			return
		}
	}
	state.deck = layoutcore.Deck{}
	state.deck.SetPaneLimit(state.workspacePanes())
	state.ensureWorkspaceDeck()
}
