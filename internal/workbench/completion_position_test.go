package workbench

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
)

// completionRowBounds paints state at size and returns the painted bounds of
// the completion list's first row.
func completionRowBounds(t *testing.T, state *State, size gfx.Size) gfx.Rect {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	hit, ok := hitByID(&canvas, hitCompletionList.At(0))
	if !ok {
		t.Fatal("completion row was not painted")
	}
	return hit.Bounds
}

// echoCompletionLine makes the fake shell echo the line it is typed the way a
// line editor does: typed characters append, backspace erases and Ctrl+U
// clears. It returns the line the prompt currently shows.
func echoCompletionLine(shell *fakeShell) func() string {
	current := ""
	shell.onWrite = func(p []byte) {
		for _, r := range string(p) {
			switch r {
			case 0x15:
				current = ""
			case 0x7f, 0x08:
				if current != "" {
					_, size := utf8.DecodeLastRuneInString(current)
					current = current[:len(current)-size]
				}
			case 0x1b:
				// Keys the test never presses on this echo path.
			default:
				if r >= 0x20 {
					current += string(r)
				}
			}
		}
		shell.say("\r$ " + current)
	}
	return func() string { return current }
}

func completionPositionSession(t *testing.T, size gfx.Size) (*State, *fakeShell, func(time.Duration), func() string) {
	t.Helper()
	state, shell, advance := shellSuggestionSession(t)
	state.Resize(size)
	state.Wake()
	line := echoCompletionLine(shell)
	return state, shell, advance, line
}

// The completion list answers the whole command line, not the word at the
// cursor. Its left edge must stay at the input's first cell and its width must
// stay fixed while typing filters the rows or Tab steps through them (#3501).
func TestCompletionListStaysAnchoredAtTheInputStart(t *testing.T) {
	const (
		short = "echo short"
		long  = "echo " + "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	)
	size := gfx.Size{Width: 900, Height: 700}
	setup := func(t *testing.T) (*State, *fakeShell, func(time.Duration), func() string) {
		t.Helper()
		state, shell, advance, line := completionPositionSession(t, size)
		state.history.tabCycle = true
		state.snippets.list = []snippet{
			{Name: "查询短", Command: short},
			{Name: "查询长", Command: long},
		}
		advance(100 * time.Millisecond)
		typeTerminalText(state, "查询")
		state.Wake()
		if !state.completion.list.active || len(state.completion.list.candidates) < 2 {
			t.Fatalf("list active=%v candidates=%d after typing 查询", state.completion.list.active, len(state.completion.list.candidates))
		}
		return state, shell, advance, line
	}

	t.Run("filtering", func(t *testing.T) {
		state, _, _, line := setup(t)
		before := completionRowBounds(t, state, size)
		typeTerminalText(state, "短")
		state.Wake()
		if !strings.HasPrefix(line(), "查询短") || len(state.completion.list.candidates) != 1 {
			t.Fatalf("line %q, candidates %d after filtering; want only the short quick command", line(), len(state.completion.list.candidates))
		}
		after := completionRowBounds(t, state, size)
		if after.X != before.X || after.Width != before.Width {
			t.Fatalf("list moved or resized while filtering: before %+v, after %+v", before, after)
		}
	})

	t.Run("tab cycle", func(t *testing.T) {
		state, _, _, line := setup(t)
		before := completionRowBounds(t, state, size)
		for step, want := range []string{short, long} {
			key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
			state.Wake()
			if line() != want {
				t.Fatalf("tab step %d echoed %q, want %q", step, line(), want)
			}
			after := completionRowBounds(t, state, size)
			if after.X != before.X || after.Width != before.Width {
				t.Fatalf("tab step %d moved or resized the list: before %+v, after %+v", step, before, after)
			}
		}
	})
}
