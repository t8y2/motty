package workbench

import (
	"fmt"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sftpclient"
)

type sftpWindowDrag struct {
	armed, active, fromLocal bool
	fromSide                 int
	fromTabID                uint64
	start, at                gfx.Point
	sourceDir                string
	entries                  []sftpclient.Entry
	screen                   gfx.Point
	outside                  bool
	target                   sftpDragTarget
	highlighted              *sftpWindow
	highlightedTab           *State
	highlightedTerminal      *State
}

type sftpDragTarget struct {
	kind     uint8 // sftpDragNone, sftpDragPeer, sftpDragSubtab, sftpDragMove, sftpDragTerminal
	peer     *sftpWindow
	side     int
	subtabID uint64
	local    bool
	dir      string
	row      int
	move     sftpMoveTarget
	state    *State
	session  uint32
}

const (
	sftpDragNone uint8 = iota
	sftpDragPeer
	sftpDragSubtab
	sftpDragMove
	sftpDragTerminal
)

func (w *sftpWindow) cancelDrag() {
	w.clearDragHighlights()
	w.drag = sftpWindowDrag{}
	pending := w.deferredListings
	w.deferredListings = [2]func(){}
	for _, apply := range pending {
		if apply != nil && !w.closed {
			apply()
		}
	}
}

func (w *sftpWindow) clearDragHighlights() {
	if peer := w.drag.highlighted; peer != nil {
		peer.foreign = sftpForeignDrag{}
		peer.invalidate()
	}
	if state := w.drag.highlightedTab; state != nil && state.foreignFileTab != 0 {
		state.foreignFileTab = 0
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}
	if state := w.drag.highlightedTerminal; state != nil {
		state.clearTerminalPathDrop()
		state.invalidateWindow()
	}
	w.drag.highlighted, w.drag.highlightedTab, w.drag.highlightedTerminal = nil, nil, nil
}

func (w *sftpWindow) trackFileDrag(event gfx.PointerEvent) {
	w.drag.screen = gfx.Point{X: event.ScreenX, Y: event.ScreenY}
	w.drag.at = gfx.Point{X: event.X, Y: event.Y}
	w.drag.outside = event.X < 0 || event.Y < 0 || event.X >= event.Viewport.Width || event.Y >= event.Viewport.Height

	// 1. Terminal pane or SFTP workspace in another window accepts the drag.
	if w.drag.outside {
		if state, session, bounds, ok := w.owner.terminalPaneAtScreen(w.drag.screen); ok && sftpPathDropAllowed(w.drag.fromLocal, session) {
			w.setDragPeerHighlight(nil, false, 0, "", -1)
			w.setDragTerminalHighlight(state, session.ID, bounds)
			w.drag.target = sftpDragTarget{kind: sftpDragTerminal, state: state, session: session.ID}
			return
		}
		if drop, ok := w.owner.workspaceDropTargetAt(w.drag.screen, w); ok {
			w.setDragTerminalHighlight(nil, 0, gfx.Rect{})
			w.setDragPeerHighlight(drop.window, w.drag.fromLocal, drop.side, drop.target, drop.row)
			drop.window.foreign.tabID = drop.tabID
			drop.window.invalidate()
			dstTab, _ := drop.window.findTabByID(drop.tabID)
			if dstTab == nil && drop.tabID == 0 {
				dstTab = drop.window.visibleTabOn(drop.side)
			}
			w.drag.target = sftpDragTarget{kind: sftpDragPeer, peer: drop.window, side: drop.side, subtabID: drop.tabID, local: dstTab != nil && dstTab.isLocal(), dir: drop.target, row: drop.row}
			return
		}
	}
	w.setDragTerminalHighlight(nil, 0, gfx.Rect{})

	if !w.drag.outside || event.Viewport.Width <= 0 {
		// 2. Dropping onto any ready sub-tab header (including background sub-tabs).
		if dstTab, dstSide, dir, ok := w.subtabDropTarget(event.X, event.Y, w.drag.fromTabID); ok {
			w.setDragPeerHighlight(nil, false, 0, "", -1)
			w.drag.target = sftpDragTarget{kind: sftpDragSubtab, peer: w, side: dstSide, subtabID: dstTab.id, local: dstTab.isLocal(), dir: dir, row: -1}
			return
		}
		// 3. Dropping onto the opposite pane's file list or subfolder row.
		otherSide := 1 - w.drag.fromSide
		if target, row, valid := w.dropTargetSide(otherSide, event.X, event.Y); valid {
			dstTab := w.visibleTabOn(otherSide)
			w.setDragPeerHighlight(nil, false, 0, "", -1)
			w.drag.target = sftpDragTarget{kind: sftpDragPeer, peer: w, side: otherSide, local: dstTab != nil && dstTab.isLocal(), dir: target, row: row}
			return
		}
		// 4. Moving within the same tab (subfolder row, directory tree node, breadcrumb).
		if move := w.sameSideMoveTarget(event.X, event.Y); move.kind != sftpMoveTargetNone {
			w.setDragPeerHighlight(nil, false, 0, "", -1)
			w.drag.target = sftpDragTarget{kind: sftpDragMove, peer: w, side: w.drag.fromSide, local: w.drag.fromLocal, dir: move.dir, row: move.row, move: move}
			return
		}
	}
	if !w.drag.outside {
		w.setDragPeerHighlight(nil, false, 0, "", -1)
		w.drag.target = sftpDragTarget{}
		return
	}
	// 5. Dragging out of Motty hands files to the OS desktop.
	if event.Kind == gfx.PointerMove && !w.owner.ownWindowAt(w.drag.screen, w) {
		srcTab, _ := w.findTabByID(w.drag.fromTabID)
		entries := w.drag.entries
		directory := w.drag.sourceDir
		fromLocal := w.drag.fromLocal
		w.cancelDrag()
		if srcTab != nil && srcTab.view != nil {
			w.owner.dragFilesOut(w, srcTab.view, entries, directory, fromLocal)
		}
		return
	}
	w.setDragPeerHighlight(nil, false, 0, "", -1)
	w.drag.target = sftpDragTarget{}
}

func (w *sftpWindow) setDragPeerHighlight(peer *sftpWindow, fromLocal bool, side int, target string, row int) {
	if w.drag.highlighted != peer {
		if old := w.drag.highlighted; old != nil {
			old.foreign = sftpForeignDrag{}
			old.invalidate()
		}
		w.drag.highlighted = peer
	}
	if peer == nil || peer == w {
		return
	}
	peer.foreign = sftpForeignDrag{active: true, fromLocal: fromLocal, side: side, target: target, row: row}
	peer.invalidate()
}

func (w *sftpWindow) setDragTerminalHighlight(state *State, session uint32, bounds gfx.Rect) {
	if old := w.drag.highlightedTerminal; old != nil && old != state {
		old.clearTerminalPathDrop()
		old.invalidateWindow()
	}
	w.drag.highlightedTerminal = state
	if state == nil || session == 0 {
		return
	}
	drop := terminalPathDrop{session: session, bounds: bounds}
	if state.terminalPathDrop == drop {
		return
	}
	state.terminalPathDrop = drop
	state.invalidateWindow()
}

