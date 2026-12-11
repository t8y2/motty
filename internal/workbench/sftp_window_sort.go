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

func (w *sftpWindow) sortFolder(local bool) {
	w.folder(local).sortRows(w.ui.sort[sideIndex(local)])
	w.selectionChanged(local)
}

// sortFolderToTop re-sorts one pane's folder after the user clicked a column
// header and puts the list back at its first row.
func (w *sftpWindow) sortFolderToTop(local bool) {
	w.sortFolder(local)
	w.folder(local).resetSFTPListToTop()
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

// resetSFTPListToTop scrolls a freshly re-sorted folder back to its first row.
// sortRows keeps the old top row in place so a refresh does not move the list
// under the user, but a sort the user asked for by clicking a column should
// show the list from the top; otherwise the scrollbar lands wherever the file
// that used to be on top moved to.
func (folder *sftpFolder) resetSFTPListToTop() {
	folder.first = 0
	folder.scrollOffset = 0
	folder.listNeedsSeed = true
	folder.listPendingFirst = 0
}

func (view *sftpView) sortFilteredFolder(local bool) {
	if view.detached != nil {
		// The detached window resolves the pane by view, not by the folder
		// pointer: the left pane's server folder is not its local folder.
		switch {
		case view.detached.paneView(0) == view:
			view.detached.sortFolder(true)
		case view.detached.paneView(1) == view:
			view.detached.sortFolder(false)
		}
		return
	}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	folder.sortRows(folder.sortOrder)
}

// Resolve by owning browser, never by whichever tab happens to be active.
func (state *State) sftpSession(view *sftpView) (*Session, bool) {
	if view.sessionID != 0 {
		session, ok := state.sessionByIDPointer(view.sessionID)
		return session, ok
	}
	if view.detached != nil {
		return &view.detached.session, !view.detached.closed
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
