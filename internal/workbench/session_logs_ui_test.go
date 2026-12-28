//go:build darwin || windows || linux

package workbench

import (
	"math"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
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
