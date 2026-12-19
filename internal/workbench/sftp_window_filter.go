package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (w *sftpWindow) headerMenu() (int, bool) {
	for side := range 2 {
		if w.folder(side == 0).headerMenuOpen {
			return side, true
		}
	}
	return 0, false
}
func (w *sftpWindow) headerMenuOpen() bool { _, ok := w.headerMenu(); return ok }
func (w *sftpWindow) closeHeaderMenu() {
	for _, view := range w.windowViews() {
		if view != nil {
			view.lfolder.headerMenuOpen, view.sftpFolder.headerMenuOpen = false, false
		}
	}
}

func (w *sftpWindow) targetSide(id gfx.ID) (bool, bool) {
	for side := range 2 {
		if _, ok := id.In(sftpWindowBreadcrumbs[side]); ok {
			return side == 0, true
		}
		if id == sftpWindowPathEdit[side] {
			return side == 0, true
		}
		if _, ok := id.In(sftpWindowRecentHits[side]); ok {
			return side == 0, true
		}
		if id == sftpWindowHistoryBack[side] || id == sftpWindowHistoryForward[side] {
			return side == 0, true
		}
	}
	switch id {
	case hitSFTPBrowseSync, hitSFTPLocalPlaces, hitSFTPLocalStar:
		return true, true
	case hitSFTPBookmarkList, hitSFTPBookmarkToggle, hitSFTPNewLink, hitSFTPWindowUpload, hitSFTPWindowDownload:
		return false, true
	}
	if local, _, ok := w.rowTarget(id); ok {
		return local, true
	}
	for side := range 2 {
		if id == sftpWindowTreeToggle[side] {
			return side == 0, true
		}
		if _, ok := id.In(sftpWindowTreeRows[side]); ok {
			return side == 0, true
		}
		if _, ok := id.In(sftpWindowTreeDisclosures[side]); ok {
			return side == 0, true
		}
		if _, ok := id.In(sftpWindowSortHits[side]); ok {
			return side == 0, true
		}
		if _, ok := id.In(sftpWindowActions[side]); ok {
			return side == 0, true
		}
		for _, ids := range [][2]gfx.ID{sftpWindowPath, sftpWindowFilter, sftpWindowList, sftpWindowMore, sftpWindowFilterClear, sftpWindowFilterToggle, sftpWindowHidden, sftpWindowRefresh, sftpWindowUp, sftpWindowNewFile, sftpWindowNewFolder, sftpWindowTreeBar} {
			if id == ids[side] {
				return side == 0, true
			}
		}
	}
	return false, false
}

func (w *sftpWindow) applyFolderFilter(local bool) {
	w.cancelDrag()
	folder := w.folder(local)
	folder.rememberSelection()
	w.owner.applySFTPFilter(w.paneView(local), folder, false)
	w.ui.offset[sideIndex(local)] = float32(folder.first) * sftpRowHeight
}

func (w *sftpWindow) clickFilterControl(id gfx.ID) bool {
	if local, ok := w.targetSide(id); ok {
		w.setActivePane(local)
	}
	if id == hitSFTPWindowHeaderDismiss {
		w.closeHeaderMenu()
		return true
	}
	if w.headerMenuOpen() {
		w.closeHeaderMenu()
	}
	for side := range 2 {
		folder, local := w.folder(side == 0), side == 0
		view, remote := w.paneView(local), w.paneRemote(local)
		if w.owner.clickSFTPHistory(view, w.folderKind(local), id, sftpWindowHistoryBack[side], sftpWindowHistoryForward[side], sftpWindowRecentHits[side]) {
			return true
		}
		switch id {
		case sftpWindowMore[side]:
			w.cancelDrag()
			w.setActivePane(local)
			folder.headerMenuOpen = true
			return true
		case sftpWindowFilterToggle[side]:
			w.setActivePane(local)
			folder.filterOpen = !folder.filterOpen
			return true
		case sftpWindowHeaderEditor[side]:
			w.setActivePane(local)
			w.owner.openSFTPInEditor(view)
			return true
		case sftpWindowHidden[side]:
			w.setActivePane(local)
			folder.showHidden = !folder.showHidden
			w.owner.rememberSFTPShowHidden(!remote, folder.showHidden)
			w.applyFolderFilter(local)
			return true
		case sftpWindowFilterClear[side]:
			w.setActivePane(local)
			folder.clearFilter()
			w.applyFolderFilter(local)
			return true
		}
	}
	return false
}

