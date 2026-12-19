package workbench

import (
	"fmt"
	"path"
	"path/filepath"
	"sync/atomic"

	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
)

type sftpPaneTabs struct {
	view           *sftpView
	session        Session
	sourceConn     Connection
	remoteTab      layoutcore.WorkspaceID
	own            bool
	localWorkspace layoutcore.WorkspaceID
	localTabs      map[layoutcore.WorkspaceID]*sftpLocalTabState
	remoteTabs     map[layoutcore.WorkspaceID]*sftpRemoteTabState
}

type sftpWindow struct {
	owner                   *State
	session                 Session
	window                  *app.ContentWindow
	view                    *sftpView
	closed, closeConfirm    bool
	closedSignal            atomic.Bool
	allowClose, afterClosed func()
	activeLocal             bool
	// pendingFocus is the control the next paint hands the keyboard to, for a
	// focus change the model makes outside an input event.
	pendingFocus                gfx.ID
	localRefresh                bool
	pendingLocal                string
	phase                       sshconn.Phase
	language                    i18n.Language
	pal                         *palette
	tabTitle                    string
	tabTitleSource              string
	tabTitleLanguage            i18n.Language
	tabTitleReady               bool
	shownPaths                  [2]string
	input                       app.TextInput
	notices                     fileNotices
	ui                          sftpWindowUI
	drag                        sftpWindowDrag
	marquee                     sftpMarquee
	deferredListings            [2]func()
	externalConflict            uint32
	ownsConnection              bool
	sourceConn, boundConn       Connection
	initialLocal, initialRemote string
	left, right                 sftpPaneTabs
	retiring                    []*sftpView
	ownWorkspace                layoutcore.WorkspaceID
	browse                      sftpBrowseSync
	fileProperties              sftpFileProperties
	sudoSFTP                    sudoSFTPDialog
	sudoSFTPOpen                bool
	directoryTree               [2]sftpDirectoryTree
	// frame and visible let another window find this one while a file drag is
	// outside its own content area. They are nil for a tab hosted by the main
	// window, which the drag finds through the tab strip instead.
	frame   func() (gfx.Rect, bool)
	visible func() bool
	// foreign is what another window's drag would drop here, for the highlight.
	foreign sftpForeignDrag
}

// sftpForeignDrag is a file drag from another window that would land in this
// window's pane. The highlight is cleared by the drag's source.
type sftpForeignDrag struct {
	active    bool
	fromLocal bool // the source folder is this computer's, answered by the source window
	left      bool // the target pane's side, not its folder kind
	target    string
	row       int
}

func (state *State) openSFTPWindow(source *Session) {
	if source == nil || source.conn == nil || !source.hasServer() || source.phase != sshconn.PhaseConnected || !state.sftpManagersAvailable() {
		return
	}
	if existing := state.sftpWindows[source.ID]; existing != nil && !existing.closed {
		existing.reveal()
		return
	}
	w := state.newSFTPWindow(source)
	if state.sftpOpenMode == sftpOpenTab {
		w.openTab()
	} else {
		w.show()
	}
}

func (state *State) newSFTPWindow(source *Session) *sftpWindow {
	w := &sftpWindow{owner: state, activeLocal: true, phase: source.phase, language: state.language, pal: state.pal, sourceConn: source.conn}
	order := sftpDefaultOrders[state.sftpDefaultSort]
	w.ui.sort = [2]sftpWindowSort{order, order}
	w.ownWorkspace = state.sftpOwnWorkspace(source)
	w.left = sftpPaneTabs{
		localWorkspace: state.sftpSourceWorkspace(source),
		localTabs:      make(map[layoutcore.WorkspaceID]*sftpLocalTabState),
		remoteTabs:     make(map[layoutcore.WorkspaceID]*sftpRemoteTabState),
	}
	w.right = sftpPaneTabs{
		own:        true,
		remoteTab:  w.ownWorkspace,
		localTabs:  make(map[layoutcore.WorkspaceID]*sftpLocalTabState),
		remoteTabs: make(map[layoutcore.WorkspaceID]*sftpRemoteTabState),
	}
	w.directoryTree[0].enabled = state.sftpDirectoryTree
	w.directoryTree[1].enabled = state.sftpDirectoryTree
	w.view = &sftpView{detached: w, busy: true, operation: sftpclient.OperationList}
	w.view.startListingStatus(state.messages.SFTPLoading)
	// Both panes open with the visibility last chosen for their side.
	w.view.sftpFolder.showHidden = state.sftpShowHidden
	w.view.lfolder.showHidden = state.sftpLocalShowHidden
	w.view.transferServer, w.view.transferAddress = source.Title, source.Address
	w.view.transferHost = transferHostFor(source)
	w.view.selected, w.view.lfolder.selected = -1, -1
	w.session = Session{ID: source.ID, HostID: source.HostID, Title: source.Title, Address: source.Address, host: source.host, conn: source.conn, endpoint: source.endpoint, phase: source.phase, files: w.view}
	w.ui.split = ui.SplitterState{Ratio: .5}
	w.initialLocal = state.localSideStart()
	if source.files != nil {
		w.initialRemote = source.files.path
		if source.files.lfolder.path != "" {
			w.initialLocal = source.files.lfolder.path
		}
	}
	// The reserved  tab answers the default folder; a workspace tab opens in
	// the folder its own shell or file panel last showed.
	if w.left.localWorkspace != 0 && (source.files == nil || source.files.lfolder.path == "") {
		if workspace, ok := state.workspaceInfo(w.left.localWorkspace); ok {
			w.initialLocal = w.localWorkspaceStart(workspace)
		}
	}
	// Opened from a terminal, the remote side starts where the shell is, as
	// the docked panel does when it opens. The docked panel's folder is only
	// a stand-in: it is stale while that panel shows its local side, was
	// browsed away or was never opened.
	if directory, ok := state.followedTerminalDirectory(source); ok {
		w.initialRemote = directory
	}
	if state.sftpWindows == nil {
		state.sftpWindows = make(map[uint32]*sftpWindow)
	}
	state.sftpWindows[source.ID] = w
	return w
}

