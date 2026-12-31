//go:build darwin || windows || linux

package workbench

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sessionlog"
)

func seedSessionLogsForUI(t *testing.T, state *State) {
	t.Helper()
	now := state.wallNow()
	if state.sessionLogs.store == nil {
		t.Fatal("the session log store is not open")
	}
	records := []sessionlog.Record{
		{
			ID: "11111111111111111111111111111111", RunID: state.sessionLogs.runID,
			Host: "app-01.example.com", Address: "10.0.0.10", Account: "root", Port: 22,
			Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
			StartedAt: now.Add(-10 * time.Minute), EndedAt: now.Add(-5 * time.Minute),
		},
		{
			ID: "22222222222222222222222222222222", RunID: state.sessionLogs.runID,
			Host: "db-01.example.com", Address: "10.0.0.20", Account: "admin", Port: 22,
			Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusFailed, Reason: sessionlog.ReasonNetworkLost,
			StartedAt: now.Add(-20 * time.Minute), EndedAt: now.Add(-18 * time.Minute),
		},
	}
	for _, record := range records {
		if err := state.sessionLogs.store.Start(record); err != nil {
			t.Fatalf("seed session log %s: %v", record.ID, err)
		}
		if err := state.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
			t.Fatalf("finish session log %s: %v", record.ID, err)
		}
	}
}

func openSessionLogsPageWindow(t *testing.T, size gfx.Size) (*State, func() error) {
	t.Helper()
	now := time.Duration(0)
	_, options := sessionLogTestOptions(t, &now)
	state := newTestState(t, options)
	seedSessionLogsForUI(t, state)
	state.openSessionLogs()
	deadline := time.Now().Add(5 * time.Second)
	for len(state.sessionLogs.view.page) < 2 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(10 * time.Millisecond)
	}
	return state, func() error {
		deadline := time.Now().Add(5 * time.Second)
		for state.sessionLogs.view.loading && time.Now().Before(deadline) {
			state.Wake()
			time.Sleep(10 * time.Millisecond)
		}
		state.Wake()
		return nil
	}
}

func TestSessionLogsReclickSameRowOpensDetailAndDrawerKeepsTableSteady(t *testing.T) {
	state, waitLoaded := openSessionLogsPageWindow(t, gfx.Size{Width: 1253, Height: 727})
	if err := waitLoaded(); err != nil {
		t.Fatal(err)
	}
	if len(state.sessionLogs.view.page) < 2 {
		t.Fatalf("expected 2 loaded session log records, got %d", len(state.sessionLogs.view.page))
	}
	view := gridPageWindow(t, state, gfx.Size{Width: 1253, Height: 727})
	driver := view.Driver()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Rest())

	hit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		h, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok {
			for _, candidate := range view.Snapshot().Hits {
				if candidate.ID.Scope() == hitSessionLogsRowFavorite || candidate.ID.Scope() == state.sessionLogs.view.rowScope {
					t.Logf("hit %s bounds=%v", tree.Text(candidate.ID), candidate.Bounds)
				}
			}
			t.Fatalf("missing control %s (tableWidth=%g items=%d page=%d)", tree.Text(id), state.sessionLogs.view.tableWidth, len(state.sessionLogs.view.items), len(state.sessionLogs.view.page))
		}
		return h
	}
	textX := func(label string) float32 {
		t.Helper()
		for _, text := range view.Snapshot().Texts {
			if text.Value == label {
				return text.Bounds.X
			}
		}
		t.Fatalf("missing text %q", label)
		return 0
	}

	searchBounds := hit(hitSessionLogsSearch).Bounds
	timeBounds := hit(hitSessionLogsTime).Bounds
	if gap := timeBounds.Y - (searchBounds.Y + searchBounds.Height); gap < sessionLogToolbarGap-0.5 {
		t.Fatalf("search-to-filter vertical gap = %g, want >= %g", gap, sessionLogToolbarGap)
	}

	closedTableWidth := state.sessionLogs.view.tableWidth
	closedFavoriteX := hit(hitSessionLogsRowFavorite.At(0)).Bounds.X
	closedWhenX := textX(state.messages.SessionLogs.ColumnWhen)
	rowIndex := -1
	for i, item := range state.sessionLogs.view.items {
		if item.row == 0 {
			rowIndex = i
			break
		}
	}
	if rowIndex < 0 {
		t.Fatal("missing first record row item")
	}
	rowID := state.sessionLogs.view.rowsList.RowID(rowIndex)
	rowBounds := hit(rowID).Bounds
	clickX := rowBounds.X + 40
	clickY := rowBounds.Y + rowBounds.Height/2

	// First click opens the detail drawer without shifting the table.
	must(driver.Click(clickX, clickY))
	must(view.Rest())
	if !state.sessionLogs.view.detailOpen {
		t.Fatal("first click did not open the detail drawer")
	}
	if got := state.sessionLogs.view.tableWidth; got != closedTableWidth {
		t.Fatalf("tableWidth shifted when opening detail drawer: got %g, want %g", got, closedTableWidth)
	}
	if got := textX(state.messages.SessionLogs.ColumnWhen); got != closedWhenX {
		t.Fatalf("Start Time header X shifted when opening detail drawer: got %g, want %g", got, closedWhenX)
	}
	if got := hit(hitSessionLogsRowFavorite.At(0)).Bounds.X; got != closedFavoriteX {
		t.Fatalf("favorite button X shifted when opening detail drawer: got %g, want %g", got, closedFavoriteX)
	}

	// Closing the detail drawer leaves the row selected.
	closeBtn := hit(hitSessionLogsDetailClose).Bounds
	must(driver.Click(closeBtn.X+closeBtn.Width/2, closeBtn.Y+closeBtn.Height/2))
	must(view.Rest())
	if state.sessionLogs.view.detailOpen {
		t.Fatal("close button did not close the detail drawer")
	}
	if state.sessionLogs.view.selected != "11111111111111111111111111111111" {
		t.Fatalf("expected row to remain selected after close, got %q", state.sessionLogs.view.selected)
	}

	// Clicking the same row again must reopen the detail drawer immediately.
	rowBounds = hit(rowID).Bounds
	must(driver.Click(rowBounds.X+40, rowBounds.Y+rowBounds.Height/2))
	must(view.Rest())
	if !state.sessionLogs.view.detailOpen {
		t.Fatal("re-clicking the same selected row did not reopen the detail drawer")
	}

	// Closing and pressing ArrowDown moves selection without auto-opening detail.
	closeBtn = hit(hitSessionLogsDetailClose).Bounds
	must(driver.Click(closeBtn.X+closeBtn.Width/2, closeBtn.Y+closeBtn.Height/2))
	must(view.Rest())
	must(driver.Key(gfx.KeyDown, 0))
	must(view.Rest())
	if state.sessionLogs.view.detailOpen {
		t.Fatal("ArrowDown should move selection without opening the detail drawer")
	}
}

