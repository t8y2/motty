package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPColumnFitTracksFilteredRowsAndFont(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sftpColumns = restoreSFTPColumnPreferences("name,permissions,size,modified")
	view := &sftpView{}
	folder := view.active()
	entries := sftpTestEntries(1001)
	entries[1000].Name = "widest.txt"
	entries[1000].Size = 1023 << 40
	entries[1000].ModTime = time.Date(2026, 8, 28, 11, 22, 0, 0, time.Local)
	entries[1000].Mode = 0o777
	folder.setListingRows(prepareSFTPRows(nil, entries))
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})

	// Model a proportional font where the widest strings come after row 1000.
	var canvas gfx.Canvas
	measured := 0
	canvas.SetMeasurer(func(text string, size, weight float32) float32 {
		switch text {
		case "1023.0 TB":
			measured++
			return 118
		case "2026/08/28 11:22":
			return 165
		case "-rwxrwxrwx":
			return 44
		default:
			return 24
		}
	})
	paint := func() sftpColumnMetrics {
		return state.pendingSFTPColumnMetrics(view, folder, &canvas, 750, 0)
	}
	first := paint()
	if first[sftpColumnSize] < 118 || first[sftpColumnModified] < 165 || first[sftpColumnPermissions] < 44 || first[sftpColumnPermissions] > 54 {
		t.Fatalf("columns did not fit the widest displayed text: %v", first)
	}
	measured = 0
	if second := paint(); second != first || measured != 0 {
		t.Fatalf("repaint changed widths or remeasured file sizes: %v, measurements=%d", second, measured)
	}
	if got := state.sftpColumnFitWidthFor(state.sftpColumns, folder, &canvas, 2); got != first[sftpColumnSize] {
		t.Errorf("double-click fit missed the widest size after row 1000: %v, want %v", got, first[sftpColumnSize])
	}
	if folder.rows[999].columns != nil {
		t.Fatal("fitting eagerly retained all metadata for an off-screen row")
	}

	folder.setFilter("file-")
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})
	filtered := paint()
	if filtered[sftpColumnSize] >= first[sftpColumnSize] || filtered[sftpColumnModified] >= first[sftpColumnModified] {
		t.Fatalf("filtering out widest row did not release its space: %v -> %v", first, filtered)
	}
	// Both fitted columns are at their drag limit. An immovable divider must
	// not turn those temporary widths into permanent manual choices.
	for _, delta := range []float32{0, 20, -20} {
		got := state.applySFTPColumnResizeFor(state.sftpColumns, filtered, 2, filtered[sftpColumnSize]+delta, 750, 0)
		if got != filtered || state.sftpColumnWidthsChosen {
			t.Errorf("blocked drag with delta %v changed automatic widths: %v, manual=%v", delta, got, state.sftpColumnDraggedWidths)
		}
	}
	state.applySFTPColumnFitFor(state.sftpColumns, filtered, 0, filtered[sftpColumnName]-30)
	folder.setFilter("")
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})
	after := paint()
	if after[sftpColumnPermissions] != filtered[sftpColumnPermissions]+30 || after[sftpColumnSize] != first[sftpColumnSize] || after[sftpColumnModified] != first[sftpColumnModified] {
		t.Fatalf("dragging Permissions must preserve automatic sizing of Size and Modified: %v -> %v", filtered, after)
	}
	got := state.applySFTPColumnResizeFor(state.sftpColumns, after, 2, after[sftpColumnSize]+20, 750, 0)
	if got[sftpColumnSize] != after[sftpColumnSize]+20 || got[sftpColumnModified] != after[sftpColumnModified]-20 || paint() != got {
		t.Fatalf("movable divider did not preserve a real drag: %v -> %v", after, got)
	}
}