func (w *sftpWindow) show() {
	state := w.owner
	window, err := state.options.OpenContentWindow(w.config(), nil)
	if err != nil {
		state.fileNotices.show(state.messages.SFTPWindow.Title, err.Error(), components.ToastError)
		w.onClosed()
		return
	}
	w.window = window
	w.frame = window.Frame
	w.visible = func() bool { return !window.Closed() && !window.Minimized() }
	if w.ownsConnection && w.session.relay != nil {
		w.session.relay.set(func() { window.Invalidate(); state.options.Invalidate() })
	}
	w.startBrowser()
	window.Invalidate()
}

func (w *sftpWindow) startBrowser() {
	if w.closed || w.view.worker != nil || !w.connected() {
		return
	}
	state := w.owner
	connection, mode := w.session.conn, w.session.host.Transfer
	w.boundConn = connection
	if !w.ownsConnection {
		w.sourceConn = connection
	}
	w.clearDirectoryTreeRequests()
	w.view.openFiles = func() (sftpclient.Remote, error) { return openRemoteFiles(connection, mode) }
	// Wake both windows when a transfer changes. w.invalidate alone only
	// repaints the detached window, leaving the transfer center in the main
	// window showing a completed upload as still running until some other
	// event invalidates it (closing the file window used to be that event).
	w.view.worker = sftpclient.NewWorker(w.view.openFiles, state.notifyForView(&w.session, w.view))
	w.view.adoptSFTPFilenameEncoding(w.session.host.Encoding)
	state.configureSFTPWorker(w.view)
	local, remote := w.initialLocal, w.initialRemote
	host := w.session.host
	if dir := localStartupFolder(host); dir != "" && state.listLocal(w.view, dir) == nil {
		local = dir
		w.initialLocal = dir
	} else {
		state.listLocal(w.view, local)
	}
	_, remoteStart := hostStartupFolders(host)
	if remoteStart != "" {
		state.listSFTPStartup(w.view, remoteStart, remote)
	} else {
		state.listSFTP(w.view, remote)
	}
	if w.directoryTree[0].enabled {
		w.enableDirectoryTree(0, local)
	}
	if w.directoryTree[1].enabled {
		w.enableDirectoryTree(1, remote)
	}
	w.invalidate()
}

func (w *sftpWindow) config() app.Config {
	base := app.Config{Title: w.owner.messages.SFTPWindow.Title + " — " + w.session.Title + " · " + w.session.Address, Icon: AppIcon(), Width: 1200, Height: 800, MinWidth: sftpWindowMinWidth, MinHeight: sftpWindowMinHeight, WindowMode: app.WindowCustomTitlebar, TitlebarHeight: standaloneTitlebarHeight, WindowControls: w.owner.WindowControlsStyle, ClearColor: windowClearColor(w.pal.workspace), WindowBorderColor: func() app.Color { return windowClearColor(w.pal.windowStroke) }, Tree: Tree(), Paint: w.paint, OnWake: w.wake, OnPointer: w.pointer, OnKey: w.key, OnShortcut: w.shortcut, OnScroll: w.scroll, OnFileDrop: w.fileDrop, TextInput: w.textInput, OnCloseRequest: w.requestClose, OnClosed: w.onClosed}
	// The window's page routes its chrome, its panes' Lists and its connecting
	// state. The window keeps Paint (it also paints the toolbar controls, dialogs
	// and transfer queue the page only lays out) and OnScroll (a wheel notch moves
	// whole rows, and the window hands the offset to each List).
	config := desktop.Configure(w.windowPage(), base)
	config.Paint = base.Paint
	config.OnScroll = w.scrollWindow
	config.OnActivate = w.activate
	return config
}

func (w *sftpWindow) connected() bool {
	return w.session.conn != nil && w.session.conn.Status().Phase == sshconn.PhaseConnected
}

func (w *sftpWindow) wake() {
	if w.closed {
		return
	}
	if w.ownsConnection {
		w.owner.pumpSFTPConnections()
		w.owner.showNextPrompt()
	} else {
		w.syncBorrowedConnection()
	}
	w.pump()
	w.owner.pumpExternalEdits()
}

// wakeEmbedded runs the per-browser work for a main-window tab. State.Wake has
// already pumped standalone connections and authentication prompts once for the
// whole workbench, so doing that here would make every open file tab scan all
// the others.
func (w *sftpWindow) wakeEmbedded() {
	if w.closed {
		return
	}
	w.pump()
	w.owner.pumpExternalEdits()
}