func TestSessionLogsStackedFiltersSpacingAndColumnWidths(t *testing.T) {
	state, waitLoaded := openSessionLogsPageWindow(t, gfx.Size{Width: 760, Height: 727})
	view := gridPageWindow(t, state, gfx.Size{Width: 760, Height: 727})
	if err := waitLoaded(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	hit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		h, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok {
			for _, candidate := range view.Snapshot().Hits {
				if candidate.ID.Scope() == hitSessionLogsRowFavorite || candidate.ID.Scope() == state.sessionLogs.view.rowScope {
					t.Logf("hit %s bounds=%v", tree.Text(candidate.ID), candidate.Bounds)
				}
			}
			t.Fatalf("missing control %s (tableWidth=%g items=%d page=%d)", tree.Text(id), state.sessionLogs.view.tableWidth, len(state.sessionLogs.view.items), len(state.sessionLogs.view.page))
		}
		return h
	}
	searchBounds := hit(hitSessionLogsSearch).Bounds
	timeBounds := hit(hitSessionLogsTime).Bounds
	outcomeBounds := hit(hitSessionLogsOutcome).Bounds
	if gap := timeBounds.Y - (searchBounds.Y + searchBounds.Height); gap < sessionLogToolbarGap-0.5 {
		t.Fatalf("search-to-filter vertical gap = %g, want >= %g", gap, sessionLogToolbarGap)
	}
	if gap := outcomeBounds.Y - (timeBounds.Y + timeBounds.Height); gap < sessionLogToolbarGap-0.5 {
		t.Fatalf("stacked filter vertical gap = %g, want >= %g", gap, sessionLogToolbarGap)
	}

	for _, width := range []float32{700, 1037, 1162, 1600} {
		widths, _, count := state.sessionLogColumns(width)
		if count != 6 {
			t.Fatalf("width %g: got %d columns, want 6", width, count)
		}
		var sum float32
		for i := 0; i < count; i++ {
			sum += widths[i]
		}
		if math.Abs(float64(sum-width)) > 0.5 {
			t.Fatalf("width %g: columns sum to %g", width, sum)
		}
		if widths[1] < 128 {
			t.Fatalf("width %g: start time column too narrow (%g)", width, widths[1])
		}
		if widths[0] > width*0.40 {
			t.Fatalf("width %g: target column too wide (%g, %.1f%%)", width, widths[0], 100*widths[0]/width)
		}
	}
	compact, _, count := state.sessionLogColumns(560)
	if count != 4 {
		t.Fatalf("compact width 560: got %d columns, want 4", count)
	}
	if compact[1] < 120 {
		t.Fatalf("compact width 560: start time column too narrow (%g)", compact[1])
	}
}

