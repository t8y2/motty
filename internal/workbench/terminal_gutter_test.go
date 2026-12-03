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
	clickSettingsChoice(t, state, state.settingsGutterLabel(gutterTime))
	if restored := newTestState(t, options); restored.terminalGutter != gutterTime {
		t.Fatalf("restored gutter %v", restored.terminalGutter)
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
	wantMinWidth := snap(float32(gutterMinNumberChars+1)*state.cellWidth) + state.gutterMarkWidth() + gutterRuleGap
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
	wantWiderWidth := snap(float32(gutterMinNumberChars+1+1)*state.cellWidth) + state.gutterMarkWidth() + gutterRuleGap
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

	// Both mode starts with the minimum digits, the cell before the mark column,
	// the two cells around the time, and 8 time chars = 14 cells.
	wantInitial := snap(float32(gutterMinNumberChars+1+gutterTimeChars+1)*state.cellWidth) + state.gutterMarkWidth() + gutterRuleGap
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
	if afterAlt := state.layoutForSession(session.ID); afterAlt != beforeAlt {
		t.Fatalf("entering alt screen resized gutter: %+v -> %+v", beforeAlt, afterAlt)
	}
	session.term.write([]byte("\x1b[?1049l"))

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

// gutterLabel is the bounds of the label the strip painted with this text.
func gutterLabel(canvas *gfx.Canvas, value string) (gfx.Rect, bool) {
	for _, text := range canvas.Texts() {
		if text.Value == value {
			return text.Bounds, true
		}
	}
	return gfx.Rect{}, false
}

func TestGutterSetsTheTimeBeforeTheNumber(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	state.wallClock = func() int64 { return stamp }
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	session.term.write([]byte("alpha\r\nbeta\r\n"))

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	at, ok := gutterLabel(&canvas, time.Unix(stamp, 0).Format("15:04:05"))
	if !ok {
		t.Fatalf("no time in %q", gutterTexts(&canvas))
	}
	number, ok := gutterLabel(&canvas, "1")
	if !ok {
		t.Fatalf("no line number in %q", gutterTexts(&canvas))
	}
	if number.X <= at.X+at.Width-state.cellWidth {
		t.Fatalf("number at %v does not sit right of the time at %v", number.X, at.X)
	}
}

func TestGutterKeepsTheNumbersAgainstTheRuleWithoutTheTime(t *testing.T) {
	// The number's distance from the text is the same whether or not the strip
	// also shows a time.
	distance := func(mode terminalGutter) float32 {
		state, session, _ := selectionState()
		state.viewport.Width = 600
		state.setTerminalGutter(mode)
		geometry := state.layoutForSession(session.ID)
		session.term.write([]byte("alpha\r\nbeta\r\n"))
		var canvas gfx.Canvas
		state.paintGrid(&canvas, session, geometry)
		number, ok := gutterLabel(&canvas, "1")
		if !ok {
			t.Fatalf("no line number in %q", gutterTexts(&canvas))
		}
		return geometry.left - number.X
	}
	if both, numbers := distance(gutterBoth), distance(gutterNumbers); both != numbers {
		t.Fatalf("number is %v from the text with a time and %v without", both, numbers)
	}
}

// markBands are the rows of the grid that have something painted in the mark
// column.
func markBands(canvas *gfx.Canvas, state *State, geometry terminalGeometry, rows int) []bool {
	width := state.gutterMarkWidth()
	x := geometry.left - gutterRuleGap - width
	bands := make([]bool, rows)
	for _, rect := range canvas.Rectangles() {
		if rect.Bounds.X < x || rect.Bounds.X+rect.Bounds.Width > x+width {
			continue
		}
		if row := int((rect.Bounds.Y - geometry.top) / state.cellHeight); row >= 0 && row < rows {
			bands[row] = true
		}
	}
	return bands
}

func TestGutterMarksTheRowsThatContinueAWrappedLine(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)

	var canvas gfx.Canvas
	// Three full rows of one line: the last two continue it.
	session.term.write([]byte(strings.Repeat("x", 3*geometry.cols) + "\r\n"))
	state.paintGrid(&canvas, session, geometry)
	bands := markBands(&canvas, state, geometry, geometry.rows)
	for row := 0; row < 4; row++ {
		if want := session.term.screen.ContinuesAbove(row); bands[row] != want {
			t.Fatalf("row %d: mark painted = %v, continues the line above = %v", row, bands[row], want)
		}
	}
	if !bands[1] || !bands[2] {
		t.Fatal("the rows a long line wrapped into carry no corner")
	}

	canvas.Reset()
	session.term.screen.ClearScreen()
	session.term.write([]byte("alpha\r\nbeta\r\n"))
	state.paintGrid(&canvas, session, geometry)
	for row, painted := range markBands(&canvas, state, geometry, geometry.rows) {
		if painted {
			t.Fatalf("row %d has a mark on a screen that does not wrap", row)
		}
	}
}

// integrated is a terminal that has the shell's markers: it expects the token
// the shell integration would carry.
func integrated(state *State, session *Session) string {
	token := "test-token"
	session.term.screen.SetPromptToken(token)
	return ";motty=" + token
}

func shellBlock(suffix, prompt, command, output string) string {
	return "\x1b]133;A" + suffix + "\x07" + prompt + "\x1b]133;B" + suffix + "\x07" + command + "\r\n\x1b]133;C" + suffix + "\x07" + output
}

