package term

import (
	"strings"
	"testing"
	"unicode/utf8"
)

const inputMarkA, inputMarkB, inputMarkC = "\x1b]133;A;motty=t\a", "\x1b]133;B;motty=t\a", "\x1b]133;C;motty=t\a"

func promptTerminal(cols int, typed string) *Terminal {
	t := New(cols, 6, 100)
	t.SetPromptToken("t")
	t.Write([]byte(inputMarkA + "$ " + inputMarkB + typed))
	return t
}

func TestInputMoveWithinLine(t *testing.T) {
	term := promptTerminal(40, "echo hello") // cursor at column 12
	for _, tc := range []struct {
		column, want int
	}{{2, -10}, {7, -5}, {12, 0}} {
		got, ok := term.InputMove(Position{Row: 0, Column: tc.column})
		if !ok || got != tc.want {
			t.Errorf("column %d: got %d, %v; want %d", tc.column, got, ok, tc.want)
		}
	}
	// Left of the input start is the prompt, and the shell cannot go there.
	if _, ok := term.InputMove(Position{Row: 0, Column: 1}); ok {
		t.Error("a click on the prompt moved the cursor")
	}
	// Cursor in the middle of the text: clicks right of it move right, and a
	// click past the text means its end.
	term.Write([]byte("\x1b[5D")) // cursor at column 7
	if got, ok := term.InputMove(Position{Row: 0, Column: 10}); !ok || got != 3 {
		t.Errorf("right: got %d, %v; want 3", got, ok)
	}
	if got, ok := term.InputMove(Position{Row: 0, Column: 39}); !ok || got != 5 {
		t.Errorf("past end: got %d, %v; want 5", got, ok)
	}
}

func TestInputMoveCountsWideCharactersOnce(t *testing.T) {
	term := promptTerminal(40, "a你好b") // columns: a=2, 你=3-4, 好=5-6, b=7; cursor at 8
	for _, tc := range []struct {
		column, want int
	}{{7, -1}, {5, -2}, {4, -3}, {3, -3}, {2, -4}} {
		got, ok := term.InputMove(Position{Row: 0, Column: tc.column})
		if !ok || got != tc.want {
			t.Errorf("column %d: got %d, %v; want %d", tc.column, got, ok, tc.want)
		}
	}
}

func TestInputMoveAcrossSoftWrap(t *testing.T) {
	term := promptTerminal(10, "abcdefghijklmno") // "$ " + 15 letters over rows 0-1, cursor at row 1 column 7
	if got, ok := term.InputMove(Position{Row: 0, Column: 4}); !ok || got != -13 {
		t.Errorf("up a row: got %d, %v; want -13", got, ok)
	}
	if got, ok := term.InputMove(Position{Row: 1, Column: 2}); !ok || got != -5 {
		t.Errorf("same row: got %d, %v; want -5", got, ok)
	}
	term.Write([]byte("\x1b[A\x1b[5D")) // cursor at row 0, column 2 (the input start)
	if got, ok := term.InputMove(Position{Row: 1, Column: 3}); !ok || got != 11 {
		t.Errorf("down a row: got %d, %v; want 11", got, ok)
	}
}

func TestInputMoveAcrossPastedNewlinesAndSoftWrap(t *testing.T) {
	screen := promptTerminal(12, "\x1b[?2004h")
	screen.BeginMultilineInput()
	screen.Write([]byte("curl url \\\r\n  -H 'long header'\r\n  -b 你好"))

	for _, tc := range []struct {
		position Position
		want     int
	}{
		{Position{Row: 0, Column: 7}, -32},
		{Position{Row: 0, Column: 11}, -28},
		{Position{Row: 1, Column: 2}, -24},
		{Position{Row: 2, Column: 3}, -11},
		{Position{Row: 3, Column: 6}, -2},
	} {
		if got, ok := screen.InputMove(tc.position); !ok || got != tc.want {
			t.Errorf("click %+v: got %d, %v; want %d, true", tc.position, got, ok, tc.want)
		}
	}

	screen.Write([]byte("\x1b[1;8H")) // The shell moved the cursor back to the URL.
	if got, ok := screen.InputMove(Position{Row: 3, Column: 5}); !ok || got != 30 {
		t.Errorf("move forward across newlines: got %d, %v; want 30, true", got, ok)
	}
	if _, ok := screen.InputMove(Position{Row: 4, Column: 0}); ok {
		t.Error("moved below the editable input")
	}
	screen.Write([]byte("\x1b[?2004l\x1b[?2004h"))
	if _, ok := screen.InputMove(Position{Row: 3, Column: 5}); ok {
		t.Error("reused the old edit buffer after the shell left bracketed paste mode")
	}
}