func TestSessionLogsPinnedHeaderOpaque(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode appearance
	}{
		{name: "dark", mode: appearanceDark},
		{name: "light", mode: appearanceLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Duration(0)
			_, options := sessionLogTestOptions(t, &now)
			state := newTestState(t, options)
			state.setAppearance(tc.mode)
			if state.sessionLogs.store == nil {
				t.Fatal("the session log store is not open")
			}
			base := state.wallNow().Add(-72 * time.Hour)
			const total = 30
			for i := 0; i < total; i++ {
				id := string(makeRecordID(i))
				record := sessionlog.Record{
					ID: id, RunID: state.sessionLogs.runID,
					Host: "WWWWWWWWWWWWWWWWWWWW", Address: "10.0.0.1", Account: "root", Port: 22,
					Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
					StartedAt: base.Add(-time.Duration(i) * time.Minute),
					EndedAt:   base.Add(-time.Duration(i)*time.Minute + 30*time.Second),
				}
				if err := state.sessionLogs.store.Start(record); err != nil {
					t.Fatalf("seed session log %d: %v", i, err)
				}
				if err := state.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
					t.Fatalf("finish session log %d: %v", i, err)
				}
			}
			state.openSessionLogs()
			deadline := time.Now().Add(5 * time.Second)
			for (len(state.sessionLogs.view.page) < total || state.sessionLogs.view.loading) && time.Now().Before(deadline) {
				state.Wake()
				time.Sleep(10 * time.Millisecond)
			}
			if len(state.sessionLogs.view.page) < total {
				t.Fatalf("expected %d loaded session log records, got %d", total, len(state.sessionLogs.view.page))
			}

			view := gridPageWindow(t, state, gfx.Size{Width: 1253, Height: 727})
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}

			// Keep a scrolled-under record selected so even blank gaps between
			// its cells carry a surface color distinct from pal.workspace.
			state.sessionLogs.view.selected = state.sessionLogs.view.page[3].id
			state.sessionLogs.view.detailOpen = false

			var whenBounds, dateBounds gfx.Rect
			for _, text := range view.Snapshot().Texts {
				if text.Value == state.messages.SessionLogs.ColumnWhen && whenBounds.Width == 0 {
					whenBounds = text.Bounds
				}
				if text.Value == state.messages.SessionLogs.DateEarlier && dateBounds.Width == 0 {
					dateBounds = text.Bounds
				}
			}
			if whenBounds.Width == 0 || dateBounds.Width == 0 {
				t.Fatalf("missing header texts: when=%v date=%v", whenBounds, dateBounds)
			}

			// Scroll down so the DateEarlier header is pinned and row 3 passes
			// directly behind it (showing both its selected fill and cell text).
			rowHeight := state.Theme().Metrics.ControlHeight + 4
			targetOffset := sessionLogGroupHeight + 3*rowHeight + rowHeight/2
			if err := view.Driver().Scroll(gfx.ScrollEvent{
				X:      whenBounds.X + 20,
				Y:      whenBounds.Y + whenBounds.Height + 60,
				DeltaY: targetOffset,
			}); err != nil {
				t.Fatal(err)
			}
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			if state.sessionLogs.view.scrollRows < sessionLogGroupHeight {
				t.Fatalf("list did not scroll enough to pin header: offset=%g", state.sessionLogs.view.scrollRows)
			}

			img, err := view.Image()
			if errors.Is(err, headless.ErrNoRenderer) {
				t.Skip("headless offscreen renderer unavailable on this platform")
			}
			if err != nil {
				t.Fatalf("capture image: %v", err)
			}

			// Sample across the pinned header band to the right of the heading
			// label (spanning the scrolled record's target and Start Time cells).
			want := state.pal.workspace
			wantR := int(math.Round(float64(want.Red * 255)))
			wantG := int(math.Round(float64(want.Green * 255)))
			wantB := int(math.Round(float64(want.Blue * 255)))

			bandTop := int(math.Ceil(float64(whenBounds.Y+whenBounds.Height))) + 2
			bandBottom := int(math.Floor(float64(whenBounds.Y+whenBounds.Height+sessionLogGroupHeight))) - 2
			xStart := int(math.Ceil(float64(dateBounds.X+dateBounds.Width))) + 24
			xEnd := int(math.Floor(float64(whenBounds.X + 80)))
			if xEnd <= xStart || bandBottom <= bandTop {
				t.Fatalf("invalid sample rect: x=[%d,%d] y=[%d,%d] (when=%v date=%v)", xStart, xEnd, bandTop, bandBottom, whenBounds, dateBounds)
			}

			mismatches := 0
			var sampleX, sampleY int
			var sampleR, sampleG, sampleB uint8
			for y := bandTop; y <= bandBottom; y++ {
				for x := xStart; x <= xEnd; x++ {
					c := img.RGBAAt(x, y)
					dr := int(c.R) - wantR
					dg := int(c.G) - wantG
					db := int(c.B) - wantB
					if dr < -2 || dr > 2 || dg < -2 || dg > 2 || db < -2 || db > 2 {
						if mismatches == 0 {
							sampleX, sampleY = x, y
							sampleR, sampleG, sampleB = c.R, c.G, c.B
						}
						mismatches++
					}
				}
			}
			if mismatches > 0 {
				t.Fatalf("pinned header leaked %d non-workspace pixels (first at %d,%d: got rgb(%d,%d,%d), want rgb(%d,%d,%d))",
					mismatches, sampleX, sampleY, sampleR, sampleG, sampleB, wantR, wantG, wantB)
			}
		})
	}
}

