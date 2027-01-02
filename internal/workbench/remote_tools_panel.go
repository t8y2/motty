package workbench

import (
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

var remotePanelModes = [...]remoteToolsMode{remoteModeProcesses, remoteModeContainers, remoteModeSlurm}

const (
	remotePanelCount          = len(remotePanelModes)
	slurmPanelPart            = "slurm-panel"
	remoteProcessesPanelPart  = "remote-processes-panel"
	remoteContainersPanelPart = "remote-containers-panel"

	remotePanelDefaultWidth = float32(560)
	remotePanelMinWidth     = float32(360)
	remotePanelMaxWidth     = float32(960)
)

var (
	remotePanelChromeHits = tree.Feature("remote-tools-panel")

	hitSlurmDivider            = tree.ID(remotePanelChromeHits, "slurm-divider")
	hitSlurmClose              = tree.ID(remotePanelChromeHits, "slurm-close")
	hitRemoteProcessesDivider  = tree.ID(remotePanelChromeHits, "processes-divider")
	hitRemoteContainersDivider = tree.ID(remotePanelChromeHits, "containers-divider")
	hitRemoteProcessesClose    = tree.ID(remotePanelChromeHits, "processes-close")
	hitRemoteContainersClose   = tree.ID(remotePanelChromeHits, "containers-close")

	// Separate IDs for the docked Containers panel so Processes and Containers
	// can both be docked inside the main window simultaneously without colliding
	// in state.windowPage().
	remoteContainersDockHits          = tree.Feature("remote-containers-dock")
	hitRemoteContainersSearch         = tree.ID(remoteContainersDockHits, "search")
	hitRemoteContainersSearchScope    = tree.ID(remoteContainersDockHits, "search-scope")
	hitRemoteContainersSnapshotStatus = tree.ID(remoteContainersDockHits, "snapshot-status")
	hitRemoteContainersSudo           = tree.ID(remoteContainersDockHits, "sudo")
	hitRemoteContainersSelectAll      = tree.ID(remoteContainersDockHits, "select-all")
	hitRemoteContainersRowCheck       = tree.Sub(remoteContainersDockHits, tree.Name("row-check"))
)

func remoteProcessesPanelScope() gfx.Scope {
	return tree.Sub(tree.Feature(shellPageRoot), tree.Name(remoteProcessesPanelPart))
}

func remoteContainersPanelScope() gfx.Scope {
	return tree.Sub(tree.Feature(shellPageRoot), tree.Name(remoteContainersPanelPart))
}

func remotePanelSlot(panel sidePanel) int {
	if panel == sidePanelSlurm {
		return 2
	}
	if panel == sidePanelContainers {
		return 1
	}
	return 0
}

func remotePanelForMode(mode remoteToolsMode) sidePanel {
	if mode == remoteModeSlurm {
		return sidePanelSlurm
	}
	if mode == remoteModeProcesses {
		return sidePanelProcesses
	}
	return sidePanelContainers
}

func remoteModeForPanel(panel sidePanel) remoteToolsMode {
	if panel == sidePanelSlurm {
		return remoteModeSlurm
	}
	if panel == sidePanelProcesses {
		return remoteModeProcesses
	}
	return remoteModeContainers
}

func (state *State) useContainersDockHits() bool {
	return state != nil && state.remoteWindow != nil && state.remoteWindow.inMainPanel && state.remoteWindow.mode == remoteModeContainers
}

func (state *State) remoteSearchID() gfx.ID {
	if state.useContainersDockHits() {
		return hitRemoteContainersSearch
	}
	return hitRemoteSearch
}

func (state *State) remoteSearchScopeID() gfx.ID {
	if state.useContainersDockHits() {
		return hitRemoteContainersSearchScope
	}
	return hitRemoteSearchScope
}

func (state *State) remoteSnapshotStatusID() gfx.ID {
	if state.useContainersDockHits() {
		return hitRemoteContainersSnapshotStatus
	}
	return hitRemoteSnapshotStatus
}

func (state *State) remoteSudoID() gfx.ID {
	if state.useContainersDockHits() {
		return hitRemoteContainersSudo
	}
	return hitRemoteSudo
}

func (state *State) remoteSelectAllID() gfx.ID {
	if state.useContainersDockHits() {
		return hitRemoteContainersSelectAll
	}
	return hitRemoteSelectAll
}

func (state *State) remoteRowCheckScope() gfx.Scope {
	if state.useContainersDockHits() {
		return hitRemoteContainersRowCheck
	}
	return hitRemoteRowCheck
}

func (state *State) remotePanelPreferredWidth(panel sidePanel, room float32) float32 {
	slot := remotePanelSlot(panel)
	width := state.remotePanelWidth[slot]
	if width <= 0 {
		width = remotePanelDefaultWidth
	}
	maxW := min(remotePanelMaxWidth, max(room*0.75, remotePanelMinWidth))
	return min(max(width, remotePanelMinWidth), maxW)
}

func (state *State) workspaceContextSession(workspace layoutcore.WorkspaceID) *Session {
	if workspace == 0 {
		return nil
	}
	if workspace == state.deck.ActiveWorkspace() {
		return state.contextSession()
	}
	paneID := state.deck.ActivePane(workspace)
	if paneID == 0 {
		return nil
	}
	pane, ok := state.deck.Pane(workspace, paneID)
	if !ok || pane.SessionID == 0 {
		return nil
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok {
		return nil
	}
	return session
}

func (state *State) dockedRemoteToolForSession(session *Session, mode remoteToolsMode) *remoteToolsWindow {
	if state == nil || session == nil || session.conn == nil {
		return nil
	}
	for _, w := range state.remoteWindows {
		if w != nil && !w.closed && w.inMainPanel && w.mode == mode && w.connection == session.conn {
			return w
		}
	}
	return nil
}

func (state *State) dockedRemoteToolForWorkspace(workspace layoutcore.WorkspaceID, mode remoteToolsMode) *remoteToolsWindow {
	return state.dockedRemoteToolForSession(state.workspaceContextSession(workspace), mode)
}

func (state *State) activeDockedRemoteTool(mode remoteToolsMode) *remoteToolsWindow {
	if state == nil || state.activeSection != sectionTerminal {
		return nil
	}
	return state.dockedRemoteToolForSession(state.contextSession(), mode)
}

func (state *State) dockedRemoteToolForPanel(panel sidePanel) *remoteToolsWindow {
	if !panel.isRemoteTool() {
		return nil
	}
	return state.activeDockedRemoteTool(remoteModeForPanel(panel))
}

func (state *State) activateWorkspaceForConnection(conn Connection) {
	if state == nil || conn == nil {
		return
	}
	for i := range state.sessions {
		if state.sessions[i].conn != conn {
			continue
		}
		if ws, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(state.sessions[i].ID)); ok {
			if state.deck.ActiveWorkspace() != ws {
				state.activateWorkspace(ws)
			}
			if state.deck.ActivePane(ws) != pane {
				state.activatePane(ws, pane)
			} else if state.activeSection != sectionTerminal {
				state.setActiveSection(sectionTerminal)
			}
			return
		}
	}
}

func (state *State) openRemoteToolInMainPanel(w *remoteToolsWindow) {
	if state == nil || state.closed || state.terminalOnly || w == nil || w.closed || w.owner != state {
		return
	}
	state.activateWorkspaceForConnection(w.connection)
	w.inMainPanel = true
	w.invalidate = state.invalidateWindow
	state.setActiveSection(sectionTerminal)
	state.reconcileWorkspacePanels(state.viewport, w.sidePanel())
	state.panelDockChanged()
	state.invalidateWindow()
}

// dockRemoteToolToPanel moves a standalone Processes or Containers system
// window into a dockable workspace side/bottom panel (optionally onto edge)
// without losing live rows, search queries, auto-refresh, or detail state.
func (state *State) dockRemoteToolToPanel(w *remoteToolsWindow, edge *components.DockEdge) {
	if state == nil || state.closed || state.terminalOnly || w == nil || w.closed || w.inMainPanel || w.owner != state {
		return
	}
	w.chipDrag.cancel()
	w.ui.remote.auto.open = false
	w.ui.remote.rowMenuOpen = false
	w.ui.remote.dockerContextMenuOpen = false
	w.docking = true
	w.windowGen++
	win := w.window
	w.window = nil
	w.page = nil
	if win != nil {
		win.Close()
	}
	w.docking = false
	state.activateWorkspaceForConnection(w.connection)
	w.inMainPanel = true
	w.invalidate = state.invalidateWindow
	if edge != nil {
		panel := w.sidePanel()
		dock := &state.panelDocks[panel]
		dock.edge, dock.set = *edge, true
	}
	state.setActiveSection(sectionTerminal)
	state.reconcileWorkspacePanels(state.viewport, w.sidePanel())
	state.panelDockChanged()
	if state.options.Raise != nil {
		state.options.Raise()
	}
	state.invalidateWindow()
}

// dockRemoteToolPanelToMain docks the active session's standalone Processes or
// Containers window into the main window on edge (when non-nil).
func (state *State) dockRemoteToolPanelToMain(panel sidePanel, edge *components.DockEdge) {
	if state == nil || state.closed || (!panel.isRemoteTool()) {
		return
	}
	mode := remoteModeForPanel(panel)
	session := state.contextSession()
	var target *remoteToolsWindow
	for _, w := range state.remoteWindows {
		if w == nil || w.closed || w.inMainPanel || w.mode != mode {
			continue
		}
		if session != nil && w.connection == session.conn {
			target = w
			break
		}
		if target == nil {
			target = w
		}
	}
	if target != nil {
		state.dockRemoteToolToPanel(target, edge)
	}
}

// popOutRemoteToolPanelAt moves a docked Processes or Containers panel into an
// independent system window at drop (when non-nil), preserving all live state
// and rolling back cleanly if opening the window fails.
func (state *State) popOutRemoteToolPanelAt(w *remoteToolsWindow, drop *gfx.Point) bool {
	if state == nil || state.closed || w == nil || w.closed || !w.inMainPanel || w.owner != state || state.options.OpenContentWindow == nil {
		return false
	}
	w.ui.remote.auto.open = false
	w.ui.remote.rowMenuOpen = false
	w.ui.remote.dockerContextMenuOpen = false
	w.inMainPanel = false
	w.page = nil
	if err := w.openStandaloneWindow(drop); err != nil {
		w.inMainPanel = true
		w.page = nil
		w.invalidate = state.invalidateWindow
		state.fileNotices.show(w.windowTitle(), err.Error(), components.ToastError)
		state.invalidateWindow()
		return false
	}
	state.panelDockChanged()
	state.invalidateWindow()
	return true
}

func (state *State) popOutDockedRemoteToolPanel(panel sidePanel, drop *gfx.Point) bool {
	w := state.dockedRemoteToolForPanel(panel)
	if w == nil {
		return false
	}
	return state.popOutRemoteToolPanelAt(w, drop)
}

// workspaceDrawerCandidate reports whether panel is open in the active
// workspace (not detached into its own window) and currently overflows the dock
// plan into a modal drawer at size.
func (state *State) workspaceDrawerCandidate(panel sidePanel, workspace layoutcore.WorkspaceID, plan dockPlan) bool {
	if state == nil || workspace == 0 || state.activeSection != sectionTerminal {
		return false
	}
	if plan.docked(panel) {
		return false
	}
	switch panel {
	case sidePanelMonitor:
		return state.monitorShown(workspace) && !state.sidePanelDetachedForWorkspace(sidePanelMonitor, workspace)
	case sidePanelFiles:
		context, ok := state.deck.Context(workspace)
		return ok && context.Open && context.Kind == layoutcore.ContextSFTP && !state.sidePanelDetachedForWorkspace(sidePanelFiles, workspace)
	case sidePanelProcesses:
		return !state.terminalOnly && state.dockedRemoteToolForWorkspace(workspace, remoteModeProcesses) != nil
	case sidePanelSlurm:
		return !state.terminalOnly && state.dockedRemoteToolForWorkspace(workspace, remoteModeSlurm) != nil
	case sidePanelContainers:
		return !state.terminalOnly && state.dockedRemoteToolForWorkspace(workspace, remoteModeContainers) != nil
	}
	return false
}

// activeWorkspaceDrawerPanel picks the single modal workspace drawer shown at
// narrow widths across Monitor, Files (SFTP), Processes, and Containers.
// Keeping this selection separate from closing/disposing panel instances lets
// narrow resizes hide colliding panels without cancelling in-flight remote
// actions and automatically reveal them again once room returns.
func (state *State) activeWorkspaceDrawerPanel(size gfx.Size) (sidePanel, bool) {
	if state == nil || state.activeSection != sectionTerminal || size.Width <= 0 || size.Height <= 0 {
		return 0, false
	}
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		return 0, false
	}
	plan := state.workspaceDockPlan(workspace, size)
	if pref := state.preferredDrawerPanel; pref != 0 && state.workspaceDrawerCandidate(pref, workspace, plan) {
		return pref, true
	}
	for _, panel := range [...]sidePanel{sidePanelMonitor, sidePanelFiles, sidePanelProcesses, sidePanelContainers, sidePanelSlurm} {
		if state.workspaceDrawerCandidate(panel, workspace, plan) {
			return panel, true
		}
	}
	return 0, false
}

