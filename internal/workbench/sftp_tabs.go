package workbench

import (
	"slices"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// sftpManagersAvailable reports whether the chosen host can accept a manager.
// Tabs need no native content-window factory; windows still do.
func (state *State) sftpManagersAvailable() bool {
	return state.sftpOpenMode == sftpOpenTab || state.options.OpenContentWindow != nil
}

func (state *State) openSFTPTab(w *sftpWindow) {
	if w == nil || w.closed {
		return
	}
	if !containsSFTPTab(state.sftpTabs, w) {
		state.sftpTabs = append(state.sftpTabs, w)
	}
	state.activeSFTPTab = w.session.ID
	state.setActiveSection(sectionSFTP)
	state.rebuildFileTabOptions()
	state.options.Invalidate()
	w.startBrowser()
}

func (w *sftpWindow) openTab() {
	if w == nil || w.closed {
		return
	}
	w.owner.openSFTPTab(w)
}

// openNewTab opens the same connection picker the tab bar's plus opens. A
// standalone file window brings the main window forward first, since the picker
// is the main window's.
func (w *sftpWindow) openNewTab() {
	w.revealConnectPicker()
}

// revealConnectPicker brings the workbench forward and opens its connection
// picker; a standalone file window does not own that picker.
func (w *sftpWindow) revealConnectPicker() {
	state := w.owner
	if w.window != nil {
		if state.options.Raise != nil {
			state.options.Raise()
		}
		state.options.Invalidate()
	}
	state.openConnectPicker()
}

// revealWorkspace brings the workbench forward and activates a workspace tab,
// the same path clicking that tab in the main window takes; a standalone file
// window does not own the workbench's tabs.
func (w *sftpWindow) revealWorkspace(target layoutcore.WorkspaceID) {
	state := w.owner
	if w.window != nil {
		if state.options.Raise != nil {
			state.options.Raise()
		}
		state.options.Invalidate()
	}
	if state.activateWorkspace(target) {
		state.save()
	}
}

type sftpLocalTabState struct {
	folder  sftpFolder
	tree    sftpDirectoryTree
	pending string
	offset  float32
}

// sftpRemoteTabState snapshots the server pane for a workspace tab so returning
// to the tab restores its folder, tree and scroll instead of the start dir.
type sftpRemoteTabState struct {
	folder sftpFolder
	tree   sftpDirectoryTree
	offset float32
}

func (state *State) workspaceInfo(id layoutcore.WorkspaceID) (layoutcore.WorkspaceInfo, bool) {
	for _, workspace := range state.deck.Workspaces(nil) {
		if workspace.ID == id {
			return workspace, true
		}
	}
	return layoutcore.WorkspaceInfo{}, false
}
func (state *State) sftpOwnWorkspace(source *Session) layoutcore.WorkspaceID {
	if source != nil {
		if workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(source.ID)); ok {
			return workspace
		}
	}
	return 0
}

func (state *State) sftpSourceWorkspace(source *Session) layoutcore.WorkspaceID {
	if source != nil {
		if workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(source.ID)); ok {
			return workspace
		}
	}
	// A session outside the workbench's panes has no workspace to answer for.
	// Answering with the active one would open the window in that workspace's
	// folder instead of the folder this window's own settings name.
	return 0
}

func (w *sftpWindow) syncLocalWorkspaceTabs(workspaces []layoutcore.WorkspaceInfo) {
	// 本机 (workspace 0) is reserved and always selectable.
	selected := w.left.localWorkspace == 0
	for _, workspace := range workspaces {
		if workspace.ID == w.left.localWorkspace {
			selected = true
			break
		}
	}
	if !selected {
		w.selectLocalWorkspace(0)
	}
	for id, saved := range w.left.localTabs {
		if id == 0 {
			continue
		}
		if slices.ContainsFunc(workspaces, func(workspace layoutcore.WorkspaceInfo) bool { return workspace.ID == id }) {
			continue
		}
		saved.folder.stopSizeCalculation()
		delete(w.left.localTabs, id)
	}
}

// syncPaneWorkspaceTabs drops a pane's saved server state for workspaces that no
// longer exist. Workspace 0 is not a remote key; it marks that a pane no longer
// tracks a workspace's server.
func (w *sftpWindow) syncPaneWorkspaceTabs(local bool, workspaces []layoutcore.WorkspaceInfo) {
	pane := w.paneState(local)
	selected := pane.remoteTab == 0
	for _, workspace := range workspaces {
		if workspace.ID == pane.remoteTab {
			selected = true
			break
		}
	}
	if !selected && pane.view == nil {
		pane.remoteTab = 0
	}
	for id, saved := range pane.remoteTabs {
		if id == 0 {
			continue
		}
		if slices.ContainsFunc(workspaces, func(workspace layoutcore.WorkspaceInfo) bool { return workspace.ID == id }) {
			continue
		}
		saved.folder.stopSizeCalculation()
		delete(pane.remoteTabs, id)
	}
}

