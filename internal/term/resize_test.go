package term

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

func TestResizeReflowsLongLinesInsteadOfClippingThem(t *testing.T) {
	terminal := New(10, 4, 20)
	feed(terminal, "0123456789ABCDE\r\n$ ")
	terminal.Resize(20, 4)
	expectText(t, terminal, "0123456789ABCDE\n$")
	expectCursor(t, terminal, 2, 1)
	terminal.Resize(5, 4)
	expectText(t, terminal, "01234\n56789\nABCDE\n$")
	expectCursor(t, terminal, 2, 3)
	if !terminal.Row(0).Wrapped || !terminal.Row(1).Wrapped || terminal.Row(2).Wrapped {
		t.Fatal("the rows of one line are not marked as continued")
	}
}

func TestResizeRestoresTheTextAfterNarrowingAndWideningAgain(t *testing.T) {
	terminal := New(16, 4, 20)
	feed(terminal, "0123456789ABCDEF\r\nsecond-row-END\r\nprompt> ")
	firstID := terminal.Row(0).ID
	for _, width := range []int{8, 4, 12, 6, 16} {
		terminal.Resize(width, 4)
		checkInvariants(t, terminal)
	}
	expectText(t, terminal, "0123456789ABCDEF\nsecond-row-END\nprompt>")
	expectCursor(t, terminal, 8, 2)
	if terminal.Row(0).ID != firstID {
		t.Fatal("reflowing changed the identity of the first row of a line")
	}
	if terminal.Scrollback() != 0 || terminal.histBytes != terminal.historyBytes() {
		t.Fatalf("scrollback = %d, history bytes %d, counted %d", terminal.Scrollback(), terminal.histBytes, terminal.historyBytes())
	}
}

func TestResizeKeepsCellMetadataThroughAReflow(t *testing.T) {
	terminal := New(16, 3, 20)
	terminal.SetClockMillis(func() int64 { return 123 })
	feed(terminal, "\x1b[31;44mabc界é\x1b]8;;https://example.test\x07LINK\x1b]8;;\x07")
	before := terminal.Row(0)
	cells := append([]Cell(nil), before.Cells...)
	marks := append([]Mark(nil), before.Marks...)
	terminal.Resize(4, 3) // The wide character no longer fits after "abc".
	checkInvariants(t, terminal)
	if row := terminal.Row(1); row.Cells[0].R != '界' || row.Cells[0].Attr&WideHead == 0 {
		t.Fatalf("the wide character did not move to the next row whole: %+v", row.Cells)
	}
	if row := terminal.Row(1); len(row.Marks) != 1 || row.Marks[0] != (Mark{Col: 2, R: '́'}) {
		t.Fatalf("combining mark = %+v", row.Marks)
	}
	if link, ok, _ := terminal.LinksAt(BufferPosition{Line: 1, Column: 3}); !ok || link.Target != "https://example.test" {
		t.Fatalf("narrow OSC 8 link = %+v, %v", link, ok)
	}
	terminal.Resize(16, 3)
	after := terminal.Row(0)
	if !reflect.DeepEqual(after.Cells, cells) || !reflect.DeepEqual(after.Marks, marks) || after.WrittenMillis != 123 {
		t.Fatalf("rejoined row lost cells, marks or timestamp: %+v", after)
	}
	link, ok, _ := terminal.LinksAt(BufferPosition{Line: 0, Column: 6})
	if !ok || link.Target != "https://example.test" {
		t.Fatalf("rejoined OSC 8 link = %+v, %v", link, ok)
	}
}

func TestResizeRejoinsRowsEditedWhileNarrow(t *testing.T) {
	for _, test := range []struct {
		name, edit, want string
	}{
		// Writing a character at the row's first cell starts a new line instead
		// (see TestResizeDoesNotJoinAProgressLineRewrittenBelowAWrappedRow);
		// erasing, inserting and deleting inside the continuation keep it.
		{"erase", "\r\x1b[2K", "abcd"},
		{"insert", "\r\x1b[@", "abcd EFG"},
		{"delete", "\r\x1b[P", "abcdFGH"},
	} {
		t.Run(test.name, func(t *testing.T) {
			terminal := New(8, 3, 20)
			feed(terminal, "abcdEFGH")
			terminal.Resize(4, 3)
			feed(terminal, test.edit)
			terminal.Resize(8, 3)
			expectText(t, terminal, test.want)
		})
	}
}

// A progress meter such as scp or wget redraws its line in place with a
// carriage return. A resize that splits that line under it leaves the cursor on
// the row the split made the continuation, and the program's next update then
// starts there. The row above must stop continuing into it: keeping the link
// would splice the old line and the new one together at the next reflow,
// repeating and shifting text the program had replaced (#2393).
func TestResizeDoesNotJoinAProgressLineRewrittenBelowAWrappedRow(t *testing.T) {
	terminal := New(12, 4, 100)
	feed(terminal, "0123456789AB") // exactly one row, cursor pending at its edge
	terminal.Resize(8, 4)
	expectText(t, terminal, "01234567\n89AB")
	// The update that was in flight for the old width lands on the row the
	// split left as the continuation, starting at its first cell.
	feed(terminal, "\rNEW")
	if terminal.Row(0).Wrapped {
		t.Fatal("the rewritten continuation row still continues the row above")
	}
	terminal.Resize(20, 4)
	expectText(t, terminal, "01234567\nNEWB")
}

