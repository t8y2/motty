package workbench

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func gutterTexts(canvas *gfx.Canvas) []string {
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	return texts
}

func anyContains(texts []string, want string) bool {
	for _, text := range texts {
		if strings.Contains(text, want) {
			return true
		}
	}
	return false
}

func TestGutterShowsNumbersAndTimesAndHidesOnTheAlternateScreen(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	state.wallClock = func() int64 { return stamp }
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	session.term.write([]byte("alpha\r\nbeta\r\n"))
	want := time.Unix(stamp, 0).Format("15:04:05")

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	texts := gutterTexts(&canvas)
	if !anyContains(texts, want) || !slices.Contains(texts, "2") {
		t.Fatalf("no gutter for line 2 in %q", texts)
	}

	canvas.Reset()
	session.term.write([]byte("\x1b[?1049h"))
	state.paintGrid(&canvas, session, geometry)
	if texts := gutterTexts(&canvas); anyContains(texts, want) {
		t.Fatalf("gutter still painted on the alternate screen: %q", texts)
	}
}

// A program that repaints a row in place (top, a progress bar) moves that
// row's time forward; the gutter must not keep showing when the row first
// appeared.
func TestGutterFollowsRepaintedLines(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	state.wallClock = func() int64 { return stamp }
	state.setTerminalGutter(gutterTime)
	geometry := state.layoutForSession(session.ID)
	session.term.write([]byte("alpha"))

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	first := time.Unix(stamp, 0).Format("15:04:05")
	if !anyContains(gutterTexts(&canvas), first) {
		t.Fatalf("gutter = %q, want %s", gutterTexts(&canvas), first)
	}

	stamp += 60
	canvas.Reset()
	session.term.write([]byte("\x1b[HALPHA"))
	state.paintGrid(&canvas, session, geometry)
	second := time.Unix(stamp, 0).Format("15:04:05")
	texts := gutterTexts(&canvas)
	if !anyContains(texts, second) || anyContains(texts, first) {
		t.Fatalf("gutter after repaint = %q, want %s and not %s", texts, second, first)
	}
}

func TestGutterTakesColumnsAndCopyLeavesItOut(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterOff)
	before := state.layoutForSession(session.ID)
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	if geometry.cols >= before.cols || geometry.left <= before.left {
		t.Fatalf("gutter did not take room: %+v -> %+v", before, geometry)
	}
	if cols, _ := session.term.screen.Size(); cols != geometry.cols {
		t.Fatalf("terminal has %d columns, layout %d: the remote would be told the wrong size", cols, geometry.cols)
	}

	session.term.write([]byte("alpha beta\r\n"))
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 2, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 0, 7, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	if copied := state.Shortcut(gfx.KeyEvent{Target: hit, Modifiers: keymap.Primary, Text: "c"}).ClipboardText; copied != "pha be" {
		t.Fatalf("copied %q", copied)
	}
}

func TestGutterSettingPersists(t *testing.T) {
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvTerminal)))
	clickSettingsChoice(t, state, state.settingsGutterLabel(gutterTime))
	if restored := newTestState(t, options); restored.terminalGutter != gutterTime {
		t.Fatalf("restored gutter %v", restored.terminalGutter)
	}
}

func TestTerminalMenuTurnsEachHalfOfTheGutterOn(t *testing.T) {
	now := time.Second
	state, _, _ := liveRecordingSession(t, &now)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTerminalGutter(gutterOff)

	choose := func(id gfx.ID) {
		t.Helper()
		rightClick(state, session, 400, 300)
		chooseMenu(t, state, id)
	}

	// Each row is a checkbox for its own half, so the other half survives.
	choose(hitTerminalMenuGutterNumbers)
	if state.terminalGutter != gutterNumbers {
		t.Fatalf("gutter = %v after showing the numbers", state.terminalGutter)
	}
	choose(hitTerminalMenuGutterTime)
	if state.terminalGutter != gutterBoth {
		t.Fatalf("gutter = %v after showing the times", state.terminalGutter)
	}
	choose(hitTerminalMenuGutterNumbers)
	if state.terminalGutter != gutterTime {
		t.Fatalf("gutter = %v after hiding the numbers", state.terminalGutter)
	}
	choose(hitTerminalMenuGutterTime)
	if state.terminalGutter != gutterOff {
		t.Fatalf("gutter = %v after hiding the times", state.terminalGutter)
	}
}