// selectLocalWorkspace changes only the left pane's local folder. The server
// views and the workbench's active workspace retain their own selections.
func (w *sftpWindow) selectLocalWorkspace(target layoutcore.WorkspaceID) {
	if target == w.left.localWorkspace && w.left.view == nil || w.view == nil || w.view.worker == nil || w.view.localBusy || w.browse.pending != nil || w.browse.creating != nil || w.view.rename != nil && w.view.rename.local {
		return
	}
	var workspace layoutcore.WorkspaceInfo
	found := target == 0
	if !found {
		for _, candidate := range w.owner.deck.Workspaces(nil) {
			if candidate.ID == target {
				workspace, found = candidate, true
				break
			}
		}
	}
	if !found {
		return
	}
	w.cancelDrag()
	w.saveLocalWorkspace()
	w.left.localWorkspace = target
	saved := w.left.localTabs[target]
	if saved == nil {
		saved = w.newLocalWorkspaceTab()
		w.left.localTabs[target] = saved
	}
	w.view.lfolder = saved.folder
	w.directoryTree[0] = saved.tree
	w.pendingLocal = saved.pending
	w.ui.offset[0] = saved.offset
	w.ui.offsetSynced[0] = saved.offset - 1
	w.setActivePane(true)
	w.selectionChanged(true)
	w.ui.typeahead[0] = components.MenuTypeahead{}
	w.shownPaths[0] = ""
	w.initialLocal = saved.folder.path
	directory := saved.pending
	if directory == "" && saved.folder.path == "" {
		if target == 0 {
			directory = w.owner.localSideStart()
		} else {
			directory = w.localWorkspaceStart(workspace)
		}
	}
	if directory != "" {
		w.pendingLocal = ""
		w.initialLocal = directory
		w.owner.listLocal(w.view, directory)
	}
	if w.directoryTree[0].enabled {
		if saved.folder.path == "" || saved.pending != "" {
			w.enableDirectoryTree(0, w.initialLocal)
		} else {
			w.loadExpandedDirectoryTree(true)
		}
	}
	w.invalidate()
}

// activateWorkspaceTab points a pane at a workspace's server, or at this
// computer for workspace 0. The other pane is untouched. A workspace whose
// terminal is offline opens its workbench tab, where it can be reconnected.
func (w *sftpWindow) activateWorkspaceTab(local bool, target layoutcore.WorkspaceID) {
	if target == 0 {
		w.showPaneLocal(local)
		return
	}
	w.setActivePane(local)
	if !local && target == w.ownWorkspace && w.ownWorkspace != 0 {
		w.showRightOwn()
		return
	}
	workspace, ok := w.owner.workspaceInfo(target)
	if !ok {
		return
	}
	session := w.owner.tabSession(workspace)
	if !w.paneSessionOnline(session) {
		w.revealWorkspace(target)
		return
	}
	if w.bindPaneSession(local, target, session) {
		w.invalidate()
	}
}

// showPaneLocal returns a pane to this computer. The right pane shares the
// window's local folder; the left pane restores its own per-workspace state.
func (w *sftpWindow) showPaneLocal(local bool) {
	if w.paneTabDisabled(local) {
		w.notifyDualLocal()
		return
	}
	if pane := w.paneState(local); pane.view != nil && !w.paneViewIdle(local) {
		w.notifyPaneBusy()
		return
	}
	if local {
		w.savePaneWorkspace(true)
		w.releasePaneView(true)
		w.selectLocalWorkspace(0)
		w.setActivePane(true)
		return
	}
	w.savePaneWorkspace(false)
	w.releasePaneView(false)
	w.right.own = false
	side := sideIndex(false)
	w.ui.offset[side], w.ui.offsetSynced[side] = 0, -1
	w.shownPaths[side] = ""
	w.selectionChanged(false)
	directory := w.view.lfolder.path
	if directory == "" {
		directory = w.owner.localSideStart()
	}
	w.owner.listLocal(w.view, directory)
	if w.directoryTree[side].enabled {
		w.enableDirectoryTree(side, directory)
	}
	w.setActivePane(false)
	w.invalidate()
}

// showRightOwn returns the right pane to the server the window was opened on,
// keeping the folder it was showing.
func (w *sftpWindow) showRightOwn() {
	if w.right.view == nil && w.right.own {
		return
	}
	if w.right.view != nil && !w.paneViewIdle(false) {
		w.notifyPaneBusy()
		return
	}
	w.savePaneWorkspace(false)
	w.releasePaneView(false)
	w.right.own = true
	side := sideIndex(false)
	w.ui.offset[side], w.ui.offsetSynced[side] = 0, -1
	w.shownPaths[side] = ""
	w.selectionChanged(false)
	if w.directoryTree[side].enabled {
		if directory := w.view.sftpFolder.path; directory != "" {
			w.enableDirectoryTree(side, directory)
		}
	}
	w.setActivePane(false)
	w.invalidate()
}

func (w *sftpWindow) remoteWorkspaceStart(session *Session) string {
	if session == nil {
		return "/"
	}
	if directory, ok := w.owner.followedTerminalDirectory(session); ok {
		return directory
	}
	if session.files != nil && session.files.path != "" {
		return session.files.path
	}
	if directory := session.fileHistory[1].path; directory != "" {
		return directory
	}
	if session.startDirectory != "" {
		return session.startDirectory
	}
	return "/"
}