// A progress meter that wraps naturally at the narrowed width (such as after
// opening the Notes sidebar) and then returns with CR must break the live wrap
// links so widening the terminal later does not splice separate updates
// together into one line (#4493).
func TestResizeDoesNotJoinCRProgressLinesAfterLiveWrap(t *testing.T) {
	terminal := New(100, 10, 100)
	line1 := "🔄 检查进度: 1386/28701 | 已发现孤儿文件: 1385 (实时统计) | 正在处理: group1/M00/04/00/CoAMx2kMTNCANabcdefghij"
	line2 := "🔄 检查进度: 1387/28701 | 已发现孤儿文件: 1386 (实时统计) | 正在处理: group1/M00/04/00/CoAMx2kMT0-AYabcdefghij"
	line3 := "🔄 检查进度: 1388/28701 | 已发现孤儿文件: 1387 (实时统计) | 正在处理: group1/M00/04/00/CoAMx2kMTPeAcabcdefghij"
	feed(terminal, "\r"+line1)
	if !terminal.Row(0).Wrapped {
		t.Fatal("expected row 0 to soft-wrap at 100 cols")
	}
	feed(terminal, "\r\x1b[32m"+line2+"\x1b[0m")
	if terminal.Row(0).Wrapped {
		t.Fatal("row 0 stayed wrapped after CR rewrite on continuation row 1")
	}
	feed(terminal, "\r"+line3)
	if terminal.Row(1).Wrapped {
		t.Fatal("row 1 stayed wrapped after CR rewrite on continuation row 2")
	}
	terminal.Resize(148, 10)
	if terminal.Row(0).Wrapped || terminal.Row(1).Wrapped {
		t.Fatalf("resized progress rows stayed joined: row0=%v row1=%v", terminal.Row(0).Wrapped, terminal.Row(1).Wrapped)
	}
	want := "🔄 检查进度: 1386/28701 | 已发现孤儿文件: 1385 (实时统计) | 正在处理: group1/M00/04/00/CoAMx2kMTNCAN\n" +
		"🔄 检查进度: 1387/28701 | 已发现孤儿文件: 1386 (实时统计) | 正在处理: group1/M00/04/00/CoAMx2kMT0-AY\n" +
		"🔄 检查进度: 1388/28701 | 已发现孤儿文件: 1387 (实时统计) | 正在处理: group1/M00/04/00/CoAMx2kMTPeAcabcdefghij"
	expectText(t, terminal, want)
	checkInvariants(t, terminal)
}

func TestCRBreaksCurrentRowLiveWrapOnShortRewrite(t *testing.T) {
	terminal := New(10, 4, 100)
	feed(terminal, "0123456789tail\x1b[A\rshort")
	if terminal.Row(0).Wrapped {
		t.Fatal("row 0 stayed wrapped after CR rewrite from column 0")
	}
	logical0, ok0 := terminal.LogicalAt(1)
	logical1, ok1 := terminal.LogicalAt(2)
	if !ok0 || !ok1 || logical0 == logical1 {
		t.Fatalf("expected distinct logical lines after CR split: %d(%v) vs %d(%v)", logical0, ok0, logical1, ok1)
	}
	terminal.Resize(30, 4)
	expectText(t, terminal, "short56789\ntail")
	checkInvariants(t, terminal)
}

// The rewrite crosses back into a suffix that still spans two rows.
// Moving the cursor between them must not fire an instant trigger again:
// LiveLineText has to report the same logical ID on every fragment.
func TestCRRewriteRejoinsEntireWrappedSuffix(t *testing.T) {
	screen := New(4, 4, 100)
	feed(screen, "ABCDEFGHIJKL\x1b[2A\r12345")
	text, id, ok := screen.LiveLineText(100)
	if !ok || text != "12345FGHIJKL" || id == 0 {
		t.Fatalf("rewritten line = %q, %d, %v", text, id, ok)
	}
	feed(screen, "\x1b[3;1H")
	if got, current, ok := screen.LiveLineText(100); !ok || got != text || current != id {
		t.Fatalf("after cursor move = %q, %d, %v, want %q, %d, true", got, current, ok, text, id)
	}
	if screen.RetainedLogical(0) != id || screen.RetainedLogical(3) == id {
		t.Fatal("logical ID does not follow the soft-wrap boundaries")
	}
	screen.Resize(6, 4)
	if got, current, ok := screen.LiveLineText(100); !ok || got != text || current != id {
		t.Fatalf("after reflow = %q, %d, %v, want %q, %d, true", got, current, ok, text, id)
	}
}

func TestCRRewriteBreaksWrapFromDroppedHistory(t *testing.T) {
	for _, limit := range []int{0, 1} {
		screen := New(4, 1, limit)
		feed(screen, "ABCDE")
		if limit > 0 {
			screen.ClearScrollback()
		}
		before := screen.RetainedLogical(0)
		if n, head, ok := screen.LogicalLineNumberAt(0); !ok || n != 1 || head {
			t.Fatalf("limit %d: expected a continuation before CR, got %d, %v, %v", limit, n, head, ok)
		}
		feed(screen, "\rNEW")
		if n, head, ok := screen.LogicalLineNumberAt(0); !ok || n != 2 || !head {
			t.Fatalf("limit %d: rewritten row = %d, %v, %v, want a new line 2", limit, n, head, ok)
		}
		if current := screen.RetainedLogical(0); current == 0 || current == before {
			t.Fatalf("limit %d: logical ID after CR = %d, previously %d", limit, current, before)
		}
		feed(screen, "\r\nnext")
		if n, head, ok := screen.LogicalLineNumberAt(screen.Scrollback()); !ok || n != 3 || !head {
			t.Fatalf("limit %d: next row = %d, %v, %v, want a new line 3", limit, n, head, ok)
		}
	}
}

func TestCRFollowedByCursorAddressingKeepsLiveWrap(t *testing.T) {
	terminal := New(10, 4, 100)
	feed(terminal, "\x1b[1;1H0123456789a\r\x1b[2;1Hb")
	if !terminal.Row(0).Wrapped {
		t.Fatal("cursor addressing after CR should not break a live soft wrap")
	}
	checkInvariants(t, terminal)
}

