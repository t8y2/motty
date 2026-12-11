package workbench

import (
	"testing"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/term"
)

func assertValidUTF8Runs(t *testing.T, text string, runs []gfx.TextRun) {
	t.Helper()
	offset := 0
	for i, run := range runs {
		end := offset + int(run.Bytes)
		if run.Bytes < 0 || run.Cells < 0 || end < offset || end > len(text) {
			t.Fatalf("run %d (%+v): invalid byte range [%d:%d] for %q (len=%d)",
				i, run, offset, end, text, len(text))
		}
		piece := text[offset:end]
		offset = end
		if !utf8.ValidString(piece) {
			t.Fatalf("run %d (%+v): text run splits a UTF-8 sequence: piece=%x in %q",
				i, run, piece, text)
		}
	}
	if offset != len(text) {
		t.Fatalf("runs consumed %d of %d bytes in %q", offset, len(text), text)
	}
}

func TestTerminalFindRunsDoesNotSplitWideUTF8Glyphs(t *testing.T) {
	screen := term.New(40, 4, 0)
	_, _ = screen.Write([]byte("中文ab"))
	var cache rowCache
	entry := cache.row(screen.Row(0), 40, -1, cellSpan{}, &darkPalette, false)
	ink := darkPalette.terminal

	for _, test := range []struct {
		name          string
		from, to      int
		wantFirstInk  bool
		wantSecondInk bool
	}{
		{name: "match starts inside first wide glyph", from: 1, to: 2, wantFirstInk: true, wantSecondInk: false},
		{name: "match ends inside first wide glyph", from: 0, to: 1, wantFirstInk: true, wantSecondInk: false},
		{name: "match spans tail of first and head of second wide glyph", from: 1, to: 3, wantFirstInk: true, wantSecondInk: true},
		{name: "match covers trailing ASCII after wide glyphs", from: 4, to: 5, wantFirstInk: false, wantSecondInk: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			find := &terminalFind{
				matches: []term.SearchMatch{{
					Start: term.BufferPosition{Line: 0, Column: test.from},
					End:   term.BufferPosition{Line: 0, Column: test.to},
				}},
			}
			runs, _ := terminalFindRuns(nil, entry, find, 0, 40, 0, ink)
			assertValidUTF8Runs(t, entry.text, runs)
			if len(runs) < 2 {
				t.Fatalf("runs = %+v, want at least 2", runs)
			}
			if runs[0].Bytes != 3 || runs[0].Cells != 2 {
				t.Fatalf("first wide run = %+v, want Bytes=3 Cells=2", runs[0])
			}
			if (runs[0].Color == ink) != test.wantFirstInk {
				t.Fatalf("first wide run colored=%t, want %t", runs[0].Color == ink, test.wantFirstInk)
			}
			if runs[1].Bytes != 3 || runs[1].Cells != 2 {
				t.Fatalf("second wide run = %+v, want Bytes=3 Cells=2", runs[1])
			}
			if (runs[1].Color == ink) != test.wantSecondInk {
				t.Fatalf("second wide run colored=%t, want %t", runs[1].Color == ink, test.wantSecondInk)
			}
		})
	}
}

func TestTerminalFindRunsKeepsClampedRightEdgeWideGlyphIntact(t *testing.T) {
	entry := &rowEntry{
		text: "a中",
		runs: []gfx.TextRun{
			{Column: 0, Bytes: 1, Cells: 1, Color: darkPalette.termFG},
			{Column: 1, Bytes: 3, Cells: 2, Color: darkPalette.termFG},
		},
	}
	find := &terminalFind{
		matches: []term.SearchMatch{{
			Start: term.BufferPosition{Line: 0, Column: 1},
			End:   term.BufferPosition{Line: 0, Column: 2},
		}},
	}
	runs, _ := terminalFindRuns(nil, entry, find, 0, 2, 0, darkPalette.terminal)
	assertValidUTF8Runs(t, entry.text, runs)
	if len(runs) != 2 || runs[1].Bytes != 3 || runs[1].Cells != 2 || runs[1].Color != darkPalette.terminal {
		t.Fatalf("runs = %+v, want intact recolored wide run at right edge", runs)
	}
}

func TestRowCacheHiddenWideCellsKeepByteCellAlignment(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
	}{
		{name: "plain hidden wide cell", input: "a\x1b[8m中\x1b[0mb中"},
		{name: "underlined hidden wide cell", input: "a\x1b[4;8m中\x1b[0mb中"},
	} {
		t.Run(test.name, func(t *testing.T) {
			screen := term.New(40, 4, 0)
			_, _ = screen.Write([]byte(test.input))
			var cache rowCache
			entry := cache.row(screen.Row(0), 40, -1, cellSpan{}, &darkPalette, false)
			assertValidUTF8Runs(t, entry.text, entry.runs)

			find := &terminalFind{
				matches: []term.SearchMatch{{
					Start: term.BufferPosition{Line: 0, Column: 3},
					End:   term.BufferPosition{Line: 0, Column: 4},
				}},
			}
			runs, _ := terminalFindRuns(nil, entry, find, 0, 40, 0, darkPalette.terminal)
			assertValidUTF8Runs(t, entry.text, runs)
		})
	}
}

func TestTerminalFindHeadlessRenderWithWideAndHiddenWideUTF8(t *testing.T) {
	state, _, _, shell := liveSession(t)
	view, err := headless.Open(app.Config{
		Title:     "Terminal find UTF-8 render",
		Width:     1400,
		Height:    900,
		Tree:      Tree(),
		Paint:     state.Paint,
		OnResize:  state.Resize,
		OnKey:     state.Key,
		OnPointer: state.Pointer,
	}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatalf("headless.Open: %v", err)
	}
	defer view.Close()

	shell.say("a\x1b[8m中\x1b[0mb中\r\n")
	state.Wake()
	session, find := openFindForTest(t, state)
	typeTerminalFind(t, state, "b")
	if len(find.matches) == 0 {
		t.Fatalf("expected at least one match for %q", "b")
	}
	if err := view.Frame(); err != nil {
		t.Fatalf("view.Frame: %v", err)
	}
	if _, err := view.Image(); err != nil {
		t.Fatalf("render hidden wide cell with find highlight: %v", err)
	}

	// Simulate a stale match landing inside a wide UTF-8 character during the
	// streaming refresh debounce interval.
	shell.say("\x1b[1;1H中文\x1b[K")
	state.Wake()
	find.screenState = session.term.screen.Version()
	find.matches = []term.SearchMatch{{
		Start: term.BufferPosition{Line: 0, Column: 1},
		End:   term.BufferPosition{Line: 0, Column: 2},
	}}
	if err := view.Frame(); err != nil {
		t.Fatalf("view.Frame: %v", err)
	}
	if _, err := view.Image(); err != nil {
		t.Fatalf("render stale match over wide UTF-8 glyph: %v", err)
	}
}
