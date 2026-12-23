package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalFindWrapToggleWithLiveOutput(t *testing.T) {
	state, session, _ := selectionState()
	terminal := session.term
	terminal.screen.Write([]byte("hit\r\nhit\r\n"))
	find := &terminal.find
	find.open = true
	find.start = findSessionTop
	find.setQuery("hit")
	find.refresh(terminal, state.messages, false)
	check := func(active, total int) {
		t.Helper()
		if find.active != active || len(find.matches) != total {
			t.Fatalf("active=%d matches=%d, want %d of %d", find.active, len(find.matches), active, total)
		}
	}
	check(0, 2)
	state.clickTerminalFind(hitTerminalFindPrevious)
	check(1, 2)
	state.clickTerminalFind(hitTerminalFindNext)
	check(0, 2)

	state.clickTerminalFind(hitTerminalFindWrap)
	state.terminalFindKey(gfx.KeyEvent{Target: hitTerminalFindField, Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift})
	check(0, 2)
	state.clickTerminalFind(hitTerminalFindNext)
	check(1, 2)
	state.clickTerminalFind(hitTerminalFindNext)
	check(1, 2)

	// Navigate before the next throttled refresh of the find bar.
	terminal.screen.Write([]byte("hit\r\n"))
	state.terminalFindKey(gfx.KeyEvent{Target: hitTerminalFindField, Key: gfx.KeyEnter})
	check(2, 3)
	state.clickTerminalFind(hitTerminalFindWrap)
	state.clickTerminalFind(hitTerminalFindNext)
	check(0, 3)
}
