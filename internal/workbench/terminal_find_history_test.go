package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestTerminalFindHistoryRecordsTheSearchedQuery checks that pressing Enter
// files the query under the history button straight away: the list is there to
// recall earlier searches while the bar is still open, without closing it first.
func TestTerminalFindHistoryRecordsTheSearchedQuery(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.Resize(gfx.Size{Width: 420, Height: 260})
	shell.say("alpha\r\nbeta\r\nalpha beta\r\n")
	state.Wake()

	_, find := openFindForTest(t, state)
	if len(state.terminalFindHistory) != 0 {
		t.Fatalf("history before searching = %q", state.terminalFindHistory)
	}

	for _, query := range []string{"alpha", "beta", "alpha"} {
		find.setQuery(query)
		state.Key(gfx.KeyEvent{Target: hitTerminalFindField, Key: gfx.KeyEnter})
	}
	if len(state.terminalFindHistory) != 2 ||
		state.terminalFindHistory[0] != "alpha" ||
		state.terminalFindHistory[1] != "beta" {
		t.Fatalf("history = %q, want [alpha beta]", state.terminalFindHistory)
	}

	// Jumping to the next match with the arrow button counts as a search too.
	find.setQuery("beta")
	state.Click(hitTerminalFindNext)
	if len(state.terminalFindHistory) != 2 || state.terminalFindHistory[0] != "beta" {
		t.Fatalf("history after the next button = %q, want beta first", state.terminalFindHistory)
	}

	// A query typed but not searched is kept when the bar closes, as before.
	find.setQuery("gamma")
	state.Key(gfx.KeyEvent{Target: hitTerminalFindField, Key: gfx.KeyEscape})
	if len(state.terminalFindHistory) != 3 || state.terminalFindHistory[0] != "gamma" {
		t.Fatalf("history after closing on a typed query = %q, want gamma first", state.terminalFindHistory)
	}
}