func makeRecordID(i int) []byte {
	const hexDigits = "0123456789abcdef"
	buf := make([]byte, 32)
	for j := range buf {
		buf[j] = '0'
	}
	buf[30] = hexDigits[(i>>4)&0xf]
	buf[31] = hexDigits[i&0xf]
	return buf
}

func TestSessionLogsFavoriteButtonClearsScrollbarGutter(t *testing.T) {
	now := time.Duration(0)
	_, options := sessionLogTestOptions(t, &now)
	state := newTestState(t, options)
	if state.sessionLogs.store == nil {
		t.Fatal("the session log store is not open")
	}
	base := state.wallNow().Add(-72 * time.Hour)
	const total = 30
	for i := 0; i < total; i++ {
		record := sessionlog.Record{
			ID: string(makeRecordID(i + 1)), RunID: state.sessionLogs.runID,
			Host: "app.example.com", Address: "10.0.0.1", Account: "root", Port: 22,
			Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
			StartedAt: base.Add(-time.Duration(i) * time.Minute),
			EndedAt:   base.Add(-time.Duration(i)*time.Minute + 30*time.Second),
		}
		if err := state.sessionLogs.store.Start(record); err != nil {
			t.Fatalf("seed session log %d: %v", i, err)
		}
		if err := state.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
			t.Fatalf("finish session log %d: %v", i, err)
		}
	}
	state.openSessionLogs()
	deadline := time.Now().Add(5 * time.Second)
	for (len(state.sessionLogs.view.page) < total || state.sessionLogs.view.loading) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(10 * time.Millisecond)
	}
	if len(state.sessionLogs.view.page) < total {
		t.Fatalf("expected %d loaded session log records, got %d", total, len(state.sessionLogs.view.page))
	}

	view := gridPageWindow(t, state, gfx.Size{Width: 1253, Height: 727})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	rowIndex := -1
	for i, item := range state.sessionLogs.view.items {
		if item.row == 0 {
			rowIndex = i
			break
		}
	}
	if rowIndex < 0 {
		t.Fatal("missing first record row item")
	}
	rowHit, ok := hitByIDSnapshot(view.Snapshot().Hits, state.sessionLogs.view.rowsList.RowID(rowIndex))
	if !ok {
		t.Fatal("missing first row hit")
	}
	fav, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSessionLogsRowFavorite.At(0))
	if !ok {
		t.Fatal("missing first row favorite button")
	}
	const rightInset = float32(18)
	listRight := float32(1253) - rightInset
	if got := listRight - fav.Bounds.Right(); got < catalogBarGutter-0.5 {
		t.Fatalf("favorite button overlaps scrollbar gutter: favRight=%g rowRight=%g listRight=%g clearance=%g want>=%g",
			fav.Bounds.Right(), rowHit.Bounds.Right(), listRight, got, catalogBarGutter)
	}
	if fav.Bounds.Right() > rowHit.Bounds.Right()+0.5 {
		t.Fatalf("favorite button overflows row bounds: favRight=%g rowRight=%g", fav.Bounds.Right(), rowHit.Bounds.Right())
	}
}