func (w *sftpWindow) filterEscape(event gfx.KeyEvent) (gfx.EventResult, bool) {
	for side, id := range sftpWindowFilter {
		folder := w.folder(side == 0)
		if event.Target != id || !folder.filterOpen {
			continue
		}
		result := gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}
		if _, composing := folder.filterInputEditor().Composition(); composing || event.Repeat {
			return result, true
		}
		if folder.filterInputEditor().String() != "" {
			folder.clearFilter()
			w.applyFolderFilter(side == 0)
		} else {
			folder.filterOpen = false
			result.Focus = sftpWindowList[side]
			if len(folder.rows) > 0 {
				result.Focus = w.rowID(side, max(0, folder.selected))
			}
		}
		return result, true
	}
	return gfx.EventResult{}, false
}

// headerMenuRows is one pane's More menu as page menu rows: the history the pane
// can reach, the filters and hidden toggle, and the actions the bar could not fit.
func (w *sftpWindow) headerMenuRows(side int, paneWidth float32) menuRows {
	m, folder, local := w.owner.messages, w.folder(side == 0), side == 0
	remote := w.paneRemote(local)
	tools := m.Tools
	var rows menuRows
	ready := w.owner.sftpNavigationReady(w.paneView(local), !remote)
	_, canBack := folder.historyTarget(-1)
	_, canForward := folder.historyTarget(1)
	rows.add(components.ContextMenuItem{ID: sftpWindowHistoryBack[side], Label: tools.FilesBack, Shortcut: "Alt+Left", Disabled: !ready || !canBack})
	rows.add(components.ContextMenuItem{ID: sftpWindowHistoryForward[side], Label: tools.FilesForward, Shortcut: "Alt+Right", Disabled: !ready || !canForward})
	if paneWidth < sftpPaneNavigationWidth {
		// The bar leaves out Up and Refresh on a narrow pane: they are here instead.
		rows.add(components.ContextMenuItem{ID: sftpWindowUp[side], Label: m.SFTPUp, Icon: lucideIcons[iconSFTPUp], Disabled: w.upDisabled(local)})
		rows.add(components.ContextMenuItem{ID: sftpWindowRefresh[side], Label: m.SFTPRefresh, Icon: lucideIcons[iconRefresh], Disabled: w.refreshDisabled(local)})
	}
	if len(folder.history.recent) > 0 {
		rows.add(components.ContextMenuItem{Label: tools.FilesRecent, Disabled: true})
		for index, directory := range folder.history.recent {
			rows.add(components.ContextMenuItem{ID: sftpWindowRecentHits[side].At(index), Label: directory, Hint: directory, Disabled: !ready, Selected: directory == folder.path})
		}
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: sftpWindowFilterToggle[side], Label: tools.FilesFilterLabel, Icon: lucideIcons[iconSearch], Kind: components.ContextMenuCheckbox, Checked: folder.filterOpen || folder.filterInputEditor().String() != ""})
	if label, disabled := w.owner.sftpEditorItem(w.paneView(local), folder); label != "" {
		rows.add(components.ContextMenuItem{ID: sftpWindowHeaderEditor[side], Label: label, Icon: lucideIcons[iconExternal], Disabled: disabled})
	}
	busy := w.browse.pending != nil || !remote && w.pendingLocal != "" || remote && (w.paneView(local).busy || !w.paneConnected(local))
	rows.add(components.ContextMenuItem{
		ID:    sftpWindowActions[side].At(sftpWindowActionIndex(hitSFTPCalculateDirectorySize)),
		Label: m.SFTPWindow.CalculateDirectorySize, Icon: lucideIcons[iconInfo], Disabled: folder.path == "" || remote && w.paneView(local).openFiles == nil,
	})
	rows.add(components.ContextMenuItem{ID: sftpWindowNewFile[side], Label: m.SFTPNewFile, Icon: lucideIcons[iconSFTPNewFile], Disabled: busy})
	rows.add(components.ContextMenuItem{ID: sftpWindowNewFolder[side], Label: m.SFTPNewDirectory, Icon: lucideIcons[iconSFTPNewDirectory], Disabled: busy})
	if remote {
		rows.add(components.ContextMenuItem{ID: hitSFTPNewLink, Label: tools.TipNewLink, Icon: lucideIcons[iconLink], Disabled: busy})
		if paneWidth < sftpPaneTransferWidth {
			// The bar leaves out Upload and Download on a narrow pane: they are here instead.
			rows.add(components.ContextMenuItem{ID: hitSFTPWindowUpload, Label: m.SFTPWindow.Upload, Icon: lucideIcons[iconSFTPUpload], Disabled: !w.canTransfer(true)})
			rows.add(components.ContextMenuItem{ID: hitSFTPWindowDownload, Label: m.SFTPWindow.Download, Icon: lucideIcons[iconDownload], Disabled: !w.canTransfer(false)})
		}
	}
	return rows
}