func TestInputMoveIgnoresRightPromptAcrossPastedNewline(t *testing.T) {
	screen := promptTerminal(24, "\x1b[16CRIGHT\x1b[21D\x1b[?2004h")
	screen.BeginMultilineInput()
	screen.Write([]byte("echo \\\r\n  arg"))
	if got, ok := screen.InputMove(Position{Row: 0, Column: 6}); !ok || got != -8 {
		t.Errorf("move across right prompt row: got %d, %v; want -8, true", got, ok)
	}
	if got, ok := screen.InputMove(Position{Row: 0, Column: 14}); !ok || got != -6 {
		t.Errorf("click past the end of the first row: got %d, %v; want -6, true", got, ok)
	}
}

func TestInputMoveSkipsPaddingBeforeWideCharacterWrap(t *testing.T) {
	screen := promptTerminal(7, "\x1b[?2004h")
	screen.BeginMultilineInput()
	screen.Write([]byte("abcd你z\r\nnext"))
	if got, ok := screen.InputMove(Position{Row: 0, Column: 2}); !ok || got != -11 {
		t.Errorf("move across wide character wrap: got %d, %v; want -11, true", got, ok)
	}
}

func TestInputMoveRefusesWhatItCannotPlace(t *testing.T) {
	click := Position{Row: 0, Column: 4}
	// A continuation prompt (PS2) is not part of the editable input: the shell
	// leaves bracketed paste mode before printing it, in either order.
	term := promptTerminal(40, "\x1b[?2004hecho \\")
	term.Write([]byte("\x1b[?2004l\r\r\n> \x1b[K\x1b[?2004hmore"))
	if _, ok := term.InputMove(click); ok {
		t.Error("moved across a PS2 continuation from a hard line break")
	}
	term = promptTerminal(40, "\x1b[?2004hecho \\")
	term.Write([]byte("\r\n\x1b[?2004l\r\x1b[?2004h> more"))
	if _, ok := term.InputMove(click); ok {
		t.Error("moved across a PS2 continuation echoed before the mode switch")
	}
	// A command is running.
	term = promptTerminal(40, "sleep 9")
	term.Write([]byte(inputMarkC))
	if _, ok := term.InputMove(click); ok {
		t.Error("moved while a command runs")
	}
	// A prompt drawn again is a new one.
	term.Write([]byte(inputMarkA))
	if _, ok := term.InputMove(click); ok {
		t.Error("moved before the next prompt ended")
	}
	// The full-screen program's screen is not the shell's line.
	term = promptTerminal(40, "vim")
	term.Write([]byte("\x1b[?1049h"))
	if _, ok := term.InputMove(click); ok {
		t.Error("moved on the alternate screen")
	}
	// Markers without this shell's token, such as ones a program printed.
	term = New(40, 6, 100)
	term.Write([]byte("\x1b]133;A\a$ \x1b]133;B\ahello"))
	if _, ok := term.InputMove(click); ok {
		t.Error("moved on a prompt nobody vouched for")
	}
	// Reflow moves the line.
	term = promptTerminal(40, "echo hello")
	term.Resize(20, 6)
	if _, ok := term.InputMove(click); ok {
		t.Error("moved after a resize")
	}
}

