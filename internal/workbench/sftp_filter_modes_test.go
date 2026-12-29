package workbench

import (
	"errors"
	"os"
	"slices"
	"testing"

	"motty/internal/sftpclient"

	"github.com/vivaui/viva/gfx"
)

func sftpFilterModeFixture() []sftpclient.Entry {
	return []sftpclient.Entry{
		{Name: "docs", Mode: os.ModeDir | 0o755},
		{Name: "notes.txt"},
		{Name: "notes.txt.bak"},
		{Name: "notes_01.txt"},
		{Name: "report_02.txt"},
		{Name: "20261224.txt"},
		{Name: "20261224.log"},
		{Name: "backup-20261224-01.txt"},
		{Name: "file_01.txt"},
		{Name: "file_ab.txt"},
		{Name: "file_1.txt"},
		{Name: "file_0001.txt"},
		{Name: "readme.md"},
		{Name: "Photo.TXT"},
	}
}

func sortedFilterNames(rows []*sftpRow) []string {
	names := make([]string, len(rows))
	for index := range rows {
		names[index] = rows[index].entry.Name
	}
	slices.Sort(names)
	return names
}

func checkFilterModeNames(t *testing.T, folder *sftpFolder, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := sortedFilterNames(folder.rows); !slices.Equal(got, want) {
		t.Fatalf("query %q mode %d case %v: got %v, want %v (error %q)",
			folder.filterInputEditor().String(), folder.filterMode, folder.filterMatchCase, got, want, folder.filterError)
	}
}

// newFilterTestState makes a State whose type-icon slots are already settled,
// so listing files with extensions in a test does not ask the system for icons.
func newFilterTestState() *State {
	state := &State{}
	state.sftpTypeIcons = map[string]*fileIconSlot{}
	for _, ext := range []string{".txt", ".md", ".log", ".bak"} {
		state.sftpTypeIcons[ext] = &fileIconSlot{failed: true}
	}
	return state
}

func newFilterModeFolder(t *testing.T, entries []sftpclient.Entry, query string, mode sftpFilterMode, matchCase bool) (*State, *sftpView, *sftpFolder) {
	t.Helper()
	state, view := newFilterTestState(), &sftpView{}
	folder := &view.sftpFolder
	folder.filterMode, folder.filterMatchCase = mode, matchCase
	folder.setFilter(query)
	state.updateSFTPRows(view, entries)
	return state, view, folder
}