func TestSessionLogsFavoriteToggleUpdatesInPlaceWithoutReload(t *testing.T) {
	now := time.Duration(0)
	_, options := sessionLogTestOptions(t, &now)
	state := newTestState(t, options)
	if state.sessionLogs.store == nil {
		t.Fatal("the session log store is not open")
	}
	base := state.wallNow().Add(-time.Hour)
	const total = 55
	for i := 0; i < total; i++ {
		record := sessionlog.Record{
			ID: string(makeRecordID(i + 1)), RunID: state.sessionLogs.runID,
			Host: "app.example.com", Address: "10.0.0.1", Account: "root", Port: 22,
			Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
			StartedAt: base.Add(-time.Duration(i) * time.Minute),
			EndedAt:   base.Add(-time.Duration(i)*time.Minute + 30*time.Second),
		}
		if err := state.sessionLogs.store.Start(record); err != nil {
			t.Fatalf("seed session log %d: %v", i, err)
		}
		if err := state.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
			t.Fatalf("finish session log %d: %v", i, err)
		}
	}
	state.openSessionLogs()
	deadline := time.Now().Add(5 * time.Second)
	for (len(state.sessionLogs.view.page) < sessionLogPageSize || state.sessionLogs.view.loading) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(10 * time.Millisecond)
	}
	view := &state.sessionLogs.view
	if len(view.page) != sessionLogPageSize || !view.more || view.total != total || view.matched != total {
		t.Fatalf("unexpected initial page: len=%d more=%v total=%d matched=%d", len(view.page), view.more, view.total, view.matched)
	}
	wantCountText := fmt.Sprintf(state.messages.SessionLogs.CountSummaryFmt, sessionLogPageSize, total, total)
	if view.countText != wantCountText {
		t.Fatalf("initial countText=%q, want %q", view.countText, wantCountText)
	}

	targetID := view.rows[0].ID
	view.selected = targetID
	view.detailOpen = true
	state.prepareSessionLogDetail()

	// Normal view: toggling favorite updates the row and detail panel in place
	// without marking the page dirty, clearing view.more, or flashing countText.
	state.toggleSessionLogFavoriteID(targetID)
	settleSessionLogs(t, state)
	deadline = time.Now().Add(5 * time.Second)
	for (view.favoritePending != "" || view.reconciling) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if view.favoritePending != "" || view.reconciling {
		t.Fatalf("favorite write did not finish reconciling (pending=%q reconciling=%v)", view.favoritePending, view.reconciling)
	}
	state.Wake()
	if view.dirty {
		t.Fatal("favorite toggle marked view dirty and would reload the whole page")
	}
	if view.loading {
		t.Fatal("favorite toggle started a page reload")
	}
	if !view.more {
		t.Fatal("favorite toggle hid the Load More button")
	}
	if view.countText != wantCountText {
		t.Fatalf("countText flashed/changed to %q, want %q", view.countText, wantCountText)
	}
	if !view.rows[0].Favorite || !view.page[0].favorite {
		t.Fatal("favorite toggle did not update the row state in place")
	}
	favField := ""
	for i := 0; i < view.detail.count; i++ {
		if view.detail.fields[i].label == state.messages.SessionLogs.FieldFavorite {
			favField = view.detail.fields[i].value
			break
		}
	}
	if favField != state.messages.SessionLogs.Yes {
		t.Fatalf("detail Favorite field = %q, want %q", favField, state.messages.SessionLogs.Yes)
	}

	// Favorites-only view: unfavoriting removes a matching row, so dirty must
	// be set to reconcile with the store.
	view.favoriteOnly = true
	state.sessionLogWriteSettled(sessionlog.Operation{Kind: sessionlog.OpSetFavorite, ID: targetID, Favorite: false}, nil)
	if !view.dirty {
		t.Fatal("unfavoriting under favoriteOnly filter must mark view dirty")
	}
	view.favoriteOnly = false
	view.dirty = false

	// In-flight query: settling a favorite write must mark view dirty so the
	// older query snapshot cannot overwrite the updated favorite state.
	view.loading = true
	state.sessionLogWriteSettled(sessionlog.Operation{Kind: sessionlog.OpSetFavorite, ID: targetID, Favorite: false}, nil)
	if !view.dirty {
		t.Fatal("favorite write settling during an in-flight query must mark view dirty")
	}
	view.loading = false
	view.dirty = false

	// Off-page settlement: navigating away before the async write ack arrives
	// must still mark the originating window dirty so returning refreshes it.
	state.setActiveSection(sectionHosts)
	state.sessionLogWriteSettled(sessionlog.Operation{Kind: sessionlog.OpSetFavorite, ID: targetID, Favorite: false}, nil)
	if !view.dirty {
		t.Fatal("favorite write settling off-page must mark originating view dirty")
	}
}

