package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func TestSFTPDirectorySizeSorting(t *testing.T) {
	state, view := &State{}, &sftpView{}
	f := &view.sftpFolder
	entries := []sftpclient.Entry{
		{Name: "uncalc-z", Mode: os.ModeDir, Size: 12288},
		{Name: "uncalc-a", Mode: os.ModeDir, Size: 4096},
		{Name: "link-dir", Mode: os.ModeSymlink | 0o777, LinkDir: true, Size: 20},
		{Name: "empty-a", Mode: os.ModeDir, Size: 4096},
		{Name: "empty-b", Mode: os.ModeDir, Size: 4096},
		{Name: "small", Mode: os.ModeDir, Size: 4096},
		{Name: "partial", Mode: os.ModeDir, Size: 4096},
		{Name: "large", Mode: os.ModeDir, Size: 4096},
		{Name: "err-dir", Mode: os.ModeDir, Size: 4096},
		{Name: "file-big", Size: 999999},
		{Name: "file-small", Size: 10},
	}
	state.updateSFTPRows(view, entries)

	// Apply sizes while sorted by Name: cached rowOrder must be invalidated.
	state.applySFTPDirectorySizes(view, f, map[string]sftpSizeResult{
		"empty-a": {size: 0, text: "0 B"},
		"empty-b": {size: 0, text: "0 B"},
		"small":   {size: 12 * 1024, text: "12.0 KB"},
		"partial": {size: 512 * 1024, text: "512.0 KB (partial)", incomplete: true},
		"large":   {size: 10 * 1024 * 1024, text: "10.0 MB"},
		"err-dir": {size: -1, text: "permission denied", incomplete: true, textFinal: true},
	})

	// Ascending: known dirs (0 B, tiebreak A-Z, then ascending), then unknown dirs A-Z, then files asc.
	state.toggleSFTPSidebarSort(f, int(sftpColumnSize))
	checkSFTPFilterOrder(t, f,
		"empty-a", "empty-b", "small", "partial", "large",
		"err-dir", "link-dir", "uncalc-a", "uncalc-z",
		"file-small", "file-big",
	)

	// Descending: known dirs (largest first, equal tiebreak Z-A), then unknown dirs A-Z, then files desc.
	state.toggleSFTPSidebarSort(f, int(sftpColumnSize))
	checkSFTPFilterOrder(t, f,
		"large", "partial", "small", "empty-b", "empty-a",
		"err-dir", "link-dir", "uncalc-a", "uncalc-z",
		"file-big", "file-small",
	)

	// While sorted by Size descending at top, arriving result must re-sort live and stay at top.
	state.applySFTPDirectorySizes(view, f, map[string]sftpSizeResult{
		"uncalc-z": {size: 50 * 1024 * 1024, text: "50.0 MB"},
	})
	checkSFTPFilterOrder(t, f,
		"uncalc-z", "large", "partial", "small", "empty-b", "empty-a",
		"err-dir", "link-dir", "uncalc-a",
		"file-big", "file-small",
	)
	if f.first != 0 || f.listPendingFirst != 0 {
		t.Fatalf("expected top pin to remain at row 0, got first=%d pending=%d", f.first, f.listPendingFirst)
	}

	// Failed recalculation preserves unknown ordering without treating error as 0 B.
	state.applySFTPDirectorySizes(view, f, map[string]sftpSizeResult{
		"uncalc-z": {size: -1, text: "permission denied", incomplete: true, textFinal: true},
	})
	checkSFTPFilterOrder(t, f,
		"large", "partial", "small", "empty-b", "empty-a",
		"err-dir", "link-dir", "uncalc-a", "uncalc-z",
		"file-big", "file-small",
	)
}