func (w *sftpWindow) pump() {
	w.pumpRetiredViews()
	if w.view.worker == nil && w.left.view == nil && w.right.view == nil {
		return
	}
	w.pumpOwnView()
	w.pumpPaneView(true)
	w.pumpPaneView(false)
	if w.externalConflict != 0 && w.owner.editByID(w.externalConflict) == nil {
		w.externalConflict = 0
	}
	if w.view.dialog != sftpDialogNone || w.left.view != nil && w.left.view.dialog != sftpDialogNone || w.right.view != nil && w.right.view.dialog != sftpDialogNone {
		w.cancelDrag()
	}
	w.view.local = !w.paneRemote(w.activeLocal)
	if w.localRefresh && w.pendingLocal == "" && !sftpTransfersActive(w.view.transfers) {
		w.localRefresh = false
		w.owner.listLocal(w.view, w.view.lfolder.path)
	}
	for side, folder := range []*sftpFolder{w.folder(true), w.folder(false)} {
		if folder.path != w.shownPaths[side] {
			w.ui.offset[side] = 0
			w.shownPaths[side] = folder.path
		}
	}
}

func (w *sftpWindow) pumpOwnView() {
	if w.view.worker == nil {
		return
	}
	w.owner.pumpSFTP(&w.session)
	if !w.connected() {
		if w.view.sudo {
			w.owner.forgetSFTPDocumentAccess(w.view)
			w.owner.abandonSFTPDelete(w.view, true)
			w.view.worker.Interrupt()
			w.view.worker.Close()
			w.owner.refreshSFTPTransfers(w.view)
			w.owner.archiveTransfers(w.view)
			w.view.worker = nil
			w.view.openFiles = nil
			w.view.sudo = false
			w.boundConn = nil
		}
		w.browse.enabled, w.browse.pending = false, nil
		if w.view.dialog == sftpDialogBrowseCreateDirectory {
			w.owner.closeSFTPDialog(w.view)
		}
		w.clearPendingSudoSFTP()
	}
}

// pumpPaneView keeps a pane's borrowed server alive: it follows the terminal's
// connection and drains the view's own worker.
func (w *sftpWindow) pumpPaneView(local bool) {
	pane := w.paneState(local)
	if pane.view == nil {
		return
	}
	if _, ok := w.owner.sessionByIDPointer(pane.session.ID); !ok {
		// The terminal this pane borrowed is gone; the pane returns to its own
		// side and the window stays open.
		w.savePaneWorkspace(local)
		w.releasePaneView(local)
		if local {
			w.selectLocalWorkspace(0)
		} else {
			w.showRightOwn()
		}
		return
	}
	if !w.syncPaneConnection(local) {
		return
	}
	w.owner.pumpSFTPView(&pane.session, pane.view)
}

// syncPaneConnection points a pane's view at the borrowed session's current
// connection. It reports whether the view has a worker to pump.
func (w *sftpWindow) syncPaneConnection(local bool) bool {
	pane := w.paneState(local)
	if pane.view == nil {
		return false
	}
	source, ok := w.owner.sessionByIDPointer(pane.session.ID)
	if !ok || source.conn == nil || source.conn.Status().Phase != sshconn.PhaseConnected {
		// The terminal is between connections. The view keeps the worker it has,
		// so keep draining it: a copy in flight only settles through that pump,
		// and the pane follows the new connection once there is one. The
		// tradeoff is that a terminal that never reconnects leaves the pane on a
		// worker whose connection is gone, where freezing it would have shown
		// nothing; draining it keeps a transfer's progress and its result.
		return pane.view.worker != nil
	}
	if source.conn != pane.sourceConn || pane.view.worker == nil {
		// A copy still reads from or writes into this view. Reconnecting now
		// would end the connection it holds; keep that connection and pump it so
		// the copy can settle, then the pane follows the new connection.
		if pane.view.copiesInFlight() && pane.view.worker != nil {
			return true
		}
		pane.session.conn = source.conn
		pane.session.phase = source.phase
		pane.session.endpoint = source.endpoint
		pane.sourceConn = source.conn
		w.reconnectPaneView(local, source)
	}
	return pane.view != nil && pane.view.worker != nil
}

