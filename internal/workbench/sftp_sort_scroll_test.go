package workbench

import (
	"testing"

	"motty/internal/sftpclient"
)

func fillSortTestRows(folder *sftpFolder) {
	for _, name := range []string{"e", "d", "c", "b", "a"} {
		folder.rows = append(folder.rows, sftpRow{entry: sftpclient.Entry{Name: name}, sortName: name})
	}
}

// A sort the user asks for by clicking a column header must show the list from
// its first row. Before, sortRows kept the previously top file in place so a
// refresh would not move the list, which left the scrollbar wherever that file
// moved to after a re-sort (issue 2703).
func TestSFTPWindowSortReturnsListToTop(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	window := state.newSFTPWindow(&Session{})
	defer delete(state.sftpWindows, window.session.ID)
	for side := range 2 {
		folder := window.folder(side == 0)
		fillSortTestRows(folder)
		folder.first = 2
		folder.listPendingFirst = 2
		folder.scrollOffset = 100
		window.ui.sort[side] = sftpWindowSort{column: int(sftpColumnName)}
		window.sortFolderToTop(side == 0)
		if folder.first != 0 || folder.listPendingFirst != 0 || folder.scrollOffset != 0 {
			t.Fatalf("side %d: window sort left the list off the top: first=%d pending=%d offset=%v", side, folder.first, folder.listPendingFirst, folder.scrollOffset)
		}
	}
}

func TestSFTPSidebarSortReturnsListToTop(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	folder := &sftpFolder{sortChosen: true, sortOrder: sftpWindowSort{column: int(sftpColumnName)}}
	fillSortTestRows(folder)
	folder.first = 3
	folder.listPendingFirst = 3
	folder.scrollOffset = 120
	state.toggleSFTPSidebarSort(folder, int(sftpColumnModified))
	if folder.first != 0 || folder.listPendingFirst != 0 || folder.scrollOffset != 0 {
		t.Fatalf("sidebar sort left the list off the top: first=%d pending=%d offset=%v", folder.first, folder.listPendingFirst, folder.scrollOffset)
	}
}
