package workbench

import (
	"os"
	"slices"
	"testing"

	"motty/internal/sftpclient"
)

func checkSFTPFilterOrder(t *testing.T, folder *sftpFolder, names ...string) {
	t.Helper()
	var got []string
	for _, row := range folder.rows {
		got = append(got, row.entry.Name)
	}
	if !slices.Equal(got, names) {
		t.Fatalf("query %q: got %v, want %v", folder.filterInputEditor().String(), got, names)
	}
}

func TestSFTPFilterOrderAcrossEditsAndSortChanges(t *testing.T) {
	state, view := &State{}, &sftpView{}
	f := &view.sftpFolder
	entries := []sftpclient.Entry{
		{Name: "dir", Mode: os.ModeDir},
		{Name: ".hidden", Size: 1},
		{Name: "alpha", Size: 30},
		{Name: "beta", Size: 10},
		{Name: "delta", Size: 20},
	}
	state.updateSFTPRows(view, entries)
	state.toggleSFTPSidebarSort(f, int(sftpColumnSize))
	checkSFTPFilterOrder(t, f, "dir", "beta", "delta", "alpha")
	f.rows[1].selected, f.rows[2].selected = true, true
	f.selected, f.anchor, f.first = 2, 1, 1
	edit := func(query string) {
		f.setFilter(query)
		state.applySFTPFilter(view, f, false)
	}
	edit("TA")
	checkSFTPFilterOrder(t, f, "beta", "delta")
	if f.selected != 1 || f.anchor != 0 || f.first != 0 || !f.rows[0].selected || !f.rows[1].selected {
		t.Fatalf("lost cursor, anchor, scroll or selection: %d %d %d", f.selected, f.anchor, f.first)
	}
	state.toggleSFTPSidebarSort(f, int(sftpColumnSize))
	checkSFTPFilterOrder(t, f, "delta", "beta")
	if f.selected != 0 || f.anchor != 1 || !f.rows[0].selected || !f.rows[1].selected {
		t.Fatal("sort lost selection")
	}
	edit("DE")
	checkSFTPFilterOrder(t, f, "delta")
	if !f.hiddenMatch {
		t.Fatal("missing hidden match")
	}
	f.showHidden = true
	edit("DE")
	checkSFTPFilterOrder(t, f, "delta", ".hidden")
	edit("")
	checkSFTPFilterOrder(t, f, "dir", "alpha", "delta", "beta", ".hidden")
	if !f.rows[2].selected || f.rows[3].selected || f.rows[2].matchEnd != 0 {
		t.Fatal("stale highlights or checks after clearing the filter")
	}
	if !sameResolvedSFTPListing(f.allRows, entries) {
		t.Fatal("display sorting changed the worker listing")
	}
}

func TestSFTPFilterOrderAfterRefreshAndDelete(t *testing.T) {
	state, view := &State{}, &sftpView{}
	f := &view.sftpFolder
	f.sortOrder.column = int(sftpColumnSize)
	f.setFilter("a")
	entries := []sftpclient.Entry{{Name: "aa", Size: 30}, {Name: "ab", Size: 10}, {Name: "ac", Size: 20}}
	state.updateSFTPRows(view, entries)
	checkSFTPFilterOrder(t, f, "ab", "ac", "aa")
	f.rows[0].selected = true
	entries[0].Size = 1
	entries[2].LinkDir = true
	state.updateSFTPRows(view, entries)
	checkSFTPFilterOrder(t, f, "ac", "aa", "ab")
	if !f.rows[2].selected {
		t.Fatal("refresh lost selection")
	}
	state.dropSFTPDeletedRows(view, f, []string{"aa"})
	checkSFTPFilterOrder(t, f, "ac", "ab")
	if !f.rows[1].selected {
		t.Fatal("delete lost selection")
	}
}

func TestSFTPFilterOrderLocalPaneAndDecodedLabels(t *testing.T) {
	state, view := &State{}, &sftpView{}
	tab := &sftpPaneTab{kind: sftpPaneLocal, view: view, sort: sftpWindowSort{column: int(sftpColumnSize)}}
	view.detached, view.paneTab = &sftpWindow{owner: state}, tab
	f := tab.folder()
	rows := prepareSFTPRows(nil, []sftpclient.Entry{{Name: "a", Size: 5}, {Name: "b", Size: 2}, {Name: "c", Size: 1}})
	rows[0].label, rows[1].label = "İtem", "其他Item"
	f.setListingRows(rows)
	f.setFilter("tem")
	tab.selection.valid = true
	state.applySFTPFilter(view, f, true)
	checkSFTPFilterOrder(t, f, "b", "a")
	if tab.selection.valid {
		t.Fatal("stale detached selection count")
	}
	for _, r := range f.rows {
		if r.filenameLabel()[r.matchStart:r.matchEnd] != "tem" {
			t.Fatalf("incorrect match in %q", r.filenameLabel())
		}
	}
	f.setFilter("no match")
	state.applySFTPFilter(view, f, false)
	checkSFTPFilterOrder(t, f)
	f.clearFilter()
	state.applySFTPFilter(view, f, false)
	checkSFTPFilterOrder(t, f, "c", "b", "a")
}

func TestSFTPFilterOrderFallbackKeepsListingPosition(t *testing.T) {
	state, view := &State{}, &sftpView{}
	f := &view.sftpFolder
	f.sortOrder.column = int(sftpColumnSize)
	state.updateSFTPRows(view, []sftpclient.Entry{{Name: "a1", Size: 30}, {Name: "a2", Size: 20}, {Name: "other", Size: 10}})
	f.first, f.selected, f.anchor = 0, 0, 0
	f.setFilter("a")
	state.applySFTPFilter(view, f, false)
	checkSFTPFilterOrder(t, f, "a2", "a1")
	if f.first != 1 || f.selected != 1 || f.anchor != 1 {
		t.Fatalf("fallback moved from a1: %d %d %d", f.first, f.selected, f.anchor)
	}
}

func TestSFTPFilterRefreshRetainsPlaceByName(t *testing.T) {
	s, v := newTestState(t, freshOptions(t)), &sftpView{}
	entries := sftpTestEntries(40)
	s.updateSFTPRows(v, entries)
	v.first, v.anchor, v.selected = 1, 3, 4
	v.rows[4].selected = true
	before := v.rows[4].columnText(sftpColumnSize)
	slices.Reverse(entries)
	entries[35].Size = 8192
	s.updateSFTPRows(v, entries)
	if v.first != 1 || v.anchor != 3 || v.selected != 4 || !v.rows[4].selected || v.rows[4].columnText(sftpColumnSize) == before {
		t.Fatal("refresh lost position, checkmark, or displayed stale metadata")
	}
	s.dropSFTPDeletedRows(v, &v.sftpFolder, []string{entries[39].Name})
	if v.first != 0 || v.anchor != 2 || v.selected != 3 || !v.rows[3].selected {
		t.Fatal("deletion shifted the selection to another file")
	}
	s.updateSFTPRows(v, entries[:1])
	if cap(v.rows) >= len(entries) || cap(v.allRows) >= len(entries) {
		t.Fatal("small folder still retains the previous large listing")
	}
}