func TestInputEmptyTracksPromptInputIndependentlyOfScrollback(t *testing.T) {
	// Empty token-bound prompt.
	term := promptTerminal(40, "")
	if !term.InputEmpty() {
		t.Fatal("empty token-bound prompt reported InputEmpty=false")
	}

	// Scrolling up into scrollback must not hide the live empty prompt.
	term.Write([]byte("\r\n"))
	for i := 0; i < 15; i++ {
		term.Write([]byte("history line\r\n"))
	}
	term.Write([]byte(inputMarkA + "❯ " + inputMarkB))
	if !term.Scroll(10) || term.ViewOffset() == 0 {
		t.Fatal("failed to scroll into scrollback")
	}
	if !term.InputEmpty() {
		t.Fatal("empty prompt while viewing scrollback reported InputEmpty=false")
	}

	// Typed text moves cursor past InputStart.
	term.Write([]byte("rm -rf"))
	if term.InputEmpty() {
		t.Fatal("partially typed line reported InputEmpty=true")
	}

	// Moving cursor back to InputStart while text remains must still be false.
	term.Write([]byte("\x1b[6D"))
	if term.InputEmpty() {
		t.Fatal("cursor at InputStart with remaining text reported InputEmpty=true")
	}

	// Erasing the text back to empty restores InputEmpty.
	term.Write([]byte("\x1b[K"))
	if !term.InputEmpty() {
		t.Fatal("erased prompt line reported InputEmpty=false")
	}

	// Running command (133;C) and alternate screen clear InputEmpty.
	term.Write([]byte(inputMarkC))
	if term.InputEmpty() {
		t.Fatal("running command reported InputEmpty=true")
	}
	term = promptTerminal(40, "")
	term.Write([]byte("\x1b[?1049h"))
	if term.InputEmpty() {
		t.Fatal("alt screen reported InputEmpty=true")
	}

	// Untokenized markers are never trusted.
	untrusted := New(40, 6, 100)
	untrusted.Write([]byte("\x1b]133;A\a$ \x1b]133;B\a"))
	if untrusted.InputEmpty() {
		t.Fatal("untokenized prompt reported InputEmpty=true")
	}
}

func TestLiveCursorRowIgnoresScrollbackOffset(t *testing.T) {
	term := New(40, 6, 100)
	for i := 0; i < 15; i++ {
		term.Write([]byte("output line\r\n"))
	}
	term.Write([]byte("root@box:/etc# "))
	if !term.Scroll(10) || term.ViewOffset() == 0 {
		t.Fatal("failed to scroll into scrollback")
	}
	before, full, ok := term.LiveCursorRow()
	if !ok || before != "root@box:/etc# " || full != "root@box:/etc#" {
		t.Fatalf("LiveCursorRow = %q, %q, %v; want root@box:/etc# ", before, full, ok)
	}
	// Cursor moved left over text distinguishes before from full.
	term.Write([]byte("ls\x1b[2D"))
	before, full, ok = term.LiveCursorRow()
	if !ok || before != "root@box:/etc# " || full != "root@box:/etc# ls" {
		t.Fatalf("LiveCursorRow after left move = %q, %q, %v", before, full, ok)
	}
	// Column zero returns ok=false.
	term.Write([]byte("\r\n"))
	if _, _, ok := term.LiveCursorRow(); ok {
		t.Fatal("column zero reported ok=true")
	}
}

