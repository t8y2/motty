package workbench

import (
	"cmp"
	"slices"
	"strings"
)

type sftpWindowSort struct {
	column     int
	descending bool
}

const sftpSortCreated = int(sftpColumnCount)

var sftpDefaultOrders = [...]sftpWindowSort{
	{column: int(sftpColumnName)},
	{column: sftpSortCreated, descending: true}, {column: sftpSortCreated},
	{column: int(sftpColumnModified), descending: true}, {column: int(sftpColumnModified)},
	{column: int(sftpColumnSize)}, {column: int(sftpColumnSize), descending: true},
}

func (order *sftpWindowSort) toggle(column int) {
	if order.column == column {
		order.descending = !order.descending
	} else {
		order.column, order.descending = column, false
	}
}

func (w *sftpWindow) sortFolderOnSide(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return
	}
	w.sortTabFolder(tab)
}

func (w *sftpWindow) sortTabFolder(tab *sftpPaneTab) {
	if tab == nil {
		return
	}
	if folder := tab.folder(); folder != nil {
		folder.sortRows(tab.sort)
		w.markTabSelectionChanged(tab)
	}
}

func (w *sftpWindow) sortFolderToTopOnSide(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return
	}
	w.sortTabFolder(tab)
	if folder := tab.folder(); folder != nil {
		folder.resetSFTPListToTop()
	}
}

func (folder *sftpFolder) sortRows(order sftpWindowSort) {
	selected, anchor, top := "", "", ""
	if folder.first >= 0 && folder.first < len(folder.rows) {
		top = folder.rows[folder.first].entry.Name
	}
	if folder.selected >= 0 && folder.selected < len(folder.rows) {
		selected = folder.rows[folder.selected].entry.Name
	}
	if folder.anchor >= 0 && folder.anchor < len(folder.rows) {
		anchor = folder.rows[folder.anchor].entry.Name
	}
	for i := range folder.rows {
		if folder.rows[i].sortName == "" {
			folder.rows[i].sortName = strings.ToLower(folder.rows[i].filenameLabel())
		}
	}
	slices.SortStableFunc(folder.rows, func(a, b sftpRow) int {
		if a.entry.IsDir() != b.entry.IsDir() {
			if a.entry.IsDir() {
				return -1
			}
			return 1
		}
		result := 0
		switch sftpColumnKey(order.column) {
		case sftpColumnSize:
			if !a.entry.IsDir() {
				result = cmp.Compare(a.entry.Size, b.entry.Size)
			}
		case sftpColumnKey(sftpSortCreated):
			if a.entry.CreatedTime.IsZero() != b.entry.CreatedTime.IsZero() {
				if a.entry.CreatedTime.IsZero() {
					return 1
				}
				return -1
			}
			if a.entry.CreatedTime.IsZero() {
				return strings.Compare(a.sortName, b.sortName)
			}
			result = a.entry.CreatedTime.Compare(b.entry.CreatedTime)
		case sftpColumnModified:
			result = a.entry.ModTime.Compare(b.entry.ModTime)
		case sftpColumnOwner:
			result = compareSFTPOwnership(a.entry.Owner, b.entry.Owner, a.entry.UID, b.entry.UID, a.entry.HasOwner, b.entry.HasOwner)
		case sftpColumnGroup:
			result = compareSFTPOwnership(a.entry.Group, b.entry.Group, a.entry.GID, b.entry.GID, a.entry.HasOwner, b.entry.HasOwner)
		case sftpColumnPermissions:
			result = strings.Compare(a.columnText(sftpColumnPermissions), b.columnText(sftpColumnPermissions))
		default:
			result = strings.Compare(a.sortName, b.sortName)
		}
		if result == 0 {
			result = strings.Compare(a.sortName, b.sortName)
		}
		if result == 0 {
			result = strings.Compare(a.entry.Name, b.entry.Name)
		}
		if order.descending {
			return -result
		}
		return result
	})
	for i := range folder.rows {
		if folder.rows[i].entry.Name == top {
			folder.first = i
		}
		if folder.rows[i].entry.Name == selected {
			folder.selected = i
		}
		if folder.rows[i].entry.Name == anchor {
			folder.anchor = i
		}
	}
	folder.listNeedsSeed = true
	folder.listPendingFirst = folder.first
}

func (folder *sftpFolder) resetSFTPListToTop() {
	folder.first = 0
	folder.scrollOffset = 0
	folder.listNeedsSeed = true
	folder.listPendingFirst = 0
}

func (view *sftpView) sortFilteredFolder(local bool) {
	if view.detached != nil && view.paneTab != nil {
		view.detached.sortTabFolder(view.paneTab)
		return
	}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	folder.sortRows(folder.sortOrder)
}

// Resolve by owning browser tab or terminal session, never by whichever tab
// happens to be active.
func (state *State) sftpSession(view *sftpView) (*Session, bool) {
	if view == nil {
		return nil, false
	}
	if view.paneTab != nil {
		return &view.paneTab.session, !view.paneTab.closed
	}
	for i := range state.sessions {
		if state.sessions[i].files == view {
			return &state.sessions[i], true
		}
	}
	return nil, false
}

func compareSFTPOwnership(a, b string, aid, bid uint32, aKnown, bKnown bool) int {
	if aKnown != bKnown {
		if aKnown {
			return 1
		}
		return -1
	}
	if a != b {
		return strings.Compare(a, b)
	}
	return cmp.Compare(aid, bid)
}