// saveLocalWorkspace detaches the current folder from callbacks that may arrive
// after another workspace is shown. A pending directory is read again on return.
func (w *sftpWindow) saveLocalWorkspace() {
	w.owner.retireLocalListingStatus(w.view)
	w.view.localSeq++
	w.view.lfolder.stopSizeCalculation()
	folder := w.view.lfolder
	folder.navigation = sftpNavigation{}
	tree := w.directoryTree[0]
	tree.generation++
	clear(tree.requests)
	for _, node := range tree.nodes {
		node.loading = false
		node.requestID++
	}
	if w.left.localTabs == nil {
		w.left.localTabs = make(map[layoutcore.WorkspaceID]*sftpLocalTabState)
	}
	w.left.localTabs[w.left.localWorkspace] = &sftpLocalTabState{
		folder: folder, tree: tree, pending: w.pendingLocal, offset: w.ui.offset[0],
	}
	w.pendingLocal = ""
}

func (w *sftpWindow) newLocalWorkspaceTab() *sftpLocalTabState {
	return &sftpLocalTabState{
		folder: sftpFolder{showHidden: w.owner.sftpLocalShowHidden, selected: -1},
		tree:   sftpDirectoryTree{enabled: w.owner.sftpDirectoryTree},
	}
}

// bindPaneSession points a pane at a workspace's server. The pane keeps its own
// view and worker on that terminal's connection; the other pane is untouched.
// It refuses while a dialog, a listing or a transfer owns the pane.
func (w *sftpWindow) bindPaneSession(local bool, target layoutcore.WorkspaceID, session *Session) bool {
	if !w.paneSessionOnline(session) {
		return false
	}
	pane := w.paneState(local)
	if pane.view != nil && pane.session.ID == session.ID && pane.sourceConn == session.conn {
		pane.remoteTab = target
		return true
	}
	if pane.view != nil && !w.paneViewIdle(local) {
		w.notifyPaneBusy()
		return false
	}
	w.savePaneWorkspace(local)
	w.releasePaneView(local)
	view := &sftpView{detached: w, busy: true, operation: sftpclient.OperationList, sessionID: session.ID}
	view.sftpFolder.showHidden = w.owner.sftpShowHidden
	view.selected = -1
	view.transferServer, view.transferAddress = session.Title, session.Address
	view.transferHost = transferHostFor(session)
	view.startListingStatus(w.owner.messages.SFTPLoading)
	pane.view = view
	pane.session = *session
	pane.sourceConn = session.conn
	pane.remoteTab = target
	pane.own = false
	side := sideIndex(local)
	if local {
		w.browse.enabled, w.browse.pending = false, nil
		w.drag = sftpWindowDrag{}
	}
	w.directoryTree[side] = sftpDirectoryTree{enabled: w.owner.sftpDirectoryTree}
	w.ui.offset[side], w.ui.offsetSynced[side] = 0, -1
	w.ui.typeahead[side] = components.MenuTypeahead{}
	w.selectionChanged(local)
	w.shownPaths[side] = ""
	if saved := pane.remoteTabs[target]; saved != nil && saved.folder.path != "" {
		w.restorePaneFolder(local, saved)
	}
	targetDir := view.sftpFolder.path
	if targetDir == "" {
		targetDir = w.remoteWorkspaceStart(session)
	}
	w.startPaneBrowser(local, session, targetDir)
	return true
}

// paneSessionOnline reports whether a workspace's terminal has a live server
// connection a pane can borrow.
func (w *sftpWindow) paneSessionOnline(session *Session) bool {
	return session != nil && session.conn != nil && session.hasServer() && session.conn.Status().Phase == sshconn.PhaseConnected
}

// startPaneBrowser opens a pane's worker on the borrowed connection and lists
// targetDir.
func (w *sftpWindow) startPaneBrowser(local bool, session *Session, targetDir string) {
	state := w.owner
	side := sideIndex(local)
	view := w.paneState(local).view
	connection, mode := session.conn, session.host.Transfer
	view.openFiles = func() (sftpclient.Remote, error) { return openRemoteFiles(connection, mode) }
	view.worker = sftpclient.NewWorker(view.openFiles, state.notifyForView(session, view))
	view.adoptSFTPFilenameEncoding(session.host.Encoding)
	state.configureSFTPWorker(view)
	state.listSFTP(view, targetDir)
	if w.directoryTree[side].enabled {
		if w.directoryTree[side].rootPath == "" {
			w.enableDirectoryTree(side, targetDir)
		} else {
			w.loadExpandedDirectoryTree(local)
		}
	}
}

// paneViewIdle reports that a pane has nothing a switch would lose.
func (w *sftpWindow) paneViewIdle(local bool) bool {
	view := w.paneState(local).view
	if view == nil || view.dialog != sftpDialogNone || view.rename != nil || view.busy || view.localBusy || view.editPath != "" || view.pathEditing {
		return false
	}
	if w.owner.viewHoldsUnsettledEdit(view) {
		// Releasing the view would remove the copy the editor is still writing.
		return false
	}
	if view.worker == nil {
		return true
	}
	for _, transfer := range view.worker.Transfers(nil) {
		if transfer.Operation != sftpclient.OperationRemoteCopy && transferActive(transfer) {
			return false
		}
	}
	return true
}

// paneTabDisabled reports whether the reserved 本机 chip would create a second
// local pane. Both panes show the same window folder, so only one may use it.
func (w *sftpWindow) paneTabDisabled(local bool) bool {
	return w.paneRemote(local) && !w.paneRemote(!local)
}