func TestSessionLogsUnfavoritingExpiredRecordPrunesInPlaceKeepingLoadedPages(t *testing.T) {
	now := time.Duration(0)
	_, options := sessionLogTestOptions(t, &now)
	state := newTestState(t, options)
	if state.sessionLogs.store == nil {
		t.Fatal("the session log store is not open")
	}
	base := state.wallNow()
	const recentCount = 54
	for i := 0; i < recentCount; i++ {
		record := sessionlog.Record{
			ID: string(makeRecordID(i + 1)), RunID: state.sessionLogs.runID,
			Host: "app.example.com", Address: "10.0.0.1", Account: "root", Port: 22,
			Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
			StartedAt: base.Add(-time.Duration(i+1) * time.Minute),
			EndedAt:   base.Add(-time.Duration(i+1)*time.Minute + 30*time.Second),
		}
		if err := state.sessionLogs.store.Start(record); err != nil {
			t.Fatalf("seed session log %d: %v", i, err)
		}
		if err := state.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
			t.Fatalf("finish session log %d: %v", i, err)
		}
	}
	// Seed a 100-day-old favorited record (exempt from retention while favorited).
	expiredID := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	expired := sessionlog.Record{
		ID: expiredID, RunID: state.sessionLogs.runID,
		Host: "old.example.com", Address: "10.0.0.99", Account: "root", Port: 22,
		Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
		Favorite:  true,
		StartedAt: base.Add(-100 * 24 * time.Hour),
		EndedAt:   base.Add(-100*24*time.Hour + time.Minute),
	}
	if err := state.sessionLogs.store.Start(expired); err != nil {
		t.Fatalf("seed expired favorite: %v", err)
	}
	if err := state.sessionLogs.store.Finish(expired.ID, expired.Status, expired.EndedAt, expired.Reason); err != nil {
		t.Fatalf("finish expired favorite: %v", err)
	}

	const totalBefore = recentCount + 1
	state.openSessionLogs()
	deadline := time.Now().Add(5 * time.Second)
	for (len(state.sessionLogs.view.page) < sessionLogPageSize || state.sessionLogs.view.loading) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	state.loadMoreSessionLogs()
	deadline = time.Now().Add(5 * time.Second)
	for (len(state.sessionLogs.view.page) < totalBefore || state.sessionLogs.view.loadingMore) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	view := &state.sessionLogs.view
	if len(view.rows) != totalBefore || view.total != totalBefore || view.matched != totalBefore {
		t.Fatalf("unexpected pre-unfavorite state: len=%d total=%d matched=%d", len(view.rows), view.total, view.matched)
	}

	// Select the expired row and unfavorite it.
	view.selected = expiredID
	view.detailOpen = true
	state.prepareSessionLogDetail()
	state.toggleSessionLogFavoriteID(expiredID)
	settleSessionLogs(t, state)
	deadline = time.Now().Add(5 * time.Second)
	for (view.favoritePending != "" || view.reconciling) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if view.favoritePending != "" || view.reconciling {
		t.Fatalf("unfavorite did not finish reconciling (pending=%q reconciling=%v)", view.favoritePending, view.reconciling)
	}
	if view.dirty || view.loading {
		t.Fatalf("unfavorite should reconcile in place without reload (dirty=%v loading=%v)", view.dirty, view.loading)
	}
	// Record must be pruned immediately from SQLite and reconciled from view & counts
	// without dropping the remaining 54 loaded rows across both pages.
	page, err := state.sessionLogs.store.List(sessionlog.Query{})
	if err != nil {
		t.Fatalf("list store: %v", err)
	}
	if page.Total != recentCount {
		t.Fatalf("store total after unfavoriting 100d record = %d, want %d", page.Total, recentCount)
	}
	if len(view.rows) != recentCount || view.total != recentCount || view.matched != recentCount {
		t.Fatalf("view after pruning expired row: len=%d total=%d matched=%d, want %d", len(view.rows), view.total, view.matched, recentCount)
	}
	if view.detailOpen || view.selected != "" {
		t.Fatalf("pruned selected row should close detail (open=%v selected=%q)", view.detailOpen, view.selected)
	}
}