func TestCRBreaksIncomingWrapFromHistoryAtRowZero(t *testing.T) {
	terminal := New(10, 1, 100)
	feed(terminal, "0123456789abc")
	if terminal.Scrollback() != 1 || !terminal.histAt(0).wrapped {
		t.Fatalf("expected wrapped history row before CR rewrite, scrollback=%d", terminal.Scrollback())
	}
	feed(terminal, "\rNEW")
	if terminal.histAt(0).wrapped {
		t.Fatal("last history row stayed wrapped into CR-rewritten row 0")
	}
	terminal.Resize(20, 2)
	expectText(t, terminal, "0123456789\nNEW")
	checkInvariants(t, terminal)
}

func TestImageCursorPlacementClearsCRAtStart(t *testing.T) {
	terminal := New(10, 4, 100)
	feed(terminal, "\x1b[1;1H0123456789a\r")
	if !terminal.crAtStart {
		t.Fatal("expected crAtStart after main-screen CR")
	}
	terminal.cursorAfterImage(10, 1, 100, 20)
	if terminal.crAtStart {
		t.Fatal("cursorAfterImage did not clear crAtStart")
	}
	feed(terminal, "\x1b[1;1H0123456789a\r")
	if !terminal.crAtStart {
		t.Fatal("expected crAtStart after main-screen CR")
	}
	terminal.cursorBelowImage(20)
	if terminal.crAtStart {
		t.Fatal("cursorBelowImage did not clear crAtStart")
	}
}

// A resize arriving between CR and the next progress update must keep the
// cursor at column 0 instead of shifting it into the rejoined line (#4508).
func TestResizeBetweenCRAndNextWriteKeepsColumnZero(t *testing.T) {
	terminal := New(8, 4, 100)
	feed(terminal, "progress 1/3\r")
	terminal.Resize(16, 4)
	expectCursor(t, terminal, 0, 0)
	feed(terminal, "progress 2/3")
	expectText(t, terminal, "progress 2/3")
	checkInvariants(t, terminal)
}

func TestRowOnlyResizeBetweenCRAndNextWriteBreaksLiveWrap(t *testing.T) {
	terminal := New(8, 4, 100)
	feed(terminal, "progress 1/3\r")
	terminal.Resize(8, 3)
	expectCursor(t, terminal, 0, 1)
	feed(terminal, "progress 2/3")
	if terminal.Row(0).Wrapped {
		t.Fatal("row 0 stayed wrapped after row-only resize between CR and rewrite")
	}
	terminal.Resize(16, 3)
	expectText(t, terminal, "progress\nprogress 2/3")
	checkInvariants(t, terminal)
}

// A window drag can reflow the same line several times between the CR
// and LF of one newline. LF must follow the last fragment of the output.
func TestResizeDuringSplitCRLF(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		widths     []int
	}{
		{"widen then restore", "progress 1/3", []int{16, 8}},
		{"narrow then restore", "progress 1/3", []int{7, 8}},
		{"narrow", "progress 1/3", []int{5}},
		{"exact fit", "progress 1/3", []int{16, 14, 5, 6}},
		{"pending wrap", "progress", []int{7}},
		{"wide character", "abcdefg界", []int{16, 8, 5}},
		{"padded row", "done    ", []int{5}},
	} {
		for _, isolated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/isolated=%t", tc.name, isolated), func(t *testing.T) {
				terminal := New(8, 4, 100)
				terminal.SetIsolatedScreenReflow(isolated)
				feed(terminal, tc.text+"\r")
				for _, width := range tc.widths {
					terminal.Resize(width, 4)
					if c := terminal.Cursor(); c.X != 0 {
						t.Fatalf("width %d: cursor at column %d after CR", width, c.X)
					}
				}
				feed(terminal, "\nNEXT")
				want := strings.TrimRight(tc.text, " ") + "\nNEXT"
				if got := string(terminal.AppendRetainedText(nil)); got != want {
					t.Fatalf("after split CRLF got %q, want %q", got, want)
				}
				checkInvariants(t, terminal)
			})
		}
	}
}

func TestResizeDuringSplitCRLFWithoutAutowrap(t *testing.T) {
	terminal := New(8, 4, 100)
	feed(terminal, "\x1b[?7lprogress\r")
	terminal.Resize(7, 4)
	feed(terminal, "\nNEXT")
	expectText(t, terminal, "progres\ns\nNEXT")
}

func TestResizeAfterCRWhileWaitingForPromptRedraw(t *testing.T) {
	terminal := New(16, 4, 100)
	feed(terminal, "\x1b]133;A\x07user$ \x1b]133;B\x07")
	terminal.Resize(8, 4)
	feed(terminal, "\r")
	terminal.Resize(16, 4)
	expectCursor(t, terminal, 0, 0)
	feed(terminal, "new$ ")
	expectText(t, terminal, "new$")
}

func TestResizeKeepsCRRewriteOnItsRow(t *testing.T) {
	terminal := New(8, 4, 100)
	feed(terminal, "progress 1/3\r")
	terminal.Resize(16, 4)
	feed(terminal, "\x1b[32m\r")
	terminal.Resize(8, 4)
	expectCursor(t, terminal, 0, 1)
	feed(terminal, "NEW")
	expectText(t, terminal, "progress\nNEW3")
	terminal.Resize(16, 4)
	expectText(t, terminal, "progress\nNEW3")
	checkInvariants(t, terminal)
}

func TestResizeAfterCRRespectsCursorAddressingAndAlternateScreen(t *testing.T) {
	terminal := New(8, 4, 100)
	feed(terminal, "progress 1/3\r")
	terminal.Resize(16, 4)
	feed(terminal, "\x1b[1;3H")
	terminal.Resize(8, 4)
	expectCursor(t, terminal, 2, 0)
	feed(terminal, "\x1b[?1049h\x1b[Hprogress 1/3\r")
	terminal.Resize(16, 4)
	expectCursor(t, terminal, 0, 1)
	feed(terminal, "NEW\x1b[?1049l")
	expectCursor(t, terminal, 2, 0)
	expectText(t, terminal, "progress 1/3")
}