// gutterCrossLine is the first line number that no longer fits the minimum
// width, so the gutter grows by one digit there.
func gutterCrossLine() int {
	line := 1
	for range gutterMinNumberChars {
		line *= 10
	}
	return line
}

func TestGutterNumberDigitsBoundaries(t *testing.T) {
	cases := []struct {
		line uint64
		want int
	}{
		{0, gutterMinNumberChars},
		{1, gutterMinNumberChars},
		{99, gutterMinNumberChars},
		{999, gutterMinNumberChars},
		{9999, gutterMinNumberChars},
		{10000, 5},
		{99999, 5},
		{100000, 6},
		{999999, 6},
		{1000000, 6},
	}
	for _, tc := range cases {
		if got := gutterNumberDigits(tc.line); got != tc.want {
			t.Errorf("gutterNumberDigits(%d) = %d, want %d", tc.line, got, tc.want)
		}
	}
}

func TestGutterAutoSizesNumberColumn(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterNumbers)
	cross := gutterCrossLine()

	// A fresh session with 12 lines stays at the minimum width instead of reserving 6 digits.
	session.term.write([]byte(strings.Repeat("line\r\n", 11)))
	state.fitTerminal(session)
	minimum := state.layoutForSession(session.ID)
	wantMinWidth := snap(float32(gutterMinNumberChars)*state.cellWidth) + gutterRuleGap
	if got := state.gutterWidthFor(session.term); got != wantMinWidth {
		t.Fatalf("12-line gutter width = %v, want %v (%d digits)", got, wantMinWidth, gutterMinNumberChars)
	}

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, minimum)
	found12 := false
	for _, text := range canvas.Texts() {
		if text.Value == "12" {
			found12 = true
			wantBox := float32(gutterMinNumberChars) * state.cellWidth
			if text.Bounds.Width != wantBox {
				t.Fatalf("line 12 label width = %v, want %v", text.Bounds.Width, wantBox)
			}
		}
	}
	if !found12 {
		t.Fatalf("line 12 not painted in %q", gutterTexts(&canvas))
	}

	// Up to the last line that fits keeps the same width with no resize.
	session.term.write([]byte(strings.Repeat("line\r\n", cross-1-12)))
	state.fitTerminal(session)
	if got := state.layoutForSession(session.ID); got != minimum {
		t.Fatalf("line %d resized gutter: %+v -> %+v", cross-1, minimum, got)
	}

	// Crossing it widens the gutter by one digit and shrinks the grid by 1 column.
	session.term.write([]byte("line\r\n"))
	state.fitTerminal(session)
	wider := state.layoutForSession(session.ID)
	wantWiderWidth := snap(float32(gutterMinNumberChars+1)*state.cellWidth) + gutterRuleGap
	if got := state.gutterWidthFor(session.term); got != wantWiderWidth {
		t.Fatalf("line %d gutter width = %v, want %v", cross, got, wantWiderWidth)
	}
	if wider.left != minimum.left+state.cellWidth {
		t.Fatalf("wider left = %v, want %v", wider.left, minimum.left+state.cellWidth)
	}
	if cols, _ := session.term.screen.Size(); cols != wider.cols {
		t.Fatalf("screen cols = %d, want layout cols %d", cols, wider.cols)
	}

	canvas.Reset()
	state.paintGrid(&canvas, session, wider)
	if !slices.Contains(gutterTexts(&canvas), strconv.Itoa(cross)) {
		t.Fatalf("line %d not painted in %q", cross, gutterTexts(&canvas))
	}
}

func TestGutterAutoWidthInBothModeAndPerSession(t *testing.T) {
	state, first, _ := selectionState()
	state.viewport.Width = 700
	state.setTerminalGutter(gutterBoth)

	secondTerm := newTerminal(80, 24)
	second := Session{ID: first.ID + 1, Title: "second", term: secondTerm}
	state.sessions = append(state.sessions, second)
	first = &state.sessions[0]
	secondPtr := &state.sessions[1]

	// Both mode starts with the minimum digits + 1 space + 8 time chars = 11 cells.
	wantInitial := snap(float32(gutterMinNumberChars+1+gutterTimeChars)*state.cellWidth) + gutterRuleGap
	if got := state.gutterWidthFor(first.term); got != wantInitial {
		t.Fatalf("initial both-mode width = %v, want %v", got, wantInitial)
	}

	// Push only the first session past the minimum width; the second session keeps its narrow gutter.
	first.term.write([]byte(strings.Repeat("x\r\n", gutterCrossLine()+50)))
	secondPtr.term.write([]byte("short\r\n"))
	state.fitTerminals()

	firstLayout := state.layoutForSession(first.ID)
	secondLayout := state.layoutForSession(secondPtr.ID)
	if firstLayout.left != secondLayout.left+state.cellWidth {
		t.Fatalf("per-session gutter mismatch: first.left=%v second.left=%v cellWidth=%v", firstLayout.left, secondLayout.left, state.cellWidth)
	}
	if firstCols, _ := first.term.screen.Size(); firstCols != firstLayout.cols {
		t.Fatalf("first screen cols = %d, want %d", firstCols, firstLayout.cols)
	}
	if secondCols, _ := secondPtr.term.screen.Size(); secondCols != secondLayout.cols {
		t.Fatalf("second screen cols = %d, want %d", secondCols, secondLayout.cols)
	}
}