func TestSFTPFilterModesCaseAndRegexpError(t *testing.T) {
	entries := sftpFilterModeFixture()

	t.Run("wildcard matches the whole name", func(t *testing.T) {
		_, _, folder := newFilterModeFolder(t, entries, "*.txt", sftpFilterWildcard, false)
		checkFilterModeNames(t, folder,
			"notes.txt", "notes_01.txt", "report_02.txt", "20261224.txt", "backup-20261224-01.txt",
			"file_01.txt", "file_ab.txt", "file_1.txt", "file_0001.txt", "Photo.TXT")
		if folder.filterError != "" {
			t.Fatalf("wildcard error %q", folder.filterError)
		}
		_, _, folder = newFilterModeFolder(t, entries, "2026*.txt", sftpFilterWildcard, false)
		checkFilterModeNames(t, folder, "20261224.txt")
		_, _, folder = newFilterModeFolder(t, entries, "*20261224*.txt", sftpFilterWildcard, false)
		checkFilterModeNames(t, folder, "20261224.txt", "backup-20261224-01.txt")
		_, _, folder = newFilterModeFolder(t, entries, "file_??.txt", sftpFilterWildcard, false)
		checkFilterModeNames(t, folder, "file_01.txt", "file_ab.txt")
	})

	t.Run("regexp expressions and invalid pattern", func(t *testing.T) {
		_, _, folder := newFilterModeFolder(t, entries, `^file_[0-9]{4}\.txt$`, sftpFilterRegexp, false)
		checkFilterModeNames(t, folder, "file_0001.txt")
		if row := folder.rows[0]; row.matchStart != 0 || row.matchEnd != len("file_0001.txt") {
			t.Fatalf("regexp highlight = %d..%d in %q", row.matchStart, row.matchEnd, row.filenameLabel())
		}
		_, _, folder = newFilterModeFolder(t, entries, `^(notes|report)_.*\.txt$`, sftpFilterRegexp, false)
		checkFilterModeNames(t, folder, "notes_01.txt", "report_02.txt")

		state, view, folder := newFilterModeFolder(t, entries, `^file_[`, sftpFilterRegexp, false)
		if len(folder.rows) != 0 || folder.filterError == "" {
			t.Fatalf("invalid regexp: rows=%d error=%q", len(folder.rows), folder.filterError)
		}
		// Switching to wildcard recompiles and clears the regexp error.
		folder.filterMode = sftpFilterWildcard
		folder.setFilter("file_??.txt")
		state.applySFTPFilter(view, folder, false)
		checkFilterModeNames(t, folder, "file_01.txt", "file_ab.txt")
		if folder.filterError != "" {
			t.Fatalf("wildcard kept regexp error %q", folder.filterError)
		}
	})

	t.Run("case insensitive by default and switchable", func(t *testing.T) {
		_, _, folder := newFilterModeFolder(t, entries, "photo", sftpFilterNormal, false)
		checkFilterModeNames(t, folder, "Photo.TXT")
		_, _, folder = newFilterModeFolder(t, entries, "photo", sftpFilterNormal, true)
		checkFilterModeNames(t, folder)
		_, _, folder = newFilterModeFolder(t, entries, "*.txt", sftpFilterWildcard, false)
		if len(folder.rows) != 10 {
			t.Fatalf("insensitive wildcard rows = %d, want 10", len(folder.rows))
		}
		_, _, folder = newFilterModeFolder(t, entries, "*.txt", sftpFilterWildcard, true)
		checkFilterModeNames(t, folder,
			"notes.txt", "notes_01.txt", "report_02.txt", "20261224.txt", "backup-20261224-01.txt",
			"file_01.txt", "file_ab.txt", "file_1.txt", "file_0001.txt")
		_, _, folder = newFilterModeFolder(t, entries, `^photo\.txt$`, sftpFilterRegexp, false)
		checkFilterModeNames(t, folder, "Photo.TXT")
		_, _, folder = newFilterModeFolder(t, entries, `^photo\.txt$`, sftpFilterRegexp, true)
		checkFilterModeNames(t, folder)
	})

	t.Run("wildcard highlights its longest literal", func(t *testing.T) {
		_, _, folder := newFilterModeFolder(t, entries, "*20261224*.txt", sftpFilterWildcard, false)
		index := sftpRowNameIndex(folder.rows, "backup-20261224-01.txt")
		if index < 0 {
			t.Fatal("missing backup row")
		}
		row := folder.rows[index]
		if got := row.filenameLabel()[row.matchStart:row.matchEnd]; got != "20261224" {
			t.Fatalf("wildcard highlight = %q", got)
		}
	})
}

func TestSFTPFilterModesOnLocalPane(t *testing.T) {
	state, view := newFilterTestState(), &sftpView{}
	tab := &sftpPaneTab{kind: sftpPaneLocal, view: view, sort: sftpWindowSort{column: int(sftpColumnName)}}
	view.detached, view.paneTab = &sftpWindow{owner: state}, tab
	folder := tab.folder()
	folder.setListingRows(prepareSFTPRows(nil, sftpFilterModeFixture()))

	folder.filterMode, folder.filterMatchCase = sftpFilterWildcard, false
	folder.setFilter("file_??.txt")
	state.applySFTPFilter(view, folder, true)
	checkFilterModeNames(t, folder, "file_01.txt", "file_ab.txt")

	folder.filterMode, folder.filterMatchCase = sftpFilterRegexp, false
	folder.setFilter(`^file_[0-9]{4}\.txt$`)
	state.applySFTPFilter(view, folder, true)
	checkFilterModeNames(t, folder, "file_0001.txt")

	folder.filterMode, folder.filterMatchCase = sftpFilterNormal, true
	folder.setFilter("Photo")
	state.applySFTPFilter(view, folder, true)
	checkFilterModeNames(t, folder, "Photo.TXT")
	folder.setFilter("photo")
	state.applySFTPFilter(view, folder, true)
	checkFilterModeNames(t, folder)
}

