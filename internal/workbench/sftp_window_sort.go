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

// A refresh can reuse the same backing array and change only metadata. Even
// then the previous order may be wrong (for example after resolving links).
func (folder *sftpFolder) setListingRows(rows []sftpRow) {
	folder.allRows = rows
	folder.columnFit = sftpColumnFit{}
	folder.sizeOrderDirty = false
	folder.rowOrder = nil
	folder.visibleAt = nil
}

// Keep allRows in the order the worker supplied for sameResolvedSFTPListing.
// Filtering only removes entries, so every query can walk the same permutation.
func (folder *sftpFolder) orderedIndexes(order sftpWindowSort) []int {
	// A size change invalidates only the permutation sorted by size. Keep
	// the index storage and the folded names until the listing changes.
	if folder.rowOrder != nil && folder.orderedBy == order && !folder.sizeOrderDirty {
		return folder.rowOrder
	}
	if folder.rowOrder == nil {
		folder.rowOrder = make([]int, len(folder.allRows))
		folder.visibleAt = make([]int, len(folder.allRows))
		for i := range folder.allRows {
			row := &folder.allRows[i]
			row.sortName = strings.ToLower(row.filenameLabel())
		}
	}
	// Start from listing order each time so equal keys keep their original order.
	for i := range folder.rowOrder {
		folder.rowOrder[i] = i
	}
	slices.SortStableFunc(folder.rowOrder, func(i, j int) int {
		return order.compare(&folder.allRows[i], &folder.allRows[j])
	})
	folder.orderedBy = order
	folder.sizeOrderDirty = false
	return folder.rowOrder
}

func (folder *sftpFolder) sortRows(order sftpWindowSort) {
	folder.filterRows(order, false, folder.filterPlace())
	folder.listNeedsSeed = true
	folder.listPendingFirst = folder.first
}

func (order sftpWindowSort) compare(a, b *sftpRow) int {
	if a.entry.IsDir() != b.entry.IsDir() {
		if a.entry.IsDir() {
			return -1
		}
		return 1
	}
	result := 0
	switch sftpColumnKey(order.column) {
	case sftpColumnSize:
		if a.entry.IsDir() {
			if a.sizeKnown != b.sizeKnown {
				if a.sizeKnown {
					return -1
				}
				return 1
			}
			if !a.sizeKnown {
				if res := strings.Compare(a.sortName, b.sortName); res != 0 {
					return res
				}
				return strings.Compare(a.entry.Name, b.entry.Name)
			}
		}
		result = cmp.Compare(a.entry.Size, b.entry.Size)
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
		result = cmp.Compare(sftpPermissionBits(a.entry.Mode), sftpPermissionBits(b.entry.Mode))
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
}

func (folder *sftpFolder) resetSFTPListToTop() {
	folder.first = 0
	folder.scrollOffset = 0
	folder.listNeedsSeed = true
	folder.listPendingFirst = 0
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