func TestGutterAutoWidthStaysMonotonicAcrossScrollAltScreenAndCursorMove(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport = gfx.Size{Width: 600, Height: 600}
	state.setTerminalGutter(gutterNumbers)
	state.fitTerminal(session)

	// Advance to 20 lines short of the crossing, then enter alternate screen and
	// move the cursor to the bottom row: main scrolled + alt row would cross it
	// if the alternate screen were not ignored.
	cross := gutterCrossLine()
	session.term.write([]byte(strings.Repeat("x\r\n", cross-21)))
	state.fitTerminal(session)
	beforeAlt := state.layoutForSession(session.ID)
	if got := session.term.gutterNumberChars(); got != gutterMinNumberChars {
		t.Fatalf("%d-line digits = %d, want %d", cross-20, got, gutterMinNumberChars)
	}
	session.term.write([]byte("\x1b[?1049h\x1b[40;1H"))
	state.fitTerminal(session)
	// On the alternate screen the strip takes no columns, so the program gets the
	// whole width. A cursor on the bottom row still does not grow the digit column.
	altLayout := state.layoutForSession(session.ID)
	if altLayout.left >= beforeAlt.left || altLayout.cols <= beforeAlt.cols {
		t.Fatalf("alternate screen did not take the whole width: %+v -> %+v", beforeAlt, altLayout)
	}
	if got := session.term.gutterNumberChars(); got != gutterMinNumberChars {
		t.Fatalf("alt-screen digits = %d, want %d", got, gutterMinNumberChars)
	}
	session.term.write([]byte("\x1b[?1049l"))
	state.fitTerminal(session)
	if restored := state.layoutForSession(session.ID); restored != beforeAlt {
		t.Fatalf("leaving the alternate screen did not restore the gutter: %+v -> %+v", beforeAlt, restored)
	}

	// Now cross the minimum width on the main screen -> grows by one digit.
	session.term.write([]byte(strings.Repeat("x\r\n", 40)))
	state.fitTerminal(session)
	threeDigit := state.layoutForSession(session.ID)
	if got := session.term.gutterNumberChars(); got != gutterMinNumberChars+1 {
		t.Fatalf("%d-line digits = %d, want %d", cross+20, got, gutterMinNumberChars+1)
	}

	// Scrolling back to line 1 must not shrink the gutter or resize the grid.
	session.term.screen.Scroll(session.term.screen.Scrollback())
	state.fitTerminal(session)
	if got := state.layoutForSession(session.ID); got != threeDigit {
		t.Fatalf("scrolling to top changed layout: %+v -> %+v", threeDigit, got)
	}

	// Moving cursor to home row must not shrink the gutter either.
	session.term.screen.ScrollToBottom()
	session.term.write([]byte("\x1b[H"))
	state.fitTerminal(session)
	if got := state.layoutForSession(session.ID); got != threeDigit {
		t.Fatalf("cursor home changed layout: %+v -> %+v", threeDigit, got)
	}
}

func TestGutterAutoWidthResizesLiveShellOnWake(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterNumbers)
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.fitTerminal(session)
	before := state.layoutForSession(session.ID)
	resizesBefore := shell.resizeCount()

	shell.say(strings.Repeat("out\r\n", gutterCrossLine()+5))
	state.Wake()

	after := state.layoutForSession(session.ID)
	if after.cols >= before.cols || after.left <= before.left {
		t.Fatalf("Wake did not widen gutter past the minimum: %+v -> %+v", before, after)
	}
	if cols, _ := session.term.screen.Size(); cols != after.cols {
		t.Fatalf("screen cols = %d, want %d", cols, after.cols)
	}
	if shell.resizeCount() <= resizesBefore {
		t.Fatalf("live shell was not notified of auto-width resize")
	}
	if got := shell.lastResize(); got[0] != after.cols || got[1] != after.rows {
		t.Fatalf("shell resize = %v, want [%d %d]", got, after.cols, after.rows)
	}
}

