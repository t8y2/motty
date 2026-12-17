package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (w *sftpWindow) headerMenu() (int, bool) {
	for side := range 2 {
		if folder := w.sideFolder(side); folder != nil && folder.headerMenuOpen {
			return side, true
		}
	}
	return 0, false
}

func (w *sftpWindow) headerMenuOpen() bool { _, ok := w.headerMenu(); return ok }

func (w *sftpWindow) closeHeaderMenu() {
	for _, tab := range w.allTabs() {
		if tab.view != nil {
			tab.view.lfolder.headerMenuOpen = false
			tab.view.sftpFolder.headerMenuOpen = false
		}
	}
}

func (w *sftpWindow) targetSide(id gfx.ID) (int, bool) {
	for side := range 2 {
		if w.targetsFilterPanelControl(id, side) {
			return side, true
		}
		if _, ok := id.In(sftpWindowBreadcrumbs[side]); ok {
			return side, true
		}
		if id == sftpWindowPathEdit[side] {
			return side, true
		}
		if _, ok := id.In(sftpWindowRecentHits[side]); ok {
			return side, true
		}
		if id == sftpWindowHistoryBack[side] || id == sftpWindowHistoryForward[side] {
			return side, true
		}
		if _, ok := id.In(sftpPaneSubtabHits[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpPaneSubtabCloseHits[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpPanePickerGroupHits[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpPanePickerHostHits[side]); ok {
			return side, true
		}
	}
	if id == hitSFTPBrowseSync {
		return 0, true
	}
	if side, _, ok := w.rowTarget(id); ok {
		return side, true
	}
	for side := range 2 {
		if id == sftpWindowTreeToggle[side] {
			return side, true
		}
		if _, ok := id.In(sftpWindowTreeRows[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpWindowTreeDisclosures[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpWindowSortHits[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpWindowActions[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpPaneSubtabMenuHits[side]); ok {
			return side, true
		}
		if _, ok := id.In(sftpPaneSubtabMenuCloseHits[side]); ok {
			return side, true
		}
		if tree.Within(id.Scope(), sftpPaneSubtabMenuScope[side]) {
			return side, true
		}
		for _, ids := range [][2]gfx.ID{
			sftpWindowPath, sftpWindowFilter, sftpWindowList, sftpWindowMore,
			sftpWindowFilterClear, sftpWindowFilterToggle, sftpWindowHidden,
			sftpWindowRefresh, sftpWindowUp, sftpWindowParentRow, sftpWindowNewFile, sftpWindowNewFolder,
			sftpWindowTreeBar, sftpWindowTreeSplit, sftpPaneSudoMode, sftpPanePlacesList, sftpPanePlacesStar,
			sftpPaneTransferBtn, sftpPaneSubtabAdd, sftpPaneSubtabOverflow, sftpPaneSubtabMenuCard, sftpPaneSelectHostBtn, sftpPaneOpenLocalBtn,
			sftpPanePickerBack, sftpPanePickerLocal, sftpPanePickerSearch,
			sftpPaneConnectClose, sftpPaneConnectRetry, sftpPaneConnectAuth, sftpPaneConnectStart,
		} {
			if id == ids[side] {
				return side, true
			}
		}
	}
	return 0, false
}

func (w *sftpWindow) applyFolderFilter(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil || tab.view == nil {
		return
	}
	w.cancelDrag()
	folder := tab.folder()
	folder.rememberSelection()
	w.owner.applySFTPFilter(tab.view, folder, false)
	w.syncFilterOffset(side)
}

// syncFilterOffset brings the pane's pixel scroll position in line with the
// model's first visible row after a filter changed the row set.
func (w *sftpWindow) syncFilterOffset(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil || tab.view == nil {
		return
	}
	tab.offset = float32(tab.folder().first) * sftpRowHeight
	w.ui.offset[side] = tab.offset
}

// commitFilterExtDraft commits the extension draft from inside the quick
// popover and keeps a detached pane's scroll offset in step with the rows.
func (w *sftpWindow) commitFilterExtDraft(view *sftpView, folder *sftpFolder, side int) bool {
	if !w.owner.commitSFTPFilterExtDraft(view, folder) {
		return false
	}
	w.syncFilterOffset(side)
	return true
}

func (w *sftpWindow) targetsFilterPanelControl(id gfx.ID, side int) bool {
	for _, candidate := range []gfx.ID{
		sftpWindowFilterOptions[side], sftpWindowFilterReset[side], sftpWindowFilterExt[side], sftpWindowFilterToday[side],
	} {
		if id == candidate {
			return true
		}
	}
	for _, scope := range []gfx.Scope{
		sftpWindowFilterKind[side], sftpWindowFilterType[side], sftpWindowFilterSize[side], sftpWindowFilterAge[side],
	} {
		if _, ok := id.In(scope); ok {
			return true
		}
	}
	return false
}

func (w *sftpWindow) clickFilterControl(id gfx.ID) bool {
	if side, ok := w.targetSide(id); ok {
		w.setActiveSide(side)
	}
	if id == hitSFTPWindowHeaderDismiss {
		w.closeHeaderMenu()
		return true
	}
	if w.headerMenuOpen() {
		w.closeHeaderMenu()
	}
	for side := range 2 {
		tab := w.visibleTabOn(side)
		if tab == nil || !tab.ready() {
			continue
		}
		folder, local := tab.folder(), tab.isLocal()
		ids := sftpWindowFilterPanelIDsFor(side)
		if id == ids.options {
			w.setActiveSide(side)
			if !folder.filterOpen {
				folder.filterOpen = true
			}
			w.owner.clickSFTPFilterPanel(tab.view, folder, id, ids)
			return true
		}
		if folder.filterPanelOpen && w.owner.clickSFTPFilterPanel(tab.view, folder, id, ids) {
			w.setActiveSide(side)
			tab.offset = float32(folder.first) * sftpRowHeight
			w.ui.offset[side] = tab.offset
			return true
		}
		if w.owner.clickSFTPHistory(tab.view, local, id, sftpWindowHistoryBack[side], sftpWindowHistoryForward[side], sftpWindowRecentHits[side]) {
			return true
		}
		switch id {
		case sftpWindowMore[side]:
			w.cancelDrag()
			w.setActiveSide(side)
			folder.headerMenuOpen = true
			return true
		case sftpWindowFilterToggle[side]:
			w.setActiveSide(side)
			folder.filterOpen = !folder.filterOpen
			return true
		case sftpWindowHeaderEditor[side]:
			w.setActiveSide(side)
			tab.view.local = local
			w.owner.openSFTPInEditor(tab.view)
			return true
		case sftpWindowHidden[side]:
			w.setActiveSide(side)
			folder.showHidden = !folder.showHidden
			w.owner.rememberSFTPShowHidden(local, folder.showHidden)
			w.applyFolderFilter(side)
			return true
		case sftpWindowFilterClear[side]:
			w.setActiveSide(side)
			folder.clearFilter()
			w.applyFolderFilter(side)
			return true
		}
	}
	return false
}

func (w *sftpWindow) filterEscape(event gfx.KeyEvent) (gfx.EventResult, bool) {
	for side, id := range sftpWindowFilter {
		folder := w.sideFolder(side)
		if folder == nil || event.Target != id || !folder.filterOpen {
			continue
		}
		result := gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}
		if _, composing := folder.filterInputEditor().Composition(); composing || event.Repeat {
			return result, true
		}
		if folder.filterInputEditor().String() != "" {
			folder.clearFilter()
			w.applyFolderFilter(side)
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

func (w *sftpWindow) headerMenuRows(side int, paneWidth float32) menuRows {
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		return menuRows{}
	}
	m, folder, local := w.owner.messages, tab.folder(), tab.isLocal()
	tools := m.Tools
	var rows menuRows
	ready := w.owner.sftpNavigationReady(tab.view, local)
	_, canBack := folder.historyTarget(-1)
	_, canForward := folder.historyTarget(1)
	rows.add(components.ContextMenuItem{ID: sftpWindowHistoryBack[side], Label: tools.FilesBack, Shortcut: "Alt+Left", Disabled: !ready || !canBack})
	rows.add(components.ContextMenuItem{ID: sftpWindowHistoryForward[side], Label: tools.FilesForward, Shortcut: "Alt+Right", Disabled: !ready || !canForward})
	if paneWidth < sftpPaneNavigationWidth {
		rows.add(components.ContextMenuItem{ID: sftpWindowRefresh[side], Label: m.SFTPRefresh, Icon: lucideIcons[iconRefresh], Disabled: w.refreshDisabled(side)})
	}
	if len(folder.history.recent) > 0 {
		rows.add(components.ContextMenuItem{Label: tools.FilesRecent, Disabled: true})
		for index, directory := range folder.history.recent {
			rows.add(components.ContextMenuItem{ID: sftpWindowRecentHits[side].At(index), Label: directory, Hint: directory, Disabled: !ready, Selected: directory == folder.path})
		}
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: sftpWindowFilterToggle[side], Label: tools.FilesFilterLabel, Icon: lucideIcons[iconSearch], Kind: components.ContextMenuCheckbox, Checked: folder.filterOpen || folder.filterInputEditor().String() != ""})
	if label, disabled := w.owner.sftpEditorItem(tab.view, folder); label != "" {
		rows.add(components.ContextMenuItem{ID: sftpWindowHeaderEditor[side], Label: label, Icon: lucideIcons[iconExternal], Disabled: disabled})
	}
	busy := w.browse.pending != nil || (local && tab.pendingLocal != "") || (!local && (tab.view.busy || !tab.connected()))
	rows.add(components.ContextMenuItem{
		ID:    sftpWindowActions[side].At(sftpWindowActionIndex(hitSFTPCalculateDirectorySize)),
		Label: m.SFTPWindow.CalculateDirectorySize, Icon: lucideIcons[iconInfo], Disabled: folder.path == "" || (!local && tab.view.openFiles == nil),
	})
	rows.add(components.ContextMenuItem{ID: sftpWindowNewFile[side], Label: m.SFTPNewFile, Icon: lucideIcons[iconSFTPNewFile], Disabled: busy})
	rows.add(components.ContextMenuItem{ID: sftpWindowNewFolder[side], Label: m.SFTPNewDirectory, Icon: lucideIcons[iconSFTPNewDirectory], Disabled: busy})
	if !local {
		rows.add(components.ContextMenuItem{ID: hitSFTPNewLink, Label: tools.TipNewLink, Icon: lucideIcons[iconLink], Disabled: busy})
	}
	if paneWidth < sftpPaneTransferWidth {
		transferGlyph := uint8(iconSFTPUpload)
		if !local {
			if other := w.visibleTabOn(1 - side); other != nil && other.isLocal() {
				transferGlyph = iconDownload
			} else {
				transferGlyph = iconCopy
			}
		}
		rows.add(components.ContextMenuItem{ID: sftpPaneTransferBtn[side], Label: w.transferButtonLabel(side), Icon: lucideIcons[transferGlyph], Disabled: !w.canTransferFrom(side)})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: sftpPaneSubtabAdd[side], Label: m.SFTPWindow.NewPaneTab, Icon: lucideIcons[iconPlus]})
	return rows
}

const (
	sftpPaneNavigationWidth = 340
	sftpPaneTransferWidth   = 420
	sftpPaneShortDateWidth  = 420
)

func (w *sftpWindow) upDisabled(side int) bool {
	return w.browse.pending != nil || w.sideBusy(side) || w.parentDirectory(side) == ""
}

func (w *sftpWindow) refreshDisabled(side int) bool {
	tab := w.visibleTabOn(side)
	if tab == nil || w.browse.pending != nil {
		return true
	}
	if tab.isLocal() {
		return tab.pendingLocal != "" || tab.view.localBusy
	}
	return tab.view.busy || (!tab.connected() && !tab.canReconnectOwned())
}

func (w *sftpWindow) declareHeaderMenus(anchors *[2]ui.Box) {
	side, open := w.headerMenu()
	if !open || !anchors[side].Valid() {
		return
	}
	tab := w.visibleTabOn(side)
	if tab == nil || tab.view == nil || !w.owner.sftpHeaderMenuAvailable(tab.view) {
		if folder := w.sideFolder(side); folder != nil {
			folder.headerMenuOpen = false
		}
		return
	}
	rows := w.headerMenuRows(side, w.ui.panes[side].bounds.Width)
	folder := tab.folder()
	w.owner.declareMenuOn(&folder.headerMenuOpen, anchors[side], &rows, func(id gfx.ID) {
		if !w.clickFilterControl(id) {
			w.click(id)
		}
	})
}