// workspacePanelHiddenByDrawer reports whether an open workspace panel is
// currently hidden behind another modal drawer at size.
func (state *State) workspacePanelHiddenByDrawer(panel sidePanel, size gfx.Size) bool {
	if state == nil || size.Width <= 0 || size.Height <= 0 || state.activeSection != sectionTerminal {
		return false
	}
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		return false
	}
	plan := state.workspaceDockPlan(workspace, size)
	if !state.workspaceDrawerCandidate(panel, workspace, plan) {
		return false
	}
	activeDrawer, ok := state.activeWorkspaceDrawerPanel(size)
	return !ok || activeDrawer != panel
}

// remoteToolPanelVisibleInMain reports whether w (a Processes or Containers
// instance hosted in the main window) is currently rendered on screen at size,
// either docked beside the panes or claiming the active modal drawer slot.
func (state *State) remoteToolPanelVisibleInMain(w *remoteToolsWindow, size gfx.Size) bool {
	if state == nil || state.terminalOnly || state.activeSection != sectionTerminal || w == nil || w.closed || !w.inMainPanel {
		return false
	}
	session := state.contextSession()
	if session == nil || session.conn == nil || w.connection != session.conn {
		return false
	}
	panel := w.sidePanel()
	if size.Width <= 0 || size.Height <= 0 {
		return true
	}
	workspace := state.deck.ActiveWorkspace()
	if state.workspaceDockPlan(workspace, size).docked(panel) {
		return true
	}
	activeDrawer, ok := state.activeWorkspaceDrawerPanel(size)
	return ok && activeDrawer == panel
}

