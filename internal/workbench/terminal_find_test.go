package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func openFindForTest(t testing.TB, state *State) (*Session, *terminalFind) {
	t.Helper()
	result := state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "f"})
	if !result.Handled || !result.Repaint || result.Focus != hitTerminalFindField || !result.FocusVisible {
		t.Fatalf("find shortcut result = %+v", result)
	}
	session := &state.sessions[0]
	if !session.term.find.open {
		t.Fatal("find shortcut did not open the bar")
	}
	return session, &session.term.find
}

func typeTerminalFind(t testing.TB, state *State, value string) {
	t.Helper()
	input := state.TerminalFindInput(app.TextInputContext{ID: hitTerminalFindField})
	if input == nil || input.OnEvent == nil {
		t.Fatal("find field has no native text input")
	}
	if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: value}); err != nil {
		t.Fatalf("typing find query: %v", err)
	}
}

// settleSessionBackground waits for the work a new session starts off the UI
// thread: the built-in completion catalog decodes and the session log writes
// its records. AllocsPerRun counts the allocations of every goroutine, and both
// allocate thousands of times, so a paint measured while they still run counts
// theirs; on a slow runner they outlast the few frames such a test paints first.
func settleSessionBackground(t *testing.T, state *State) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for state.completion.catalogLoading {
		if time.Now().After(deadline) {
			t.Fatal("the completion catalog did not load")
		}
		time.Sleep(time.Millisecond)
		state.Wake()
	}
	if state.sessionLogs.queue != nil {
		settleSessionLogs(t, state)
	}
	state.Wake()
}