func TestSFTPDeepSearchReusesReadItemsAcrossQueryModesAndCase(t *testing.T) {
	state, view := newFilterTestState(), &sftpView{}
	folder := &view.sftpFolder
	folder.path = t.TempDir()
	folder.deep = true
	folder.filterMode = sftpFilterWildcard
	folder.setFilter("*.txt")
	items := []sftpSearchItem{
		{name: "notes.txt", label: "notes.txt", folded: "notes.txt"},
		{name: "file_0001.txt", label: "file_0001.txt", folded: "file_0001.txt"},
		{name: "Photo.TXT", label: "Photo.TXT", folded: "photo.txt"},
		{name: "readme.md", label: "readme.md", folded: "readme.md"},
	}
	search := &sftpSearch{root: folder.path, hidden: folder.showHidden, items: items, selected: -1}
	search.match(folder.filterInputEditor().String(), folder.filterOptions())
	folder.search = search
	opened := 0
	view.openFiles = func() (sftpclient.Remote, error) {
		opened++
		return nil, errors.New("the search must reuse what it read")
	}

	checkSearch := func(want ...string) {
		t.Helper()
		slices.Sort(want)
		got := make([]string, len(search.rows))
		for index := range search.rows {
			got[index] = search.rows[index].entry.Name
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("search %q options %+v: got %v, want %v", search.query, search.options, got, want)
		}
		if opened != 0 {
			t.Fatalf("search reopened the tree %d times", opened)
		}
		if folder.search != search {
			t.Fatal("changing the query or options restarted the search")
		}
		if len(search.items) != len(items) {
			t.Fatalf("search items = %d, want %d", len(search.items), len(items))
		}
	}

	checkSearch("notes.txt", "file_0001.txt", "Photo.TXT")

	// Switching mode and query rematches the items already read.
	folder.filterMode = sftpFilterRegexp
	folder.setFilter(`^file_[0-9]{4}\.txt$`)
	state.applySFTPFilter(view, folder, false)
	checkSearch("file_0001.txt")

	folder.filterMatchCase = true
	folder.setFilter(`^photo\.txt$`)
	state.applySFTPFilter(view, folder, false)
	checkSearch()

	folder.filterMode = sftpFilterWildcard
	folder.setFilter("*.txt")
	state.applySFTPFilter(view, folder, false)
	checkSearch("notes.txt", "file_0001.txt")

	folder.filterMode = sftpFilterRegexp
	folder.setFilter(`^file_[`)
	state.applySFTPFilter(view, folder, false)
	checkSearch()
	if folder.filterError == "" || search.filter.invalid == "" {
		t.Fatalf("invalid regexp left no reason: folder=%q search=%q", folder.filterError, search.filter.invalid)
	}
}