func (w *sftpWindow) dropFileDrag() {
	target := w.drag.target
	srcTab, _ := w.findTabByID(w.drag.fromTabID)
	switch target.kind {
	case sftpDragPeer:
		peer := target.peer
		if peer == nil {
			peer = w
		}
		var dstTab *sftpPaneTab
		if peer != w && target.subtabID != 0 {
			dstTab, _ = peer.findTabByID(target.subtabID)
		} else {
			dstTab = peer.visibleTabOn(target.side)
		}
		if dstTab == nil {
			return
		}
		if peer != w && target.local && !w.drag.fromLocal {
			// A remote -> local drop queues the download on the source window's
			// worker and Transfer Center, then lets the destination local tab
			// refresh once the files land.
			w.transferBetweenTabs(srcTab, dstTab, w.drag.entries, w.drag.sourceDir, target.dir)
			return
		}
		peer.transferBetweenTabs(srcTab, dstTab, w.drag.entries, w.drag.sourceDir, target.dir)
	case sftpDragSubtab:
		dstTab, _ := w.findTabByID(target.subtabID)
		w.transferBetweenTabs(srcTab, dstTab, w.drag.entries, w.drag.sourceDir, target.dir)
	case sftpDragMove:
		if srcTab == nil || srcTab.view == nil {
			return
		}
		if srcTab.isLocal() {
			w.owner.moveLocalEntries(srcTab.view, w.drag.sourceDir, w.drag.entries, target.dir)
		} else {
			w.owner.moveSFTPEntries(srcTab.view, w.drag.sourceDir, w.drag.entries, target.dir)
		}
	case sftpDragTerminal:
		w.dropOnTerminal(target)
	}
}

func (w *sftpWindow) dropOnTerminal(target sftpDragTarget) {
	if target.state == nil {
		return
	}
	session, ok := target.state.sessionByIDPointer(target.session)
	if !ok || !sftpPathDropAllowed(w.drag.fromLocal, session) {
		return
	}
	if target.state.insertSFTPPaths(session, w.drag.fromLocal, w.drag.sourceDir, w.drag.entries) {
		if target.state.options.Raise != nil {
			target.state.options.Raise()
		}
	}
}

func (w *sftpWindow) reportRemoteCopy(queued, rejected int, target string) {
	if queued > 0 {
		w.notices.show(w.owner.messages.SFTPWindow.Title,
			fmt.Sprintf(w.owner.messages.SFTPCopiedCountFmt, queued, target), components.ToastSuccess)
	}
	if rejected > 0 {
		w.notices.show(w.owner.messages.SFTPWindow.Title,
			fmt.Sprintf(w.owner.messages.SFTPWindow.QueueRejectedFmt, rejected), components.ToastWarning)
	}
}

func (view *sftpView) deferDraggedListing(local bool, apply func()) bool {
	if w := view.detached; w != nil && (w.drag.armed || w.drag.active) {
		side := sideIndex(local)
		if view.paneTab != nil {
			if foundSide, ok := w.sideOfTab(view.paneTab); ok {
				side = foundSide
			}
		}
		w.deferredListings[side] = apply
		return true
	}
	if view.panelDrag.state.Dragging() {
		view.deferredPanelListings[sideIndex(local)] = apply
		return true
	}
	return false
}

func (w *sftpWindow) rowTarget(id gfx.ID) (int, int, bool) {
	for side := range 2 {
		folder := w.sideFolder(side)
		if folder != nil {
			if scope := folder.listRowsScope; !scope.IsZero() {
				if index, ok := id.In(scope); ok {
					return side, index, true
				}
			}
		}
	}
	for side, scope := range sftpWindowRows {
		if index, ok := id.In(scope); ok {
			return side, index, true
		}
	}
	return 0, 0, false
}

func (w *sftpWindow) listTarget(id gfx.ID) (int, bool) {
	for side, listID := range sftpWindowList {
		if id == listID {
			return side, true
		}
	}
	return 0, false
}

func (w *sftpWindow) rowID(side, index int) gfx.ID {
	if folder := w.sideFolder(side); folder != nil {
		if scope := folder.listRowsScope; !scope.IsZero() {
			return scope.At(index)
		}
	}
	return sftpWindowRows[side].At(index)
}

func (w *sftpWindow) transferConflictOpen() bool {
	if w == nil || w.owner == nil {
		return false
	}
	for _, tab := range w.allTabs() {
		if tab.view != nil && w.owner.transferConflictShowing(tab.view) {
			return true
		}
	}
	return false
}

func (w *sftpWindow) listBlockedForSide(side int) bool {
	if !w.sideReady(side) {
		return true
	}
	return w.localListBlocked()
}

func (w *sftpWindow) listBlocked() bool {
	return w.localListBlocked()
}

func (w *sftpWindow) localListBlocked() bool {
	if w == nil {
		return true
	}
	return w.anyModalOpen() || w.ui.menuOpen || w.headerMenuOpen() || w.displaySettingsOpen() || w.anyPlacesMenuOpen() || w.anySubtabMenuOpen() || w.subtabContextMenu.open || w.subtabInlineActive() || w.containerMenu.open
}

func (w *sftpWindow) anyPlacesMenuOpen() bool {
	tab, _ := w.openPlacesMenuTab()
	return tab != nil
}

func (w *sftpWindow) listTypeahead(event gfx.KeyEvent) (gfx.EventResult, bool) {
	text := event.Text
	if text == "" && event.Key == gfx.KeySpace {
		text = " "
	}
	if text == "" || w.localListBlocked() {
		return gfx.EventResult{}, false
	}
	for side := range 2 {
		folder := w.sideFolder(side)
		if folder == nil {
			continue
		}
		scope := folder.listRowsScope
		if scope.IsZero() || len(folder.rows) == 0 {
			continue
		}
		if _, inside := event.Target.In(scope); !inside {
			continue
		}
		rows := components.MenuTypeaheadRows{
			N:     len(folder.rows),
			ID:    func(i int) gfx.ID { return scope.At(i) },
			Label: func(i int) string { return folder.rows[i].entry.Name },
		}
		id, ok := w.ui.typeahead[side].TypeRows(text, time.Now(), rows, event.Target)
		if !ok {
			return gfx.EventResult{}, false
		}
		index, ok := id.In(scope)
		if !ok || index < 0 || index >= len(folder.rows) {
			return gfx.EventResult{}, false
		}
		folder.selectRow(index, 0)
		folder.list.Select(index)
		folder.list.ScrollIntoView(index)
		w.markSideSelectionChanged(side)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}, true
	}
	return gfx.EventResult{}, false
}

func (w *sftpWindow) listOffset(side int) float32 {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return 0
	}
	if w.ui.offset[side] != w.ui.offsetSynced[side] && tab.offset == tab.offsetSynced {
		tab.offset = w.ui.offset[side]
	}
	if tab.offset != tab.offsetSynced {
		return w.setListOffset(side, tab.offset)
	}
	return tab.offset
}

func (w *sftpWindow) setListOffset(side int, offset float32) float32 {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return 0
	}
	folder := tab.folder()
	offset = max(offset, 0)
	if scroll := folder.listScroll; scroll != nil {
		if room := scroll.Max(); room > 0 && offset > room {
			offset = room
		}
		scroll.ScrollTo(offset)
		offset = scroll.Offset
	}
	tab.offset, tab.offsetSynced = offset, offset
	w.ui.offset[side], w.ui.offsetSynced[side] = offset, offset
	folder.scrollOffset = offset
	folder.first = max(0, int(offset/sftpRowHeight))
	return offset
}

func (w *sftpWindow) dropTargetSide(side int, x, y float32) (target string, row int, valid bool) {
	row = -1
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() || w.sideBusy(side) || w.anyModalOpen() || w.ui.menuOpen || w.headerMenuOpen() || w.displaySettingsOpen() || w.anyPlacesMenuOpen() || !pointInRect(x, y, w.ui.list[side]) {
		return
	}
	folder := tab.folder()
	if folder == nil || folder.path == "" {
		return
	}
	local := tab.isLocal()
	target = folder.path
	index := int((y - w.ui.listRows[side].Y + w.ui.offset[side]) / sftpRowHeight)
	if index >= 0 && index < len(folder.rows) && folder.rows[index].entry.IsDir() && !folder.rows[index].entry.LinkBroken {
		row = index
		if local {
			target = filepath.Join(target, folder.rows[index].entry.Name)
		} else {
			target = path.Join(target, folder.rows[index].entry.Name)
		}
	}
	valid = true
	return
}