// reconnectPaneView reopens a pane's worker on a new connection of the terminal
// it borrows, keeping its folder unless the host changed.
func (w *sftpWindow) reconnectPaneView(local bool, source *Session) {
	pane := w.paneState(local)
	view := pane.view
	if view == nil || source == nil || source.conn == nil || view.copiesInFlight() {
		return
	}
	side := sideIndex(local)
	state := w.owner
	targetDir := view.sftpFolder.path
	if view.transferAddress != "" && source.Address != "" && view.transferAddress != source.Address {
		view.sftpFolder.history = sftpHistory{}
		view.sftpFolder.path = ""
		view.sftpFolder.allRows, view.sftpFolder.rows, view.sftpFolder.crumbs = nil, nil, nil
		targetDir = ""
		resetDirectoryTree(&w.directoryTree[side])
	}
	if targetDir == "" {
		targetDir = w.remoteWorkspaceStart(source)
	}
	view.transferServer, view.transferAddress = source.Title, source.Address
	view.transferHost = transferHostFor(source)
	// A deletion, extraction or compression running on the old worker would
	// never report back to the view; it is stopped and settled before the
	// worker goes, exactly as the window's own view does on a reconnect.
	state.abandonSFTPWork(view, true)
	if view.worker != nil {
		view.worker.Interrupt()
		view.worker.Close()
		state.refreshSFTPTransfers(view)
		state.archiveTransfers(view)
	}
	for id := range view.remoteCopies {
		state.releaseRemoteCopySource(view, id)
	}
	view.remoteCopies = nil
	w.invalidateDirectoryTree(local)
	view.forgetListings()
	view.remoteSeq++
	view.navigation = sftpNavigation{}
	view.waitingNavigation = sftpNavigation{}
	view.waiting, view.preparingPath, view.abandonedPath, view.pathRequest = "", "", "", ""
	view.errorText, view.refreshStatus, view.status, view.sudo, view.busy = "", "", "", false, false
	view.resetSharedFiles()
	connection, mode := source.conn, source.host.Transfer
	view.openFiles = func() (sftpclient.Remote, error) { return openRemoteFiles(connection, mode) }
	view.worker = sftpclient.NewWorker(view.openFiles, state.notifyForView(source, view))
	view.adoptSFTPFilenameEncoding(source.host.Encoding)
	state.configureSFTPWorker(view)
	for _, document := range state.fileWindows.documents {
		if document.view == view && !document.local && !document.closed && document.worker != nil {
			document.worker.Close()
			document.openRemoteWorker(view.acquireFiles())
		}
	}
	state.listSFTP(view, targetDir)
	if w.directoryTree[side].enabled {
		if w.directoryTree[side].rootPath == "" {
			w.enableDirectoryTree(side, targetDir)
		} else {
			w.loadExpandedDirectoryTree(local)
		}
	}
	w.invalidate()
}

func (view *sftpView) invalidateDetached() {
	if view.detached != nil {
		view.detached.invalidate()
	}
}

func (state *State) syncSFTPWindows() {
	for _, w := range state.sftpWindows {
		if w.closed {
			continue
		}
		w.syncBorrowedConnection()
		phase := w.session.phase
		if w.session.conn != nil {
			phase = w.session.conn.Status().Phase
		}
		if w.phase != phase || w.language != state.language || w.pal != state.pal {
			w.phase, w.language, w.pal = phase, state.language, state.pal
			w.session.phase = phase
			w.invalidate()
		}
	}
}

func (w *sftpWindow) syncBorrowedConnection() {
	if w == nil || w.closed || w.ownsConnection || w.owner == nil {
		return
	}
	source, ok := w.owner.sessionByIDPointer(w.session.ID)
	if !ok {
		return
	}
	if source.conn != w.sourceConn {
		w.sourceConn = source.conn
		w.session.conn = source.conn
		w.session.phase = source.phase
		w.session.endpoint = source.endpoint
		w.session.sudoCommands, w.session.sudoPassword = false, ""
		w.clearPendingSudoSFTP()
		w.phase = source.phase
		w.invalidate()
	}
	if w.connected() && (w.boundConn != w.sourceConn || w.view.worker == nil) {
		w.reconnectBrowser(source)
	}
}

func (w *sftpWindow) reconnectBrowser(source *Session) {
	if w == nil || w.closed || source == nil || !w.connected() {
		return
	}
	state := w.owner
	prevAddress := w.view.transferAddress
	if prevAddress == "" {
		prevAddress = w.session.Address
	}
	endpointChanged := source.Address != "" && prevAddress != "" && source.Address != prevAddress

	// A deletion, extraction or compression running on the old worker would
	// never report back to the view; it is stopped and settled before the
	// worker goes.
	state.abandonSFTPWork(w.view, true)
	if w.view.worker != nil {
		w.view.worker.Interrupt()
		w.view.worker.Close()
		state.refreshSFTPTransfers(w.view)
		state.archiveTransfers(w.view)
	}
	for id := range w.view.remoteCopies {
		state.releaseRemoteCopySource(w.view, id)
	}
	w.view.remoteCopies = nil
	w.clearDirectoryTreeRequests()
	w.invalidateDirectoryTree(false)
	w.view.forgetListings()
	w.view.remoteSeq++
	w.view.navigation = sftpNavigation{}
	w.view.waitingNavigation = sftpNavigation{}
	w.view.waiting = ""
	w.view.preparingPath = ""
	w.view.abandonedPath = ""
	w.view.pathRequest = ""
	w.view.errorText = ""
	w.view.refreshStatus = ""
	w.view.status = ""
	w.view.sudo = false
	w.clearPendingSudoSFTP()
	w.view.busy = false
	w.browse.enabled, w.browse.pending = false, nil

	if !w.ownsConnection {
		w.sourceConn = source.conn
		w.session.HostID = source.HostID
		w.session.Title = source.Title
		w.session.Address = source.Address
		w.session.host = source.host
		w.session.conn = source.conn
		w.session.phase = source.phase
		w.session.endpoint = source.endpoint
		w.session.sudoCommands, w.session.sudoPassword = false, ""
		w.phase = source.phase
		w.view.transferServer, w.view.transferAddress = source.Title, source.Address
		w.view.transferHost = transferHostFor(source)
		if w.window == nil {
			state.rebuildFileTabOptions()
		}
	} else {
		w.phase = w.session.phase
	}

	targetDir := w.view.sftpFolder.path
	if targetDir == "" {
		if w.view.restorePath != "" {
			targetDir = w.view.restorePath
		} else {
			targetDir = w.initialRemote
		}
	}
	if endpointChanged {
		w.view.sftpFolder.history = sftpHistory{}
		w.view.sftpFolder.path = ""
		w.view.sftpFolder.allRows = nil
		w.view.sftpFolder.rows = nil
		w.view.sftpFolder.crumbs = nil
		targetDir, w.initialRemote, w.view.restorePath = "", "", ""
		resetDirectoryTree(&w.directoryTree[1])
	} else {
		w.view.restorePath = targetDir
	}

	connection, mode := w.session.conn, w.session.host.Transfer
	w.boundConn = connection
	w.view.openFiles = func() (sftpclient.Remote, error) { return openRemoteFiles(connection, mode) }
	w.view.worker = sftpclient.NewWorker(w.view.openFiles, state.notifyForView(&w.session, w.view))
	w.view.adoptSFTPFilenameEncoding(w.session.host.Encoding)
	state.configureSFTPWorker(w.view)

	// The window connected again, possibly to another host: the documents must
	// not keep a lease on the subsystem of the connection it left.
	w.view.resetSharedFiles()
	for _, document := range state.fileWindows.documents {
		if document.view == w.view && !document.local && !document.closed && document.worker != nil {
			document.worker.Close()
			document.openRemoteWorker(w.view.acquireFiles())
		}
	}
	if w.view.lfolder.path == "" {
		state.listLocal(w.view, w.initialLocal)
	}
	state.listSFTP(w.view, targetDir)
	if w.directoryTree[1].enabled {
		if w.directoryTree[1].rootPath == "" {
			w.enableDirectoryTree(1, targetDir)
		} else {
			w.loadExpandedDirectoryTree(false)
		}
	}
	w.invalidate()
	state.options.Invalidate()
}