func TestSFTPDirectorySizeSortingDetachedWindowAndScrollPreserve(t *testing.T) {
	state, view := &State{}, &sftpView{}
	tab := &sftpPaneTab{
		id:   1,
		kind: sftpPaneLocal,
		view: view,
		sort: sftpWindowSort{column: int(sftpColumnSize), descending: true},
	}
	w := &sftpWindow{owner: state}
	w.panes[0] = sftpWorkspacePane{mode: sftpPaneTabs, tabs: []*sftpPaneTab{tab}, activeTabID: tab.id}
	view.detached, view.paneTab = w, tab
	f := &view.lfolder
	entries := []sftpclient.Entry{
		{Name: "alpha", Mode: os.ModeDir, Size: 4096},
		{Name: "beta", Mode: os.ModeDir, Size: 4096},
		{Name: "gamma", Mode: os.ModeDir, Size: 4096},
		{Name: "note.txt", Size: 100},
	}
	f.setListingRows(prepareSFTPRows(nil, entries))
	tab.selection.valid = true
	f.sortRows(tab.sort)
	checkSFTPFilterOrder(t, f, "alpha", "beta", "gamma", "note.txt")

	f.first, f.selected, f.anchor = 1, 2, 2
	f.rows[2].selected = true
	tab.offset = sftpRowHeight
	w.ui.offset[0] = tab.offset
	state.applySFTPDirectorySizes(view, f, map[string]sftpSizeResult{
		"gamma": {size: 2048, text: "2.0 KB"},
		"alpha": {size: 512, text: "512 B"},
	})
	checkSFTPFilterOrder(t, f, "gamma", "alpha", "beta", "note.txt")
	if tab.selection.valid {
		t.Fatal("detached selection cache was not invalidated after re-sort")
	}
	if f.first != 2 || f.selected != 0 || f.anchor != 0 || !f.rows[0].selected {
		t.Fatalf("scrolled re-sort lost place or selection: first=%d selected=%d anchor=%d row0Selected=%v",
			f.first, f.selected, f.anchor, f.rows[0].selected)
	}
	wantOffset := float32(f.first) * sftpRowHeight
	if tab.offset != wantOffset || w.ui.offset[0] != wantOffset {
		t.Fatalf("detached scroll offset not synced after re-sort: tab.offset=%v ui.offset=%v want=%v",
			tab.offset, w.ui.offset[0], wantOffset)
	}
}

func TestSFTPDirectorySizeStartResetsKnownFlag(t *testing.T) {
	state, view := &State{}, &sftpView{local: true}
	f := &view.lfolder
	f.path = t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(f.path, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.setListingRows(prepareSFTPRows(nil, []sftpclient.Entry{
		{Name: "a", Mode: os.ModeDir, Size: 4096},
		{Name: "b", Mode: os.ModeDir, Size: 4096},
	}))
	f.allRows[0].sizeKnown = true
	f.allRows[0].entry.Size = 9999
	f.sortOrder = sftpWindowSort{column: int(sftpColumnSize), descending: true}
	f.sortRows(f.sortOrder)

	state.calculateSFTPDirectorySize(view)
	defer f.stopSizeCalculation()
	if f.allRows[0].sizeKnown || f.allRows[1].sizeKnown {
		t.Fatal("expected calculating directories to reset sizeKnown")
	}
	if f.rowOrder != nil {
		t.Fatal("expected calculating directories to invalidate rowOrder")
	}
}

func TestSFTPSizeWalkerErrorsReturnNegativeSize(t *testing.T) {
	join := func(dir, name string) string { return filepath.Join(dir, name) }
	walker := &sftpSizeWalker{
		open: func() (sftpclient.Remote, error) {
			return nil, errors.New("boom")
		},
		join: join,
	}
	if res := walker.walk(context.Background(), "/missing"); res.size != -1 || !res.incomplete || !res.textFinal {
		t.Fatalf("open error result = %+v, want negative size and incomplete/textFinal", res)
	}

	localWalker := &sftpSizeWalker{local: true, join: join}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if res := localWalker.walk(context.Background(), missing); res.size != -1 || !res.incomplete || !res.textFinal {
		t.Fatalf("root error result = %+v, want negative size and incomplete/textFinal", res)
	}
}