func (w *sftpWindow) sameSideMoveTarget(x, y float32) sftpMoveTarget {
	if !w.drag.active || len(w.drag.entries) == 0 {
		return sftpMoveTarget{}
	}
	side := w.drag.fromSide
	tab := w.visibleTabOn(side)
	if tab == nil || tab.id != w.drag.fromTabID || !tab.ready() || w.sideBusy(side) || w.anyModalOpen() || w.ui.menuOpen || w.headerMenuOpen() || w.displaySettingsOpen() || w.anyPlacesMenuOpen() {
		return sftpMoveTarget{}
	}
	local := tab.isLocal()
	folder := tab.folder()
	if folder == nil || folder.path == "" {
		return sftpMoveTarget{}
	}
	if row := w.ui.parentRow[side]; row.Width > 0 && row.Height > 0 && pointInRect(x, y, row) {
		if !w.upDisabled(side) {
			if parent := w.parentDirectory(side); parent != "" && validFileMoveTarget(local, w.drag.sourceDir, w.drag.entries, parent) {
				return sftpMoveTarget{kind: sftpMoveTargetParent, dir: parent, row: -1, rect: row, clip: row}
			}
		}
		return sftpMoveTarget{}
	}
	if pointInRect(x, y, w.ui.list[side]) {
		rows := w.ui.listRows[side]
		index := int((y - rows.Y + w.ui.offset[side]) / sftpRowHeight)
		if index >= 0 && index < len(folder.rows) {
			entry := folder.rows[index].entry
			if entry.IsDir() && !entry.LinkBroken {
				targetDir := joinSFTPPath(local, folder.path, entry.Name)
				if validFileMoveTarget(local, w.drag.sourceDir, w.drag.entries, targetDir) {
					return sftpMoveTarget{
						kind: sftpMoveTargetRow,
						dir:  targetDir,
						row:  index,
						rect: gfx.Rect{
							X:      rows.X,
							Y:      rows.Y + float32(index)*sftpRowHeight - w.ui.offset[side],
							Width:  rows.Width,
							Height: sftpRowHeight,
						},
						clip: w.ui.list[side],
					}
				}
			}
		}
		return sftpMoveTarget{}
	}
	tree := &tab.directoryTree
	if tree.enabled && tree.bounds.Width > 0 && tree.bounds.Height > 0 && pointInRect(x, y, tree.bounds) {
		index := int((y - tree.bounds.Y + tree.scrollOffset) / sftpDirectoryTreeRowHeight)
		if index >= 0 && index < len(tree.visible) {
			node := tree.visible[index].node
			if node != nil && validFileMoveTarget(local, w.drag.sourceDir, w.drag.entries, node.path) {
				return sftpMoveTarget{
					kind: sftpMoveTargetTree,
					dir:  node.path,
					row:  index,
					rect: gfx.Rect{
						X:      tree.bounds.X,
						Y:      tree.bounds.Y + float32(index)*sftpDirectoryTreeRowHeight - tree.scrollOffset,
						Width:  tree.bounds.Width,
						Height: sftpDirectoryTreeRowHeight,
					},
					clip: tree.bounds,
				}
			}
		}
		return sftpMoveTarget{}
	}
	return sftpBreadcrumbMoveTarget(folder, local, w.drag.sourceDir, w.drag.entries, x, y)
}