// sftpPaneNavigationWidth is the pane width from which the bar shows Up and
// Refresh; a narrower pane offers them in its More menu.
const sftpPaneNavigationWidth = 340

// sftpPaneTransferWidth is the server pane width from which the bar shows
// Upload and Download; a narrower pane offers them in its More menu.
const sftpPaneTransferWidth = 420

// sftpPaneShortDateWidth is the pane width below which the modification time
// shows as a short date. It is its own breakpoint: it happens to equal
// sftpPaneTransferWidth, but the date column does not follow the bar.
const sftpPaneShortDateWidth = 420

// upDisabled reports whether a side cannot go up a folder now.
func (w *sftpWindow) upDisabled(local bool) bool {
	remote, view := w.paneRemote(local), w.paneView(local)
	return w.folder(local).path == "" || remote && (view.busy || !w.paneConnected(local))
}

// refreshDisabled reports whether a side cannot be read again now.
func (w *sftpWindow) refreshDisabled(local bool) bool {
	remote, view := w.paneRemote(local), w.paneView(local)
	return remote && (view.busy || (!w.paneConnected(local) && !(!local && w.right.view == nil && w.canReconnectOwned())))
}

// headerMenuAvailable reports whether the window's More menu may open now. A pane
// menu takes the press for itself and is declared with the page's dialogs, so the
// layout it hangs in must not be covered by another modal: a file being edited
// outside, or a dialog this window opened. A tab is a page of the workbench, whose
// transfer center and modal are declared over that same page and whose dismissal
// backdrop would take the press the menu opened on; a detached window owns its
// page, so the workbench's overlays are in another window and cannot be over it.
func (w *sftpWindow) headerMenuAvailable(local bool) bool {
	view := w.paneView(local)
	if view == nil {
		return false
	}
	if w.window == nil {
		return w.owner.sftpHeaderMenuAvailable(view)
	}
	return view.dialog == sftpDialogNone && view.editPath == ""
}

// declareHeaderMenus declares each pane's open More menu over the page, so its
// backdrop covers the window bar too. The menu hangs off the More button's own
// box: the page places it from the rectangle the control is laid out at, not the
// one the declaration can read before layout.
func (w *sftpWindow) declareHeaderMenus(anchors *[2]ui.Box) {
	for side := range 2 {
		folder := w.folder(side == 0)
		if !folder.headerMenuOpen {
			continue
		}
		if !w.headerMenuAvailable(side == 0) || !anchors[side].Valid() {
			folder.headerMenuOpen = false
			continue
		}
		rows := w.headerMenuRows(side, w.ui.panes[side].bounds.Width)
		w.owner.declareMenuOn(&folder.headerMenuOpen, anchors[side], &rows, func(id gfx.ID) {
			// The menu's rows are the pane's own controls. The filter, its
			// history and the editor answer to the dispatcher above; the folder
			// size, New file, New folder, New link, Upload and Download are the
			// actions the bar's buttons run, so they take the pane's click path.
			// A page menu takes the press for itself: a row it does not hand on
			// is a row that does nothing.
			if !w.clickFilterControl(id) {
				w.click(id)
			}
		})
	}
}