// A native transfer window receives its own OnWake callback. A manager hosted
// by a main-window tab does not, so the workbench pumps it here even while
// another tab is visible. This keeps transfers and document polling alive in
// the background without painting the hidden manager.
func (state *State) wakeEmbeddedSFTPWindows() {
	for _, w := range state.sftpWindows {
		if w != nil && !w.closed && w.window == nil {
			w.wakeEmbedded()
		}
	}
}

func (state *State) closeSFTPWindows() {
	for _, w := range state.sftpWindows {
		w.afterClosed = nil
		if w.window != nil {
			w.window.Close()
		} else {
			w.onClosed()
		}
		w.releaseConnection()
	}
	state.sftpWindows = nil
	state.sftpTabs = nil
	state.activeSFTPTab = 0
}

func (w *sftpWindow) requestClose(allow func()) {
	if w.hasWork() {
		w.allowClose = allow
		w.closeConfirm = true
		w.cancelDrag()
		w.invalidate()
		return
	}
	allow()
}

func (w *sftpWindow) closeDescription() string {
	if w.window == nil {
		return w.owner.messages.SFTPWindow.CloseTabDescription
	}
	return w.owner.messages.SFTPWindow.CloseDescription
}

func (w *sftpWindow) onClosed() {
	if w.closedSignal.Swap(true) {
		return
	}
	w.closed = true
	w.releasePaneView(true)
	w.releasePaneView(false)
	for _, view := range w.retiring {
		w.finishPaneViewRelease(view)
	}
	w.retiring = nil
	w.owner.cancelReconnect(&w.session)
	w.fileProperties.close()
	w.view.sftpFolder.stopSizeCalculation()
	w.view.lfolder.stopSizeCalculation()
	w.clearPendingSudoSFTP()
	w.browse.pending, w.browse.enabled = nil, false
	if w.ownsConnection && w.owner.modalSession == w.session.ID {
		w.owner.closeModal()
	}
	w.deferredListings = [2]func(){}
	w.view.localSeq++
	w.view.remoteSeq++
	w.cancelDrag()
	w.clearDirectoryTreeRequests()
	// The copied server files stay available while another terminal keeps the
	// connection; only a window that takes its own connection away ends them.
	if w.ownsConnection {
		w.owner.clearSFTPRemoteClipboardFrom(w.view)
	}
	w.owner.cancelRemoteCopiesFrom(w.view)
	if w.view.cancelExtract != nil {
		w.view.cancelExtract()
	}
	w.view.extracting = false
	w.view.compression = nil
	w.owner.dropWindowExternalEdits(w)
	if w.view.sudo {
		w.owner.forgetSFTPDocumentAccess(w.view)
	}
	if w.view.worker != nil {
		// The window's connection is going away with it. Its unfinished uploads
		// and downloads keep their partial files and wait for a view of the same
		// host (ADR 0028).
		w.owner.abandonSFTPDelete(w.view, false)
		w.view.worker.Interrupt()
		w.view.worker.Close()
		w.owner.refreshSFTPTransfers(w.view)
		w.owner.archiveTransfers(w.view)
	}
	w.view.openFiles = nil
	w.view.sudo = false
	w.owner.options.Invalidate()
	w.view.rows = nil
	w.view.lfolder.rows = nil
	w.view.forgetListings()
	w.releaseConnection()
	if w.afterClosed != nil {
		next := w.afterClosed
		w.afterClosed = nil
		next()
	}
}

func (state *State) confirmSFTPWindows(allow func()) bool {
	for _, w := range state.sftpWindows {
		if !w.hasWork() {
			continue
		}
		w.afterClosed = func() {
			if !state.confirmSFTPWindows(allow) {
				allow()
			}
		}
		w.requestClose(w.closeHostNow)
		w.reveal()
		return true
	}
	return false
}