func (w *sftpWindow) pointer(event gfx.PointerEvent) gfx.EventResult {
	if result := w.owner.sftpRenameClick(w, event); result.Handled {
		return result
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if w.closeConfirm {
		return gfx.EventResult{}
	}
	if w.fileProperties.open {
		if event.Target == hitFilePropertiesClose || event.Target == hitFilePropertiesDismiss {
			return gfx.EventResult{}
		}
		return handled
	}
	if w.anyModalOpen() || w.anyPlacesMenuOpen() || w.subtabContextMenu.open {
		return gfx.EventResult{}
	}
	if event.Kind == gfx.PointerDown && w.subtabInlineActive() && event.Target != hitSFTPSubtabInline {
		if !w.commitSubtabInline() {
			return gfx.EventResult{Handled: true, Focus: hitSFTPSubtabInline, Repaint: true}
		}
	}
	if event.Kind == gfx.PointerDown && event.Target == hitSFTPTransferDockSplit && event.Button == gfx.PointerButtonPrimary && event.DoubleClick() {
		w.transferDock.resetHeight(w.owner)
		return handled
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary && tree.Within(event.Target.Scope(), sftpTransferDockHits) {
		w.captureDockPress(event.Target)
	} else if event.Kind == gfx.PointerUp && w.transferDock.pressedID != (gfx.ID{}) && event.Target != w.transferDock.pressedID {
		w.transferDock.clearPressed()
	}
	if !w.hasActivePointerCapture() && (w.transferDockHitInside(event.X, event.Y) || w.isDockTarget(event.Target)) {
		return gfx.EventResult{}
	}
	if event.Kind == gfx.PointerDown {
		for side, id := range sftpWindowParentRow {
			if event.Target != id {
				continue
			}
			if event.Button != gfx.PointerButtonPrimary || w.upDisabled(side) ||
				w.localListBlocked() || w.sideFolder(side).searching() {
				return handled
			}
			w.cancelDrag()
			if event.DoubleClick() {
				w.navigateParent(side)
				handled.Focus = sftpWindowList[side]
			} else if event.Modifiers == 0 {
				w.setActiveSide(side)
				w.sideFolder(side).clearSelection()
				w.markSideSelectionChanged(side)
				handled.Focus = id
			}
			return handled
		}
	}
	if result, ok := w.subtabDragPointer(event); ok {
		return result
	}
	if result, ok := w.marqueePointer(event); ok {
		return result
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
		for side, id := range sftpWindowPathEdit {
			if event.Target == id {
				return w.startPathEditing(side)
			}
		}
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary &&
		event.Target == hitSFTPWindowSplit && event.ClickCount >= 2 {
		span := max(w.ui.body.Width-sftpWindowSplitExtent, 0)
		w.ui.split.Ratio = .5
		w.ui.split.Pos = span / 2
		w.owner.save()
		return handled
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary && event.ClickCount >= 2 {
		for side := range 2 {
			if event.Target == sftpWindowTreeSplit[side] {
				if tab := w.visibleTabOn(side); tab != nil {
					tab.directoryTree.split.Pos = 0
					tab.directoryTree.split.Ratio = 0
					return handled
				}
			}
		}
	}
	if event.Kind == gfx.PointerUp && event.Button == gfx.PointerButtonPrimary && event.Target == hitSFTPWindowSplit {
		w.owner.save()
	}
	if result, ok := w.columnResizePointer(event); ok {
		return result
	}
	if delta, ok := sftpHistoryButton(event); ok {
		side, inPane := w.targetSide(event.Target)
		if !inPane {
			side = w.activeSide
		}
		if tab := w.visibleTabOn(side); tab != nil && tab.ready() {
			w.owner.navigateSFTPHistory(tab.view, tab.isLocal(), delta)
			return handled
		}
	}
	if w.drag.armed || w.drag.active {
		w.drag.at = gfx.Point{X: event.X, Y: event.Y}
		if (event.Kind == gfx.PointerDown || event.Kind == gfx.PointerUp) && event.Button != gfx.PointerButtonPrimary {
			w.cancelDrag()
			return handled
		}
		switch event.Kind {
		case gfx.PointerMove:
			if !w.drag.active && math.Hypot(float64(event.X-w.drag.start.X), float64(event.Y-w.drag.start.Y)) >= 6 {
				srcTab, _ := w.findTabByID(w.drag.fromTabID)
				if srcTab == nil || srcTab.folder() == nil {
					w.cancelDrag()
					return handled
				}
				w.drag.entries = w.drag.entries[:0]
				for _, row := range srcTab.folder().rows {
					if row.selected {
						w.drag.entries = append(w.drag.entries, row.entry)
					}
				}
				if len(w.drag.entries) == 0 {
					w.cancelDrag()
					return handled
				}
				w.drag.active = true
			}
			if w.drag.active {
				w.trackFileDrag(event)
			}
			return handled
		case gfx.PointerUp:
			if w.drag.active {
				w.trackFileDrag(event)
				w.dropFileDrag()
			}
			w.cancelDrag()
			return handled
		case gfx.PointerExit:
			if !event.Captured {
				w.cancelDrag()
			}
			return handled
		}
	}
	if event.Kind != gfx.PointerDown {
		return gfx.EventResult{}
	}
	side, index, ok := w.rowTarget(event.Target)
	if !ok {
		for s, id := range sftpWindowList {
			if event.Target == id && event.Button == gfx.PointerButtonSecondary {
				tab := w.visibleTabOn(s)
				if tab == nil || !tab.ready() {
					return gfx.EventResult{}
				}
				w.cancelDrag()
				w.setActiveSide(s)
				tab.folder().clearSelection()
				w.markSideSelectionChanged(s)
				w.ui.menuOpen, w.ui.menuAt = true, gfx.Point{X: event.X, Y: event.Y}
				return handled
			}
		}
		return gfx.EventResult{}
	}
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		return handled
	}
	folder := tab.folder()
	local := tab.isLocal()
	if index < 0 || index >= len(folder.rows) || (!local && tab.view.busy) {
		return handled
	}
	w.markSideSelectionChanged(side)
	w.setActiveSide(side)
	handled.Focus = event.Target
	if event.Button == gfx.PointerButtonSecondary {
		w.cancelDrag()
		if !folder.rows[index].selected {
			folder.selectRow(index, 0)
		}
		w.ui.menuOpen = true
		w.ui.menuAt = gfx.Point{X: event.X, Y: event.Y}
		return handled
	}
	if event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}
	}
	if event.DoubleClick() {
		w.activateEntry(side, index, true)
		return handled
	}
	if !folder.rows[index].selected || event.Modifiers != 0 {
		folder.selectRow(index, event.Modifiers)
	}
	canDrag := (!local && tab.connected() && !tab.view.busy) || (local && !tab.view.localBusy && tab.pendingLocal == "")
	if canDrag {
		w.drag = sftpWindowDrag{
			armed:     true,
			fromLocal: local,
			fromSide:  side,
			fromTabID: tab.id,
			start:     gfx.Point{X: event.X, Y: event.Y},
			at:        gfx.Point{X: event.X, Y: event.Y},
			sourceDir: folder.path,
		}
	}
	return handled
}

func (w *sftpWindow) click(id gfx.ID) {
	for _, tab := range w.allTabs() {
		if tab.view != nil && w.owner.clickTransferConflict(tab.view, id) {
			return
		}
	}
	defer w.invalidate()
	if w.closeConfirm {
		if id == hitSFTPWindowCloseCancel {
			w.clearCloseConfirm()
			w.afterClosed = nil
		}
		if id == hitSFTPWindowCloseConfirm {
			allow := w.allowClose
			w.clearCloseConfirm()
			if allow != nil {
				allow()
			}
		}
		return
	}
	if w.clickFileProperties(id) {
		return
	}
	if w.clickDirSync(id) {
		return
	}
	if w.notices.click(id) {
		return
	}
	if w.sudoSFTPOpen {
		w.clickSudoSFTP(id)
		return
	}
	if btab := w.openBookmarkTab(); btab != nil {
		w.placeBrowserForTab(btab).clickBookmarkEditor(id)
		return
	}
	if dtab := w.openDialogTab(); dtab != nil {
		w.owner.clickSFTPDialog(dtab.view, id)
		return
	}
	if w.externalConflict != 0 {
		if id == hitSFTPWindowExternalReplace {
			if problem := w.owner.replaceOverConflict(w.externalConflict); problem != "" {
				w.owner.fileOpenNotice(w, w.owner.messages.Tools.ExtEditConflictTitle, problem, components.ToastWarning)
				return
			}
			w.externalConflict = 0
		}
		if id == hitSFTPWindowExternalReload {
			if problem := w.owner.reloadOverConflict(w.externalConflict); problem != "" {
				w.owner.fileOpenNotice(w, w.owner.messages.Tools.ExtEditConflictTitle, problem, components.ToastWarning)
				return
			}
			w.externalConflict = 0
		}
		if id == hitSFTPWindowExternalKeep {
			w.owner.keepAfterConflict(w.externalConflict)
			w.externalConflict = 0
		}
		return
	}
	if w.subtabInlineActive() && id != hitSFTPSubtabInline && id != w.subtabHitFor(w.subtabInline.tabID) {
		w.commitSubtabInline()
	}
	if id == hitSFTPSubtabMenuDismiss {
		w.closeSubtabContextMenu()
		return
	}
	if w.subtabContextMenu.open {
		side, tabID := w.subtabContextMenu.side, w.subtabContextMenu.tabID
		w.closeSubtabContextMenu()
		w.chooseSubtabContextMenuFor(side, tabID, id)
		return
	}
	if w.clickContainerMenuPopup(id) {
		return
	}
	if w.clickPaneWorkspaceControl(id) {
		return
	}
	if w.clickFilterControl(id) {
		return
	}
	for side := range 2 {
		if id == sftpWindowTreeToggle[side] {
			w.setActiveSide(side)
			w.toggleDirectoryTree(side)
			return
		}
	}
	if id == hitSFTPWindowMenuDismiss {
		w.ui.menuOpen = false
		return
	}
	if w.ui.menuOpen {
		w.ui.menuOpen = false
		w.clickFileMenuAction(id)
		return
	}
	if ptab, _ := w.openPlacesMenuTab(); ptab != nil {
		w.clickDirectoryPlaceForTab(ptab, id)
		return
	}
	for side := range 2 {
		if id == sftpPaneSudoMode[side] {
			if tab := w.visibleTabOn(side); tab != nil && !tab.isLocal() {
				w.setActiveSide(side)
				w.owner.toggleSudoSFTP(&tab.session, tab.view)
			}
			return
		}
		if id == sftpPanePlacesList[side] {
			w.openDirectoryPlacesOnSide(side)
			return
		}
		if id == sftpPanePlacesStar[side] {
			w.setActiveSide(side)
			w.editFolderFavoriteOnSide(side)
			return
		}
		if id == sftpPanePlacesCopy[side] {
			if tab := w.visibleTabOn(side); tab != nil {
				w.setActiveSide(side)
				w.owner.copySFTPCurrentPath(tab.view)
			}
			return
		}
		if id == sftpPaneTransferBtn[side] {
			w.setActiveSide(side)
			w.queueSelectionFromSide(side)
			return
		}
		if column, ok := id.In(sftpWindowSortHits[side]); ok && column < int(sftpColumnCount) && w.ui.panes[side].columns.enabled(sftpColumnKey(column)) {
			if tab := w.visibleTabOn(side); tab != nil {
				w.cancelDrag()
				w.setActiveSide(side)
				tab.sort.toggle(column)
				w.sortFolderToTopOnSide(side)
				tab.offset = 0
				w.ui.offset[side] = 0
			}
			return
		}
		if action, ok := id.In(sftpWindowActions[side]); ok && action < len(sftpWindowActionIDs) {
			w.fileAction(side, sftpWindowActionIDs[action])
			return
		}
	}
	if id == hitSFTPBrowseSync {
		w.toggleBrowseSync()
		return
	}
	if id == hitSFTPDirSync {
		w.openDirSync()
		return
	}
	if id == hitSFTPNewLink {
		w.fileAction(w.activeSide, id)
		return
	}
	for side := range sftpWindowPath {
		tab := w.visibleTabOn(side)
		if tab == nil || !tab.ready() {
			continue
		}
		folder := tab.folder()
		if index, ok := id.In(sftpWindowBreadcrumbs[side]); ok {
			if index >= 0 && index < len(folder.crumbs) {
				w.navigateTab(tab, folder.crumbs[index].path)
			}
			return
		}
		switch id {
		case sftpWindowRefresh[side]:
			w.refreshSide(side)
			return
		case sftpWindowUp[side]:
			w.navigateParent(side)
			return
		case sftpWindowNewFile[side]:
			if w.browse.pending != nil || w.sideBusy(side) {
				return
			}
			w.setActiveSide(side)
			w.cancelDrag()
			w.owner.openSFTPDialog(tab.view, sftpDialogCreateFile)
			return
		case sftpWindowNewFolder[side]:
			if w.browse.pending != nil || w.sideBusy(side) {
				return
			}
			w.setActiveSide(side)
			w.cancelDrag()
			w.owner.openSFTPDialog(tab.view, sftpDialogCreateDirectory)
			return
		}
	}
}

func (w *sftpWindow) refreshSide(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil || w.browse.pending != nil || (tab.view != nil && tab.view.bookmark.open) {
		return
	}
	if tab.isLocal() {
		w.owner.refreshLocalDirectory(tab.view)
	} else if tab.pendingConnect {
		w.connectPendingTab(tab, true)
	} else if tab.canReconnectOwned() {
		tab.dialOwned(false)
	} else if !tab.view.busy && tab.connected() {
		tab.view.forgetListings()
		target, _ := w.owner.prepareSFTPReverify(tab.view, tab.view.path, true)
		w.owner.listSFTP(tab.view, target)
	}
}

func (w *sftpWindow) activate() {
	if w == nil || w.closed || w.localListBlocked() || w.browse.pending != nil || w.drag.armed || w.drag.active || w.foreign.active {
		return
	}
	for side := range 2 {
		tab := w.visibleTabOn(side)
		if tab == nil || !tab.ready() || tab.view == nil {
			continue
		}
		folder := tab.folder()
		if folder == nil || folder.pathEditing {
			continue
		}
		if tab.isLocal() {
			if !tab.view.localBusy && tab.pendingLocal == "" {
				w.owner.refreshLocalDirectory(tab.view)
			}
		} else if tab.connected() && !tab.view.busy && tab.view.path != "" {
			w.owner.refreshSFTPDirectory(tab.view, tab.view.path)
		}
	}
}

func (w *sftpWindow) textInput(context app.TextInputContext) *app.TextInput {
	if w.fileProperties.open || w.closeConfirm || w.externalConflict != 0 {
		return nil
	}
	if w.dirSync.open {
		return w.dirSyncTextInput(context)
	}
	if w.sudoSFTPOpen {
		if context.ID == hitSudoSFTPPassword {
			w.input = app.TextInput{Editor: &w.sudoSFTP.password}
			return &w.input
		}
		return nil
	}
	if btab := w.openBookmarkTab(); btab != nil {
		if index, ok := context.ID.In(hitSFTPBookmarkFields); ok && index < len(btab.view.bookmark.fields) {
			w.input = app.TextInput{Editor: &btab.view.bookmark.fields[index]}
			return &w.input
		}
		return nil
	}
	if dtab := w.openDialogTab(); dtab != nil {
		v := dtab.view
		if context.ID == hitSFTPDialogField && !(v.dialog == sftpDialogExtract && v.extractIntoCurrent) {
			w.input = app.TextInput{Editor: &v.dialogEditor}
			return &w.input
		}
		if context.ID == hitSFTPDialogField2 {
			w.input = app.TextInput{Editor: &v.dialogEditor2}
			return &w.input
		}
		return nil
	}
	for side := range 2 {
		if w.panes[side].mode == sftpPaneSelectHost && context.ID == sftpPanePickerSearch[side] {
			w.activeSide = side
			w.panes[side].picker.searchInput = app.TextInput{Editor: &w.panes[side].picker.searchEditor}
			return &w.panes[side].picker.searchInput
		}
	}
	if w.containerMenu.open && context.ID == hitSFTPContainerSearch {
		if w.containerMenu.side >= 0 && w.containerMenu.side <= 1 {
			w.activeSide = w.containerMenu.side
		}
		w.containerMenu.searchInput = app.TextInput{Editor: &w.containerMenu.searchEditor}
		return &w.containerMenu.searchInput
	}
	if context.ID == hitSFTPSubtabInline && w.subtabInlineActive() {
		w.subtabInline.input.Editor = &w.subtabInline.editor
		return &w.subtabInline.input
	}
	if context.ID == hitSFTPInlineRename {
		for _, tab := range w.allTabs() {
			if tab.view != nil && tab.view.rename != nil {
				return &tab.view.rename.input
			}
		}
	}
	for side, id := range sftpWindowFilter {
		tab := w.visibleTabOn(side)
		if tab == nil || !tab.ready() {
			continue
		}
		folder := tab.folder()
		if context.ID == id && folder.filterOpen && !w.headerMenuOpen() && !w.ui.menuOpen && !w.anyPlacesMenuOpen() {
			w.setActiveSide(side)
			input := &folder.filterInput
			input.Editor = nil
			input.State = app.TextStateOf(folder.filterInputEditor())
			input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
				before := folder.filterInputEditor().String()
				w.cancelDrag()
				next := w.owner.applySFTPFilterText(tab.view, folder, event)
				if next.Value != before {
					tab.offset = float32(folder.first) * sftpRowHeight
					w.ui.offset[side] = tab.offset
				}
				return next, nil
			}
			return input
		}
	}
	for side, id := range sftpWindowPath {
		if context.ID == id {
			if tab := w.visibleTabOn(side); tab != nil && tab.ready() {
				w.setActiveSide(side)
				w.input = app.TextInput{Editor: tab.folder().pathInput()}
				return &w.input
			}
		}
	}
	return nil
}