// A full-screen program on the alternate screen gets the pane's whole width: the
// line-number/time strip is not shown there and takes no columns, so tmux, vim
// and less do not render beside a blank gutter. The refit runs after parsing
// output like any other auto-width change, and leaving the alternate screen
// reserves the strip again.
func TestGutterGivesTheAlternateScreenTheWholeWidth(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.fitTerminal(session)
	main := state.layoutForSession(session.ID)
	resizesBefore := shell.resizeCount()

	shell.say("\x1b[?1049h")
	state.Wake()

	alt := state.layoutForSession(session.ID)
	if alt.left >= main.left || alt.cols <= main.cols {
		t.Fatalf("alternate screen did not take the whole width: %+v -> %+v", main, alt)
	}
	if got := state.gutterWidthFor(session.term); got != 0 {
		t.Fatalf("gutter width on the alternate screen = %v, want 0", got)
	}
	if cols, _ := session.term.screen.Size(); cols != alt.cols {
		t.Fatalf("screen cols = %d, want %d", cols, alt.cols)
	}
	if shell.resizeCount() <= resizesBefore {
		t.Fatalf("the full-width size was not told to the shell")
	}
	if got := shell.lastResize(); got[0] != alt.cols || got[1] != alt.rows {
		t.Fatalf("shell resize = %v, want [%d %d]", got, alt.cols, alt.rows)
	}

	shell.say("\x1b[?1049l")
	state.Wake()
	if restored := state.layoutForSession(session.ID); restored != main {
		t.Fatalf("leaving the alternate screen did not restore the gutter: %+v -> %+v", main, restored)
	}
}

func countExact(texts []string, want string) int {
	count := 0
	for _, text := range texts {
		if text == want {
			count++
		}
	}
	return count
}

// A resize rewraps lines into more or fewer rows. The strip skips the rows a
// line gains, every number is painted once wherever the wrap falls, and the
// times stay what they were: a rewrap is not new output, so the clock must not
// move to the resize.
func TestGutterSkipsRewrappedRowsAndKeepsNumbersAndTimes(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	clock := stamp
	state.wallClock = func() int64 { return clock }
	state.setTerminalGutter(gutterBoth)
	cols, _ := session.term.screen.Size()
	session.term.write([]byte(strings.Repeat("ab", cols) + "\r\nbeta\r\ngamma"))
	want := time.Unix(stamp, 0).Format("15:04:05")

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, state.layoutForSession(session.ID))
	texts := gutterTexts(&canvas)
	for _, number := range []string{"1", "2", "3"} {
		if got := countExact(texts, number); got != 1 {
			t.Fatalf("number %s painted %d times in %q", number, got, texts)
		}
	}
	// Every line was written in the same second, so each of the three lines
	// shows it once on the row that begins it.
	if got := countExact(texts, want); got != 3 {
		t.Fatalf("time %s painted %d times in %q", want, got, texts)
	}

	clock += 3600
	later := time.Unix(clock, 0).Format("15:04:05")
	state.Resize(gfx.Size{Width: 600 - 4*state.cellWidth, Height: state.viewport.Height})
	canvas.Reset()
	state.paintGrid(&canvas, session, state.layoutForSession(session.ID))
	texts = gutterTexts(&canvas)
	for _, number := range []string{"1", "2", "3"} {
		if got := countExact(texts, number); got != 1 {
			t.Fatalf("number %s painted %d times after narrowing in %q", number, got, texts)
		}
	}
	if got, gotLater := countExact(texts, want), countExact(texts, later); got != 3 || gotLater != 0 {
		t.Fatalf("times after narrowing: %s painted %d times, %s painted %d times in %q", want, got, later, gotLater, texts)
	}

	state.Resize(gfx.Size{Width: 600, Height: state.viewport.Height})
	canvas.Reset()
	state.paintGrid(&canvas, session, state.layoutForSession(session.ID))
	texts = gutterTexts(&canvas)
	for _, number := range []string{"1", "2", "3"} {
		if got := countExact(texts, number); got != 1 {
			t.Fatalf("number %s painted %d times after widening in %q", number, got, texts)
		}
	}
	if got, gotLater := countExact(texts, want), countExact(texts, later); got != 3 || gotLater != 0 {
		t.Fatalf("times after widening: %s painted %d times, %s painted %d times in %q", want, got, later, gotLater, texts)
	}
}

