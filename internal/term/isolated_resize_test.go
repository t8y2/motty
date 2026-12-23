package term

import (
	"math/rand"
	"strings"
	"testing"
)

// A pseudo console reflows its viewport-sized screen on its own. The visible
// rows must match that layout even when the history above them could fill the
// blank rows a reflow leaves, while the history still reflows for scrolling.
func TestIsolatedScreenReflowKeepsHistoryOutOfTheViewport(t *testing.T) {
	terminal := New(10, 3, 20)
	terminal.SetIsolatedScreenReflow(true)
	feed(terminal, "history-a\r\nhistory-b\r\n0123456789ABCDE\r\n$ ")
	if terminal.Scrollback() != 2 {
		t.Fatalf("scrollback = %d, want 2", terminal.Scrollback())
	}
	terminal.Resize(20, 3)
	checkInvariants(t, terminal)
	expectText(t, terminal, "0123456789ABCDE\n$")
	expectCursor(t, terminal, 2, 1)
	if got := terminal.Scrollback(); got != 2 {
		t.Fatalf("scrollback = %d after widening, want the two history rows", got)
	}
	if got := string(terminal.AppendRetainedText(nil)); got != "history-a\nhistory-b\n0123456789ABCDE\n$" {
		t.Fatalf("retained text = %q", got)
	}

	terminal.Resize(10, 3)
	checkInvariants(t, terminal)
	expectText(t, terminal, "0123456789\nABCDE\n$")
	expectCursor(t, terminal, 2, 2)
}

// Growing the rows with an isolated screen adds space below the prompt, like
// a pseudo console's larger viewport; it does not pull scrollback down over
// content the program has already laid out.
func TestIsolatedScreenReflowGrowsFromTheTop(t *testing.T) {
	terminal := New(10, 3, 20)
	terminal.SetIsolatedScreenReflow(true)
	feed(terminal, "one\r\ntwo\r\nthree\r\n$ ")
	terminal.Resize(10, 5)
	checkInvariants(t, terminal)
	expectText(t, terminal, "two\nthree\n$")
	expectCursor(t, terminal, 2, 2)
	if got := terminal.Scrollback(); got != 1 {
		t.Fatalf("scrollback = %d after growing, want 1", got)
	}
	terminal.Resize(10, 3)
	checkInvariants(t, terminal)
	expectText(t, terminal, "two\nthree\n$")
	expectCursor(t, terminal, 2, 2)
}

// Isolating the screen does not stop the scrollback from reflowing at the new
// width; only the boundary between the two is kept separate.
func TestIsolatedScreenReflowStillRewrapsHistory(t *testing.T) {
	terminal := New(10, 2, 20)
	terminal.SetIsolatedScreenReflow(true)
	feed(terminal, "abcdefghijKLMNO\r\ns2\r\n$ ")
	if got := terminal.Scrollback(); got != 2 {
		t.Fatalf("scrollback = %d, want 2", got)
	}
	terminal.Resize(20, 2)
	checkInvariants(t, terminal)
	if got := terminal.Scrollback(); got != 1 {
		t.Fatalf("scrollback = %d after widening, want the joined history row", got)
	}
	expectText(t, terminal, "s2\n$")
	if got := string(terminal.AppendRetainedText(nil)); got != "abcdefghijKLMNO\ns2\n$" {
		t.Fatalf("retained text = %q", got)
	}
}

// The shell's prompt is a position in the screen the pseudo console reflows
// too, so tracking it must stay on the same character after the screen moves
// rows.
func TestIsolatedScreenReflowMovesPrompt(t *testing.T) {
	terminal := New(10, 6, 100)
	terminal.SetIsolatedScreenReflow(true)
	terminal.SetPromptToken("t")
	feed(terminal, "0123456789abcdefghij\r\n\x1b]133;A;motty=t\x07\x1b[2C$ \x1b]133;B;motty=t\x07abc")
	terminal.Resize(25, 6)
	checkInvariants(t, terminal)
	if row := terminal.promptRow(); row != 1 {
		t.Fatalf("prompt row = %d, want 1\n%s", row, terminal.Text())
	}
	if terminal.promptStart != 2 {
		t.Fatalf("prompt start column = %d, want 2", terminal.promptStart)
	}
	expectText(t, terminal, "0123456789"+"abcdefghij\n  $ abc")
	expectCursor(t, terminal, 7, 1)
}

// Isolated reflow must keep the buffer's geometry and metadata consistent
// through arbitrary width and height changes, including under the alternate
// screen.
func TestIsolatedScreenReflowKeepsInvariants(t *testing.T) {
	random := rand.New(rand.NewSource(2))
	pieces := []string{"word ", "世界", "e\u0301", "\x1b[44mblue\x1b[m", "\x1b]8;;https://x.test\x07link\x1b]8;;\x07", "\r\n", "0123456789", "\x1b[?1049h", "\x1b[?1049l"}
	for round := 0; round < 100; round++ {
		terminal := New(12, 4, 1000)
		terminal.SetIsolatedScreenReflow(true)
		var input strings.Builder
		for range 40 {
			input.WriteString(pieces[random.Intn(len(pieces))])
		}
		feed(terminal, input.String())
		for range 6 {
			terminal.Resize(2+random.Intn(30), 1+random.Intn(8))
			checkInvariants(t, terminal)
		}
		terminal.Resize(1000, 4)
		checkInvariants(t, terminal)
	}
}