// notifyPaneBusy reports that a pane is busy.
func (w *sftpWindow) notifyPaneBusy() {
	w.notices.show(w.owner.messages.SFTPWindow.Title, w.owner.messages.SFTPWindow.PaneBusy, components.ToastWarning)
}

// notifyDualLocal reports that a second local pane is not allowed.
func (w *sftpWindow) notifyDualLocal() {
	w.notices.show(w.owner.messages.SFTPWindow.Title, w.owner.messages.SFTPWindow.DualLocalNotAllowed, components.ToastWarning)
}

// notifySameFolder reports that a copy was dropped because it would write each
// file over itself.
func (w *sftpWindow) notifySameFolder() {
	w.notices.show(w.owner.messages.SFTPWindow.Title, w.owner.messages.SFTPWindow.SameFolderNotCopied, components.ToastWarning)
}

// disposePaneView drops the view's documents, external edits and compression
// state before its worker closes. The pane may already have left; only state
// that pointed at this view is removed.
func (w *sftpWindow) disposePaneView(view *sftpView) {
	if view == nil {
		return
	}
	w.owner.abandonSFTPDelete(view, false)
	w.owner.forgetSFTPDocumentAccess(view)
	w.owner.dropViewExternalEdits(view)
	if view.cancelExtract != nil {
		view.cancelExtract()
	}
	view.extracting = false
	view.compression = nil
	view.localSeq++
	view.remoteSeq++
	view.forgetListings()
}

// savePaneWorkspace snapshots a pane's server into the workspace's tab state and
// bumps its sequence, so a listing prepared for the old folder cannot land on
// the one the pane shows next.
func (w *sftpWindow) savePaneWorkspace(local bool) {
	pane := w.paneState(local)
	view := pane.view
	if view == nil || pane.remoteTab == 0 {
		return
	}
	side := sideIndex(local)
	view.remoteSeq++
	view.sftpFolder.stopSizeCalculation()
	folder := view.sftpFolder
	folder.navigation = sftpNavigation{}
	tree := w.directoryTree[side]
	tree.generation++
	clear(tree.requests)
	for _, node := range tree.nodes {
		node.loading = false
		node.requestID++
	}
	if pane.remoteTabs == nil {
		pane.remoteTabs = make(map[layoutcore.WorkspaceID]*sftpRemoteTabState)
	}
	pane.remoteTabs[pane.remoteTab] = &sftpRemoteTabState{
		folder: folder, tree: tree, offset: w.ui.offset[side],
	}
}

// restorePaneFolder shows a workspace's saved folder before its listing lands.
func (w *sftpWindow) restorePaneFolder(local bool, saved *sftpRemoteTabState) {
	side := sideIndex(local)
	w.paneState(local).view.sftpFolder = saved.folder
	w.directoryTree[side] = saved.tree
	w.ui.offset[side] = saved.offset
	w.ui.offsetSynced[side] = saved.offset - 1
	w.shownPaths[side] = saved.folder.path
	w.selectionChanged(local)
	w.ui.typeahead[side] = components.MenuTypeahead{}
}

// releasePaneView returns a pane to its own side and ends the view's worker. The
// other pane and the window's own connection stay. A view a server-to-server
// copy still uses keeps its worker until the last copy settles.
func (w *sftpWindow) releasePaneView(local bool) {
	pane := w.paneState(local)
	view := pane.view
	if view == nil {
		return
	}
	pane.view, pane.sourceConn, pane.remoteTab = nil, nil, 0
	pane.session = Session{}
	side := sideIndex(local)
	w.ui.offset[side], w.ui.offsetSynced[side] = 0, -1
	w.selectionChanged(local)
	w.shownPaths[side] = ""
	view.sftpFolder.stopSizeCalculation()
	view.lfolder.stopSizeCalculation()
	// Ending this view now would cancel a copy still reading from the connection
	// or writing into the folder. The pane can leave; the release waits for the
	// copies to settle.
	if !w.closed && view.copiesInFlight() {
		w.retiring = append(w.retiring, view)
		return
	}
	w.finishPaneViewRelease(view)
}

// finishPaneViewRelease ends a pane view: its worker, its transfers, and the
// source leases of the copies it wrote.
func (w *sftpWindow) finishPaneViewRelease(view *sftpView) {
	w.disposePaneView(view)
	if view.worker != nil {
		view.worker.Interrupt()
		view.worker.Close()
		w.owner.refreshSFTPTransfers(view)
		w.owner.archiveTransfers(view)
	}
	view.worker, view.openFiles = nil, nil
	for id := range view.remoteCopies {
		w.owner.releaseRemoteCopySource(view, id)
	}
	view.remoteCopies = nil
	w.owner.cancelRemoteCopiesFrom(view)
	view.resetSharedFiles()
	view.detached = nil
}

// pumpRetiredViews finishes the release of pane views a switch left behind while
// a server-to-server copy still used them, once the last copy settles.
func (w *sftpWindow) pumpRetiredViews() {
	if len(w.retiring) == 0 {
		return
	}
	kept := w.retiring[:0]
	for _, view := range w.retiring {
		if view.worker != nil {
			w.owner.refreshSFTPTransfers(view)
		}
		if view.copiesInFlight() {
			kept = append(kept, view)
			continue
		}
		w.finishPaneViewRelease(view)
	}
	clear(w.retiring[len(kept):])
	w.retiring = kept
}