func (state *State) remoteToolPanelPlacement(panel sidePanel, size gfx.Size) (components.DockPlacement, gfx.Rect, bool) {
	workspace := state.deck.ActiveWorkspace()
	if placement := state.workspaceDockPlan(workspace, size).at[panel]; placement.Docked {
		return placement, placement.Panel, false
	}
	extent := state.panelDrawerExtent(panel, state.remotePanelPreferredWidth(panel, size.Width), size)
	switch state.panelEdge(panel) {
	case components.DockLeft:
		return components.DockPlacement{}, gfx.Rect{X: 0, Y: 0, Width: extent, Height: size.Height}, true
	case components.DockRight:
		return components.DockPlacement{}, gfx.Rect{X: max(size.Width-extent, 0), Y: 0, Width: extent, Height: size.Height}, true
	}
	return components.DockPlacement{}, gfx.Rect{X: 0, Y: max(size.Height-extent, 0), Width: size.Width, Height: extent}, true
}

func (state *State) declareDockedRemoteToolsPanels() {
	if state.terminalOnly || state.activeSection != sectionTerminal {
		state.remotePanelRects = [remotePanelCount]gfx.Rect{}
		state.remotePanelDrawerOpen = [remotePanelCount]bool{}
		return
	}
	size := state.viewport
	var visible [remotePanelCount]*remoteToolsWindow
	for slot, mode := range remotePanelModes {
		w := state.activeDockedRemoteTool(mode)
		if w == nil || w.closed {
			state.remotePanelRects[slot] = gfx.Rect{}
			state.remotePanelDrawerOpen[slot] = false
			continue
		}
		if state.declareOneDockedRemoteToolPanel(w, slot, size) {
			visible[slot] = w
		}
	}
	if state.modal == modalNone {
		for _, w := range visible {
			if w != nil && !w.closed && state.remoteToolPanelOverlayOpen(w) {
				w.declareBodyOverlays()
			}
		}
	}
}