func TestClearScreenPreservesMultiLineAndCtrlLPromptInputEmpty(t *testing.T) {
	// Multi-line prompt: OSC 133;A begins on the line above OSC 133;B.
	// ClearScreen keeps only the cursor's row at row 0 and must keep the
	// prompt active so InputEmpty and InputMove continue to work (#2371).
	term := New(40, 6, 100)
	term.SetPromptToken("t")
	term.Write([]byte("previous output\r\n" + inputMarkA + "┌──(user@host)-[~/proj]\r\n└─$ " + inputMarkB))
	if !term.AtPrompt() || !term.InputEmpty() {
		t.Fatalf("before ClearScreen: AtPrompt=%v InputEmpty=%v", term.AtPrompt(), term.InputEmpty())
	}
	if !term.ClearScreen() {
		t.Fatal("ClearScreen returned false on main screen")
	}
	if !term.AtPrompt() || !term.InputEmpty() {
		t.Fatalf("after ClearScreen on multi-line prompt: AtPrompt=%v InputEmpty=%v", term.AtPrompt(), term.InputEmpty())
	}
	term.Write([]byte("ls -la"))
	if got, ok := term.InputMove(Position{Row: 0, Column: 4}); !ok || got != -6 {
		t.Fatalf("InputMove after ClearScreen = %d, %v; want -6, true", got, ok)
	}

	// Ctrl+L redraw (\x1b[H\x1b[2J + PS1 + 133;B without 133;A) pushes the
	// original promptLine into scrollback; a subsequent ClearScreen must still
	// preserve AtPrompt and InputEmpty (#2371).
	term = promptTerminal(40, "")
	term.Write([]byte("\x1b[H\x1b[2J$ " + inputMarkB))
	if !term.AtPrompt() || !term.InputEmpty() {
		t.Fatalf("after CSI 2J + 133;B: AtPrompt=%v InputEmpty=%v", term.AtPrompt(), term.InputEmpty())
	}
	if !term.ClearScreen() {
		t.Fatal("ClearScreen after CSI 2J returned false")
	}
	if !term.AtPrompt() || !term.InputEmpty() {
		t.Fatalf("after CSI 2J + ClearScreen: AtPrompt=%v InputEmpty=%v", term.AtPrompt(), term.InputEmpty())
	}

	// Token-bound 133;B without a preceding 133;A after 133;C re-anchors
	// promptActive on the current row.
	term.Write([]byte(inputMarkC + "out\r\n$ " + inputMarkB))
	if !term.AtPrompt() || !term.InputEmpty() {
		t.Fatalf("after standalone token-bound 133;B: AtPrompt=%v InputEmpty=%v", term.AtPrompt(), term.InputEmpty())
	}
}

func TestInputSawTextAndLiveCursorStampDistinguishEditsFromMetadata(t *testing.T) {
	term := promptTerminal(40, "")
	term.ResetInputSawText()
	id0, ver0 := term.LiveCursorStamp()

	// Window-title OSC and bare 133;B must neither report input text nor mutate
	// the live cursor row stamp (#2556).
	term.Write([]byte("\x1b]0;root@XTJQASSOAP01:~\a" + inputMarkB))
	if term.TakeInputSawText() {
		t.Fatal("metadata/133;B falsely reported TakeInputSawText=true")
	}
	if id1, ver1 := term.LiveCursorStamp(); id1 != id0 || ver1 != ver0 {
		t.Fatalf("metadata changed LiveCursorStamp: (%d,%d) -> (%d,%d)", id0, ver0, id1, ver1)
	}

	// Rewriting the prompt prefix before inputStart (SIGWINCH redraw) must not
	// report text written into the input region.
	term.Write([]byte("\r$ \x1b[K" + inputMarkB))
	if term.TakeInputSawText() {
		t.Fatal("prompt prefix redraw before inputStart reported TakeInputSawText=true")
	}

	// Coalesced type + erase in a single Write must latch TakeInputSawText=true
	// while ending at InputEmpty=true (#2556).
	term.Write([]byte("ls\b\b\x1b[K"))
	if !term.InputEmpty() {
		t.Fatal("expected InputEmpty=true after coalesced erase")
	}
	if !term.TakeInputSawText() {
		t.Fatal("coalesced type+erase in one Write did not latch TakeInputSawText")
	}
	if term.TakeInputSawText() {
		t.Fatal("TakeInputSawText did not reset after being taken")
	}
}

// zshEcho renders an edit buffer the way zsh's line editor repaints it after a
// bracketed paste: rows end in CR CR LF, an empty row writes no character, and
// a leading indent is crossed with cursor-right instead of written spaces, so
// the cells it skips stay unwritten.
func zshEcho(lines []string) string {
	var out string
	for i, l := range lines {
		if i > 0 {
			out += "\r\r\n"
		}
		indent := 0
		for indent < len(l) && l[indent] == ' ' {
			indent++
		}
		for range indent {
			out += "\x1b[C"
		}
		if l[indent:] != "" {
			out += l[indent:] + "\x1b[K"
		} else {
			out += "\x1b[K"
		}
	}
	return out
}