func (w *sftpWindow) localWorkspaceStart(workspace layoutcore.WorkspaceInfo) string {
	state := w.owner
	directory := state.localSideStart()
	session := state.tabSession(workspace)
	if session == nil {
		return directory
	}
	if session.isLocal() {
		directory = state.localPanelStart(session)
		// localPanelStart answers home until the shell reports its folder again;
		// the session keeps the last one while it is not reporting.
		if session.localDirectory != "" {
			directory = session.localDirectory
		}
	}
	if session.files != nil && session.files.lfolder.path != "" {
		directory = session.files.lfolder.path
	}
	if manager := state.sftpWindows[session.ID]; manager != nil && manager != w && !manager.closed {
		if manager.left.localWorkspace == 0 || manager.left.localWorkspace == workspace.ID {
			if manager.pendingLocal != "" {
				directory = manager.pendingLocal
			} else if manager.view.lfolder.path != "" {
				directory = manager.view.lfolder.path
			} else if manager.initialLocal != "" {
				directory = manager.initialLocal
			}
		} else if saved := manager.left.localTabs[workspace.ID]; saved != nil {
			if saved.pending != "" {
				directory = saved.pending
			} else if saved.folder.path != "" {
				directory = saved.folder.path
			}
		}
	}
	return directory
}

func containsSFTPTab(tabs []*sftpWindow, target *sftpWindow) bool {
	for _, tab := range tabs {
		if tab == target {
			return true
		}
	}
	return false
}

func (state *State) sftpTabIndex(id uint32) int {
	for index, tab := range state.sftpTabs {
		if tab != nil && !tab.closed && tab.session.ID == id {
			return index
		}
	}
	return -1
}

func (state *State) activeSFTPWindow() *sftpWindow {
	if state.activeSection != sectionSFTP || state.activeSFTPTab == 0 {
		return nil
	}
	if index := state.sftpTabIndex(state.activeSFTPTab); index >= 0 {
		return state.sftpTabs[index]
	}
	return nil
}