func (state *State) declareOneDockedRemoteToolPanel(w *remoteToolsWindow, slot int, size gfx.Size) bool {
	panel := w.sidePanel()
	placement, base, drawer := state.remoteToolPanelPlacement(panel, size)
	if drawer {
		if activeDrawer, ok := state.activeWorkspaceDrawerPanel(size); !ok || activeDrawer != panel {
			state.remotePanelRects[slot] = gfx.Rect{}
			state.remotePanelDrawerOpen[slot] = false
			return false
		}
	}
	state.remotePanelRects[slot] = base
	w.syncWindow()
	w.ensurePresentationCallbacks()
	w.ui.viewport = gfx.Size{Width: base.Width, Height: max(base.Height-infoBarHeight, 0)}
	partName := remoteProcessesPanelPart
	closeID := hitRemoteProcessesClose
	if w.mode == remoteModeSlurm {
		partName = slurmPanelPart
		closeID = hitSlurmClose
	}
	if w.mode == remoteModeContainers {
		partName = remoteContainersPanelPart
		closeID = hitRemoteContainersClose
	}

	declareHeader := func(withDrawerHandle bool) {
		rp := w.ui.remoteColors()
		iconGlyph, iconColor, badgeText, badgeBg, badgeFg := w.remoteTitlebarMeta(rp)
		row := func() {
			ui.Row().Height(infoBarHeight).Shrink(0).FillWidth().Background(state.pal.workspace).
				PadSides(0, 10, 0, 12).Items(ui.Center).Gap(7).Children(func() {
				ui.Icon(iconGlyph).Size(16, 16).Color(iconColor).Shrink(0)
				ui.Text(w.windowTitle()).FontSize(14).Weight(gfx.WeightSemibold).Color(state.pal.text).Shrink(0)
				if badgeText != "" {
					ui.Row().Height(20).PadSides(0, 7, 0, 7).Radius(5).Background(badgeBg).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(badgeText).FontSize(11).Weight(gfx.WeightMedium).Color(badgeFg).Shrink(0)
					})
				}
				ui.Spacer()
				closeBtn := ui.Button(state.messages.LabelCloseTab).Icon(lucideIcons[iconClose]).IconOnly().Ghost().
					Size(24, 24).Shrink(0).Hit(closeID, state.messages.LabelCloseTab).Tooltip(state.messages.LabelCloseTab)
				if closeBtn.Clicked() {
					ui.After(func() { w.dispose() })
				}
			})
		}
		if !withDrawerHandle {
			row()
			return
		}
		// Inside a ui.Drawer overlay, declare the dock handle inside the drawer's
		// own layer behind the header controls so secondary-click menus and
		// drag-to-pop-out work identically in narrow drawer mode.
		ui.Stack().Height(infoBarHeight).Shrink(0).FillWidth().Children(func() {
			ui.Slot().Absolute().Inset(0).HitWith(panelDockHandles[panel], "", gfx.HitOptions{SkipFocus: true, SkipTab: true})
			row()
		})
	}

	declareInner := func(withDrawerHandle bool) {
		declareHeader(withDrawerHandle)
		ui.Slot().Height(1).FillWidth().Shrink(0).Background(state.pal.line)
		ui.Column().Grow(1).Shrink(1).FillWidth().Clip().Children(func() {
			w.declareBodyContent()
		})
	}

	if drawer {
		side := state.panelDrawerSide(panel)
		state.remotePanelDrawerOpen[slot] = true
		drawerSize := base.Width
		if side == ui.DrawerBottom {
			drawerSize = base.Height
		}
		ui.Part(partName)
		ui.Drawer(&state.remotePanelDrawerOpen[slot], "", ui.DrawerSpec{
			Side:         side,
			Size:         drawerSize,
			NonModal:     state.aiApprovalPopupVisible(),
			InitialFocus: closeID,
		}, func() {
			ui.Column().Fill().Clip().Background(w.ui.pal.workspace).Children(func() {
				declareInner(true)
			})
		}, nil)
		if !state.remotePanelDrawerOpen[slot] {
			state.after(func() { w.dispose() })
		}
		return true
	}

	state.remotePanelDrawerOpen[slot] = false
	if state.remotePanelOverDraw[slot] == nil {
		p := panel
		state.remotePanelOverDraw[slot] = func(d *ui.DrawContext) {
			state.paintPanelOuterEdge(d.Canvas, p, d.Rect)
		}
	}
	state.declareDockHandle(panel, base, infoBarHeight)
	ui.Part(partName)
	ui.Column().Absolute().Left(base.X).Top(base.Y).Size(base.Width, base.Height).Clip().Background(state.wallpaperSurface(w.ui.pal.workspace)).
		DrawOver(state.remotePanelOverDraw[slot]).Children(func() {
		declareInner(false)
	})
	state.declareDockPlacement(panel, w.windowTitle(), placement)
	return true
}

