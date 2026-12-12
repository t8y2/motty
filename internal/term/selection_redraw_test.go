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

// Stepping the cursor down over a soft-wrapped line with a feed leaves the
// screen unchanged; the wrap must survive so a copy still joins it instead of
// splicing a newline (#2878).
func TestLineFeedOverASoftWrapKeepsTheJoin(t *testing.T) {
	screen := New(6, 4, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+inputMarkB+"ABCDEFG") // row0 fills, wraps into row1 "G"
	feed(screen, "\x1b[1A")                        // up to the wrapped row
	feed(screen, "\n")                             // step down with a feed

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 0}), "ABCDEFG"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A feed on the last row of a logical line still ends it hard, so a later prompt
// under the row is copied as its own line.
func TestLineFeedOnALineEndStartsAHardLine(t *testing.T) {
	screen := New(6, 3, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+inputMarkB+"ABCDEF\r\nx")
	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 0}), "ABCDEF\nx"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A real newline the line editor deletes and redraws as a soft wrap must be
// joined on copy: erasing the row drops the old break, so the redraw that fills
// the row to the edge can rejoin the two (#2878).
func TestCopyJoinsALineRedrawnAsASoftWrapAfterTheNewlineWasErased(t *testing.T) {
	screen := New(6, 4, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+inputMarkB+"ABCDEF\r\nG") // real newline after a full row
	// Redraw as one soft-wrapped line with explicit moves: erase each row, then
	// write it; the row above fills the edge and was not ended by a feed.
	feed(screen, "\x1b[1A\r\x1b[2K"+"ABCDEF")
	feed(screen, "\x1b[1B\r\x1b[2K"+"G")

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 0}), "ABCDEFG"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A row whose last column holds text reaches the edge. A double-width character
// with no room for both halves also reaches it, but only when it starts the
// next row with its head. A row that merely stops one cell short does not.
func TestFillsToEdgeCountsAWrappedWideCharacter(t *testing.T) {
	full := &line{cells: make([]Cell, 4)}
	full.cells[3] = Cell{R: 'x'}
	if !full.fillsToEdge(4, &line{cells: make([]Cell, 4)}) {
		t.Fatal("a row whose last column holds text was not seen as full")
	}
	wide := &line{cells: make([]Cell, 4)}
	wide.cells[2] = Cell{R: '中', Attr: WideHead}
	next := &line{cells: make([]Cell, 4)}
	next.cells[0] = Cell{R: '中', Attr: WideHead}
	if !wide.fillsToEdge(4, next) {
		t.Fatal("a wide character that moved to the next row was not seen as reaching the edge")
	}
	oneShort := &line{cells: make([]Cell, 4)}
	oneShort.cells[2] = Cell{R: 'x'} // ends one cell short, no wide char below
	if oneShort.fillsToEdge(4, &line{cells: make([]Cell, 4)}) {
		t.Fatal("a row that stopped one cell short was seen as full")
	}
}

// A long row erased down to a short line must not look full any more, or the
// row the editor redraws under it would be spliced on copy with no newline.
// used stays high after an erase, so fullness must come from the content.
func TestCopyKeepsANewlineWhenARedrawnLineIsShort(t *testing.T) {
	screen := New(6, 4, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+inputMarkB+"ABCDEF\r\nG") // full row, real newline, G below
	// Erase the full row, redraw it as a short line, then erase and redraw the
	// row below: the two rows are separate lines and the newline must stay.
	feed(screen, "\x1b[1A\r\x1b[2K"+"ABCDE") // one cell short of the six-column width
	feed(screen, "\x1b[1B\r\x1b[2K"+"CD")

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 1}), "ABCDE\nCD"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// A line editor that clears with ESC [ K from column zero (not ESC [ 2K) must
// also drop the stale break, so a real newline deleted and redrawn as a soft
// wrap is joined on copy (#2878).
func TestCopyJoinsALineRedrawnAfterAnElKClear(t *testing.T) {
	screen := New(6, 4, 100)
	screen.SetPromptToken("t")
	feed(screen, inputMarkA+inputMarkB+"ABCDEF\r\nG") // real newline after a full row
	// Redraw as one soft-wrapped line, clearing each row with CR + ESC [ K.
	feed(screen, "\x1b[1A\r\x1b[K"+"ABCDEF")
	feed(screen, "\x1b[1B\r\x1b[K"+"G")

	top, _ := screen.RetainedFrom()
	if got, want := screen.SelectedRange(Point{Line: top}, Point{Line: top + 1, Column: 0}), "ABCDEFG"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}