// bufferOffset is the index into the joined edit buffer of the character a
// click on (row, column) lands on, clamped to the end of that buffer line. The
// prompt occupies the first row's leading columns.
func bufferOffset(lines []string, prompt, row, column int) (offset int, ok bool) {
	if row < 0 || row >= len(lines) {
		return 0, false
	}
	if row == 0 {
		if column < prompt {
			return 0, false
		}
		column -= prompt
	}
	for _, l := range lines[:row] {
		offset += len(l) + 1
	}
	return offset + min(column, len(lines[row])), true
}

func TestInputMoveMatchesTheEditBufferOfAZshPaste(t *testing.T) {
	const prompt = 2
	for _, lines := range [][]string{
		{"a", "  b", "ccc"},
		{"a", "", "ccc"},
		{"echo \\", "  -n \\", "    hi"},
	} {
		for cursorAt := range []int{0, 1, 2} {
			// The shell leaves its cursor at the end of one of the rows.
			screen := promptTerminal(60, "\x1b[?2004h")
			screen.BeginMultilineInput()
			screen.Write([]byte(zshEcho(lines)))
			row := len(lines) - 1 - cursorAt
			if row < 0 {
				continue
			}
			end := len(lines[row])
			if row == 0 {
				end += prompt
			}
			screen.Write([]byte("\x1b[" + itoa(row+1) + ";" + itoa(end+1) + "H"))
			cursor, _ := bufferOffset(lines, prompt, row, end)
			for r := 0; r < len(lines)+1; r++ {
				for c := 0; c < 12; c++ {
					want, inside := bufferOffset(lines, prompt, r, c)
					got, ok := screen.InputMove(Position{Row: r, Column: c})
					if !inside {
						if ok {
							t.Errorf("%q cursor row %d: click (%d,%d) outside the buffer moved %d", lines, row, r, c, got)
						}
						continue
					}
					if !ok || got != want-cursor {
						t.Errorf("%q cursor row %d: click (%d,%d) = %d, %v; want %d", lines, row, r, c, got, ok, want-cursor)
					}
				}
			}
		}
	}
}

func TestInputMoveMatchesTheEditBufferOfARecalledHistoryEntry(t *testing.T) {
	const prompt = 2
	lines := []string{
		"curl 'https://example.com/api/v1/test' \\",
		"  -H 'Content-Type: application/json' \\",
		"  -b 'sessionid=xxxxxx; path=/'",
	}
	// The line editor repaints a recalled entry across rows without another
	// bracketed paste: zsh joins rows with CR CR LF, bash with CR LF CR.
	for _, tc := range []struct {
		name string
		echo string
	}{
		{"zsh", zshEcho(lines)},
		{"bash", strings.Join(lines, "\r\n\r")},
	} {
		screen := promptTerminal(60, "\x1b[?2004h")
		screen.Write([]byte(tc.echo))
		cursor, _ := bufferOffset(lines, prompt, len(lines)-1, len(lines[len(lines)-1]))
		for r := 0; r < len(lines)+1; r++ {
			for c := 0; c < 30; c++ {
				want, inside := bufferOffset(lines, prompt, r, c)
				got, ok := screen.InputMove(Position{Row: r, Column: c})
				if !inside {
					if ok {
						t.Errorf("%s: click (%d,%d) outside the buffer moved %d", tc.name, r, c, got)
					}
					continue
				}
				if !ok || got != want-cursor {
					t.Errorf("%s: click (%d,%d) = %d, %v; want %d", tc.name, r, c, got, ok, want-cursor)
				}
			}
		}
		// Editing from a row above the last still reaches the rows below it.
		screen.Write([]byte("\x1b[1;" + itoa(prompt+1) + "H"))
		if got, ok := screen.InputMove(Position{Row: 1, Column: 2}); !ok || got != len(lines[0])+1+2 {
			t.Errorf("%s: click on a later row after moving up = %d, %v; want %d", tc.name, got, ok, len(lines[0])+1+2)
		}
	}
}

