package workbench

import (
	"path"
	"path/filepath"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// sftpWindow is the singleton dual-pane multi-tab SFTP workspace hosted inside
// the pinned top SFTP tab. Each side (0 = left, 1 = right) manages its own
// independent list of local and remote tabs.
type sftpWindow struct {
	owner              *State
	wakeMain           func() // captured before workers start
	panes              [2]sftpWorkspacePane
	retired            []*sftpPaneTab // closed tabs awaiting document or outgoing-copy settlement before releasing their SSH connection
	activeSide         int
	nextTabID          uint64
	closed             bool
	closeConfirm       bool
	closeConfirmTitle  string
	closeConfirmDesc   string
	closeConfirmAction string
	closedSignal       atomic.Bool
	closingTab         *sftpPaneTab
	allowClose         func()
	afterClosed        func()
	// pendingFocus is the control the next paint hands the keyboard to, for a
	// focus change the model makes outside an input event.
	pendingFocus      gfx.ID
	language          i18n.Language
	pal               *palette
	input             app.TextInput
	notices           fileNotices
	ui                sftpWindowUI
	drag              sftpWindowDrag
	subtabDrag        sftpSubtabDrag
	subtabInline      sftpSubtabInline
	subtabContextMenu sftpSubtabContextMenu
	containerMenu     sftpContainerMenu
	marquee           sftpMarquee
	deferredListings  [2]func()
	externalConflict  uint32
	browse            sftpBrowseSync
	fileProperties    sftpFileProperties
	sudoSFTP          sudoSFTPDialog
	sudoSFTPOpen      bool
	// foreign is kept for cross-window drag highlight compatibility.
	foreign sftpForeignDrag
	// Only the wake target crosses threads. The UI owns detached and the
	// rest of the host state; workers must not query the native window.
	detached         bool
	detachedInactive bool // UI thread only; set by the detached window's activation callbacks
	detachedWindow   atomic.Pointer[app.ContentWindow]
	detachedPage     *ui.Page
	detachedRoot     string
	detachedSubLeft  string
	detachedSubRight string
	detachedSubText  string
	chipDrag         detachedChipDrag
	transferDock     sftpTransferDock
}

// sftpForeignDrag is a file drag from another window that would land in this
// workspace's pane.
type sftpForeignDrag struct {
	active    bool
	fromLocal bool
	side      int
	tabID     uint64
	target    string
	row       int
}

// openSFTPWindow routes a terminal's "File transfer" action into the single
// pinned top SFTP workspace tab (or its standalone window if detached or
// configured to open in a separate window), reusing the live SSH connection.
func (state *State) openSFTPWindow(source *Session) {
	if source == nil || source.conn == nil || !source.hasServer() || source.phase != sshconn.PhaseConnected || state.terminalOnly {
		return
	}
	useWindow := state.sftpWorkspaceDetached() || state.moduleDefaultDetached(moduleSFTPWorkspace)
	w := state.ensureSFTPWorkspaceOnEntry(false)
	state.clearBroadcast()
	if existing, side := w.findOpenTabForSession(source); existing != nil {
		w.selectPaneTab(side, existing.id)
		if existing.pendingConnect {
			w.connectPendingTab(existing, false)
		} else if existing.connected() && !existing.ownsConnection {
			existing.syncBorrowedConnection()
		}
		if source.files != nil && source.files.container && source.filesContainer != nil {
			if existing.ready() {
				w.showSessionContainerOnTab(existing, side, source)
			} else {
				location := source.filesContainer
				existing.pendingContainer = &sftpPendingContainer{
					id:     location.id,
					name:   location.name,
					engine: location.engine,
					path:   sessionContainerDirectory(source.files),
				}
			}
		} else {
			state.syncTerminalDirectoryToTab(source, existing)
		}
		state.presentSFTPWorkspace(useWindow)
		state.save()
		w.invalidate()
		return
	}
	side := w.targetSideForRemoteEntry()
	w.openRemoteTabFromSession(side, source, true)
	state.presentSFTPWorkspace(useWindow)
	w.invalidate()
}

// syncTerminalDirectoryToTab moves an already open tab to the terminal's
// current directory when file transfer is opened explicitly. A tab inside a
// container follows the terminal only when the terminal runs in that same
// container; entering a container stays the user's choice.
func (state *State) syncTerminalDirectoryToTab(source *Session, tab *sftpPaneTab) {
	if source == nil || tab == nil || tab.owner == nil || !tab.ready() || tab.view == nil {
		return
	}
	var directory string
	var ok bool
	if tab.container != nil {
		if state.sftpFollowOff {
			return
		}
		directory, ok = state.containerTerminalDirectory(source, tab.container)
	} else {
		directory, ok = state.terminalStartupDirectory(source)
	}
	if !ok || tab.folder() == nil || tab.folder().path == directory {
		return
	}
	// The same guards that hold back automatic following also protect an
	// explicit open from overwriting a path the user is editing or a busy view.
	if state.followSFTPUserBusy(source, tab.view) || !state.sftpNavigationReady(tab.view, false) {
		return
	}
	if state.sftpPathInput && tab.view.pathField.path == tab.view.path && tab.view.pathField.editor.String() != tab.view.path {
		return
	}
	if window := tab.view.detached; window != nil && (window.drag.armed || window.drag.active || window.foreign.active) {
		return
	}
	tab.owner.navigateTab(tab, directory)
}

// wakeEmbedded pumps every open tab in the workspace (both foreground and
// background sub-tabs) so transfers, directory listings, and external edits
// stay alive while the user works in another tab or sub-tab.
func (w *sftpWindow) wakeEmbedded() {
	if w == nil || w.closed {
		return
	}
	for _, tab := range w.allTabs() {
		tab.pump()
	}
	if w.externalConflict != 0 && w.owner.editByID(w.externalConflict) == nil {
		w.externalConflict = 0
	}
	w.owner.pumpExternalEdits()
	w.owner.pumpRevealResults()
}

func (view *sftpView) invalidateDetached() {
	if view != nil && view.detached != nil && (view.paneTab == nil || !view.paneTab.closedSignal.Load()) {
		view.detached.invalidate()
	}
}

func (state *State) syncSFTPWindows() {
	w := state.sftpWorkspace
	if w == nil || w.closed {
		return
	}
	repaint := w.language != state.language || w.pal != state.pal
	if repaint {
		w.language, w.pal = state.language, state.pal
	}
	for _, tab := range w.allTabs() {
		if tab.isLocal() {
			continue
		}
		tab.syncBorrowedConnection()
		phase := tab.session.phase
		if tab.session.conn != nil {
			phase = tab.session.conn.Status().Phase
		}
		if tab.session.phase != phase {
			tab.session.phase = phase
			repaint = true
		}
	}
	if repaint {
		w.invalidate()
	}
}

func (state *State) wakeEmbeddedSFTPWindows() {
	if w := state.sftpWorkspace; w != nil && !w.closed {
		w.wakeEmbedded()
	}
}

func (state *State) closeSFTPWindows() {
	w := state.sftpWorkspace
	if w == nil {
		return
	}
	w.afterClosed = nil
	w.onClosed()
	state.sftpWorkspace = nil
}

func (w *sftpWindow) onClosed() {
	if w == nil || w.closedSignal.Swap(true) {
		return
	}
	w.closed = true
	w.detachTransferOrigin()
	w.transferDock.clearTransient()
	w.fileProperties.close()
	w.clearPendingSudoSFTP()
	w.clearTransientUI()
	w.browse.pending, w.browse.enabled = nil, false
	w.deferredListings = [2]func(){}
	for _, tab := range w.allTabs() {
		tab.onClosed()
	}
	w.panes[0].tabs = nil
	w.panes[1].tabs = nil
	w.panes[0].activeTabID = 0
	w.panes[1].activeTabID = 0
	if w.owner != nil && w.owner.options.Invalidate != nil {
		w.owner.options.Invalidate()
	}
	if w.afterClosed != nil {
		next := w.afterClosed
		w.afterClosed = nil
		next()
	}
}

// confirmSFTPWindows checks whether any open sub-tab across both panes has
// active transfers, extractions, or external edits before closing the app.
func (state *State) confirmSFTPWindows(allow func()) bool {
	w := state.sftpWorkspace
	if w == nil || w.closed {
		return false
	}
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab == nil || tab.closed || !tab.hasWork() {
				continue
			}
			w.clearTransientUI()
			w.panes[side].activeTabID = tab.id
			w.panes[side].mode = sftpPaneTabs
			w.activeSide = side
			w.closingTab = tab
			w.closeConfirm = true
			w.closeConfirmTitle = ""
			w.closeConfirmDesc = ""
			w.closeConfirmAction = ""
			w.allowClose = func() {
				w.clearCloseConfirm()
				w.removePaneTab(tab, false)
				if !state.confirmSFTPWindows(allow) {
					allow()
				}
			}
			if state.sftpWorkspaceDetached() {
				w.detachedWindow.Load().Show()
			} else {
				state.revealPinnedSFTPTab()
				state.setActiveSection(sectionSFTP)
			}
			w.invalidate()
			return true
		}
	}
	return false
}