func TestSessionLogsFavoriteOutOfOrderAckAcrossTwoWindows(t *testing.T) {
	now := time.Duration(0)
	_, optionsA := sessionLogTestOptions(t, &now)
	group := NewGroup()
	optionsA.Group = group
	optionsB := optionsA
	stateA := newTestState(t, optionsA)
	stateB := newTestState(t, optionsB)

	recordID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	base := stateA.wallNow().Add(-10 * time.Minute)
	record := sessionlog.Record{
		ID: recordID, RunID: stateA.sessionLogs.runID,
		Host: "shared.example.com", Address: "10.0.0.5", Account: "root", Port: 22,
		Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
		StartedAt: base, EndedAt: base.Add(time.Minute),
	}
	if err := stateA.sessionLogs.store.Start(record); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	if err := stateA.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
		t.Fatalf("finish record: %v", err)
	}

	waitLoaded := func(s *State) {
		t.Helper()
		s.openSessionLogs()
		deadline := time.Now().Add(5 * time.Second)
		for (len(s.sessionLogs.view.rows) < 1 || s.sessionLogs.view.loading) && time.Now().Before(deadline) {
			s.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		if len(s.sessionLogs.view.rows) != 1 {
			t.Fatalf("expected 1 loaded row, got %d", len(s.sessionLogs.view.rows))
		}
	}
	waitReconciled := func(s *State) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for s.sessionLogs.view.reconciling && time.Now().Before(deadline) {
			s.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		if s.sessionLogs.view.reconciling {
			t.Fatal("reconcile did not finish")
		}
		s.Wake()
	}

	waitLoaded(stateA)
	waitLoaded(stateB)

	// Step 1: Window A commits favorite=true, but its ack delivery is delayed.
	if err := stateA.sessionLogs.store.SetFavorite(recordID, true); err != nil {
		t.Fatalf("window A SetFavorite(true): %v", err)
	}

	// Step 2: Window B commits favorite=false after A and its ack settles first.
	stateB.sessionLogs.view.favoritePending = recordID
	stateB.setSessionLogFavorite(recordID, false)
	settleSessionLogs(t, stateB)
	deadline := time.Now().Add(5 * time.Second)
	for (stateB.sessionLogs.view.favoritePending != "" || stateB.sessionLogs.view.reconciling) && time.Now().Before(deadline) {
		stateB.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	waitReconciled(stateA)
	if stateA.sessionLogs.view.rows[0].Favorite || stateB.sessionLogs.view.rows[0].Favorite {
		t.Fatalf("after B unfavorite: A=%v B=%v, want both false",
			stateA.sessionLogs.view.rows[0].Favorite, stateB.sessionLogs.view.rows[0].Favorite)
	}

	// Step 3: Now deliver Window A's stale favorite=true acknowledgement.
	stateA.sessionLogWriteSettled(sessionlog.Operation{Kind: sessionlog.OpSetFavorite, ID: recordID, Favorite: true}, nil)
	waitReconciled(stateA)
	waitReconciled(stateB)

	// SQLite has favorite=false; neither window may flip back to true.
	page, err := stateA.sessionLogs.store.List(sessionlog.Query{})
	if err != nil {
		t.Fatalf("list store: %v", err)
	}
	if len(page.Records) != 1 || page.Records[0].Favorite {
		t.Fatalf("store favorite = %+v, want false", page.Records)
	}
	if stateA.sessionLogs.view.rows[0].Favorite || stateB.sessionLogs.view.rows[0].Favorite {
		t.Fatalf("stale ack flipped favorite back to true: A=%v B=%v, want both false",
			stateA.sessionLogs.view.rows[0].Favorite, stateB.sessionLogs.view.rows[0].Favorite)
	}
}

func TestSessionLogsLoadMoreDuringReconcileReconcilesEarlierRows(t *testing.T) {
	now := time.Duration(0)
	_, options := sessionLogTestOptions(t, &now)
	state := newTestState(t, options)
	const total = 55
	seedSessionLogPages(t, state, total)
	state.openSessionLogs()
	deadline := time.Now().Add(5 * time.Second)
	for (len(state.sessionLogs.view.rows) < sessionLogPageSize || state.sessionLogs.view.loading) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	view := &state.sessionLogs.view
	if len(view.rows) != sessionLogPageSize || !view.more {
		t.Fatalf("unexpected initial page: len=%d more=%v", len(view.rows), view.more)
	}
	targetID := view.rows[0].ID
	if err := state.sessionLogs.store.SetFavorite(targetID, true); err != nil {
		t.Fatalf("SetFavorite(true): %v", err)
	}
	// Start a reconcile, then immediately click Load More before it lands.
	state.reconcileSessionLogRows()
	if !view.reconciling {
		t.Fatal("expected reconcile to be in flight")
	}
	state.loadMoreSessionLogs()
	if !view.reconcilePending {
		t.Fatal("expected reconcilePending to be preserved across Load More")
	}
	deadline = time.Now().Add(5 * time.Second)
	for (view.loadingMore || view.reconciling || view.reconcilePending) && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if view.loadingMore || view.reconciling || view.reconcilePending {
		t.Fatalf("load more/reconcile did not finish: loadingMore=%v reconciling=%v pending=%v",
			view.loadingMore, view.reconciling, view.reconcilePending)
	}
	if len(view.rows) != total {
		t.Fatalf("loaded rows = %d, want %d", len(view.rows), total)
	}
	if !view.rows[0].Favorite || !view.page[0].favorite {
		t.Fatalf("earlier row favorite was not reconciled after Load More: row=%v page=%v",
			view.rows[0].Favorite, view.page[0].favorite)
	}
}

func TestSessionLogsFavoriteSettlesDuringLoadMore(t *testing.T) {
	now := time.Duration(0)
	_, options := sessionLogTestOptions(t, &now)
	options.Group = NewGroup()
	origin := newTestState(t, options)
	peer := newTestState(t, options)
	const total = 55
	seedSessionLogPages(t, origin, total)
	windows := []*State{origin, peer}
	for _, window := range windows {
		window.openSessionLogs()
	}
	for i, window := range windows {
		view := &window.sessionLogs.view
		deadline := time.Now().Add(5 * time.Second)
		for (len(view.rows) < sessionLogPageSize || view.loading) && time.Now().Before(deadline) {
			window.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		if len(view.rows) != sessionLogPageSize || !view.more {
			t.Fatalf("window %d first page: rows=%d more=%v", i, len(view.rows), view.more)
		}
		window.loadMoreSessionLogs()
	}

	// Deliver the committed write while both append results are pending.
	id := origin.sessionLogs.view.rows[0].ID
	if err := origin.sessionLogs.store.SetFavorite(id, true); err != nil {
		t.Fatalf("SetFavorite(true): %v", err)
	}
	origin.sessionLogWriteSettled(sessionlog.Operation{Kind: sessionlog.OpSetFavorite, ID: id, Favorite: true}, nil)

	for i, window := range windows {
		view := &window.sessionLogs.view
		if view.dirty {
			t.Errorf("window %d scheduled a first-page reload during pagination", i)
		}
		deadline := time.Now().Add(5 * time.Second)
		for (view.dirty || view.loading || view.loadingMore || view.reconciling || view.reconcilePending) && time.Now().Before(deadline) {
			window.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		if len(view.rows) != total || len(view.page) != total || view.loading || view.loadingMore || view.reconciling || view.reconcilePending {
			t.Errorf("window %d after favorite acknowledgement: rows=%d rendered=%d, want %d; loading=%v loadingMore=%v reconciling=%v pending=%v",
				i, len(view.rows), len(view.page), total, view.loading, view.loadingMore, view.reconciling, view.reconcilePending)
		}
		if len(view.rows) == 0 || len(view.page) == 0 || !view.rows[0].Favorite || !view.page[0].favorite {
			t.Errorf("window %d did not reconcile the earlier row's favorite", i)
		}
	}
}

func seedSessionLogPages(t *testing.T, state *State, total int) {
	t.Helper()
	base := state.wallNow()
	for i := 0; i < total; i++ {
		record := sessionlog.Record{
			ID: string(makeRecordID(i + 1)), RunID: state.sessionLogs.runID,
			Host: "app.example.com", Address: "10.0.0.1", Account: "root", Port: 22,
			Protocol: sessionlog.ProtocolSSH, Status: sessionlog.StatusEnded, Reason: sessionlog.ReasonUserClosed,
			StartedAt: base.Add(-time.Duration(i+1) * time.Minute),
			EndedAt:   base.Add(-time.Duration(i+1)*time.Minute + 30*time.Second),
		}
		if err := state.sessionLogs.store.Start(record); err != nil {
			t.Fatalf("seed session log %d: %v", i, err)
		}
		if err := state.sessionLogs.store.Finish(record.ID, record.Status, record.EndedAt, record.Reason); err != nil {
			t.Fatalf("finish session log %d: %v", i, err)
		}
	}
}

func TestSessionLogsRestoreSPICEFilter(t *testing.T) {
	var state, restored State
	state.sessionLogs.view.protocolFilter = sessionlog.ProtocolSPICE
	restored.restoreSessionLogsView(state.currentSessionLogsView())
	if got := restored.sessionLogs.view.protocolFilter; got != sessionlog.ProtocolSPICE {
		t.Fatalf("restored protocol = %v, want SPICE", got)
	}
}