func (state *State) remoteToolPanelModalOpen(w *remoteToolsWindow) bool {
	if w == nil || w.closed {
		return false
	}
	return w.mode == remoteModeSlurm && w.ui.remote.slurm.dialogOpen() ||
		w.ui.modal == modalForm || w.ui.modal == modalSudoSFTP ||
		w.ui.remote.diskUsage.open || w.ui.remote.composeConfig.open ||
		w.ui.remote.imageHistory.open || w.ui.remote.processDetails.open ||
		w.ui.remote.containerDetails.open
}

func (state *State) remoteToolPanelPopupOpen(w *remoteToolsWindow) bool {
	if w == nil || w.closed {
		return false
	}
	return w.ui.remote.auto.open || w.ui.remote.rowMenuOpen || w.ui.remote.dockerContextMenuOpen
}

func (state *State) remoteToolPanelOverlayOpen(w *remoteToolsWindow) bool {
	return state.remoteToolPanelModalOpen(w) || state.remoteToolPanelPopupOpen(w)
}

func (state *State) dockedRemoteToolWithModal() *remoteToolsWindow {
	for _, mode := range remotePanelModes {
		if w := state.activeDockedRemoteTool(mode); w != nil && state.remoteToolPanelVisibleInMain(w, state.viewport) && state.remoteToolPanelModalOpen(w) {
			return w
		}
	}
	return nil
}