func TestSFTPFilterModeControlsInDockedPanel(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.Click(hitSFTPFilterToggle)
	view := session.files
	folder := &view.sftpFolder
	replaceSFTPFilter(t, state, session, false, "*.txt")
	if len(folder.rows) != 0 {
		t.Fatalf("normal filter matched %v for *.txt", sortedFilterNames(folder.rows))
	}
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	checkToggle := func(canvas *gfx.Canvas, id gfx.ID, label string, checked bool) {
		t.Helper()
		hit, ok := hitByID(canvas, contextID(id))
		if !ok {
			t.Fatalf("filter control %v is not painted", id)
		}
		if hit.Label != label || hit.Checked != checked {
			t.Fatalf("filter control = label %q checked %v, want %q %v", hit.Label, hit.Checked, label, checked)
		}
	}

	canvas := paint()
	checkToggle(canvas, hitSFTPFilterMatchCase, state.messages.Tools.FilesFilterMatchCase, false)
	checkToggle(canvas, hitSFTPFilterWildcard, state.messages.Tools.FilesFilterWildcard, false)
	checkToggle(canvas, hitSFTPFilterRegexp, state.messages.Tools.FilesFilterRegexp, false)

	state.Click(hitSFTPFilterWildcard)
	checkFilterModeNames(t, folder, "notes.txt")
	canvas = paint()
	checkToggle(canvas, hitSFTPFilterWildcard, state.messages.Tools.FilesFilterWildcard, true)
	checkToggle(canvas, hitSFTPFilterRegexp, state.messages.Tools.FilesFilterRegexp, false)

	state.Click(hitSFTPFilterMatchCase)
	if !folder.filterMatchCase {
		t.Fatal("match case did not turn on")
	}
	canvas = paint()
	checkToggle(canvas, hitSFTPFilterMatchCase, state.messages.Tools.FilesFilterMatchCase, true)
	if _, ok := hitByID(canvas, contextID(hitSFTPFilterError)); ok {
		t.Fatal("valid wildcard showed a regexp error")
	}

	state.Click(hitSFTPFilterRegexp)
	if folder.filterMode != sftpFilterRegexp || folder.filterError == "" {
		t.Fatalf("regexp mode=%d error=%q", folder.filterMode, folder.filterError)
	}
	if len(folder.rows) != 0 {
		t.Fatalf("invalid regexp kept rows %v", sortedFilterNames(folder.rows))
	}
	canvas = paint()
	checkToggle(canvas, hitSFTPFilterRegexp, state.messages.Tools.FilesFilterRegexp, true)
	checkToggle(canvas, hitSFTPFilterWildcard, state.messages.Tools.FilesFilterWildcard, false)
	errorHit, ok := hitByID(canvas, contextID(hitSFTPFilterError))
	if !ok || errorHit.Label != state.sftpFilterErrorText(folder) || errorHit.Label == "" {
		t.Fatalf("regexp error hit = %+v, present=%v, want %q", errorHit, ok, state.sftpFilterErrorText(folder))
	}
	if !folder.filterUI.Invalid || folder.filterUI.Hint != errorHit.Label {
		t.Fatalf("filter field invalid=%v hint=%q", folder.filterUI.Invalid, folder.filterUI.Hint)
	}

	replaceSFTPFilter(t, state, session, false, `^notes\.txt$`)
	checkFilterModeNames(t, folder, "notes.txt")
	if folder.filterError != "" {
		t.Fatalf("fixed regexp kept error %q", folder.filterError)
	}
	if folder.filterUI.Invalid {
		t.Fatal("valid regexp left the field invalid")
	}
}

func TestSFTPWindowFilterModeControls(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	folder := w.folder(true)
	folder.filterOpen = true
	folder.setFilter("*.yml")
	w.applyFolderFilter(0)
	w.invalidate()
	dualWait(t, state, w, view, func() bool { return len(folder.rows) == 0 })
	click := func(id gfx.ID) {
		t.Helper()
		hit := dualHit(t, view, id)
		if err := view.Click(hit.X+hit.Width/2, hit.Y+hit.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	click(sftpWindowFilterWildcard[0])
	dualWait(t, state, w, view, func() bool { return len(folder.rows) == 1 })
	if folder.rows[0].entry.Name != "中文上传.yml" || folder.filterMode != sftpFilterWildcard {
		t.Fatalf("wildcard rows=%v mode=%d", sortedFilterNames(folder.rows), folder.filterMode)
	}
	click(sftpWindowFilterMatchCase[0])
	dualWait(t, state, w, view, func() bool { return folder.filterMatchCase })
	click(sftpWindowFilterRegexp[0])
	dualWait(t, state, w, view, func() bool { return folder.filterMode == sftpFilterRegexp && folder.filterError != "" })
	if len(folder.rows) != 0 {
		t.Fatalf("invalid regexp rows=%v", sortedFilterNames(folder.rows))
	}
	message := state.sftpFilterErrorText(folder)
	found := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == sftpWindowFilterError[0] && hit.Label == message {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("window filter error %q was not painted", message)
	}
	folder.setFilter(`^中文上传\.yml$`)
	w.applyFolderFilter(0)
	w.invalidate()
	dualWait(t, state, w, view, func() bool { return len(folder.rows) == 1 && folder.filterError == "" })
	if folder.rows[0].entry.Name != "中文上传.yml" {
		t.Fatalf("regexp rows=%v", sortedFilterNames(folder.rows))
	}
}
