package term

import (
	"strings"
	"testing"
)

// When the shell's line editor recalls a wrapped command it first erases the
// row (CSI 2K, which clears the soft-wrap mark) and then redraws the line with
// explicit cursor positioning, so the terminal never auto-wraps it again. The
// rows are still one soft-wrapped line, and copying the recalled command must
// join them back into one line instead of splicing a newline at the wrap
// (#2878).
func TestCopyJoinsAWrappedCommandRedrawnByTheLineEditor(t *testing.T) {
	const cols = 20
	prompt := "$ "
	cmd := "echo " + strings.Repeat("a", 15) // 20 chars; over rows of 20 cols after a 2-col prompt

	// The whole command shares one row pair: prompt + 18 command chars fill the
	// first row exactly, the last 2 chars go to the second.
	row0 := prompt + cmd[:cols-len(prompt)]
	row1 := cmd[cols-len(prompt):]

	screen := New(cols, 6, 100)
	screen.SetPromptToken("t")

	// Type the command once; ordinary output auto-wraps it and marks the wrap.
	feed(screen, inputMarkA+prompt+inputMarkB+cmd)
	feed(screen, "\r\noutput\r\n")
	feed(screen, inputMarkA+prompt+inputMarkB) // fresh prompt, cursor at the input start

	// Press the up arrow: the line editor erases the prompt row and redraws the
	// recalled command from column zero, moving to the next row explicitly.
	feed(screen, "\r\x1b[2K"+row0)        // clear + redraw the first row, full to edge
	feed(screen, "\x1b[1B\r\x1b[2K"+row1) // move down, clear, redraw the rest

	top, _ := screen.RetainedFrom()
	from, to := Point{Line: top + 3}, Point{Line: top + 4, Column: 1}
	if got, want := screen.SelectedRange(from, to), prompt+cmd; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
	if strings.Contains(screen.SelectedRange(from, to), "\n") {
		t.Fatalf("copy of the recalled command kept a newline at the wrap")
	}
}

// The direct path must keep working: text that really auto-wraps joins on copy.
func TestCopyJoinsAPlainlyAutowrappedLine(t *testing.T) {
	screen := New(8, 3, 0)
	screen.Write([]byte(strings.Repeat("x", 12)))
	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 3}), strings.Repeat("x", 12); got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A full row above a real newline in the prompt must stay two lines. Only the
// rows of the input region (at or after OSC 133 B) are joined; text above it,
// like a prompt line filled to the width and ended with a newline, is not.
func TestCopyKeepsANewlineAfterAFullPromptRow(t *testing.T) {
	screen := New(6, 3, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+"ABCDEF\r\n"+inputMarkB)
	feed(screen, "\r\x1b[2Kx") // redraw the input row from column zero

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 0}), "ABCDEF\nx"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A real newline inside the line buffer (a multi-line edit or bracketed paste)
// emits a line feed, not an explicit move. Even when the line above fills the
// width, the two rows stay separate lines on copy.
func TestCopyKeepsANewlineInAMultiLineInput(t *testing.T) {
	screen := New(6, 3, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+inputMarkB+"ABCDEF\r\nx")

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 0}), "ABCDEF\nx"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A real newline in a multi-line buffer must survive a redraw. The line editor
// can move the cursor up and back down with explicit moves (not a feed) and
// redraw the second row from column zero; the break belongs to the buffer, so
// the rows stay two lines even though the row above fills the width and the
// move would otherwise read as a soft wrap (#2878).
func TestCopyKeepsANewlineWhenAMultiLineInputIsRedrawn(t *testing.T) {
	screen := New(6, 4, 100)
	screen.SetPromptToken("t")
	// "ABCDEF" fills the first row, the line feed starts the second, "xy" is
	// typed there.
	feed(screen, inputMarkA+inputMarkB+"ABCDEF\r\nxy")
	// Move the cursor up to the first row and back down to the second, clear it
	// and redraw from column zero, as an up/down redraw does.
	feed(screen, "\x1b[1A\x1b[1B\r\x1b[2Kxy")

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 1}), "ABCDEF\nxy"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A line feed ends the row hard and drops any soft-wrap mark a redraw may have
// put on it, so a later prompt under the row is copied as its own line.
func TestLineFeedClearsAWrapMark(t *testing.T) {
	screen := New(6, 3, 100)
	screen.SetPromptToken("t")
	screen.main.lines[0].wrapped = true
	feed(screen, "\n")
	if l := screen.main.lines[0]; l.wrapped || !l.hardEnd {
		t.Fatalf("after a line feed the row is wrapped=%v hardEnd=%v, want false/true", l.wrapped, l.hardEnd)
	}
}

// A double-width character that did not fit leaves the last column empty but
// the row still reaches the edge; a shorter row does not.
func TestFillsToEdgeCountsAWrappedWideCharacter(t *testing.T) {
	if l := (&line{cells: make([]Cell, 4), used: 3}); !l.fillsToEdge(4) {
		t.Fatal("a row written to the second-to-last column was not seen as full")
	}
	if l := (&line{cells: make([]Cell, 4), used: 1}); l.fillsToEdge(4) {
		t.Fatal("a row that stopped early was seen as full")
	}
}