func TestInputMoveMatchesTheEditBufferWhenRecallLeavesCursorOnFirstRow(t *testing.T) {
	const prompt = 2
	lines := []string{
		"curl 'https://example.com/api/v1/test' \\",
		"  -H 'Content-Type: application/json' \\",
		"  -b 'sessionid=xxxxxx; path=/'",
	}
	// zsh's up-line-or-beginning-search, the default Up binding in Oh My Zsh,
	// recalls a multiline entry and calls end-of-line on the first row, leaving
	// the cursor there while the rows below still belong to the edit buffer.
	end := prompt + len(lines[0])
	screen := promptTerminal(60, "\x1b[?2004h")
	screen.Write([]byte(zshEcho(lines) + "\x1b[1;" + itoa(end+1) + "H"))
	cursor, _ := bufferOffset(lines, prompt, 0, end)
	check := func(t *testing.T, screen *Terminal, cursor int) {
		t.Helper()
		for r := 0; r < len(lines)+1; r++ {
			for c := 0; c < 30; c++ {
				want, inside := bufferOffset(lines, prompt, r, c)
				got, ok := screen.InputMove(Position{Row: r, Column: c})
				if !inside {
					if ok {
						t.Errorf("click (%d,%d) outside the buffer moved %d", r, c, got)
					}
					continue
				}
				if !ok || got != want-cursor {
					t.Errorf("click (%d,%d) = %d, %v; want %d", r, c, got, ok, want-cursor)
				}
			}
		}
	}
	check(t, screen, cursor)

	// Syntax highlighting repaints the input row first, then the rows below it
	// again, and only then returns the cursor to the first row.
	screen = promptTerminal(60, "\x1b[?2004h")
	screen.Write([]byte(zshEcho(lines) + "\x1b[1;" + itoa(end+1) + "H"))
	screen.Write([]byte("\x1b[1;3H" + lines[0] + "\x1b[2;1H" + lines[1] + "\x1b[3;1H" + lines[2] + "\x1b[1;" + itoa(end+1) + "H"))
	check(t, screen, cursor)
}

func TestInputMoveIgnoresCompletionRowsBelowTheInput(t *testing.T) {
	screen := promptTerminal(40, "\x1b[?2004hecho /tmp/alp")
	// zsh prints the completion list below the input, then brings the cursor
	// back up to the line being edited.
	screen.Write([]byte("\r\r\n\x1b[Jalpha  alpine  alps\x1b[A\x1b[0m\r\x1b[2Cecho /tmp/alp\x1b[K"))
	if _, ok := screen.InputMove(Position{Row: 1, Column: 2}); ok {
		t.Error("moved onto a completion list row below the input")
	}
	// Readline prints the list without erasing below it, then repaints its
	// prompt and input line over the list.
	screen = promptTerminal(40, "\x1b[?2004hecho /tmp/alp")
	screen.Write([]byte("\r\r\nalpha  alpine\r\n\r\x1b[2A\x1b[2Cecho /tmp/alp\x1b[K"))
	if _, ok := screen.InputMove(Position{Row: 1, Column: 2}); ok {
		t.Error("moved onto a readline completion list row below the input")
	}
}

func TestInputMoveRefusesRowsTheShellDeleted(t *testing.T) {
	screen := promptTerminal(60, "\x1b[?2004h")
	screen.BeginMultilineInput()
	screen.Write([]byte(zshEcho([]string{"a", "b", "ccc"})))
	if _, ok := screen.InputMove(Position{Row: 2, Column: 1}); !ok {
		t.Fatal("the last row of the pasted input was not reachable")
	}
	// Delete the last row: the shell erases it and goes back to the end of the
	// row above. Nothing is left to click on there, and a cursor key sent for
	// it would be a key the shell cannot honour.
	screen.Write([]byte("\r\x1b[K\x1b[A\x1b[1C"))
	if _, ok := screen.InputMove(Position{Row: 2, Column: 1}); ok {
		t.Error("a click on the row the shell deleted moved the cursor")
	}
	if got, ok := screen.InputMove(Position{Row: 0, Column: 2}); !ok || got != -3 {
		t.Errorf("click on the first row after the delete = %d, %v; want -3, true", got, ok)
	}
	// Typing a new line brings the row back.
	screen.Write([]byte("\r\r\nz"))
	if got, ok := screen.InputMove(Position{Row: 2, Column: 0}); !ok || got != -1 {
		t.Errorf("click on the re-created row = %d, %v; want -1, true", got, ok)
	}
}