func TestGutterBoxFoldsTheOutputOfACommandTheShellMarked(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	suffix := integrated(state, session)
	session.term.write([]byte(shellBlock(suffix, "$ ", "ll", "alpha\r\nbeta\r\ngamma\r\n") + "\x1b]133;A" + suffix + "\x07$ "))

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	state.declareFoldBoxes(&canvas, session)
	fold := hitTerminalFold.At(foldHitIndex(session.ID, 0))
	hits := canvas.Hits()
	if !slices.ContainsFunc(hits, func(hit gfx.Hit) bool { return hit.ID == fold }) {
		t.Fatal("the command row has no fold button")
	}
	if hits[len(hits)-1].ID == hitTerminalList.At(int(session.ID)) {
		t.Fatal("the terminal's region is declared over the fold button and takes its presses")
	}

	if !session.term.screen.ToggleFold(0) {
		t.Fatal("nothing to fold")
	}
	canvas.Reset()
	state.paintGrid(&canvas, session, geometry)
	if texts := gutterTexts(&canvas); anyContains(texts, "alpha") || !anyContains(texts, "ll") {
		t.Fatalf("folded block still paints its output or lost its command: %q", texts)
	}
	// The rows a fold hides take their numbers with them: the prompt under the
	// block keeps the number it had, and no hidden row's number is painted.
	texts := gutterTexts(&canvas)
	if got := countExact(texts, "5"); got != 1 {
		t.Fatalf("the prompt after the block is numbered %d times in %q, want once", got, texts)
	}
	if got := countExact(texts, "2"); got != 0 {
		t.Fatalf("a hidden row's number is painted %d times in %q", got, texts)
	}
}

func TestTheFoldBoxLightsUnderThePointer(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	suffix := integrated(state, session)
	session.term.write([]byte(shellBlock(suffix, "$ ", "ll", "alpha\r\nbeta\r\n") + "\x1b]133;A" + suffix + "\x07$ "))
	fold := hitTerminalFold.At(foldHitIndex(session.ID, 0))

	var rest, lit gfx.Canvas
	state.paintGrid(&rest, session, geometry)
	lit.SetInteraction(fold, gfx.ID{}, gfx.ID{}, false)
	state.paintGrid(&lit, session, geometry)
	if len(lit.Rectangles()) <= len(rest.Rectangles()) {
		t.Fatalf("hovered box painted %d rectangles, resting %d: nothing lights it", len(lit.Rectangles()), len(rest.Rectangles()))
	}
}

func TestAShellWithoutTheIntegrationHasNoFoldBoxes(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	session.term.write([]byte("$ ll\r\nalpha\r\nbeta\r\n$ "))
	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	state.declareFoldBoxes(&canvas, session)
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitTerminalFold {
			t.Fatal("a fold button for a session with no shell markers")
		}
	}
	// The numbers and times are the gutter's own and need nothing from the shell.
	if !slices.Contains(gutterTexts(&canvas), "2") {
		t.Fatalf("no line numbers without the integration: %q", gutterTexts(&canvas))
	}
}

func TestTurningTheGutterOffOpensEverythingThatWasFolded(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	suffix := integrated(state, session)
	session.term.write([]byte(shellBlock(suffix, "$ ", "ll", "alpha\r\nbeta\r\n") + "\x1b]133;A" + suffix + "\x07$ "))
	session.term.screen.ToggleFold(0)

	state.setTerminalGutter(gutterOff)
	geometry := state.layoutForSession(session.ID)
	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	if texts := gutterTexts(&canvas); !anyContains(texts, "alpha") || !anyContains(texts, "beta") {
		t.Fatalf("output stayed hidden with no gutter to open it: %q", texts)
	}

	// The choice is remembered for when the gutter comes back.
	state.setTerminalGutter(gutterNumbers)
	geometry = state.layoutForSession(session.ID)
	canvas.Reset()
	state.paintGrid(&canvas, session, geometry)
	if texts := gutterTexts(&canvas); anyContains(texts, "alpha") {
		t.Fatalf("the fold was forgotten: %q", texts)
	}
}

func TestAFullScreenProgramOverScrollbackIsPaintedWithTheGutterOn(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.setTerminalGutter(gutterBoth)
	geometry := state.layoutForSession(session.ID)
	suffix := integrated(state, session)
	session.term.write([]byte(shellBlock(suffix, "$ ", "seq 1 30", strings.Repeat("n\r\n", 30)) + "\x1b]133;A" + suffix + "\x07$ vim"))
	session.term.write([]byte("\x1b[?1049h\x1b[H\x1b[2Jvim-content"))

	var canvas gfx.Canvas
	state.paintGrid(&canvas, session, geometry)
	if texts := gutterTexts(&canvas); !anyContains(texts, "vim-content") {
		t.Fatalf("the alternate screen is blank: %q", texts)
	}
}

// BenchmarkPaintTerminalGutterBlocks is a repaint of an unchanged screen with
// the gutter on, with and without the shell's command blocks, one of them folded.
func BenchmarkPaintTerminalGutterBlocks(b *testing.B) {
	for _, blocks := range []bool{false, true} {
		name := "no markers"
		if blocks {
			name = "three blocks, one folded"
		}
		b.Run(name, func(b *testing.B) {
			state, session, _ := selectionState()
			state.viewport.Width = 600
			state.setTerminalGutter(gutterBoth)
			geometry := state.layoutForSession(session.ID)
			suffix := ""
			if blocks {
				suffix = integrated(state, session)
			}
			for _, command := range []string{"one", "two", "three"} {
				if blocks {
					session.term.write([]byte("\x1b]133;A" + suffix + "\x07$ " + "\x1b]133;B" + suffix + "\x07" + command + "\r\n\x1b]133;C" + suffix + "\x07out\r\n"))
				} else {
					session.term.write([]byte("$ " + command + "\r\nout\r\n"))
				}
			}
			if blocks {
				session.term.screen.ToggleFold(0)
			}
			var canvas gfx.Canvas
			state.paintGrid(&canvas, session, geometry)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				canvas.Reset()
				state.paintGrid(&canvas, session, geometry)
			}
		})
	}
}