func TestResizeReflowsHistory(t *testing.T) {
	terminal := New(8, 2, 20)
	feed(terminal, "ABCDEFGHijkl\r\nmn\r\nx")
	if terminal.Scrollback() != 2 {
		t.Fatalf("scrollback = %d", terminal.Scrollback())
	}
	terminal.Resize(12, 2)
	expectText(t, terminal, "mn\nx")
	if terminal.Scrollback() != 1 {
		t.Fatalf("scrollback = %d after widening, want the joined line", terminal.Scrollback())
	}
	terminal.Resize(4, 2)
	if got := string(terminal.AppendRetainedText(nil)); got != "ABCDEFGHijkl\nmn\nx" {
		t.Fatalf("retained output = %q", got)
	}
	if terminal.Scrollback() != 3 || terminal.histBytes != terminal.historyBytes() {
		t.Fatalf("scrollback = %d, history bytes %d, counted %d", terminal.Scrollback(), terminal.histBytes, terminal.historyBytes())
	}
	if number := terminal.LineNumber(0); number != 4 {
		t.Fatalf("first screen line number = %d, want 4", number)
	}
}

func TestResizeKeepsTheCursorOnItsCharacter(t *testing.T) {
	terminal := New(20, 3, 20)
	feed(terminal, "hello world\r\x1b[6C")
	terminal.Resize(5, 3)
	expectText(t, terminal, "hello\n worl\nd")
	expectCursor(t, terminal, 1, 1)
	terminal.Resize(20, 3)
	expectText(t, terminal, "hello world")
	expectCursor(t, terminal, 6, 0)
}

func TestResizeKeepsABottomPromptAtTheBottom(t *testing.T) {
	terminal := New(10, 3, 20)
	feed(terminal, "one\r\ntwo\r\n0123456789abcdefghij\r\n$ ")
	expectText(t, terminal, "0123456789\nabcdefghij\n$")
	terminal.Resize(20, 3)
	expectText(t, terminal, "two\n0123456789abcdefghij\n$")
	expectCursor(t, terminal, 2, 2)
	terminal.Resize(10, 3)
	expectText(t, terminal, "0123456789\nabcdefghij\n$")
	expectCursor(t, terminal, 2, 2)
}

func TestResizeKeepsTheTopOfAScreenThatIsNotFull(t *testing.T) {
	terminal := New(10, 5, 20)
	feed(terminal, "history\r\n\x1b[2J\x1b[H0123456789abc\r\n$ ")
	terminal.Resize(20, 5)
	expectText(t, terminal, "0123456789abc\n$")
	expectCursor(t, terminal, 2, 1)
}

// Erase in display keeps the wiped rows in the scrollback, so they are still
// there with the wheel. Growing the window with the cursor anywhere but the
// bottom row adds the rows below the live screen instead of pulling that
// history back in: toggling a side panel must not put a screen a shell cleared
// back on display. The bottom row is the exception, because there a shrink had
// pushed the rows above the cursor into history and growth takes them back.
func TestResizeDoesNotBringClearedRowsBackOntoTheScreen(t *testing.T) {
	terminal := New(20, 4, 100)
	feed(terminal, "one\r\ntwo\r\nthree\r\n$ ")
	feed(terminal, "\x1b[H\x1b[2J$ ")
	if got := terminal.Scrollback(); got != 4 {
		t.Fatalf("scrollback = %d, want the four cleared rows", got)
	}
	terminal.Resize(20, 8)
	expectText(t, terminal, "$")
	expectCursor(t, terminal, 2, 0)
	if !terminal.Scroll(4) {
		t.Fatal("the cleared rows are no longer reachable with the wheel")
	}
	for y, want := range []string{"one", "two", "three", "$"} {
		if got := terminal.RowText(y); got != want {
			t.Errorf("scrollback row %d = %q, want %q", y, got, want)
		}
	}
}

func TestResizeMovesAWideCharacterThatWouldStraddleTheEdge(t *testing.T) {
	terminal := newTerm(6, 2)
	feed(terminal, "ab世")
	terminal.Resize(3, 2)
	checkInvariants(t, terminal)
	expectText(t, terminal, "ab\n世")
	terminal.Resize(1, 2)
	checkInvariants(t, terminal)
	terminal.Resize(6, 2)
	checkInvariants(t, terminal)
}

func TestResizeRetainsBackgroundMainButNotAlternateScreen(t *testing.T) {
	terminal := New(8, 3, 20)
	feed(terminal, "main-END\x1b[?1049h\x1b[Halt-END")
	terminal.Resize(4, 3)
	terminal.Resize(8, 3)
	expectText(t, terminal, "alt-")
	feed(terminal, "\x1b[?1049l")
	expectText(t, terminal, "main-END")
}

func TestResizeReflowsTheMainScreenUnderTheAlternateScreen(t *testing.T) {
	terminal := New(8, 3, 20)
	feed(terminal, "main-END\x1b[?1049h\x1b[Halt")
	terminal.Resize(4, 3)
	feed(terminal, "\x1b[?1049l")
	expectText(t, terminal, "main\n-END")
	checkInvariants(t, terminal)
}

func TestResizeUnderTheAlternateScreenKeepsTheSavedCursorLine(t *testing.T) {
	terminal := New(10, 3, 20)
	feed(terminal, "one\r\n0123456789abc\r\n$ \x1b[?1049h\x1b[Halt")
	terminal.Resize(5, 3)
	feed(terminal, "\x1b[?1049l")
	expectText(t, terminal, "56789\nabc\n$")
	expectCursor(t, terminal, 2, 2)
}