func (state *State) dockedRemoteToolWithOverlay() *remoteToolsWindow {
	if w := state.dockedRemoteToolWithModal(); w != nil {
		return w
	}
	for _, mode := range remotePanelModes {
		if w := state.activeDockedRemoteTool(mode); w != nil && state.remoteToolPanelVisibleInMain(w, state.viewport) && state.remoteToolPanelPopupOpen(w) {
			return w
		}
	}
	return nil
}

func (state *State) remoteToolPanelOverlayOpenActive() bool {
	return state.dockedRemoteToolWithOverlay() != nil
}

func (state *State) remoteToolPanelOwns(w *remoteToolsWindow, id gfx.ID) bool {
	if w == nil || w.closed || !w.inMainPanel || id.IsZero() {
		return false
	}
	if w.mode == remoteModeSlurm {
		return id == hitSlurmClose || id == hitSlurmDialogClose ||
			tree.Within(id.Scope(), tree.Sub(tree.Feature(shellPageRoot), tree.Name(slurmPanelPart)))
	}
	if w.mode == remoteModeContainers {
		if tree.Within(id.Scope(), remoteContainersPanelScope()) ||
			tree.Within(id.Scope(), remoteContainersDockHits) ||
			id == hitRemoteContainersClose {
			return true
		}
		if id == hitRemoteDockerContext || id == hitRemoteDiskUsage ||
			id == hitRemoteComposeExpandAll || id == hitRemoteComposeCollapseAll ||
			id == hitRemoteGroupExpandAll || id == hitRemoteGroupCollapseAll ||
			id == hitRemoteCreate || id == hitRemotePull ||
			id == hitRemoteStart || id == hitRemoteStop || id == hitRemoteRestart ||
			id == hitRemotePause || id == hitRemoteUnpause || id == hitRemoteRename ||
			id == hitRemoteLogs || id == hitRemoteShell || id == hitRemoteRemove ||
			id == hitRemoteExport || id == hitRemoteImageTag || id == hitRemoteImageHistory ||
			id == hitRemotePruneDangling || id == hitRemoteComposeViewConfig ||
			id == hitRemoteClearSelection ||
			id == hitRemoteDown || id.Scope() == hitRemoteRowExpand || id.Scope() == hitRemoteTabChoice {
			return true
		}
	} else {
		if tree.Within(id.Scope(), remoteProcessesPanelScope()) ||
			id == hitRemoteProcessesClose ||
			id == hitRemoteSearch || id == hitRemoteSearchScope || id == hitRemoteSnapshotStatus ||
			id == hitRemoteSudo || id == hitRemoteClearSelection ||
			id == hitRemoteSelectAll || id.Scope() == hitRemoteRowCheck ||
			id == hitRemoteSortCPU || id == hitRemoteSortMemory ||
			id == hitRemoteTerminate || id == hitRemoteKill ||
			id == hitRemoteNiceLower || id == hitRemoteNiceNormal || id == hitRemoteNiceHigher {
			return true
		}
	}
	if id.Scope() == hitRemoteSortColumns {
		idx := item(id)
		isProc := idx >= int(remoteProcesses)*remoteMaxColumns && idx < (int(remoteProcesses)+1)*remoteMaxColumns
		return isProc == (w.mode == remoteModeProcesses)
	}
	if state.remoteToolPanelModalOpen(w) {
		if tree.Within(id.Scope(), dialogHits) ||
			tree.Within(id.Scope(), formDialogHits) ||
			tree.Within(id.Scope(), sudoSFTPHits) ||
			tree.Within(id.Scope(), remoteToolsHits) {
			return true
		}
	}
	return false
}