// invalidateSFTPWindows repaints every manager after a setting that changes
// their shared presentation. A native manager repaints itself; a tab asks the
// main window, which hosts it.
func (state *State) invalidateSFTPWindows() {
	for _, w := range state.sftpWindows {
		if !w.closed {
			w.invalidate()
		}
	}
	state.options.Invalidate()
}

func (w *sftpWindow) invalidate() {
	if w == nil || w.closedSignal.Load() || w.owner == nil {
		return
	}
	if w.window != nil {
		w.window.Invalidate()
		return
	}
	w.owner.options.Invalidate()
}

func (w *sftpWindow) reveal() {
	if w == nil || w.closed {
		return
	}
	if w.window != nil {
		w.window.Show()
		w.window.Invalidate()
		return
	}
	w.owner.activateSFTPTab(w.session.ID)
}

func (w *sftpWindow) closeHostNow() {
	if w == nil || w.closed {
		return
	}
	if w.window != nil {
		w.window.Close()
		return
	}
	w.owner.removeSFTPTab(w)
}

func (w *sftpWindow) requestHostClose() {
	if w == nil || w.closed {
		return
	}
	if w.window != nil {
		w.window.RequestClose()
		return
	}
	w.owner.requestCloseSFTPTab(w)
}

func (w *sftpWindow) hasWork() bool {
	if w.view.extracting || w.owner.edits.opening.active && w.owner.edits.opening.origin == w {
		return true
	}
	for i := range w.owner.edits.list {
		if w.owner.edits.list[i].origin == w {
			return true
		}
	}
	// A copy this window is the source of still reads through its connection:
	// closing the window must ask first, and cancel it if the user agrees.
	views := []*sftpView{w.view, w.left.view, w.right.view}
	views = append(views, w.retiring...)
	for _, view := range views {
		if view == nil {
			continue
		}
		if view.extracting || len(view.outgoingCopies) > 0 {
			return true
		}
		if view.worker != nil && sftpTransfersActive(view.worker.Transfers(nil)) {
			return true
		}
	}
	return false
}

func (w *sftpWindow) paneState(local bool) *sftpPaneTabs {
	if local {
		return &w.left
	}
	return &w.right
}

// paneView is the view a pane reads. A pane borrows its own view while it shows
// a workspace's server; otherwise it reads the window's own view.
func (w *sftpWindow) paneView(local bool) *sftpView {
	pane := w.paneState(local)
	if pane.view != nil {
		return pane.view
	}
	return w.view
}

// paneRemote reports whether a pane browses a server rather than this computer.
func (w *sftpWindow) paneRemote(local bool) bool {
	pane := w.paneState(local)
	return pane.view != nil || !local && pane.own
}

// windowViews is every view the window shows. Retiring views are left out: the
// pane no longer shows them, so their transfers keep running but the window
// does not claim them as its own.
func (w *sftpWindow) windowViews() []*sftpView {
	views := []*sftpView{w.view}
	if w.left.view != nil {
		views = append(views, w.left.view)
	}
	if w.right.view != nil && w.right.view != w.view {
		views = append(views, w.right.view)
	}
	return views
}

// sameCopyOntoItself reports whether a remote copy would write each entry over
// the file it reads: the same server's folder on both sides. A pane's session
// names the server when both panes borrow it; otherwise two sessions compare by
// the connection they share or the endpoint they dialed.
func sameCopyOntoItself(source, target *Session, sourceDir, targetDir string) bool {
	if source == nil || target == nil {
		return false
	}
	sameServer := source.conn != nil && target.conn != nil && source.conn == target.conn ||
		source.ID != 0 && source.ID == target.ID ||
		// Matching endpoints do not prove one filesystem: a pane borrowing a
		// container workspace dials the host's endpoint but shows the container's
		// files, where the same path is another place.
		(source.endpoint != (sshconn.Endpoint{}) && source.endpoint == target.endpoint &&
			source.containerCommand == "" && target.containerCommand == "")
	if !sameServer {
		return false
	}
	return sameSFTPPath(false, cleanSFTPPath(false, sourceDir), cleanSFTPPath(false, targetDir))
}

// paneSession is the session a pane's server belongs to; nil for this computer.
func (w *sftpWindow) paneSession(local bool) *Session {
	pane := w.paneState(local)
	if pane.view != nil {
		return &pane.session
	}
	if !local && pane.own {
		return &w.session
	}
	return nil
}

// paneConnected reports whether a pane can browse its directory: this computer
// always can.
func (w *sftpWindow) paneConnected(local bool) bool {
	session := w.paneSession(local)
	return session == nil || session.conn != nil && session.conn.Status().Phase == sshconn.PhaseConnected
}

// setActivePane marks the pane the user acted on, so local-side operations read
// the view side that pane shows.
func (w *sftpWindow) setActivePane(local bool) {
	w.activeLocal = local
	w.view.local = !w.paneRemote(local)
}

// anyDialog reports a dialog open on either pane; a dialog takes every input.
func (w *sftpWindow) anyDialog() bool {
	return w.view.dialog != sftpDialogNone || w.left.view != nil && w.left.view.dialog != sftpDialogNone ||
		w.right.view != nil && w.right.view.dialog != sftpDialogNone
}