func TestResizeReflowKeepsInvariantsAndText(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	pieces := []string{"word ", "世界", "é", "\x1b[44mblue\x1b[m", "\x1b]8;;https://x.test\x07link\x1b]8;;\x07", "\r\n", "0123456789"}
	for round := 0; round < 200; round++ {
		terminal := New(12, 4, 1000)
		var input strings.Builder
		for range 40 {
			input.WriteString(pieces[random.Intn(len(pieces))])
		}
		feed(terminal, input.String())
		// What a terminal too wide to wrap anything retains, where no space
		// can be mistaken for the end of a wrapped row.
		wide := New(1000, 4, 1000)
		feed(wide, input.String())
		want := string(wide.AppendRetainedText(nil))
		for range 6 {
			// From two columns up, where every character still fits a row.
			terminal.Resize(2+random.Intn(30), 1+random.Intn(8))
			checkInvariants(t, terminal)
		}
		terminal.Resize(1000, 4)
		checkInvariants(t, terminal)
		if got := string(terminal.AppendRetainedText(nil)); got != want {
			t.Fatalf("round %d: input %q\nretained %q\nwant     %q", round, input.String(), got, want)
		}
	}
}

func TestResizeReflowRespectsTheHistoryLimit(t *testing.T) {
	terminal := New(20, 2, 3)
	for index := 0; index < 6; index++ {
		feed(terminal, fmt.Sprintf("line-%d-0123456789\r\n", index))
	}
	terminal.Resize(5, 2)
	checkInvariants(t, terminal)
	if terminal.Scrollback() != 3 {
		t.Fatalf("scrollback = %d, want the limit", terminal.Scrollback())
	}
}

// A program on the alternate screen leaves the main screen's cursor saved on a
// row a shorter window no longer has (vim, less and tmux all do). A width
// change then reflows the main screen, and the saved cursor must be clamped to
// the buffer instead of indexing past it.
func TestResizeKeepsASavedCursorInsideAShrunkenScreen(t *testing.T) {
	terminal := New(10, 40, 20)
	feed(terminal, "0123456789ABCDEF")
	feed(terminal, "\x1b[40;1H")
	feed(terminal, "\x1b[?1049h") // save the cursor on the bottom row, then switch
	terminal.Resize(10, 3)
	terminal.Resize(60, 3)
	checkInvariants(t, terminal)
	if !terminal.onAlt {
		t.Fatal("the resize left the alternate screen")
	}
	feed(terminal, "\x1b[?1049l")
	checkInvariants(t, terminal)
	if terminal.cy > terminal.rows-1 || terminal.cx > terminal.cols-1 {
		t.Fatalf("restored cursor %d,%d is not on a %dx%d screen", terminal.cx, terminal.cy, terminal.cols, terminal.rows)
	}
}

// Shrinking the terminal vertically while a full-screen program (such as vim)
// owns the alternate screen must push top main-screen rows into scrollback
// relative to the saved main-screen cursor instead of discarding the bottom
// rows. Otherwise exiting the alternate screen restores the cursor onto an
// earlier line and the shell's next prompt overwrites it (#2693).
func TestResizeShrinkUnderAlternateScreenPreservesSavedCursorRow(t *testing.T) {
	terminal := New(20, 5, 20)
	feed(terminal, "zero\r\n一二三四五\r\n六七八\r\nvi haha.txt\r\n")
	// Cursor is now on the blank bottom row (row 4, col 0).
	expectCursor(t, terminal, 0, 4)
	feed(terminal, "\x1b[?1049h\x1b[Hvim screen")

	// Shrink height by 2 rows while vim is active.
	terminal.Resize(20, 3)
	checkInvariants(t, terminal)

	// Exit vim and print the next shell prompt without clearing to EOL.
	feed(terminal, "\x1b[?1049l$ ")
	checkInvariants(t, terminal)

	expectText(t, terminal, "六七八\nvi haha.txt\n$")
	expectCursor(t, terminal, 2, 2)
	if terminal.Scrollback() != 2 {
		t.Fatalf("scrollback = %d, want 2", terminal.Scrollback())
	}
}

func TestResizeGrowUnderAlternateScreenRestoresHistoryForSavedCursor(t *testing.T) {
	terminal := New(20, 5, 20)
	feed(terminal, "zero\r\n一二三四五\r\n六七八\r\nvi haha.txt\r\n")
	feed(terminal, "\x1b[?1049h\x1b[Hvim screen")

	// Shrink then grow back to the original height while still in vim.
	terminal.Resize(20, 3)
	terminal.Resize(20, 5)
	checkInvariants(t, terminal)

	feed(terminal, "\x1b[?1049l$ ")
	checkInvariants(t, terminal)

	expectText(t, terminal, "zero\n一二三四五\n六七八\nvi haha.txt\n$")
	expectCursor(t, terminal, 2, 4)
	if terminal.Scrollback() != 0 {
		t.Fatalf("scrollback = %d, want 0", terminal.Scrollback())
	}
}

func TestResizeAdjustsMainSavedCursorWithHistoryShifts(t *testing.T) {
	terminal := New(20, 5, 20)
	feed(terminal, "row0\r\nrow1\r\nrow2\x1b7\r\nrow3\r\nrow4")
	// Saved cursor is on row 2 ("row2"), live cursor is on row 4 ("row4").
	terminal.Resize(20, 3)
	// Rows 0 and 1 scrolled into history, so "row2" is now row 0.
	feed(terminal, "\x1b8")
	expectCursor(t, terminal, 4, 0)
	if got := terminal.RowText(terminal.Cursor().Y); got != "row2" {
		t.Fatalf("restored cursor row = %q, want %q", got, "row2")
	}
}

func TestResizeShrinkGrowRoundTripPreservesSavedCursorAboveActive(t *testing.T) {
	terminal := New(20, 5, 20)
	feed(terminal, "row0\r\nrow1\x1b7\r\nrow2\r\nrow3\r\nrow4")
	// Saved cursor is on row 1 ("row1"), active cursor is lower on row 4 ("row4").
	terminal.Resize(20, 3)
	checkInvariants(t, terminal)
	// Row 1 moved into scrollback; growing back pulls it back to row 1.
	terminal.Resize(20, 5)
	checkInvariants(t, terminal)
	feed(terminal, "\x1b8")
	expectCursor(t, terminal, 4, 1)
	if got := terminal.RowText(terminal.Cursor().Y); got != "row1" {
		t.Fatalf("restored cursor row = %q, want %q", got, "row1")
	}

	// Restoring while the saved row is still in scrollback clamps safely to row 0.
	feed(terminal, "\x1b[5;1H")
	terminal.Resize(20, 3)
	checkInvariants(t, terminal)
	feed(terminal, "\x1b8")
	checkInvariants(t, terminal)
	expectCursor(t, terminal, 4, 0)
}