func TestSFTPColumnFitReusesLargeListingAcrossFilters(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sftpColumns = restoreSFTPColumnPreferences("name,size")
	view := &sftpView{}
	folder := view.active()
	entries := sftpTestEntries(10_000)
	entries[9999].Name, entries[9999].Size = "widest.txt", 1023<<40
	stamp := time.Date(2026, 8, 28, 11, 22, 0, 0, time.Local)
	for i := range entries {
		entries[i].ModTime = stamp
	}
	folder.setListingRows(prepareSFTPRows(nil, entries))
	var canvas gfx.Canvas
	var sizes, dates, permissions int
	canvas.SetMeasurer(func(text string, size, weight float32) float32 {
		switch text {
		case "1023.0 TB":
			sizes++
			return 110
		case "0 B":
			sizes++
		case "2026/08/28 11:22":
			dates++
			return 150
		case "-rw-r--r--", "drwxrwxrwx":
			permissions++
		}
		return 25
	})
	paint := func() sftpColumnMetrics {
		return state.pendingSFTPColumnMetrics(view, folder, &canvas, 750, 0)
	}
	filter := func(query string) sftpColumnMetrics {
		folder.setFilter(query)
		folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})
		return paint()
	}
	first := filter("")
	if first[sftpColumnSize] != 110+sftpColumnNameGap || sizes == 0 {
		t.Fatalf("missed the widest size in the last row: %v", first)
	}
	if dates != 0 || permissions != 0 {
		t.Errorf("measured hidden columns: %d dates and %d permissions", dates, permissions)
	}
	sizes, dates, permissions = 0, 0, 0
	for _, query := range []string{"f", "fi", "file-1", "file-12", "file-"} {
		if got := filter(query); got[sftpColumnSize] >= first[sftpColumnSize] {
			t.Fatalf("filter %q kept the widest row: %v", query, got)
		}
	}
	if got := filter(""); got != first {
		t.Fatalf("clearing filter gave %v, want %v", got, first)
	}
	if sizes != 0 || dates != 0 || permissions != 0 {
		t.Errorf("filter edits remeasured %d sizes, %d dates and %d permissions", sizes, dates, permissions)
	}
	sizes, dates = 0, 0
	state.sftpColumns.setEnabled(sftpColumnModified, true)
	if got := paint(); got[sftpColumnModified] != 150+sftpColumnNameGap || sizes != 0 || dates == 0 {
		t.Fatalf("enabling Modified gave %v after measuring %d sizes and %d dates", got, sizes, dates)
	}
	sizes, dates = 0, 0
	folder.sortRows(sftpWindowSort{column: int(sftpColumnSize), descending: true})
	if got := paint(); got[sftpColumnSize] != first[sftpColumnSize] || sizes != 0 || dates != 0 {
		t.Fatalf("sorting gave %v after measuring %d sizes and %d dates", got, sizes, dates)
	}
	entries[9999].Size = 0
	folder.setListingRows(prepareSFTPRows(folder.allRows, entries))
	if got := filter(""); got[sftpColumnSize] >= first[sftpColumnSize] {
		t.Fatalf("same-length refresh reused the previous listing: %v", got)
	}
	folder.setListingRows(nil)
	folder.rows = nil
	if got := folder.fitColumns(&canvas, state.sftpColumns, sftpModifiedLayout); got[sftpColumnSize] != sftpColumnNameGap {
		t.Fatalf("cleared listing kept the old width: %v", got)
	}
}

func TestSFTPColumnFitSkippedDuringPanelSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := &sftpView{columnFitPending: true}
	folder := view.active()
	folder.setListingRows(prepareSFTPRows(nil, sftpTestEntries(2)))
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})
	folder.deep, folder.search = true, &sftpSearch{query: "file"}
	var canvas gfx.Canvas
	canvas.SetMeasurer(func(text string, size, weight float32) float32 {
		t.Fatalf("measured %q for a name-only search result", text)
		return 0
	})
	state.pendingSFTPColumnMetrics(view, folder, &canvas, 750, 0)
	if view.columnFitPending {
		t.Fatal("search left a double-click pending for the next listing")
	}
}