func (state *State) invalidateSFTPWindows() {
	if w := state.sftpWorkspace; w != nil && !w.closed {
		w.invalidate()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (w *sftpWindow) invalidate() {
	if w == nil || w.closedSignal.Load() || w.owner == nil {
		return
	}
	// Viva's invalidator is safe even if docking closes the window after Load.
	if win := w.detachedWindow.Load(); win != nil {
		win.Invalidate()
	}
	if w.wakeMain != nil {
		w.wakeMain()
	}
}

func (w *sftpWindow) reveal() {
	if w == nil || w.closed || w.owner == nil {
		return
	}
	if win := w.detachedWindow.Load(); w.detached && !win.Closed() {
		win.Show()
		win.Invalidate()
		return
	}
	w.owner.openPinnedSFTPTab()
}

func (w *sftpWindow) clearCloseConfirm() {
	w.closeConfirm = false
	w.closeConfirmTitle = ""
	w.closeConfirmDesc = ""
	w.closeConfirmAction = ""
	w.closingTab = nil
	w.allowClose = nil
}

func (w *sftpWindow) closeConfirmTitleText() string {
	if w.closeConfirmTitle != "" {
		return w.closeConfirmTitle
	}
	return w.owner.messages.SFTPWindow.CloseTitle
}

func (w *sftpWindow) closeDescription() string {
	if w.closeConfirmDesc != "" {
		return w.closeConfirmDesc
	}
	return w.owner.messages.SFTPWindow.CloseTabDescription
}

func (w *sftpWindow) closeConfirmButtonText() string {
	if w.closeConfirmAction != "" {
		return w.closeConfirmAction
	}
	return w.owner.messages.SFTPWindow.CloseTransfers
}

func (w *sftpWindow) hasWork() bool {
	if w == nil || w.closed {
		return false
	}
	for _, tab := range w.allTabs() {
		if tab.hasWork() {
			return true
		}
	}
	return false
}

func (w *sftpWindow) navigateSide(side int, location string) {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return
	}
	w.navigateTab(tab, location)
}

func (w *sftpWindow) parentDirectory(side int) string {
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		return ""
	}
	folder := tab.folder()
	if folder == nil {
		return ""
	}
	current := folder.path
	if tab.isLocal() {
		if !filepath.IsAbs(current) {
			return ""
		}
		current = filepath.Clean(current)
		parent := filepath.Dir(current)
		if parent != current {
			return parent
		}
		return ""
	}
	if path.IsAbs(current) && path.Clean(current) != "/" {
		return path.Dir(path.Clean(current))
	}
	return ""
}

