package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// Bash lists completion matches on new rows and repaints the prompt with the
// same input line below them. Holding Backspace must still stop at the prompt
// on that redrawn row, not erase it (#4064).
func TestWorkbenchPredictedBackspaceStopsAtPromptAfterCompletionRedrawsOnNewRow(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	const prompt = "user@host:/work$ "
	shell.say(prompt)
	state.Wake()
	for _, ch := range []string{"c", "d", " ", " ", " ", "."} {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: ch})
		advance(80 * time.Millisecond)
		shell.say(ch)
		state.Wake()
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	advance(80 * time.Millisecond)
	shell.say("\r\n./  ../ \r\n" + prompt + "cd   .")
	state.Wake()
	if got := screenText(state, 0); !strings.HasSuffix(got, prompt+"cd   .") {
		t.Fatalf("after completion redraw the screen = %q", got)
	}

	shell.input = nil
	for i := 0; i < 15; i++ {
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace, Repeat: i > 0})
		if i == 0 {
			advance(80 * time.Millisecond)
			shell.say("\b \b")
			state.Wake()
		}
		if i >= 1 {
			if _, texts := paintedTexts(state); !containsSubstring(texts, prompt) {
				t.Fatalf("after %d backspaces the prompt was erased: %q", i+1, texts)
			}
		}
	}
	prediction := &session.term.prediction
	if x, ok := prediction.caretX(state.now()); !ok || x != len(prompt) {
		t.Fatalf("predicted caret after holding Backspace = %d (ok=%v), want the prompt end %d", x, ok, len(prompt))
	}
	cells := prediction.predSlice(prediction.baseCols)
	for i, r := range prompt {
		if cells[i].R != r {
			t.Fatalf("prediction erased prompt cell %d: %q", i, string(cells[i].R))
		}
	}
	if len(shell.input) != 15 {
		t.Fatalf("expected all 15 backspaces to reach the shell, got %d", len(shell.input))
	}
}

// Submitting the line ends its erase boundary: a new prompt with the same
// prompt text must not inherit the previous input's boundary.
func TestWorkbenchEnterEndsPredictionInputBoundary(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	const prompt = "user@host:/work$ "
	shell.say(prompt)
	state.Wake()
	for _, ch := range []string{"l", "s"} {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: ch})
		advance(80 * time.Millisecond)
		shell.say(ch)
		state.Wake()
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	advance(80 * time.Millisecond)
	shell.say("\r\n" + prompt)
	state.Wake()
	if got, known := session.term.prediction.inputStart(session.term.screen); known {
		t.Fatalf("new prompt inherited erase boundary %d", got)
	}
}