func hasGutterRule(canvas *gfx.Canvas, geometry terminalGeometry) bool {
	wantX := geometry.left - gutterRuleGap/2
	for _, rect := range canvas.Rectangles() {
		if rect.Bounds.X == wantX && rect.Bounds.Y == geometry.top && rect.Bounds.Width == 1 && rect.Bounds.Height > 0 {
			return true
		}
	}
	return false
}

// Multi-line progress redraws (such as Homebrew's download queue) move the
// cursor back up over already-written lines between updates. The gutter must
// keep numbering and stamping every written row below cursor.Y, including blank
// rows between written lines, while leaving untouched bottom rows empty.
func TestGutterStaysVisibleBelowCursorOnProgressRedraws(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	state.wallClock = func() int64 { return stamp }
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	want := time.Unix(stamp, 0).Format("15:04:05")

	session.term.write([]byte("header\r\n[1/3] downloading\r\n[2/3] extracting\r\n[3/3] pouring\x1b[2A\r[1/3] 50%        \x1b[K"))
	if got := session.term.screen.Cursor().Y; got != 1 {
		t.Fatalf("cursor Y = %d, want 1", got)
	}

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	texts := gutterTexts(&canvas)
	for _, number := range []string{"1", "2", "3", "4"} {
		if got := countExact(texts, number); got != 1 {
			t.Fatalf("number %s painted %d times with cursor at Y=1 in %q", number, got, texts)
		}
	}
	if countExact(texts, "5") != 0 {
		t.Fatalf("untouched row 5 painted in %q", texts)
	}
	if got := countExact(texts, want); got != 4 {
		t.Fatalf("time %s painted %d times, want 4 in %q", want, got, texts)
	}

	// A blank line separating written output above and below the cursor must
	// also keep its line number.
	state2, session2, _ := selectionState()
	state2.viewport.Width = 600
	state2.setTerminalGutter(gutterNumbers)
	geometry2 := state2.layoutForSession(session2.ID)
	session2.term.write([]byte("top\r\n\r\nbottom\x1b[2A"))
	canvas.Reset()
	state2.paintGrid(&canvas, session2, geometry2)
	texts2 := gutterTexts(&canvas)
	for _, number := range []string{"1", "2", "3"} {
		if got := countExact(texts2, number); got != 1 {
			t.Fatalf("number %s painted %d times with blank middle row in %q", number, got, texts2)
		}
	}
	if countExact(texts2, "4") != 0 {
		t.Fatalf("untouched row 4 painted in %q", texts2)
	}
}