func TestInputSelectionDelete(t *testing.T) {
	for _, tc := range []struct {
		name, text  string
		cols        int
		start, end  Point
		move, count int
		ok          bool
	}{
		{"middle", "abcdef", 20, Point{1, 3}, Point{1, 5}, -2, 3, true},
		{"reversed", "abcdef", 20, Point{1, 5}, Point{1, 3}, -2, 3, true},
		{"wide", "a你好b", 20, Point{1, 3}, Point{1, 6}, -1, 2, true},
		{"wide tail", "a你好b", 20, Point{1, 4}, Point{1, 7}, 0, 0, false},
		{"wrap", "abcdefghijklmno", 10, Point{1, 8}, Point{2, 3}, -3, 6, true},
		{"prompt", "abcdef", 20, Point{1, 1}, Point{1, 5}, 0, 0, false},
		{"padding", "abcdef", 20, Point{1, 3}, Point{1, 10}, 0, 0, false},
		{"single cell", "abcdef", 20, Point{1, 3}, Point{1, 3}, -4, 1, true},
		{"four cells", "abcdef", 20, Point{1, 3}, Point{1, 6}, -1, 4, true},
		{"wide head end", "a你好b", 20, Point{1, 3}, Point{1, 5}, -1, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := promptTerminal(tc.cols, tc.text)
			move, count, ok := screen.InputSelectionDelete(tc.start, tc.end)
			if ok {
				selected := screen.SelectedRange(tc.start, tc.end)
				if got := utf8.RuneCountInString(selected); got != count {
					t.Fatalf("selection %q contains %d characters, deletion removes %d", selected, got, count)
				}
			}
			if move != tc.move || count != tc.count || ok != tc.ok {
				t.Fatalf("got (%d, %d, %v), want (%d, %d, %v)", move, count, ok, tc.move, tc.count, tc.ok)
			}
		})
	}
}

func TestInputSelectionDeleteWithCursorBeforeSelection(t *testing.T) {
	screen := promptTerminal(40, "abcdef")
	screen.Write([]byte("\x1b[5D"))
	move, count, ok := screen.InputSelectionDelete(Point{1, 4}, Point{1, 6})
	if !ok || move != 4 || count != 3 {
		t.Fatalf("got (%d, %d, %v)", move, count, ok)
	}
	screen.Write([]byte(inputMarkC))
	if _, _, ok := screen.InputSelectionDelete(Point{1, 4}, Point{1, 6}); ok {
		t.Fatal("submitted input remained editable")
	}
}

func TestInputSelectionDeleteRejectsWideWrapPadding(t *testing.T) {
	screen := promptTerminal(7, "abcd你z")
	screen.Write([]byte("\x1b[A\x1b[3G"))
	start := Point{Line: 1, Column: 5}
	if move, count, ok := screen.InputSelectionDelete(start, Point{Line: 1, Column: 6}); ok {
		t.Fatalf("selection ending in the wrap's spare cell moved %d and erased %d", move, count)
	}
	if move, count, ok := screen.InputSelectionDelete(start, Point{Line: 2, Column: 0}); !ok || move != 5 || count != 2 {
		t.Fatalf("selection from d through 你 = (%d, %d, %v), want (5, 2, true)", move, count, ok)
	}
}

func TestInputSelectionDeleteCountsLiteralTabOnce(t *testing.T) {
	screen := promptTerminal(40, "a\tbc")
	start, end := Point{1, 3}, Point{1, 9}
	move, count, ok := screen.InputSelectionDelete(start, end)
	if !ok || move != 0 || count != 3 {
		t.Fatalf("selected %q: got (%d, %d, %v), want (0, 3, true)", screen.SelectedRange(start, end), move, count, ok)
	}
	if moves, ok := screen.InputMove(Position{Row: 0, Column: 3}); !ok || moves != -3 {
		t.Fatalf("cursor movement across tab = %d, %v", moves, ok)
	}
	if _, _, ok := screen.InputSelectionDelete(Point{1, 4}, end); ok {
		t.Fatal("partial tab selection was editable")
	}
	if _, _, ok := screen.InputSelectionDelete(start, Point{1, 5}); ok {
		t.Fatal("selection ending inside tab was editable")
	}
}