func (state *State) dockedRemoteToolForHit(id gfx.ID) *remoteToolsWindow {
	if id.IsZero() || state.activeSection != sectionTerminal {
		return nil
	}
	if _, isHandle := panelOfDockHandle(id); isHandle {
		return nil
	}
	if _, isDiv := dockPanelOfDivider(id); isDiv {
		return nil
	}
	if w := state.dockedRemoteToolWithModal(); w != nil && state.remoteToolPanelOwns(w, id) {
		return w
	}
	for _, mode := range remotePanelModes {
		if w := state.activeDockedRemoteTool(mode); w != nil && state.remoteToolPanelVisibleInMain(w, state.viewport) && state.remoteToolPanelOwns(w, id) {
			return w
		}
	}
	return nil
}

func (state *State) dockedRemoteToolAtPoint(x, y float32) *remoteToolsWindow {
	if state.activeSection != sectionTerminal {
		return nil
	}
	for slot, mode := range remotePanelModes {
		if w := state.activeDockedRemoteTool(mode); w != nil && state.remoteToolPanelVisibleInMain(w, state.viewport) && pointInRect(x, y, state.remotePanelRects[slot]) {
			return w
		}
	}
	return nil
}

func (state *State) RemoteToolPanelInput(context app.TextInputContext) *app.TextInput {
	if context.ID.IsZero() || state.activeSection != sectionTerminal {
		return nil
	}
	if w := state.dockedRemoteToolForHit(context.ID); w != nil {
		return w.textInput(context)
	}
	return nil
}