func TestResizeShrinkGrowRoundTripPreservesSavedCursorBelowActive(t *testing.T) {
	terminal := New(20, 5, 20)
	feed(terminal, "row0\r\nrow1\r\nrow2\r\nrow3\r\nrow4")
	// Save cursor on bottom row 4, then move active cursor up to row 1.
	feed(terminal, "\x1b[5;1H\x1b7\x1b[2;1H")

	terminal.Resize(20, 3)
	checkInvariants(t, terminal)
	terminal.Resize(20, 5)
	checkInvariants(t, terminal)

	// Restoring must return to row 4 instead of landing on row 2 and overwriting it.
	feed(terminal, "\x1b8NEW")
	checkInvariants(t, terminal)
	expectCursor(t, terminal, 3, 4)
	if got := terminal.RowText(2); got != "row2" {
		t.Fatalf("row 2 = %q, want %q", got, "row2")
	}
	if got := terminal.RowText(4); got != "NEW" {
		t.Fatalf("row 4 = %q, want %q", got, "NEW")
	}
}

func TestResizeShrinkScrollGrowPreservesSavedCursorInHistory(t *testing.T) {
	terminal := New(20, 5, 20)
	feed(terminal, "row0\r\nrow1\x1b7\r\nrow2\r\nrow3\r\nrow4")
	// Shrink pushes row0 and row1 into scrollback (saved row1 is at -1).
	terminal.Resize(20, 3)
	checkInvariants(t, terminal)

	// Normal output scrolling pushes row2 into scrollback too (saved row1 is now at -2).
	feed(terminal, "\r\nrow5")
	checkInvariants(t, terminal)

	// Growing back pulls row1 and row2 onto rows 0 and 1; restoring must land on row1.
	terminal.Resize(20, 5)
	checkInvariants(t, terminal)
	feed(terminal, "\x1b8")
	checkInvariants(t, terminal)
	expectCursor(t, terminal, 4, 0)
	if got := terminal.RowText(terminal.Cursor().Y); got != "row1" {
		t.Fatalf("restored cursor row = %q, want %q", got, "row1")
	}
}

func TestResizeUnderAlt47And1047IgnoresUnrelatedOldSavedCursor(t *testing.T) {
	for _, tc := range []struct {
		name       string
		enter      string
		leave      string
		scrollback int
	}{
		{name: "47_with_history", enter: "\x1b[?47h", leave: "\x1b[?47l", scrollback: 2},
		{name: "47_zero_history", enter: "\x1b[?47h", leave: "\x1b[?47l", scrollback: 0},
		{name: "1047_with_history", enter: "\x1b[?1047h", leave: "\x1b[?1047l", scrollback: 2},
		{name: "1047_zero_history", enter: "\x1b[?1047h", leave: "\x1b[?1047l", scrollback: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terminal := New(20, 5, tc.scrollback)
			// Fill history if enabled so any spurious push would evict older output.
			if tc.scrollback > 0 {
				feed(terminal, "hist0\r\nhist1\r\n\r\n\r\n\r\n\r\n")
				if terminal.Scrollback() != tc.scrollback {
					t.Fatalf("initial scrollback = %d, want %d", terminal.Scrollback(), tc.scrollback)
				}
			}
			beforeScrolled := terminal.scrolled
			// Save an unrelated cursor on the bottom row, then clear screen and
			// write two rows at the top leaving the bottom rows empty.
			feed(terminal, "\x1b[5;1H\x1b7")
			feed(terminal, "\x1b[H\x1b[0Jtop0\r\ntop1")
			feed(terminal, tc.enter+"\x1b[Halt")

			terminal.Resize(20, 3)
			checkInvariants(t, terminal)
			if terminal.scrolled != beforeScrolled {
				t.Fatalf("unrelated saved cursor pushed %d rows into history", terminal.scrolled-beforeScrolled)
			}

			feed(terminal, tc.leave)
			checkInvariants(t, terminal)
			expectText(t, terminal, "top0\ntop1")
		})
	}
}

