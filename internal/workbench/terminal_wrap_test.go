package workbench

import (
	"strings"
	"testing"
)

func TestUnwrappedPromptAfterHistoryRecall(t *testing.T) {
	for _, cols := range []int{12, 208} {
		term := newTerminal(cols, 6)
		term.setUnwrapped(true)
		write := func(text string) {
			term.write([]byte(text))
			term.layoutUnwrapped(cols, 6, term.screen.Cursor())
		}
		write("$ ")
		write("中文" + strings.Repeat("x", cols-3))
		view := &term.unwrapped
		if view.offset != 4 || view.limit != 4 {
			t.Fatalf("%d columns: did not follow the recalled line, offset %d, limit %d", cols, view.offset, view.limit)
		}
		// Interrupting leaves the long line intact above a fresh prompt.
		write("^C\r\n$ ")
		if view.offset != 0 || view.limit != 5 {
			t.Errorf("%d columns: fresh prompt offset %d, limit %d, want 0, 5", cols, view.offset, view.limit)
		}
		write("echo ok\r\nok\r\n$ ")
		cursor := term.screen.Cursor()
		g := term.caretGeometry(terminalGeometry{}, cursor.Y, 1, 1)
		if cursor.X != 2 || g.left != 0 || view.position(0, 2).Column != 0 {
			t.Errorf("%d columns: prompt or output shifted, cursor %v, left %v, offset %d", cols, cursor, g.left, view.offset)
		}
		// A user can still pan back to the long line while the cursor rests.
		view.offset = 3
		write("\x1b[0m")
		if view.offset != 3 {
			t.Errorf("%d columns: repaint lost manual scrolling", cols)
		}
	}
}