// Progress renderers bracket redraws in DECSET 2026 synchronized updates. A
// paint landing while sync is held must keep the pre-sync gutter strip, panel,
// rule, numbers, and timestamps visible instead of flashing them away.
func TestGutterStaysVisibleDuringSynchronizedUpdate(t *testing.T) {
	state, session, _ := selectionState()
	session.term.screen.SetSyncHold(session.term.holdSync)
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	clock := stamp
	state.wallClock = func() int64 { return clock }
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	firstTime := time.Unix(stamp, 0).Format("15:04:05")

	session.term.write([]byte("line one\r\nbar 1\r\nbar 2"))

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	texts := gutterTexts(&canvas)
	if !hasGutterRule(&canvas, geometry) {
		t.Fatal("gutter divider not painted before synchronized update")
	}
	for _, number := range []string{"1", "2", "3"} {
		if got := countExact(texts, number); got != 1 {
			t.Fatalf("before sync: number %s painted %d times in %q", number, got, texts)
		}
	}
	if got := countExact(texts, firstTime); got != 3 {
		t.Fatalf("before sync: time %s painted %d times, want 3 in %q", firstTime, got, texts)
	}

	clock += 60
	secondTime := time.Unix(clock, 0).Format("15:04:05")
	session.term.write([]byte("\x1b[?2026h\x1b[2A\rUPDATED\r\nnext\r\nthird\r\nfourth\x1b[3A"))
	if session.term.sync == nil {
		t.Fatal("expected active synchronized update snapshot")
	}

	canvas.Reset()
	state.paintGrid(&canvas, session, geometry)
	heldTexts := gutterTexts(&canvas)
	if !hasGutterRule(&canvas, geometry) {
		t.Fatal("gutter divider disappeared during synchronized update")
	}
	for _, number := range []string{"1", "2", "3"} {
		if got := countExact(heldTexts, number); got != 1 {
			t.Fatalf("during sync: number %s painted %d times in %q", number, got, heldTexts)
		}
	}
	if countExact(heldTexts, "4") != 0 || anyContains(heldTexts, "UPDATED") || anyContains(heldTexts, secondTime) {
		t.Fatalf("during sync: post-sync state leaked into %q", heldTexts)
	}
	if got := countExact(heldTexts, firstTime); got != 3 {
		t.Fatalf("during sync: time %s painted %d times, want 3 in %q", firstTime, got, heldTexts)
	}

	session.term.write([]byte("\x1b[?2026l"))
	if session.term.sync != nil {
		t.Fatal("expected synchronized update snapshot to release")
	}

	canvas.Reset()
	state.paintGrid(&canvas, session, geometry)
	afterTexts := gutterTexts(&canvas)
	if !hasGutterRule(&canvas, geometry) {
		t.Fatal("gutter divider missing after synchronized update")
	}
	for _, number := range []string{"1", "2", "3", "4"} {
		if got := countExact(afterTexts, number); got != 1 {
			t.Fatalf("after sync: number %s painted %d times in %q", number, got, afterTexts)
		}
	}
	if !anyContains(afterTexts, "UPDATED") {
		t.Fatalf("after sync: updated grid text missing in %q", afterTexts)
	}
	if got := countExact(afterTexts, secondTime); got != 4 {
		t.Fatalf("after sync: time %s painted %d times, want 4 in %q", secondTime, got, afterTexts)
	}
}

// Clearing the screen (via UI ClearScreen, repeated CSI 2J/0J, or ConPTY
// space-padded redraws after a clear/resize) must not leave ghost line numbers
// or timestamps painted on blank rows below the cursor.
func TestGutterHidesClearedAndErasedBlankRowsBelowCursor(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	clock := stamp
	state.wallClock = func() int64 { return clock }
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)

	// Fill several rows, then clear via CSI 2J twice (second clear exercises
	// mainScreenCleared=true where eraseDisplay(2) erases lines in place) and
	// repaint only row 0.
	session.term.write([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive"))
	clock += 10
	session.term.write([]byte("\x1b[2J\x1b[Hone\r\ntwo\r\nthree\r\nfour\r\nfive"))
	clock += 10
	session.term.write([]byte("\x1b[2J\x1b[HPS C:\\> "))
	clearTime := time.Unix(clock, 0).Format("15:04:05")

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	texts := gutterTexts(&canvas)
	if got := countExact(texts, clearTime); got != 1 {
		t.Fatalf("after repeated CSI 2J: time %s painted %d times, want 1 in %q", clearTime, got, texts)
	}

	// CSI 0J (erase below cursor) and space-padded blank rows (as ConPTY sends
	// on cls or maximize/restore redraws) must likewise stay hidden below cursor.
	clock += 10
	eraseTime := time.Unix(clock, 0).Format("15:04:05")
	session.term.write([]byte("\r\nline 2\r\nline 3\r\nline 4\x1b[HPS C:\\> \x1b[0J"))
	session.term.write([]byte("\x1b[3;1H     \x1b[1;9H"))
	canvas.Reset()
	state.paintGrid(&canvas, session, geometry)
	texts = gutterTexts(&canvas)
	if got := countExact(texts, eraseTime); got != 1 {
		t.Fatalf("after CSI 0J + space-padded row: time %s painted %d times, want 1 in %q", eraseTime, got, texts)
	}

	// UI ClearScreen must also paint only the kept prompt row.
	clock += 10
	session.term.write([]byte("\r\nalpha\r\nbeta\r\ngamma\r\nPS C:\\> "))
	promptTime := time.Unix(clock, 0).Format("15:04:05")
	clock += 10
	session.term.clearScreen(state.messages)
	canvas.Reset()
	state.paintGrid(&canvas, session, geometry)
	texts = gutterTexts(&canvas)
	if got := countExact(texts, promptTime); got != 1 {
		t.Fatalf("after ClearScreen: time %s painted %d times, want 1 in %q", promptTime, got, texts)
	}
}