// sftpFileDialogOpen reports whether the file view on show has a dialog open,
// so the wheel belongs to that dialog and the page behind it must not move.
func (state *State) sftpFileDialogOpen() bool {
	if w := state.activeSFTPWindow(); w != nil && !w.closed {
		return w.view != nil && w.view.dialog != sftpDialogNone
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.files != nil && session.files.dialog != sftpDialogNone
}

func (state *State) activateSFTPTab(id uint32) bool {
	return state.selectSFTPTab(id, true)
}

func (state *State) selectSFTPTab(id uint32, refresh bool) bool {
	index := state.sftpTabIndex(id)
	if index < 0 {
		return false
	}
	changed := state.activeSection != sectionSFTP || state.activeSFTPTab != id
	state.activeSFTPTab = id
	state.setActiveSection(sectionSFTP)
	if refresh && changed && state.modal == modalNone {
		state.sftpTabs[index].activate()
	}
	state.options.Invalidate()
	return true
}

func (state *State) activateSFTPTabAt(index int) bool {
	if index < 0 || index >= len(state.sftpTabs) {
		return false
	}
	tab := state.sftpTabs[index]
	if tab == nil || tab.closed {
		return false
	}
	return state.activateSFTPTab(tab.session.ID)
}

func (state *State) cycleWindowTabs(delta int) bool {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if state.tabOrientation == tabsHorizontal {
		count := state.windowTabCount()
		if count < 2 {
			return false
		}
		current := -1
		if active, ok := state.activeWindowTab(); ok {
			current = state.windowTabIndex(active)
		}
		next := (current + delta%count + count) % count
		tab, ok := state.windowTabAt(next)
		if !ok {
			return false
		}
		return state.activateWindowTab(tab)
	}
	tabs := state.visualWorkspaceTabs()
	count := len(tabs) + state.fileTabCount()
	if count < 2 {
		return false
	}
	current := -1
	switch {
	case state.activeSection == sectionSFTP:
		if index := state.sftpTabIndex(state.activeSFTPTab); index >= 0 {
			current = len(tabs) + index
		}
	case state.activeSection == sectionDocument:
		if index := state.documentTabIndex(state.activeDocumentTab); index >= 0 {
			current = len(tabs) + len(state.sftpTabs) + index
		}
	case state.activeSection == sectionSettings && state.settingsTabShown():
		current = state.settingsTabIndex()
	default:
		active := state.deck.ActiveWorkspace()
		current = slices.IndexFunc(tabs, func(tab layoutcore.WorkspaceInfo) bool {
			return tab.ID == active
		})
	}
	if current < 0 {
		current = 0
	}
	next := (current + delta%count + count) % count
	return state.activateVerticalTabAt(tabs, next)
}

func (state *State) activateVerticalTabAt(tabs []layoutcore.WorkspaceInfo, index int) bool {
	if index < 0 {
		return false
	}
	if index < len(tabs) {
		return state.activateTab(index)
	}
	if file := index - len(tabs); file >= len(state.sftpTabs) {
		docIndex := file - len(state.sftpTabs)
		if docIndex < len(state.documentTabs) {
			return state.activateDocumentTabAt(docIndex)
		}
		if state.settingsTabShown() {
			return state.activateSettingsTab()
		}
		return false
	}
	return state.activateSFTPTabAt(index - len(tabs))
}

// topTabCount is how many tabs the number shortcuts can reach: the tabs of the
// bar in the order it shows them.
func (state *State) topTabCount() int {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if state.tabOrientation == tabsVertical && state.verticalTabsGrouped() {
		return len(state.visualWorkspaceTabs()) + state.fileTabCount()
	}
	return state.windowTabCount()
}

func (state *State) activateTopTab(index int) bool {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if state.tabOrientation == tabsVertical && state.verticalTabsGrouped() {
		return state.activateVerticalTabAt(state.visualWorkspaceTabs(), index)
	}
	tab, ok := state.windowTabAt(index)
	if !ok {
		return false
	}
	return state.activateWindowTab(tab)
}

func (state *State) requestCloseSFTPTab(w *sftpWindow) {
	if w == nil || w.closed || state.sftpTabIndex(w.session.ID) < 0 {
		return
	}
	// Selecting a tab for closure must not refresh a worker that is about to
	// be stopped.
	state.selectSFTPTab(w.session.ID, false)
	w.requestClose(func() { state.removeSFTPTab(w) })
}

func (state *State) removeSFTPTab(w *sftpWindow) {
	index := -1
	for at, tab := range state.sftpTabs {
		if tab == w {
			index = at
			break
		}
	}
	if index < 0 {
		return
	}
	wasActive := state.activeSection == sectionSFTP && state.activeSFTPTab == w.session.ID
	copy(state.sftpTabs[index:], state.sftpTabs[index+1:])
	state.sftpTabs[len(state.sftpTabs)-1] = nil
	state.sftpTabs = state.sftpTabs[:len(state.sftpTabs)-1]
	if wasActive {
		switch {
		case len(state.sftpTabs) == 0:
			state.activeSFTPTab = 0
			if state.deck.ActiveWorkspace() != 0 {
				state.setActiveSection(sectionTerminal)
			} else {
				state.setActiveSection(sectionHosts)
			}
		case index < len(state.sftpTabs):
			state.activeSFTPTab = state.sftpTabs[index].session.ID
		default:
			state.activeSFTPTab = state.sftpTabs[len(state.sftpTabs)-1].session.ID
		}
	}
	state.rebuildFileTabOptions()
	w.onClosed()
	state.options.Invalidate()
}

func (state *State) closeSFTPTabForSource(sessionID uint32) {
	index := state.sftpTabIndex(sessionID)
	if index < 0 {
		return
	}
	state.removeSFTPTab(state.sftpTabs[index])
}

func (state *State) syncSFTPTabs() {
	kept := state.sftpTabs[:0]
	for _, tab := range state.sftpTabs {
		if tab != nil && !tab.closed {
			kept = append(kept, tab)
		}
	}
	clear(state.sftpTabs[len(kept):])
	state.sftpTabs = kept
	if len(state.sftpTabs) == 0 {
		state.activeSFTPTab = 0
		if state.activeSection == sectionSFTP {
			if state.deck.ActiveWorkspace() != 0 {
				state.setActiveSection(sectionTerminal)
			} else {
				state.setActiveSection(sectionHosts)
			}
		}
	} else if state.sftpTabIndex(state.activeSFTPTab) < 0 {
		state.activeSFTPTab = state.sftpTabs[0].session.ID
	}
	state.rebuildFileTabOptions()
}

func (state *State) rebuildFileTabOptions() {
	total := len(state.sftpTabs) + state.documentTabCount()
	if cap(state.fileTabOptions) < total {
		state.fileTabOptions = make([]components.TabOption, 0, total)
	} else {
		state.fileTabOptions = state.fileTabOptions[:0]
	}
	for _, tab := range state.sftpTabs {
		state.fileTabOptions = append(state.fileTabOptions, components.TabOption{
			ID:    sftpFileTabID(tab.session.ID),
			Label: state.sftpFileTabTitle(tab),
		})
	}
	for _, doc := range state.documentTabs {
		if doc == nil || doc.closed || !doc.inMainTab {
			continue
		}
		state.fileTabOptions = append(state.fileTabOptions, components.TabOption{
			ID:    documentTabID(doc.tabID),
			Label: state.documentTabTitle(doc),
		})
	}
}

func (state *State) sftpFileTabTitle(tab *sftpWindow) string {
	if tab == nil {
		return state.messages.SFTPWindow.Title
	}
	title := tab.session.Title
	if title == "" {
		title = tab.session.Address
	}
	if !tab.tabTitleReady || tab.tabTitleSource != title || tab.tabTitleLanguage != state.language {
		tab.tabTitle = state.messages.SFTPWindow.Title + " · " + title
		tab.tabTitleSource, tab.tabTitleLanguage, tab.tabTitleReady = title, state.language, true
	}
	return tab.tabTitle
}

// fileTabAtWindowPoint names the file tab at a point in this window, if any.
// The tabs' boxes are the ones the last paint declared them with.
func (state *State) fileTabAtWindowPoint(x, y float32) (uint32, bool) {
	for index := range state.chrome.bar.tabs {
		tab := &state.chrome.bar.tabs[index]
		if tab.fileSession == 0 {
			continue
		}
		box := tab.box.Rect()
		if box.Width <= 0 || !pointInRect(x, y, box) {
			continue
		}
		return tab.fileSession, true
	}
	return 0, false
}

func (state *State) activeTopTabFocusHit() gfx.ID {
	if state.activeSection == sectionSFTP {
		if window := state.activeSFTPWindow(); window != nil {
			// Breadcrumbs mode paints the edit button, not the path field, so the
			// focus target must be the control that is actually there.
			if !state.sftpPathVisible(window.folder(true)) {
				return sftpWindowPathEdit[0]
			}
			return sftpWindowPath[0]
		}
	}
	if state.activeSection == sectionDocument {
		if doc := state.activeDocumentTabWindow(); doc != nil {
			if doc.note != nil {
				return hitNoteBody
			}
			return hitDocumentInput
		}
	}
	return state.activeTerminalFocusHit()
}

// A file-manager tab is a component of the workbench page: one Part-named
// container at the rect the window gives it, with the two panes, their Lists and
// the rest of the window's view declared inside. The page routes pointer, key and
// text; the window's own hand-painted controls keep the identities they always
// had, and no identity is mounted or translated.
const (
	fileTabPart       = "sftp-file-tab"
	fileTabLocalPart  = "local"
	fileTabRemotePart = "remote"
)

// fileTabScope is where the shell page declares the file-manager tab.
func fileTabScope() gfx.Scope {
	return tree.Sub(tree.Feature(shellPageRoot), tree.Name(fileTabPart))
}

// fileTabOwns reports whether id is an element the workbench page declared
// inside the file-manager tab: its Lists, rows, or a control of the tab's view.
func (state *State) fileTabOwns(id gfx.ID) bool {
	return !id.IsZero() && tree.Within(id.Scope(), fileTabScope())
}

// fileTabHit reports whether id belongs to the file-manager tab as the window
// sees it: a page element, or one of the hand-painted controls that keep the
// sftp window's names.
func (state *State) fileTabHit(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	return state.fileTabOwns(id) || tree.Within(id.Scope(), sftpWindowHits)
}

// sftpTabPaneRects lays the tab out as the window's view always did: padding
// around the body, a gap between the body, the transfer queue and the status
// line. The body takes the room the fixed children leave.
func sftpTabPaneRects(bounds gfx.Rect, queue, conflicts int) (body, queueRect, status gfx.Rect) {
	size := gfx.Size{Width: bounds.Width, Height: bounds.Height}
	inner := gfx.Rect{X: bounds.X + sftpWindowPad, Y: bounds.Y + sftpWindowPad,
		Width: max(size.Width-2*sftpWindowPad, 0), Height: max(size.Height-2*sftpWindowPad, 0)}
	children := 2
	queueHeight := float32(0)
	if queue > 0 {
		children = 3
		queueHeight = sftpQueueHeight(size, queue, conflicts)
	}
	body = gfx.Rect{X: inner.X, Y: inner.Y, Width: inner.Width,
		Height: max(inner.Height-sftpWindowGap*float32(children-1)-queueHeight-sftpWindowStatusHeight, 0)}
	if queue > 0 {
		queueRect = gfx.Rect{X: inner.X, Y: body.Y + body.Height + sftpWindowGap, Width: inner.Width, Height: queueHeight}
		status = gfx.Rect{X: inner.X, Y: queueRect.Y + queueRect.Height + sftpWindowGap, Width: inner.Width, Height: sftpWindowStatusHeight}
	} else {
		status = gfx.Rect{X: inner.X, Y: body.Y + body.Height + sftpWindowGap, Width: inner.Width, Height: sftpWindowStatusHeight}
	}
	return body, queueRect, status
}

// declareSFTPTab declares the active file-manager tab inside the workbench page.
// The tab's view is the window's own: the same panes, lists and status line, now
// named by the page and laid out at the tab's rectangle.
func (state *State) declareSFTPTab() {
	w := state.activeSFTPWindow()
	if w == nil {
		return
	}
	bounds := state.fileManagerPixelBounds(state.viewport)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.fileManagerRect = bounds
	w.ui.size = gfx.Size{Width: bounds.Width, Height: bounds.Height}
	w.ui.bounds = bounds
	w.ui.body, w.ui.queue = gfx.Rect{}, gfx.Rect{}
	w.ui.panes = [2]sftpWindowScratch{}
	ui.Part(fileTabPart)
	ui.Column().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).
		Clip().Background(state.Theme().Background).Children(func() {
		if w.view.worker == nil {
			w.ui.connect = sftpWindowConnectScratch{}
			w.declareConnecting()
			return
		}
		state.declareSFTPTabContent(w, bounds)
	})
	if w.view.bookmark.open && w.view.worker != nil {
		w.placeBrowser().declareBookmarkDialog()
	}
	if w.view.worker != nil && w.view.dialog != sftpDialogNone {
		state.declareSFTPDialog(bounds, w.view)
	}
	w.declareConfirmations()
	w.declarePlacesMenu()
	w.declareWindowMenu()
	w.declareHeaderMenus(&w.ui.headerAnchor)
	state.declareSFTPFileProperties(bounds, &w.fileProperties)
}