func (w *sftpWindow) startPathEditing(side int) gfx.EventResult {
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		return gfx.EventResult{}
	}
	folder := tab.folder()
	if !w.owner.sftpPathVisible(folder) {
		folder.resetPathInput()
	}
	folder.pathEditing = true
	w.setActiveSide(side)
	w.cancelDrag()
	// Clicking the path asks for the whole path (#3549): the editor opens
	// with everything selected so a copy or an overwrite is one step.
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(folder.pathInput())
	return gfx.EventResult{Handled: true, Repaint: true, Focus: sftpWindowPath[side], FocusVisible: true}
}

func (w *sftpWindow) moveSplitter(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Target != hitSFTPWindowSplit || event.Release {
		return gfx.EventResult{}, false
	}
	width := w.ui.body.Width
	least := float32(220)
	most := max(width-sftpWindowSplitExtent-least, least)
	span := max(width-sftpWindowSplitExtent, 1)
	step := span * .05
	pos := w.paneSplitWidth(width)
	switch event.Key {
	case gfx.KeyLeft, gfx.KeyUp:
		pos -= step
	case gfx.KeyRight, gfx.KeyDown:
		pos += step
	case gfx.KeyHome:
		pos = least
	case gfx.KeyEnd:
		pos = most
	default:
		return gfx.EventResult{}, false
	}
	pos = min(max(pos, least), most)
	w.ui.split.Pos = pos
	if span := width - sftpWindowSplitExtent; span > 0 {
		w.ui.split.Ratio = pos / span
		w.owner.save()
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (w *sftpWindow) key(event gfx.KeyEvent) gfx.EventResult {
	for _, tab := range w.allTabs() {
		if tab.view != nil {
			if result, handled := w.owner.transferConflictKey(tab.view, event); handled {
				return result
			}
		}
	}
	if event.Release {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	// Modal confirmations and dialogs own keyboard input (including Escape)
	// before any background inline rename, menu, or drag handler.
	if w.closeConfirm {
		if event.Key == gfx.KeyEscape && !event.Repeat {
			w.click(hitSFTPWindowCloseCancel)
			return handled
		}
		return gfx.EventResult{}
	}
	if w.externalConflict != 0 {
		if event.Key == gfx.KeyEscape && !event.Repeat {
			w.click(hitSFTPWindowExternalKeep)
			return handled
		}
		return gfx.EventResult{}
	}
	if w.sudoSFTPOpen {
		if event.Key == gfx.KeyEnter && !event.Repeat && event.Target == hitSudoSFTPPassword {
			if _, composing := w.sudoSFTP.password.Composition(); !composing {
				w.submitSudoSFTP()
			}
			return handled
		}
		if event.Key == gfx.KeyEscape && !event.Repeat {
			w.cancelSudoSFTP()
			return handled
		}
		return gfx.EventResult{}
	}
	if result, ok := w.filePropertiesKey(event); ok {
		return result
	}
	if result, ok := w.dirSyncKey(event); ok {
		return result
	}
	if w.closeConfirm {
		return gfx.EventResult{}
	}
	if w.fileProperties.open {
		return gfx.EventResult{}
	}
	if btab := w.openBookmarkTab(); btab != nil {
		if result, ok := w.placeBrowserForTab(btab).bookmarkKey(event); ok {
			return result
		}
		return gfx.EventResult{}
	}
	if dtab := w.openDialogTab(); dtab != nil {
		if result, ok := w.owner.sftpOwnershipKey(dtab.view, event); ok {
			return result
		}
		if result, ok := w.owner.sftpFolderPickerKey(dtab.view, event); ok {
			return result
		}
		if event.Key == gfx.KeyEscape {
			w.owner.clickSFTPDialog(dtab.view, hitSFTPDialogCancel)
			return handled
		}
		if event.Key == gfx.KeyEnter && (event.Target == hitSFTPDialogField || event.Target == hitSFTPDialogField2 || event.Target == hitSFTPDialogSubmit || (dtab.view.dialog == sftpDialogExtract && event.Target == hitSFTPExtractDirect && event.Modifiers == 0)) {
			w.owner.submitSFTPDialog(dtab.view)
			return handled
		}
		return gfx.EventResult{}
	}
	for _, tab := range w.allTabs() {
		if tab.view != nil && tab.view.rename != nil {
			if result := w.owner.sftpRenameKey(tab.view, event); result.Handled {
				return result
			}
		}
	}
	if result, ok := w.subtabInlineKey(event); ok {
		return result
	}
	if event.Target == hitSFTPSubtabInline {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape && !event.Repeat && (w.transferDock.details.pinned != 0 || w.transferDock.details.showing != 0) {
		w.transferDock.details.dismiss()
		return handled
	}
	if event.Target == hitSFTPTransferDockSearch {
		if event.Key == gfx.KeyEscape && !event.Repeat && w.transferDock.query != "" {
			w.transferDock.search.SetText("")
			w.transferDock.query = ""
			w.transferDock.pendingScrollReset = true
			w.transferDock.details.dismiss()
			return handled
		}
		return gfx.EventResult{}
	}
	if w.isDockTarget(event.Target) {
		if event.Target == hitSFTPTransferDockSplit || event.Target == hitSFTPTransferDockList ||
			(w.transferDock.filterScope != 0 && event.Target.Scope() == w.transferDock.filterScope) {
			return gfx.EventResult{}
		}
		if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat && w.clickTransferDock(event.Target) {
			return handled
		}
		return gfx.EventResult{}
	}
	// Escape cancels active sub-tab drag, closes open menus/popovers, or exits host picker.
	if event.Key == gfx.KeyEscape && !event.Repeat {
		if dragTabID := w.subtabDrag.tabID; w.cancelSubtabDrag() {
			if hit := w.subtabHitFor(dragTabID); !hit.IsZero() {
				handled.Focus = hit
			}
			return handled
		}
		if w.closeSubtabContextMenu() {
			return handled
		}
		if w.closeSubtabMenus() {
			return handled
		}
		for side := range 2 {
			if w.panes[side].mode == sftpPaneSelectHost && (event.Target == sftpPanePickerSearch[side] || w.activeSide == side) {
				w.closePaneHostPicker(side)
				return handled
			}
		}
	}
	if !event.Repeat && event.Modifiers == 0 && !w.localListBlocked() {
		for side, id := range sftpWindowParentRow {
			if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && event.Target == id && !w.upDisabled(side) && !w.sideFolder(side).searching() {
				w.navigateParent(side)
				handled.Focus = sftpWindowList[side]
				return handled
			}
		}
		if event.Key == gfx.KeyEnter {
			if side, index, ok := w.rowTarget(event.Target); ok && w.sideReady(side) {
				w.openEntry(side, index)
				return handled
			}
		}
	}
	if event.Key == gfx.KeyEscape {
		if w.displaySettingsOpen() {
			w.closeDisplaySettings()
		} else if w.headerMenuOpen() {
			w.closeHeaderMenu()
		} else if result, ok := w.filterEscape(event); ok {
			return result
		} else {
			w.cancelDrag()
			w.ui.menuOpen = false
			if ptab, _ := w.openPlacesMenuTab(); ptab != nil {
				ptab.view.bookmarksOpen = false
			}
			for side, id := range sftpWindowPath {
				if event.Target == id {
					tab := w.visibleTabOn(side)
					if tab == nil || !tab.ready() {
						continue
					}
					folder := tab.folder()
					if _, composing := folder.pathInput().Composition(); !composing && !event.Repeat {
						if tab.isLocal() && folder.navigation.id != 0 {
							w.owner.cancelSFTPLocalNavigation(tab.view)
						}
						if !tab.isLocal() && tab.view.pathRequest != "" {
							w.owner.cancelSFTPNavigation(tab.view)
						}
						folder.resetPathInput()
						if !w.owner.sftpPathInput {
							folder.pathEditing = false
							handled.Focus, handled.FocusVisible = sftpWindowPathEdit[side], true
						}
					}
				}
			}
		}
		return handled
	}
	if w.headerMenuOpen() || w.displaySettingsOpen() || w.ui.menuOpen || w.anyPlacesMenuOpen() || w.anyModalOpen() {
		return gfx.EventResult{}
	}
	if !event.Repeat && event.Modifiers == 0 && (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) {
		for side, id := range sftpWindowPathEdit {
			if event.Target == id {
				return w.startPathEditing(side)
			}
		}
	}
	if delta, ok := sftpHistoryChord(event); ok {
		isText := false
		for side := range 2 {
			isText = isText || event.Target == sftpWindowPath[side] || event.Target == sftpWindowFilter[side] || event.Target == sftpPanePickerSearch[side]
		}
		if side, fileControl := w.targetSide(event.Target); fileControl && !isText {
			if tab := w.visibleTabOn(side); tab != nil && tab.ready() {
				w.owner.navigateSFTPHistory(tab.view, tab.isLocal(), delta)
				return handled
			}
		}
	}
	for side := range 2 {
		if event.Target == sftpWindowFilter[side] || event.Target == sftpPanePickerSearch[side] {
			return gfx.EventResult{}
		}
	}
	if result, ok := w.moveSplitter(event); ok {
		return result
	}
	for side, id := range sftpWindowPath {
		if event.Target == id {
			if event.Key == gfx.KeyEnter {
				tab := w.visibleTabOn(side)
				if tab != nil && tab.ready() {
					if _, composing := tab.folder().pathInput().Composition(); !composing && !event.Repeat && event.Modifiers == 0 && (tab.isLocal() || !tab.view.busy) {
						w.cancelDrag()
						w.setActiveSide(side)
						w.owner.submitSFTPPath(tab.view)
					}
				}
				return handled
			}
			return gfx.EventResult{}
		}
	}
	side, index, row := w.rowTarget(event.Target)
	inList := row
	if !inList {
		side, inList = w.listTarget(event.Target)
	}
	if sftpParentChord(event) {
		// The pinned ".." row is outside the List. Keep keyboard focus in
		// this pane even if the row disappears when we reach the root.
		if !inList {
			side = slices.Index(sftpWindowParentRow[:], event.Target)
			inList = side >= 0
		}
		if !inList || w.localListBlocked() || w.upDisabled(side) || w.sideFolder(side).searching() {
			return gfx.EventResult{}
		}
		if event.Repeat {
			return handled
		}
		w.navigateParent(side)
		handled.Focus = sftpWindowList[side]
		return handled
	}
	if !inList {
		// 从容器菜单切换回来后焦点可能仍在工具栏按钮上；F2 仍应对当前选中项生效。
		if event.Key == gfx.KeyF2 && !w.containerMenu.open && !event.Repeat && event.Modifiers == 0 {
			candidates := make([]int, 0, 3)
			addSide := func(side int) {
				if side < 0 || side > 1 {
					return
				}
				for _, existing := range candidates {
					if existing == side {
						return
					}
				}
				candidates = append(candidates, side)
			}
			if s, ok := w.targetSide(event.Target); ok {
				addSide(s)
			}
			addSide(w.activeSide)
			addSide(1 - w.activeSide)
			for _, side := range candidates {
				tab := w.visibleTabOn(side)
				if tab == nil || !tab.ready() || w.listBlockedForSide(side) {
					continue
				}
				tab.view.local = tab.isLocal()
				if w.owner.beginSFTPRename(tab.view) {
					w.setActiveSide(side)
					return handled
				}
			}
		}
		return gfx.EventResult{}
	}
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		return gfx.EventResult{}
	}
	if event.Key != gfx.KeyTab {
		w.setActiveSide(side)
	}
	local := tab.isLocal()
	folder := tab.folder()
	switch event.Key {
	case gfx.KeyF5:
		w.queueSelectionFromSide(side)
		return handled
	case gfx.KeyEnter:
		if row {
			w.openEntry(side, index)
			return handled
		}
	case gfx.KeyF2:
		if !w.listBlockedForSide(side) && !event.Repeat && event.Modifiers == 0 {
			tab.view.local = local
			if w.owner.beginSFTPRename(tab.view) {
				return handled
			}
		}
	case gfx.KeyDelete:
		if !w.sideBusy(side) && w.browse.pending == nil {
			w.cancelDrag()
			tab.view.local = local
			w.owner.openSFTPDialog(tab.view, sftpDialogDelete)
		}
		return handled
	case gfx.KeyUp, gfx.KeyDown, gfx.KeyHome, gfx.KeyEnd, gfx.KeyPageUp, gfx.KeyPageDown:
		if len(folder.rows) == 0 {
			return handled
		}
		next := folder.selected
		switch event.Key {
		case gfx.KeyUp:
			next--
		case gfx.KeyDown:
			next++
		case gfx.KeyHome:
			next = 0
		case gfx.KeyEnd:
			next = len(folder.rows) - 1
		case gfx.KeyPageUp:
			next -= folder.visibleRows
		case gfx.KeyPageDown:
			next += folder.visibleRows
		}
		next = max(0, min(next, len(folder.rows)-1))
		folder.selectRow(next, event.Modifiers&gfx.ModifierShift)
		w.markSideSelectionChanged(side)
		top, bottom := float32(next)*sftpRowHeight, float32(next+1)*sftpRowHeight
		tab.offset = max(0, min(tab.offset, top))
		if bottom > tab.offset+w.ui.listRows[side].Height {
			tab.offset = bottom - w.ui.listRows[side].Height
		}
		w.ui.offset[side] = tab.offset
		handled.Focus = w.rowID(side, next)
		handled.FocusVisible = true
		return handled
	}
	return gfx.EventResult{}
}

func (w *sftpWindow) shortcut(event gfx.KeyEvent) gfx.EventResult {
	if event.Release || event.Target == hitSFTPInlineRename || event.Target == hitSFTPSubtabInline ||
		event.Target == hitSFTPTransferDockSearch || w.isDockTarget(event.Target) ||
		(w.detached && w.detachedPage != nil && w.detachedPage.Overlay()) {
		return gfx.EventResult{}
	}
	if event.Modifiers&^gfx.ModifierShift == 0 {
		if result, ok := w.listTypeahead(event); ok {
			return result
		}
	}
	if event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 {
		return gfx.EventResult{}
	}
	for side := range 2 {
		if event.Target == sftpPanePickerSearch[side] {
			return gfx.EventResult{}
		}
	}
	for _, id := range sftpWindowPath {
		if event.Target == id && strings.ToLower(event.Text) != "l" && strings.ToLower(event.Text) != "w" && strings.ToLower(event.Text) != "f" && strings.ToLower(event.Text) != "b" {
			return gfx.EventResult{}
		}
	}
	if w.localListBlocked() {
		return gfx.EventResult{}
	}
	for _, id := range sftpWindowFilter {
		if event.Target == id && strings.ToLower(event.Text) != "f" && strings.ToLower(event.Text) != "l" && strings.ToLower(event.Text) != "w" {
			return gfx.EventResult{}
		}
	}
	if side, ok := w.targetSide(event.Target); ok {
		w.setActiveSide(side)
	}
	tab := w.activeSideTab()
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if strings.ToLower(event.Text) == "w" {
		if tab != nil {
			if side, ok := w.sideOfTab(tab); ok {
				w.requestClosePaneTab(side, tab.id)
			}
		}
		return handled
	}
	if tab == nil || !tab.ready() {
		return gfx.EventResult{}
	}
	side, _ := w.sideOfTab(tab)
	tab.view.local = tab.isLocal()
	if chord, ok := keymap.FromEvent(event); ok {
		switch w.owner.shortcuts.actionFor(chord) {
		case shortcutCopy:
			if event.Repeat {
				return handled
			}
			if _, err := w.owner.copySFTPSelection(tab.view); err != nil {
				w.notices.show(w.owner.messages.SFTPWindow.Title, err.Error(), components.ToastError)
			}
			return handled
		case shortcutCut:
			if event.Repeat {
				return handled
			}
			w.owner.cutSFTPSelection(tab.view)
			return handled
		case shortcutPaste:
			if event.Repeat {
				return handled
			}
			w.pasteClipboard()
			return handled
		}
	}
	switch strings.ToLower(event.Text) {
	case "f":
		if event.Modifiers != keymap.Primary {
			return gfx.EventResult{}
		}
		w.cancelDrag()
		tab.folder().filterOpen = true
		handled.Focus, handled.FocusVisible = sftpWindowFilter[side], true
		return handled
	case "b":
		if event.Modifiers&(gfx.ModifierAlt|gfx.ModifierShift) == 0 {
			w.editFolderFavoriteOnSide(side)
			return handled
		}
	case "a":
		folder := tab.folder()
		for index := range folder.rows {
			folder.rows[index].selected = true
		}
		folder.listNeedsSeed = true
		w.markSideSelectionChanged(side)
		return handled
	case "l":
		handled = w.startPathEditing(side)
		app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(tab.folder().pathInput())
		return handled
	case "r":
		w.refreshSide(side)
		return handled
	}
	return gfx.EventResult{}
}

func (w *sftpWindow) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if w.openBookmarkTab() != nil || w.headerMenuOpen() || w.displaySettingsOpen() || w.ui.menuOpen || w.anyPlacesMenuOpen() || w.subtabContextMenu.open {
		return gfx.EventResult{}
	}
	for side := range 2 {
		if w.panes[side].subtabMenuOpen && w.panes[side].subtabMenuRect.Width > 0 && pointInRect(event.X, event.Y, w.panes[side].subtabMenuRect) {
			return gfx.EventResult{}
		}
	}
	if w.containerMenu.open && w.containerMenu.menuRect.Width > 0 && pointInRect(event.X, event.Y, w.containerMenu.menuRect) {
		return gfx.EventResult{}
	}
	if w.dirSync.open {
		return gfx.EventResult{}
	}
	if dtab := w.openDialogTab(); dtab != nil && (dtab.view.dialog == sftpDialogPickFolder || dtab.view.acl != nil) {
		return gfx.EventResult{}
	}
	if w.anyModalOpen() {
		return gfx.EventResult{Handled: true}
	}
	if w.transferDockHitInside(event.X, event.Y) {
		w.transferDock.details.dismiss()
		return gfx.EventResult{}
	}
	for side := range 2 {
		pane := &w.panes[side]
		if pane.mode == sftpPaneTabs && pane.subtabMaxScroll > 0 && pane.subtabStrip.Valid() && pointInRect(event.X, event.Y, pane.subtabStrip.Rect()) {
			delta := event.DeltaX
			if delta == 0 {
				delta = event.DeltaY
			}
			if !event.Precise {
				delta *= 36
			}
			before := pane.subtabScroll
			pane.subtabScroll = min(max(before+delta, 0), pane.subtabMaxScroll)
			return gfx.EventResult{Handled: true, Repaint: pane.subtabScroll != before}
		}
	}
	for side, bounds := range w.ui.list {
		tab := w.visibleTabOn(side)
		if tab == nil || !tab.ready() {
			continue
		}
		header := gfx.Rect{}
		if w.ui.panes[side].header.Valid() {
			header = w.ui.panes[side].header.Rect()
		}
		onList := pointInRect(event.X, event.Y, bounds)
		onHeader := header.Width > 0 && header.Height > 0 && pointInRect(event.X, event.Y, header)
		if !onList && !onHeader {
			continue
		}
		folder := tab.folder()
		horizontal := event.DeltaX != 0 || event.Modifiers&gfx.ModifierShift != 0
		if scroll := folder.listScroll; scroll != nil && (horizontal && scroll.MaxX() > 0 || onList && !horizontal && scroll.Max() > 0) {
			if !horizontal && !event.Precise && event.Pages == 0 {
				event.DeltaY = event.StepY(sftpRowHeight)
			}
			folder.wheel = 0
			result := scroll.Wheel(event)
			tab.offset, tab.offsetSynced = scroll.Offset, scroll.Offset
			w.ui.offset[side], w.ui.offsetSynced[side] = scroll.Offset, scroll.Offset
			folder.scrollOffset = scroll.Offset
			folder.scrollX = scroll.OffsetX
			folder.first = max(0, int(scroll.Offset/sftpRowHeight))
			return result
		}
		if !onList {
			continue
		}
		before := w.listOffset(side)
		if event.Precise {
			folder.wheel = 0
			w.setListOffset(side, before+event.DeltaY)
		} else {
			scrollFolder(folder, event)
			w.setListOffset(side, float32(folder.first)*sftpRowHeight)
		}
		return gfx.EventResult{Handled: true, Repaint: before != tab.offset}
	}
	return gfx.EventResult{}
}

func (w *sftpWindow) fileDrop(event gfx.FileDropEvent) gfx.EventResult {
	if event.Phase == gfx.FileDropLeave {
		w.cancelDrag()
		return gfx.EventResult{Repaint: true}
	}
	if w.anyModalOpen() {
		w.cancelDrag()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if w.transferDockHitInside(event.X, event.Y) {
		w.cancelDrag()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	// Resolve whichever side the OS file drop is hovering over.
	dropSide, target, row, valid := -1, "", -1, false
	for side := range 2 {
		if t, r, ok := w.dropTargetSide(side, event.X, event.Y); ok {
			dropSide, target, row, valid = side, t, r, true
			break
		}
	}
	if !valid {
		w.cancelDrag()
		return gfx.EventResult{Repaint: true}
	}
	dstTab := w.visibleTabOn(dropSide)
	if event.Phase == gfx.FileDropOver {
		w.drag = sftpWindowDrag{
			active:    true,
			fromLocal: true,
			at:        gfx.Point{X: event.X, Y: event.Y},
			target:    sftpDragTarget{kind: sftpDragPeer, peer: w, side: dropSide, local: dstTab != nil && dstTab.isLocal(), dir: target, row: row},
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	w.cancelDrag()
	w.queueLocalPathsToTab(dstTab, event.Paths, target)
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (w *sftpWindow) clickFileMenuAction(id gfx.ID) {
	tab := w.activeSideTab()
	if tab == nil || !tab.ready() {
		return
	}
	side, _ := w.sideOfTab(tab)
	local := tab.isLocal()
	tab.view.local = local
	if id == hitSFTPCopyCurrentPath {
		w.owner.copySFTPCurrentPath(tab.view)
		return
	}
	if id == hitSFTPMenuAskAI {
		w.owner.aiAskAboutSFTP(&tab.session, tab.view)
		return
	}
	if id == hitSFTPWindowMenuRefresh {
		w.refreshSide(side)
		return
	}
	if id == hitSFTPMenuSudo {
		if !local {
			w.owner.toggleSudoSFTP(&tab.session, tab.view)
		}
		return
	}
	if index, ok := id.In(sftpWindowMenuActions); ok && index < len(sftpWindowActionIDs) {
		w.fileAction(side, sftpWindowActionIDs[index])
		return
	}
	if id == hitSFTPWindowMenuCopyName {
		if err := w.owner.copySFTPNames(tab.folder()); err != nil {
			w.notices.show(w.owner.messages.SFTPWindow.Title, err.Error(), components.ToastError)
		}
	}
	if id == hitSFTPWindowMenuCopy {
		if err := w.owner.copySFTPPaths(tab.folder(), local); err != nil {
			w.notices.show(w.owner.messages.SFTPWindow.Title, err.Error(), components.ToastError)
		}
	}
	if id == hitSFTPMenuCopyFiles {
		if _, err := w.owner.copySFTPSelection(tab.view); err != nil {
			w.notices.show(w.owner.messages.SFTPWindow.Title, err.Error(), components.ToastError)
		}
	}
	if id == hitSFTPMenuCutFiles {
		w.owner.cutSFTPSelection(tab.view)
	}
	if id == hitSFTPMenuPasteFiles {
		w.pasteClipboard()
	}
}
