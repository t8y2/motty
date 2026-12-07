package workbench

import (
	"cmp"
	"motty/internal/sftpclient"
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

func (view *sftpView) sortFilteredFolder(local bool) {
	if view.detached != nil {
		view.detached.sortFolder(local)
	} else {
		folder := &view.sftpFolder
		if local {
			folder = &view.lfolder
		}
		if folder.sortChosen {
			folder.sortRows(folder.sortOrder)
		}
	}
}

// Resolve by owning browser, never by whichever tab happens to be active.
func (state *State) sftpSession(view *sftpView) (*Session, bool) {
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

// compareSFTPEntries orders two entries the column sort does: folders always
// first, then the chosen column, then the name. Descending flips everything
// but the folders-first grouping, exactly as the list's own sort does.
func compareSFTPEntries(left, right sftpclient.Entry, order sftpWindowSort) int {
	if left.IsDir() != right.IsDir() {
		if left.IsDir() {
			return -1
		}
		return 1
	}
	result := 0
	switch sftpColumnKey(order.column) {
	case sftpColumnSize:
		result = cmp.Compare(left.Size, right.Size)
	case sftpColumnModified:
		result = left.ModTime.Compare(right.ModTime)
	case sftpColumnOwner:
		result = compareSFTPOwnership(left.Owner, right.Owner, left.UID, right.UID, left.HasOwner, right.HasOwner)
	case sftpColumnGroup:
		result = compareSFTPOwnership(left.Group, right.Group, left.GID, right.GID, left.HasOwner, right.HasOwner)
	default:
		result = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
	}
	if result == 0 {
		result = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
	}
	if order.descending {
		return -result
	}
	return result
}

// resortDirectoryTree reorders every loaded branch the way the folder's column
// sort now orders the file list, so the tree keeps matching it until its next
// listing replaces the order anyway.
func (view *sftpView) resortDirectoryTree(local bool) {
	side := sideIndex(local)
	tree := &view.directoryTree[side]
	if !tree.enabled {
		return
	}
	order := view.folder(local).sortOrder
	var walk func(node *sftpTreeNode)
	walk = func(node *sftpTreeNode) {
		slices.SortStableFunc(node.children, func(a, b *sftpTreeNode) int {
			return compareSFTPEntries(a.row.entry, b.row.entry, order)
		})
		for _, child := range node.children {
			walk(child)
		}
	}
	for _, root := range tree.roots {
		walk(root)
	}
	view.invalidate()
}