func TestResizeHorizontalUnderAlternateScreenPreservesMainCursorColumn(t *testing.T) {
	t.Run("narrow_then_exit", func(t *testing.T) {
		terminal := New(20, 5, 20)
		feed(terminal, "abcdefghijklmnop\x1b[?1049h\x1b[Halt")

		terminal.Resize(8, 5)
		checkInvariants(t, terminal)

		feed(terminal, "\x1b[?1049lX")
		checkInvariants(t, terminal)

		expectText(t, terminal, "abcdefgh\nijklmnop\nX")
		expectCursor(t, terminal, 1, 2)
	})

	t.Run("midline_cursor_narrow_then_exit", func(t *testing.T) {
		terminal := New(20, 5, 20)
		feed(terminal, "abcdefghijklmnop\x1b[11G\x1b[?1049h\x1b[Halt")

		terminal.Resize(8, 5)
		checkInvariants(t, terminal)

		feed(terminal, "\x1b[?1049l")
		checkInvariants(t, terminal)

		expectText(t, terminal, "abcdefgh\nijklmnop")
		expectCursor(t, terminal, 2, 1)
	})

	t.Run("narrow_then_widen_before_exit", func(t *testing.T) {
		terminal := New(20, 5, 20)
		feed(terminal, "abcdefghijklmnop\x1b[?1049h\x1b[Halt")

		terminal.Resize(8, 5)
		terminal.Resize(20, 5)
		checkInvariants(t, terminal)

		feed(terminal, "\x1b[?1049lX")
		checkInvariants(t, terminal)

		expectText(t, terminal, "abcdefghijklmnopX")
		expectCursor(t, terminal, 17, 0)
	})

	t.Run("narrow_and_shrink_height_then_exit", func(t *testing.T) {
		terminal := New(20, 5, 20)
		feed(terminal, "r0\r\nr1\r\nr2\r\nr3\r\nabcdefghijklmnop\x1b[?1049h\x1b[Halt")

		terminal.Resize(8, 3)
		checkInvariants(t, terminal)

		feed(terminal, "\x1b[?1049l$ ")
		checkInvariants(t, terminal)

		expectText(t, terminal, "abcdefgh\nijklmnop\n$")
		expectCursor(t, terminal, 2, 2)
	})

	t.Run("1048_saved_cursor_under_1047_narrow_then_exit", func(t *testing.T) {
		terminal := New(20, 5, 20)
		feed(terminal, "abcdefghijklmnop\x1b[15G\x1b[?1048h\r\nnext\x1b[?1047h\x1b[Halt")

		terminal.Resize(8, 5)
		checkInvariants(t, terminal)

		feed(terminal, "\x1b[?1047l\x1b[?1048l")
		checkInvariants(t, terminal)

		expectCursor(t, terminal, 6, 1)
	})

	t.Run("pending_wrap_clears_across_width_change", func(t *testing.T) {
		terminal := New(8, 5, 20)
		feed(terminal, "01234567\x1b[?1049h\x1b[Halt")

		terminal.Resize(20, 5)
		checkInvariants(t, terminal)

		feed(terminal, "\x1b[?1049lX")
		checkInvariants(t, terminal)
		if terminal.Row(0).Wrapped {
			t.Fatal("row 0 remained soft-wrapped after widening cleared pending wrap")
		}
		expectText(t, terminal, "0123456X")
	})
}

// The same clamp for a DECSC saved cursor on the main screen.
func TestResizeClampsASavedCursorTheShrunkScreenDoesNotHave(t *testing.T) {
	terminal := New(20, 40, 20)
	feed(terminal, "\x1b[40;1H\x1b7")
	terminal.Resize(20, 3)
	terminal.Resize(60, 3)
	feed(terminal, "\x1b8")
	checkInvariants(t, terminal)
	if terminal.cy > terminal.rows-1 || terminal.cx > terminal.cols-1 {
		t.Fatalf("restored cursor %d,%d is not on a %dx%d screen", terminal.cx, terminal.cy, terminal.cols, terminal.rows)
	}
}

// A program that fills the rest of a row writes spaces to the edge: top pads
// its column header in reverse video and each process row in the default
// colors, then erases to the end of the line. That padding is the row's width,
// not text, so narrowing the terminal rewraps only the text: no row of blanks
// is added under each process row and no reverse-video stub under the header,
// while the header stays filled to the edge of the rows it is shown on (#1824).
func TestResizeDoesNotRewrapTheBlanksAProgramFilledARowWith(t *testing.T) {
	const tail = "\x1b(B\x1b[m\x1b[39;49m\x1b[K\r\n"
	pad := func(text string) string { return text + strings.Repeat(" ", 30-len(text)) }
	input := "\x1b[7m" + pad("  PID USER     COMMAND") + tail +
		"\x1b(B\x1b[m" + pad("    1 root     systemd") + tail +
		"\x1b(B\x1b[m" + pad("    2 root     kthreadd") + tail + "$ "
	for _, chunk := range []int{1, 7, len(input)} {
		terminal := New(30, 8, 20)
		for at := 0; at < len(input); at += chunk {
			feed(terminal, input[at:min(at+chunk, len(input))])
		}
		terminal.Resize(24, 8)
		expectText(t, terminal, "  PID USER     COMMAND\n    1 root     systemd\n    2 root     kthreadd\n$")
		expectCursor(t, terminal, 2, 3)
		for x, c := range terminal.Row(0).Cells {
			if c.Attr&Inverse == 0 {
				t.Fatalf("chunk %d: the header's reverse video stops at column %d of 24", chunk, x)
			}
		}
		// The header's text no longer fits: it wraps, and only its text does.
		terminal.Resize(12, 8)
		expectText(t, terminal, "  PID USER\n   COMMAND\n    1 root\n   systemd\n    2 root\n   kthreadd\n$")
		if terminal.Row(1).Wrapped || !terminal.Row(0).Wrapped {
			t.Fatalf("chunk %d: the header wraps into %v rows", chunk, []bool{terminal.Row(0).Wrapped, terminal.Row(1).Wrapped})
		}
		checkInvariants(t, terminal)
	}
}