// anyBookmarkOpen reports the favorite editor open on the window's view or a
// pane's borrowed one; it is a dialog of its own, outside dialog.
func (w *sftpWindow) anyBookmarkOpen() bool {
	return w.view.bookmark.open || w.left.view != nil && w.left.view.bookmark.open ||
		w.right.view != nil && w.right.view.bookmark.open
}

// conflictView is the view with a transfer conflict prompt waiting for a
// choice: a borrowed pane queues its own transfers, so the window's own view is
// not enough. Its buttons and keys must answer on that view, not on the
// window's empty prompt. Panes are checked first so a live prompt wins over a
// stale one on the window's own view.
func (w *sftpWindow) conflictView() *sftpView {
	for _, view := range []*sftpView{w.left.view, w.right.view, w.view} {
		if view != nil && len(view.conflictPrompt.targets) > 0 {
			return view
		}
	}
	return nil
}

// dialogView is the view whose dialog or favorite editor is open, so its
// fields, buttons and popups read the pane that opened it.
func (w *sftpWindow) dialogView() *sftpView {
	for _, pane := range []*sftpPaneTabs{&w.left, &w.right} {
		if pane.view != nil && (pane.view.dialog != sftpDialogNone || pane.view.rename != nil || pane.view.bookmark.open) {
			return pane.view
		}
	}
	return w.view
}

// placesView is the view whose places menu is open. The menu belongs to the
// pane that opened it, which may borrow another server's view.
func (w *sftpWindow) placesView() *sftpView {
	for _, view := range w.windowViews() {
		if view != nil && view.bookmarksOpen {
			return view
		}
	}
	return nil
}

// anyBookmarksOpen reports a places menu open on any view of the window.
func (w *sftpWindow) anyBookmarksOpen() bool { return w.placesView() != nil }

// closeBookmarks closes the places menu on every view of the window.
func (w *sftpWindow) closeBookmarks() {
	for _, view := range w.windowViews() {
		if view != nil {
			view.bookmarksOpen = false
		}
	}
}

// statusView is the view whose status, error and deletion the status line
// reports. A borrowed pane writes its own errors, deletions and archive work
// into its own view, so the window's own view is not enough: a deletion or an
// archive under way wins, since it brings a cancel the user must be able to
// reach, then an error on show. With nothing to act on, the active pane's
// status leads, and any other view's recent status follows.
func (w *sftpWindow) statusView() *sftpView {
	views := w.windowViews()
	for _, view := range views {
		if view != nil && (view.deletingRemote() || view.extracting || view.compression != nil) {
			return view
		}
	}
	for _, view := range views {
		if view != nil && view.errorText != "" {
			return view
		}
	}
	active := w.paneView(w.activeLocal)
	if active != nil && active.status != "" {
		return active
	}
	for _, view := range views {
		if view != nil && view.status != "" {
			return view
		}
	}
	return active
}

// viewLeft reports that a view is the left pane's, whose tree, offsets and
// path editor are indexed as side 0.
func (w *sftpWindow) viewLeft(view *sftpView) bool {
	return view != nil && view == w.left.view
}

func (w *sftpWindow) folder(local bool) *sftpFolder {
	if !w.paneRemote(local) {
		return &w.view.lfolder
	}
	return &w.paneView(local).sftpFolder
}

func (w *sftpWindow) navigate(local bool, location string) {
	remote, view := w.paneRemote(local), w.paneView(local)
	if view.dialog != sftpDialogNone || view.bookmark.open || w.closeConfirm || w.sudoSFTPOpen || w.browse.pending != nil || (remote && (!w.paneConnected(local) || view.busy)) {
		return
	}
	w.setActivePane(local)
	w.cancelDrag()
	if remote {
		location = path.Clean(location)
	} else {
		location = filepath.Clean(location)
	}
	w.startBrowseNavigation(local, location)
}

func (w *sftpWindow) openEntry(local bool, index int) {
	w.activateEntry(local, index, false)
}

func (w *sftpWindow) activateEntry(local bool, index int, doubleClick bool) {
	remote, view := w.paneRemote(local), w.paneView(local)
	if w.closeConfirm || w.sudoSFTPOpen || view.dialog != sftpDialogNone || w.browse.pending != nil || !remote && w.pendingLocal != "" || remote && (!w.paneConnected(local) || view.busy) {
		return
	}
	folder := w.folder(local)
	if index < 0 || index >= len(folder.rows) {
		return
	}
	entry := folder.rows[index].entry
	if entry.LinkBroken {
		return
	}
	w.setActivePane(local)
	folder.selectRow(index, 0)
	w.selectionChanged(local)
	if local && doubleClick && w.owner.doubleClickLocalFile(w.view, entry) {
		return
	}
	if entry.IsDir() {
		location := path.Join(folder.path, entry.Name)
		if !remote {
			location = filepath.Join(folder.path, entry.Name)
		}
		w.navigate(local, location)
	} else {
		location := path.Join(folder.path, entry.Name)
		if !remote {
			location = filepath.Join(folder.path, entry.Name)
		}
		w.owner.openFileWindow(view, location, !remote)
	}
}

func (w *sftpWindow) queueSelection(local bool) {
	var entries []sftpclient.Entry
	for _, row := range w.folder(local).rows {
		if row.selected {
			entries = append(entries, row.entry)
		}
	}
	w.queueEntries(local, entries, w.folder(local).path, w.folder(!local).path)
}