func (state *State) remoteToolPanelClick(id gfx.ID) bool {
	if state.modal != modalNone || state.activeSection != sectionTerminal {
		return false
	}
	return state.dockedRemoteToolForHit(id) != nil
}

func (state *State) remoteToolPanelPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionTerminal {
		return gfx.EventResult{}, false
	}
	if w := state.dockedRemoteToolWithModal(); w != nil {
		res := w.pointer(event)
		return res, res.Handled || res.Repaint
	}
	if _, isHandle := panelOfDockHandle(event.Target); isHandle {
		return gfx.EventResult{}, false
	}
	if _, isDiv := dockPanelOfDivider(event.Target); isDiv {
		return gfx.EventResult{}, false
	}
	w := state.dockedRemoteToolForHit(event.Target)
	if w == nil {
		w = state.dockedRemoteToolAtPoint(event.X, event.Y)
	}
	if w == nil {
		return gfx.EventResult{}, false
	}
	res := w.pointer(event)
	return res, res.Handled || res.Repaint
}

func (state *State) remoteToolPanelKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionTerminal {
		return gfx.EventResult{}, false
	}
	if w := state.dockedRemoteToolWithModal(); w != nil {
		return w.key(event), true
	}
	w := state.dockedRemoteToolForHit(event.Target)
	if w == nil {
		return gfx.EventResult{}, false
	}
	res := w.key(event)
	return res, res.Handled || res.Repaint
}

func (state *State) remoteToolPanelShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalNone || state.activeSection != sectionTerminal {
		return gfx.EventResult{}, false
	}
	chord, hasChord := keymap.FromEvent(event)
	if !hasChord {
		return gfx.EventResult{}, false
	}
	action := state.shortcuts.actionFor(chord)
	if w := state.dockedRemoteToolWithOverlay(); w != nil {
		w.ui.shortcuts = state.shortcuts
		if result, handled := w.ui.remoteDetailShortcut(event); handled {
			return result, true
		}
		if action == shortcutNone {
			return gfx.EventResult{}, false
		}
		if state.shortcutTextInput(event.Target) && (action.clipboard() || action == shortcutSelectAll) {
			return gfx.EventResult{}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	if action == shortcutNone {
		return gfx.EventResult{}, false
	}
	w := state.dockedRemoteToolForHit(event.Target)
	if w == nil {
		return gfx.EventResult{}, false
	}
	w.ui.shortcuts = state.shortcuts
	if action == shortcutFind {
		if result := w.ui.remoteSearchShortcut(event); result.Handled {
			return result, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	if action.clipboard() || action == shortcutSelectAll {
		if state.shortcutTextInput(event.Target) {
			return gfx.EventResult{}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	switch action {
	case shortcutCloseTab:
		if !event.Release && !event.Repeat {
			w.dispose()
		}
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}, true
	case shortcutClearScreen, shortcutHistory, shortcutCompletion, shortcutAcceptSuggestion:
		return gfx.EventResult{Handled: true}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) remoteToolPanelScroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionTerminal {
		return gfx.EventResult{}, false
	}
	if w := state.dockedRemoteToolWithOverlay(); w != nil {
		if state.remoteToolPanelPopupOpen(w) {
			return gfx.EventResult{Handled: true}, true
		}
		res := state.windowPage().RouteWheel(event)
		res.Handled = true
		return res, true
	}
	if state.dockedRemoteToolAtPoint(event.X, event.Y) == nil {
		return gfx.EventResult{}, false
	}
	res := state.windowPage().RouteWheel(event)
	res.Handled = true
	return res, true
}