// declareSFTPTabContent declares the window's body, transfer queue and status
// line in the tab's container.
func (state *State) declareSFTPTabContent(w *sftpWindow, bounds gfx.Rect) {
	queue := w.queueCount()
	body, queueRect, status := sftpTabPaneRects(bounds, queue, w.ui.queueConflicts)
	w.ui.body, w.ui.queue = body, queueRect
	state.declareSFTPTabPanes(w, bounds, body)
	if queue > 0 {
		w.declareQueue(queueRect, bounds)
	}
	state.declareSFTPTabStatus(w, bounds, status)
}

// declareSFTPTabPanes declares the two panes inside the split, in the order the
// window shows them. Each pane is a Part of its own, so its List's generated
// identities follow the logical side even when the panes swap places.
func (state *State) declareSFTPTabPanes(w *sftpWindow, bounds, body gfx.Rect) {
	firstLocal := state.sftpWindowOrder == sftpLocalLeft
	w.declarePanes(body, firstLocal, true)
}

// declareSFTPTabStatus declares the line under the panes, as the window's view
// did: what a browse-synchronized pair shows, else the window's status.
func (state *State) declareSFTPTabStatus(w *sftpWindow, bounds, rect gfx.Rect) {
	ui.Column().Absolute().
		Left(rect.X - bounds.X).Top(rect.Y - bounds.Y).
		Width(rect.Width).Height(rect.Height).Children(func() {
		w.declareStatusLine()
	})
}

