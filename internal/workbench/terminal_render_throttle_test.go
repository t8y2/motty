package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

func TestTerminalRenderThrottleTimingAndReset(t *testing.T) {
	var rt terminalRenderThrottle
	key := renderThrottleKey{cols: 120, rows: 40, cellWidth: 7.8, cellHeight: 16}

	if _, hold := rt.shouldHold(100*time.Millisecond, key, true); hold {
		t.Fatal("should not hold before any frame is captured")
	}

	rt.beginCapture(100*time.Millisecond, key, 2, term.Cursor{X: 1, Y: 1, Visible: true}, 1, true, false, 940)
	if _, hold := rt.shouldHold(110*time.Millisecond, key, true); hold {
		t.Fatal("should not hold when output is not flooding")
	}

	rt.notePump(true)
	rem, hold := rt.shouldHold(110*time.Millisecond, key, true)
	if !hold {
		t.Fatal("expected hold during active flood within interval")
	}
	wantRem := terminalRenderInterval - 10*time.Millisecond
	if rem != wantRem {
		t.Fatalf("remaining = %v, want %v", rem, wantRem)
	}

	// Past the 30 Hz interval, the next paint refreshes immediately.
	if _, hold := rt.shouldHold(100*time.Millisecond+terminalRenderInterval, key, true); hold {
		t.Fatal("should release hold once render interval elapses")
	}

	// Any key change (resize, focus, theme, font) releases immediately.
	changed := key
	changed.cols = 100
	if _, hold := rt.shouldHold(110*time.Millisecond, changed, true); hold {
		t.Fatal("should release hold when render key changes")
	}

	// Ineligibility (selection, find, alt screen, etc.) releases immediately.
	if _, hold := rt.shouldHold(110*time.Millisecond, key, false); hold {
		t.Fatal("should release hold when not eligible")
	}

	// Once output catches up, flooding clears and the final frame paints immediately.
	rt.notePump(false)
	if _, hold := rt.shouldHold(110*time.Millisecond, key, true); hold {
		t.Fatal("should release hold once output catches up")
	}
}

func TestTerminalRenderThrottleCapturesIndependentCopies(t *testing.T) {
	var rt terminalRenderThrottle
	key := renderThrottleKey{cols: 80, rows: 24}
	rt.beginCapture(0, key, 1, term.Cursor{}, 0, true, false, 640)

	entry := &rowEntry{
		id:    42,
		text:  "hello",
		runs:  []gfx.TextRun{{Column: 0, Bytes: 5, Cells: 5}},
		spans: []bgSpan{{from: 0, to: 5}},
	}
	rt.captureRow(0, entry)

	// Mutating the cached rowEntry must not corrupt the held snapshot.
	entry.runs[0].Cells = 99
	entry.spans[0].to = 99

	if rt.rows[0].id != 42 || rt.rows[0].text != "hello" {
		t.Fatalf("unexpected row snapshot: %+v", rt.rows[0])
	}
	if rt.rows[0].runs[0].Cells != 5 {
		t.Fatalf("runs slice aliased rowEntry: got %d, want 5", rt.rows[0].runs[0].Cells)
	}
	if rt.rows[0].spans[0].to != 5 {
		t.Fatalf("spans slice aliased rowEntry: got %d, want 5", rt.rows[0].spans[0].to)
	}
}