// remoteNavigationAway reports whether the remote side is on its way to a
// directory other than target. An upload may start while the remote side is
// busy with other work, but not into the directory the user is leaving: it
// would land where the user no longer looks.
func remoteNavigationAway(view *sftpView, target string) bool {
	if view == nil {
		return false
	}
	for _, pending := range [...]string{view.pathRequest, view.preparingPath} {
		if pending != "" && pending != target {
			return true
		}
	}
	return false
}

func (w *sftpWindow) queueEntries(fromLocal bool, entries []sftpclient.Entry, sourceDir, targetDir string) {
	w.queueEntriesFrom(w, fromLocal, !fromLocal, entries, sourceDir, targetDir)
}

// paneTransferBlocked reports whether a dialog on either pane owns the next
// transfer decision.
func (w *sftpWindow) paneTransferBlocked() bool {
	return w.fileProperties.open || w.closeConfirm || w.sudoSFTPOpen ||
		w.view.dialog != sftpDialogNone || w.left.view != nil && w.left.view.dialog != sftpDialogNone ||
		w.right.view != nil && w.right.view.dialog != sftpDialogNone
}

// queueEntriesFrom queues a drag whose source and target panes may belong to
// different windows. Resolving both panes explicitly keeps a borrowed source
// from being mistaken for the source window's own server.
func (w *sftpWindow) queueEntriesFrom(sourceWindow *sftpWindow, sourceLocal bool, targetLocal bool, entries []sftpclient.Entry, sourceDir, targetDir string) {
	if sourceWindow == nil || sourceDir == "" || targetDir == "" || len(entries) == 0 {
		return
	}
	if sourceWindow == w && sourceLocal == targetLocal {
		return
	}
	if sourceWindow.paneTransferBlocked() || w.paneTransferBlocked() {
		return
	}
	sourceView, sourceRemote := sourceWindow.paneView(sourceLocal), sourceWindow.paneRemote(sourceLocal)
	targetView, targetRemote := w.paneView(targetLocal), w.paneRemote(targetLocal)
	if !sourceRemote && !targetRemote {
		w.notifyDualLocal()
		return
	}
	if sourceRemote && (!sourceWindow.paneConnected(sourceLocal) || sourceView.worker == nil || sourceView.busy) || !sourceRemote && sourceWindow.pendingLocal != "" {
		return
	}
	// A busy remote target still takes an upload: the worker queues it, and the
	// pane it is shown in keeps its own folder. It refuses one aimed at a folder
	// the target pane is already leaving, and any transfer that reads the remote
	// side waits for it.
	if targetRemote && (!w.paneConnected(targetLocal) || targetView.worker == nil || targetView.busy && (!sourceLocal || remoteNavigationAway(targetView, targetDir))) || !targetRemote && w.pendingLocal != "" {
		return
	}
	if sourceRemote && targetRemote {
		queued, rejected := w.owner.queueRemoteCopies(targetView, copySourceFromView(sourceView), sourceDir, targetDir, entries)
		w.reportRemoteCopy(queued, rejected, targetDir)
		return
	}
	if sourceRemote {
		requests := make([]sftpDownloadRequest, 0, len(entries))
		for _, entry := range entries {
			if entry.LinkBroken {
				continue
			}
			requests = append(requests, sftpDownloadRequest{
				view: sourceView, remoteDir: sourceDir, entry: entry,
				localPath: filepath.Join(targetDir, safeLocalName(sourceView.displayFilename(entry.Name))),
			})
		}
		queued := w.owner.queueSFTPDownloads(sourceView, requests)
		if queued > 0 {
			w.localRefresh = true
		}
		if queued < len(entries) && sourceView.dialog == sftpDialogNone {
			w.notices.show(w.owner.messages.SFTPWindow.Title, fmt.Sprintf(w.owner.messages.SFTPWindow.QueueRejectedFmt, len(entries)-queued), components.ToastWarning)
		}
		return
	}
	if targetView.worker == nil {
		return
	}
	queued := 0
	var batch []uint64
	for _, entry := range entries {
		if entry.LinkBroken {
			continue
		}
		name, err := targetView.remoteFilename(entry.Name)
		if err != nil {
			w.notices.show(w.owner.messages.SFTPWindow.Title, w.owner.sftpNameEncodingError(targetView, entry.Name), components.ToastError)
			continue
		}
		if id, accepted := targetView.worker.QueueUpload(filepath.Join(sourceDir, entry.Name), path.Join(targetDir, name), entry.IsDir() && !entry.IsLink(), sftpclient.ExistingFail); accepted {
			queued++
			batch = append(batch, id)
		}
	}
	targetView.recordUploadBatch(batch)
	if queued > 0 {
		targetView.status = fmt.Sprintf(w.owner.messages.SFTPQueuedFmt, fmt.Sprintf("%d → %s", queued, targetView.displayFilename(targetDir)))
		targetView.errorText = ""
		w.owner.refreshSFTPTransfers(targetView)
	}
	if queued < len(entries) {
		w.notices.show(w.owner.messages.SFTPWindow.Title, fmt.Sprintf(w.owner.messages.SFTPWindow.QueueRejectedFmt, len(entries)-queued), components.ToastWarning)
	}
}