// paintSFTPTab paints what the workbench page's declaration leaves to the
// window: the split handle, the panes' hand-painted controls and scroll bars, the
// transfer queue, and the popups and messages the window owns. The tab's content
// itself is the page's, so it is painted already.
func (state *State) paintSFTPTab(canvas *gfx.Canvas, bounds gfx.Rect) {
	w := state.activeSFTPWindow()
	if w == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.fileManagerRect = bounds
	canvas.Clip(bounds)
	defer canvas.Unclip()
	if w.view.worker == nil {
		w.paintConnectingDetails(canvas)
		return
	}
	w.paintTabDetails(canvas, bounds)
}

// paintTabDetails paints the window's own parts of the tab after the page.
func (w *sftpWindow) paintTabDetails(canvas *gfx.Canvas, bounds gfx.Rect) {
	state := w.owner
	w.paintWindowTabStrip(canvas)
	firstLocal := state.sftpWindowOrder == sftpLocalLeft
	if s := &w.ui.panes[sideIndex(firstLocal)]; s.list.Valid() {
		w.paintPaneDetails(canvas, s, firstLocal)
	}
	if s := &w.ui.panes[sideIndex(!firstLocal)]; s.list.Valid() {
		w.paintPaneDetails(canvas, s, !firstLocal)
	}
	w.paintPaneHeaderOverlays(canvas, false)
	w.paintQueue(canvas, w.ui.queue, bounds)
	if w.drag.active {
		w.paintDrag(canvas)
	}
	w.notices.paintAt(canvas, state.Theme(), bounds, state.toastPlacement.position())
	w.ui.tooltip.Paint(canvas, state.Theme(), bounds, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
	if !w.pendingFocus.IsZero() {
		canvas.RequestFocus(w.pendingFocus)
		w.pendingFocus = gfx.ID{}
	}
}

// SFTPTabInput resolves text fields painted by the file manager hosted in a
// main-window tab. Its hand-painted fields keep the window's own identities.
func (state *State) SFTPTabInput(context app.TextInputContext) *app.TextInput {
	w := state.activeSFTPWindow()
	if w == nil || context.ID.IsZero() {
		return nil
	}
	return w.textInput(context)
}

func (state *State) sftpTabPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil {
		return gfx.EventResult{}, false
	}
	// A narrow assistant is a drawer over the file manager. A field on the
	// drawer may decline the press so Viva's normal text-input handling can
	// place the caret; it still must not fall through to the page behind it.
	if state.aiPanelVisible() && state.ai.panel.rect.Width > 0 &&
		pointInRect(event.X, event.Y, state.ai.panel.rect) {
		return gfx.EventResult{}, false
	}
	owns := state.fileTabOwns(event.Target)
	if !owns && !state.fileTabHit(event.Target) && !pointInRect(event.X, event.Y, state.fileManagerRect) {
		return gfx.EventResult{}, false
	}
	// The window's own behavior: rows and the drag they arm, scroll bars, the
	// split handle, popups and dialogs. Coordinates are already the window's.
	return w.pointer(event), true
}

func (state *State) sftpTabKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil {
		return gfx.EventResult{}, false
	}
	// The properties dialog a tab declares is modal for it, though the tab is
	// not a workbench modal: every key belongs to the window that opened it.
	if w.fileProperties.open {
		return w.key(event), true
	}
	if !state.fileTabHit(event.Target) {
		return gfx.EventResult{}, false
	}
	// A key over the file tab's hand-painted chrome is the file window's; the
	// page's Lists have already had their own keys.
	return w.key(event), true
}

func (state *State) sftpTabShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil || !state.fileTabHit(event.Target) {
		return gfx.EventResult{}, false
	}
	result := w.shortcut(event)
	return result, result.Handled
}

func (state *State) sftpTabScroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil || !pointInRect(event.X, event.Y, state.fileManagerRect) {
		return gfx.EventResult{}, false
	}
	// The List is the page's now, but a wheel notch moves whole rows and the
	// window owns that; it hands the resulting offset to the List.
	return w.scroll(event), true
}

func (state *State) sftpTabFileDrop(event gfx.FileDropEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil || event.Phase != gfx.FileDropLeave && !pointInRect(event.X, event.Y, state.fileManagerRect) {
		return gfx.EventResult{}, false
	}
	return w.fileDrop(event), true
}