func (w *sftpWindow) navigateParent(side int) {
	if !w.upDisabled(side) {
		w.navigateTab(w.visibleTabOn(side), w.parentDirectory(side))
	}
}

func (w *sftpWindow) navigateTab(tab *sftpPaneTab, location string) {
	if w == nil || tab == nil || tab.closed || w.anyModalOpen() || w.browse.pending != nil {
		return
	}
	if !tab.isLocal() && (!tab.connected() || tab.view.busy) {
		return
	}
	side, ok := w.sideOfTab(tab)
	if !ok {
		return
	}
	w.setActiveSide(side)
	w.cancelDrag()
	if tab.isLocal() {
		location = filepath.Clean(location)
	} else {
		location = path.Clean(location)
	}
	w.startBrowseNavigationForTab(tab, location, sftpNavigationManual, 0)
}

func (w *sftpWindow) openEntry(side, index int) {
	w.activateEntry(side, index, false)
}

func (w *sftpWindow) activateEntry(side, index int, doubleClick bool) {
	tab := w.visibleTabOn(side)
	if tab == nil || w.anyModalOpen() || w.browse.pending != nil || w.sideBusy(side) {
		return
	}
	folder := tab.folder()
	if folder == nil || index < 0 || index >= len(folder.rows) {
		return
	}
	entry := folder.rows[index].entry
	if entry.LinkBroken {
		return
	}
	w.setActiveSide(side)
	folder.selectRow(index, 0)
	w.markSideSelectionChanged(side)
	if tab.isLocal() {
		w.owner.activateLocalEntry(tab.view, entry, doubleClick)
		return
	}
	location := path.Join(folder.path, entry.Name)
	if entry.IsDir() {
		w.navigateTab(tab, location)
	} else if doubleClick && w.owner.remoteDoubleClickOpensExternally() {
		w.owner.startExternalEdit(&tab.session, tab.view)
	} else {
		w.owner.openFileWindow(tab.view, location, false)
	}
}

func (w *sftpWindow) queueSelectionFromSide(fromSide int) {
	w.queueSelectionWith(fromSide, nil)
}

func (w *sftpWindow) queueSelectionWith(fromSide int, run sftpclient.ArchiveCommand) {
	src := w.visibleTabOn(fromSide)
	dst := w.visibleTabOn(1 - fromSide)
	if src == nil || dst == nil || !src.ready() || !dst.ready() {
		return
	}
	srcFolder := src.folder()
	dstFolder := dst.folder()
	if srcFolder == nil || dstFolder == nil || srcFolder.path == "" || dstFolder.path == "" {
		return
	}
	var entries []sftpclient.Entry
	for _, row := range srcFolder.rows {
		if row.selected {
			entries = append(entries, row.entry)
		}
	}
	w.transferBetweenTabsWith(src, dst, entries, srcFolder.path, dstFolder.path, run)
}