// A program such as apt pins a progress bar below a DECSTBM scroll region
// (1..rows-1). Toggling a side panel changes only the column count: the
// scroll region must stay intact so later output cannot cross into the bar,
// overwrite it, or scroll a stale copy into history (#3848).
func TestResizePreservesScrollRegionOnColumnOnlyResize(t *testing.T) {
	terminal := New(80, 8, 100)
	feed(terminal, "line1\r\nline2\r\nline3\r\nline4\r\nline5\r\nline6\r\n")
	feed(terminal, "*** zabbix_server.conf (Y/I/N/O/D/Z) ? ")
	bar80 := "\x1b7\x1b[1;7r\x1b[8;1f\x1b[42mProgress: [ 72%] \x1b[49m[\x1b[47m" +
		strings.Repeat(" ", 42) + "\x1b[49m" + strings.Repeat(" ", 18) + "]\x1b8"
	bar50 := "\x1b7\x1b[1;7r\x1b[8;1f\x1b[42mProgress: [ 72%] \x1b[49m[\x1b[47m" +
		strings.Repeat(" ", 21) + "\x1b[49m" + strings.Repeat(" ", 9) + "]\x1b8"
	feed(terminal, bar80)

	terminal.Resize(50, 8)
	if terminal.top != 0 || terminal.bot != 6 {
		t.Fatalf("after narrow resize: margins = %d..%d, want 0..6", terminal.top, terminal.bot)
	}
	if terminal.Row(7).Wrapped {
		t.Fatal("pinned status bar row was marked wrapped on column-only shrink")
	}
	if terminal.cy != 6 {
		t.Fatalf("after narrow resize: cy = %d, want 6", terminal.cy)
	}
	checkInvariants(t, terminal)

	feed(terminal, bar50)
	terminal.Resize(80, 8)
	if terminal.top != 0 || terminal.bot != 6 {
		t.Fatalf("after widen resize: margins = %d..%d, want 0..6", terminal.top, terminal.bot)
	}

	// Output arriving before apt redraws must scroll within 0..6 and leave the
	// pinned bar untouched on row 7.
	feed(terminal, "\r\nSetting up zabbix-nginx-conf ...\r\nSetting up zabbix-agent ...")
	if terminal.cy != 6 {
		t.Fatalf("after dpkg output: cy = %d, want 6", terminal.cy)
	}
	plainRow := func(y int) string {
		var b strings.Builder
		for _, c := range terminal.Row(y).Cells {
			if c.R != 0 {
				b.WriteRune(c.R)
			} else {
				b.WriteByte(' ')
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	if got := plainRow(7); !strings.HasPrefix(got, "Progress: [ 72%]") {
		t.Fatalf("row 7 = %q, want pinned progress bar", got)
	}
	for y := 0; y < 7; y++ {
		if strings.Contains(plainRow(y), "Progress:") {
			t.Fatalf("row %d unexpectedly contains duplicated progress bar: %q", y, plainRow(y))
		}
	}
	checkInvariants(t, terminal)

	// Changing rows still resets the scroll region to the full screen.
	terminal.Resize(80, 10)
	if terminal.top != 0 || terminal.bot != 9 {
		t.Fatalf("after row resize: margins = %d..%d, want 0..9", terminal.top, terminal.bot)
	}
	checkInvariants(t, terminal)
}

func TestResizeColumnShrinkWrapsScrollRegionWithoutDisplacingPinnedFooter(t *testing.T) {
	terminal := New(80, 8, 100)
	feed(terminal, "l1\r\nl2\r\nl3\r\nl4\r\nl5\r\nl6\r\n")
	feed(terminal, "Setting up a-very-long-package-name-that-wraps-when-narrowed ...")
	feed(terminal, "\x1b7\x1b[1;7r\x1b[8;1f\x1b[42mProgress: [ 27%] \x1b[49m[   ]\x1b8")

	terminal.Resize(40, 8)
	if terminal.top != 0 || terminal.bot != 6 {
		t.Fatalf("margins = %d..%d, want 0..6", terminal.top, terminal.bot)
	}
	if terminal.cy != 6 {
		t.Fatalf("cy = %d, want 6 (inside scroll region)", terminal.cy)
	}
	var b strings.Builder
	for _, c := range terminal.Row(7).Cells {
		if c.R != 0 {
			b.WriteRune(c.R)
		} else {
			b.WriteByte(' ')
		}
	}
	if got := strings.TrimRight(b.String(), " "); !strings.HasPrefix(got, "Progress: [ 27%]") {
		t.Fatalf("pinned footer row 7 = %q, want progress bar", got)
	}
	checkInvariants(t, terminal)
}

func TestResizeKeepsFooterPinnedWhenCursorIsTemporarilyInFooter(t *testing.T) {
	terminal := New(80, 8, 100)
	feed(terminal, "l1\r\nl2\r\nl3\r\nl4\r\nl5\r\nl6\r\n")
	feed(terminal, "Setting up a-very-long-package-name-that-wraps-when-narrowed ...")
	// Cursor moved to footer row 7 to draw the bar, before restoring with ESC 8.
	feed(terminal, "\x1b7\x1b[1;7r\x1b[8;1f\x1b[42mProgress: [ 72%] \x1b[49m[   ]")

	terminal.Resize(40, 8)
	if terminal.top != 0 || terminal.bot != 6 {
		t.Fatalf("margins = %d..%d, want 0..6", terminal.top, terminal.bot)
	}
	if terminal.cy != 7 {
		t.Fatalf("cy = %d, want 7 (kept on footer row)", terminal.cy)
	}
	if terminal.Row(7).Wrapped {
		t.Fatal("footer row was wrapped while cursor was temporarily in it")
	}
	var row6 strings.Builder
	for _, c := range terminal.Row(6).Cells {
		if c.R != 0 {
			row6.WriteRune(c.R)
		} else {
			row6.WriteByte(' ')
		}
	}
	if got := strings.TrimRight(row6.String(), " "); !strings.Contains(got, "narrowed ...") {
		t.Fatalf("row 6 = %q, want wrapped continuation containing %q", got, "narrowed ...")
	}
	if terminal.main.saved.y != 6 {
		t.Fatalf("saved.y = %d, want 6 (inside scroll region, not on footer row 7)", terminal.main.saved.y)
	}
	feed(terminal, "\x1b8")
	if terminal.cy != 6 {
		t.Fatalf("after ESC 8: cy = %d, want 6", terminal.cy)
	}
	checkInvariants(t, terminal)
}

func TestResizeRowAndColumnChangeReflowsFormerFooter(t *testing.T) {
	terminal := New(40, 6, 100)
	feed(terminal, "top\r\n")
	feed(terminal, "\x1b7\x1b[1;5r\x1b[6;1f0123456789abcdefghij\x1b8")

	// Changing both cols and rows resets margins, so the former footer becomes
	// ordinary content and must reflow with the rest of the screen.
	terminal.Resize(10, 8)
	if terminal.top != 0 || terminal.bot != 7 {
		t.Fatalf("margins = %d..%d, want 0..7", terminal.top, terminal.bot)
	}
	if !terminal.Row(5).Wrapped {
		t.Fatal("former footer row was not reflowed on simultaneous row+column resize")
	}
	checkInvariants(t, terminal)
}