func TestSFTPColumnFitRefreshesAfterDirectorySize(t *testing.T) {
	state := newTestState(t, testOptions(t))
	posted := make(chan func(), 1)
	state.SetPost(func(fn func()) { posted <- fn })
	view := &sftpView{local: true}
	folder := view.active()
	folder.path = t.TempDir()
	entries := sftpTestEntries(1)
	entries[0].Name, entries[0].Mode = "docs", os.ModeDir|0755
	dir := filepath.Join(folder.path, entries[0].Name)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	folder.setListingRows(prepareSFTPRows(nil, entries))
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})
	var canvas gfx.Canvas
	canvas.SetMeasurer(func(text string, size, weight float32) float32 {
		switch text {
		case state.messages.SFTPWindow.CalculatingSize:
			return 120
		case "4 B":
			return 40
		}
		return 10
	})
	width := func() float32 {
		return folder.fitColumns(&canvas, state.sftpColumns, sftpModifiedLayout)[sftpColumnSize]
	}
	before := width()
	state.calculateSFTPDirectorySize(view)
	defer folder.stopSizeCalculation()
	during := width()
	select {
	case reply := <-posted:
		reply()
	case <-time.After(waitBudget()):
		t.Fatal("directory size did not arrive")
	}
	// A drag keeps the current layout until the queued size is applied.
	view.marquee.armed = true
	view.flushDirectorySizes(folder)
	if got := width(); got != during {
		t.Fatalf("pending size changed the width during a drag: %v, want %v", got, during)
	}
	view.marquee.finish()
	view.flushDirectorySizes(folder)
	if after := width(); before != 10+sftpColumnNameGap || during != 120+sftpColumnNameGap || after != 40+sftpColumnNameGap {
		t.Fatalf("widths before, during and after size calculation: %v, %v, %v", before, during, after)
	}
	folder.setListingRows(nil)
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})
	if empty := width(); empty != sftpColumnNameGap {
		t.Fatalf("empty directory retained the previous listing's width: %v", empty)
	}
}

func TestSFTPColumnDateWhileFilterChanges(t *testing.T) {
	const stamp = "2026/08/28 11:22"
	for layout, want := range map[string]string{
		"": stamp, sftpModifiedLayout: stamp,
		sftpModifiedLayout[5:]: "08/28 11:22", sftpModifiedLayout[5:10]: "08/28",
	} {
		if got := sftpDateText(stamp, layout); got != want {
			t.Errorf("date with layout %q = %q, want %q", layout, got, want)
		}
	}
}

func TestSFTPColumnResizeNameWhenHorizontalScrollActive(t *testing.T) {
	t.Run("overflowing wide pane widens and narrows name without crushing size", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
		area := gfx.Rect{X: 10, Width: 400}
		gap := sftpColumnNameGap
		before := state.sftpColumnMetrics(area.Width, gap)
		if before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, gap) <= area.Width {
			t.Fatalf("precondition failed: before=%+v total=%v area=%v", before, state.sftpColumnTotalWidth(before, gap), area.Width)
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+240, area, gap) {
			t.Fatal("widening name while overflowing was refused")
		}
		widened := state.sftpColumnMetrics(area.Width, gap)
		if widened[sftpColumnName] != 240 {
			t.Fatalf("name after widening = %v, want 240", widened[sftpColumnName])
		}
		if widened[sftpColumnSize] != before[sftpColumnSize] {
			t.Fatalf("size changed while widening name in overflow: got %v, want %v", widened[sftpColumnSize], before[sftpColumnSize])
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+160, area, gap) {
			t.Fatal("narrowing name while overflowing was refused")
		}
		narrowed := state.sftpColumnMetrics(area.Width, gap)
		if narrowed[sftpColumnName] != 160 || narrowed[sftpColumnSize] != before[sftpColumnSize] {
			t.Fatalf("after narrowing = %+v, want name=160 size=%v", narrowed, before[sftpColumnSize])
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+40, area, gap) {
			t.Fatal("clamping name to minimum was refused")
		}
		clamped := state.sftpColumnMetrics(area.Width, gap)
		if clamped[sftpColumnName] != sftpColumnMinName || clamped[sftpColumnSize] != before[sftpColumnSize] {
			t.Fatalf("after clamping = %+v, want name=%v size=%v", clamped, sftpColumnMinName, before[sftpColumnSize])
		}

		if !state.resizeSFTPColumns(0, area.X+gap/2+200, area, gap) {
			t.Fatal("re-widening name after clamping was refused")
		}
		rewidened := state.sftpColumnMetrics(area.Width, gap)
		if rewidened[sftpColumnName] != 200 {
			t.Fatalf("name after re-widening = %v, want 200", rewidened[sftpColumnName])
		}
	})

	t.Run("narrow pane at minimum size still widens name", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		area := gfx.Rect{X: 10, Width: 240}
		before := state.sftpColumnMetrics(area.Width, 0)
		if before[sftpColumnSize] != sftpColumnMinSize || before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, 0) <= area.Width {
			t.Fatalf("precondition failed: before=%+v total=%v", before, state.sftpColumnTotalWidth(before, 0))
		}

		if !state.resizeSFTPColumns(0, area.X+210, area, 0) {
			t.Fatal("widening name in narrow pane was refused")
		}
		after := state.sftpColumnMetrics(area.Width, 0)
		if after[sftpColumnName] != 210 || after[sftpColumnSize] != sftpColumnMinSize {
			t.Fatalf("after narrow widen = %+v, want name=210 size=%v", after, sftpColumnMinSize)
		}

		// Widening the viewport lets Name fill the extra space; narrowing it
		// slightly keeps the chosen Name floor; dragging back below the natural
		// fitting width exits overflow cleanly into the neighbor.
		if wide := state.sftpColumnMetrics(500, 0); wide[sftpColumnName] <= 210 {
			t.Fatalf("widened viewport did not grow name: %+v", wide)
		}
		medium := gfx.Rect{X: 10, Width: 320}
		if stillOverflow := state.sftpColumnMetrics(medium.Width, 0); stillOverflow[sftpColumnName] != 210 {
			t.Fatalf("medium viewport lost chosen name width: %+v", stillOverflow)
		}
		if !state.resizeSFTPColumns(0, medium.X+150, medium, 0) {
			t.Fatal("dragging back below natural fit was refused")
		}
		exited := state.sftpColumnMetrics(medium.Width, 0)
		if exited[sftpColumnName] != 150 || state.sftpColumnTotalWidth(exited, 0) != medium.Width {
			t.Fatalf("exiting overflow = %+v (total=%v), want name=150 total=%v", exited, state.sftpColumnTotalWidth(exited, 0), medium.Width)
		}
	})

	t.Run("reordered column next to name stays intact when overflowing", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.sftpColumns = restoreSFTPColumnPreferences("name,permissions,owner,modified")
		area := gfx.Rect{X: 10, Width: 260}
		before := state.sftpColumnMetrics(area.Width, 0)
		if before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, 0) <= area.Width {
			t.Fatalf("precondition failed: before=%+v", before)
		}
		if !state.resizeSFTPColumns(0, area.X+220, area, 0) {
			t.Fatal("widening name next to permissions was refused")
		}
		after := state.sftpColumnMetrics(area.Width, 0)
		if after[sftpColumnName] != 220 || after[sftpColumnPermissions] != before[sftpColumnPermissions] {
			t.Fatalf("after reordered widen = %+v, want name=220 permissions=%v", after, before[sftpColumnPermissions])
		}
	})

	t.Run("hiding columns after widening name resets floor to natural width", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
		area := gfx.Rect{X: 0, Width: 300}
		before := state.sftpColumnMetrics(area.Width, 0)
		if before[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(before, 0) <= area.Width {
			t.Fatalf("precondition failed: before=%+v", before)
		}
		if !state.resizeSFTPColumns(0, area.X+500, area, 0) {
			t.Fatal("widening name to 500 was refused")
		}
		if widened := state.sftpColumnMetrics(area.Width, 0); widened[sftpColumnName] != 500 {
			t.Fatalf("name after widening = %v, want 500", widened[sftpColumnName])
		}

		// Hide optional columns via settings toggles until only name,size remain.
		for _, key := range []sftpColumnKey{sftpColumnModified, sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
			state.clickSFTPColumnSettings(hitSFTPColumnSettingsToggles.At(int(key)))
		}
		withSize := state.sftpColumnMetrics(area.Width, 0)
		wantName := area.Width - withSize[sftpColumnSize]
		if withSize[sftpColumnName] != wantName || state.sftpColumnTotalWidth(withSize, 0) != area.Width {
			t.Fatalf("after hiding to name,size = %+v (total=%v), want name=%v total=%v",
				withSize, state.sftpColumnTotalWidth(withSize, 0), wantName, area.Width)
		}

		// Hide Size too, leaving only Name.
		state.clickSFTPColumnSettings(hitSFTPColumnSettingsToggles.At(int(sftpColumnSize)))
		onlyName := state.sftpColumnMetrics(area.Width, 0)
		if onlyName[sftpColumnName] != area.Width || state.sftpColumnTotalWidth(onlyName, 0) != area.Width {
			t.Fatalf("after hiding to name only = %+v (total=%v), want name=%v total=%v",
				onlyName, state.sftpColumnTotalWidth(onlyName, 0), area.Width, area.Width)
		}
	})
}
