package workbench

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/term"
)

func selectionState() (*State, *Session, terminalGeometry) {
	const cellWidth, cellHeight = float32(8), float32(16)
	size := gfx.Size{
		Width:  2*termPadX + 20*cellWidth,
		Height: windowBarHeight + infoBarHeight + termPadTop + 5*cellHeight + termPadBottom,
	}
	state := &State{
		options:  Options{WallNow: time.Now},
		viewport: size, cellWidth: cellWidth, cellHeight: cellHeight,
		activeSection: sectionTerminal, pal: &darkPalette,
		shortcuts: defaultShortcuts(),
	}
	// Window pointer dispatch also tracks hover in the AI conversation.
	state.initAI()
	live := newTerminal(20, 5)
	live.live = true // a shell has spoken: the terminal is what the window shows
	state.sessions = []Session{{ID: 1, Address: "test", term: live}}
	state.activeSessionID = 1
	state.installTerminalHandlers(&state.sessions[0])
	chrome, _ := state.terminalChromeForSession(1)
	return state, &state.sessions[0], terminalLayoutWithChrome(size, cellWidth, cellHeight, chrome, padNormal.padding())
}

func cellPoint(geometry terminalGeometry, row, column int, cellWidth, cellHeight float32) (float32, float32) {
	return geometry.left + (float32(column)+0.5)*cellWidth, geometry.top + (float32(row)+0.5)*cellHeight
}

// TestTerminalSelectionHighlightsExactMatches checks the rendered highlights
// for a single character and a phrase, including a match inside another word.
func TestTerminalSelectionHighlightsExactMatches(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("a A zaa a A"))
	screen := session.term.screen
	state.termPal = darkPalette
	background := withAlpha(state.termPal.termFG, 0.25)
	// Count the extra highlight fills, excluding the original selection.
	fills := func() int {
		var canvas gfx.Canvas
		state.paintGrid(&canvas, session, geometry)
		count := 0
		for _, rectangle := range canvas.Rectangles() {
			if rectangle.Color == background {
				count++
			}
		}
		return count
	}
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	event := gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2,
		Target: hit, X: x, Y: y, Viewport: state.viewport,
	}
	state.Pointer(event)
	if got := fills(); got != 0 {
		t.Fatalf("highlights before completing selection = %d, want 0", got)
	}
	event.Kind, event.Captured = gfx.PointerUp, true
	if result := state.Pointer(event); !result.Repaint {
		t.Fatalf("completing the selection did not request a repaint: %+v", result)
	}
	if got := fills(); got != 3 {
		t.Fatalf("single-character highlights = %d, want 3", got)
	}
	session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Column: 2}))
	if got := fills(); got != 1 {
		t.Fatalf("phrase highlights = %d, want 1", got)
	}
	session.term.selection.clear()
	if got := fills(); got != 0 {
		t.Fatalf("highlights after clearing the selection = %d, want 0", got)
	}
}

// TestTerminalSelectionMatchesTabs checks that matching uses the visible tab
// width while copying a complete tab retains the original character.
func TestTerminalSelectionMatchesTabs(t *testing.T) {
	terminal := newTerminal(20, 3)
	terminal.write([]byte("\tfoo foo\r\n\tfoo foo"))
	screen := terminal.screen
	focus := screen.PointAt(term.Position{Column: 14})
	for _, tc := range []struct {
		name   string
		column int
		copied string
	}{
		{name: "complete tab", copied: "\tfoo foo"},
		{name: "partial tab", column: 3, copied: "     foo foo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terminal.selection.selectRange(screen.PointAt(term.Position{Column: tc.column}), focus)
			if got := terminal.selection.text(screen); got != tc.copied {
				t.Fatalf("copy text = %q, want %q", got, tc.copied)
			}
			want := []term.SearchMatch{
				{Start: term.BufferPosition{Line: 0, Column: tc.column}, End: term.BufferPosition{Line: 0, Column: 15}},
				{Start: term.BufferPosition{Line: 1, Column: tc.column}, End: term.BufferPosition{Line: 1, Column: 15}},
			}
			if got := terminalSelectionMatches(terminal); !slices.Equal(got, want) {
				t.Fatalf("selection matches = %+v, want %+v", got, want)
			}
		})
	}
}

// TestTerminalSelectionMatchesWithDifferentWraps covers a three-row selection
// whose text fits in the two-row viewport when it starts at an earlier column.
func TestTerminalSelectionMatchesWithDifferentWraps(t *testing.T) {
	terminal := newTerminal(4, 2)
	terminal.write([]byte("xxxABCDEF\r\nABCDEF"))
	screen := terminal.screen
	top := screen.LineNumber(0)
	terminal.selection.selectRange(term.Point{Line: top - 3, Column: 3}, term.Point{Line: top - 1})

	want := []term.SearchMatch{{
		Start: term.BufferPosition{Line: screen.ViewLine(0)},
		End:   term.BufferPosition{Line: screen.ViewLine(1), Column: 2},
	}}
	if got := terminalSelectionMatches(terminal); !slices.Equal(got, want) {
		t.Fatalf("selection matches = %+v, want %+v", got, want)
	}

	screen.Scroll(1)
	if got := terminalSelectionMatches(terminal); len(got) != 0 {
		t.Fatalf("matches after scrolling the last row out of view = %+v", got)
	}
}

func TestDraggingTerminalCellsSelectsAndCopiesText(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("alpha beta\r\ngamma\r\n"))
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 2, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 1, 2, state.cellWidth, state.cellHeight)

	if result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		X: startX, Y: startY, Viewport: state.viewport,
	}); !result.Handled {
		t.Fatalf("down = %+v", result)
	}
	if result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	}); !result.Handled || !result.Repaint {
		t.Fatalf("move = %+v", result)
	}
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})

	result := state.Shortcut(gfx.KeyEvent{Target: hit, Modifiers: keymap.Primary, Text: "c"})
	if !result.Handled || result.Repaint || result.ClipboardText != "pha beta\ngam" {
		t.Fatalf("copy shortcut = %+v", result)
	}
	result = state.Key(gfx.KeyEvent{Target: hit, Modifiers: gfx.ModifierControl | gfx.ModifierShift, Text: "c"})
	if result.ClipboardText != "pha beta\ngam" {
		t.Fatalf("Control+Shift+C = %+v", result)
	}
}

func TestTerminalPublishesTheDraggedRowsWithoutMovingTheInputCaret(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[2J\x1b[Hupper text\r\nsecond line\r\nprompt>")
	state.Wake()
	paintedTexts(state)
	session := &state.sessions[0]
	geometry := state.layoutForSession(session.ID)
	id := terminalTestHit(state, session)
	caret := state.terminalTextInputFor(session).Bounds
	for row, want := range []string{"upper", "secon"} {
		// Drag right to left; the published rectangle starts at the leftmost cell.
		startX, y := cellPoint(geometry, row, 4, state.cellWidth, state.cellHeight)
		endX, _ := cellPoint(geometry, row, 0, state.cellWidth, state.cellHeight)
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: id, X: startX, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: id, Captured: true, X: endX, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: id, Captured: true, X: endX, Y: y, Viewport: state.viewport})
		canvas, _ := paintedTexts(state)
		hit, ok := hitByID(canvas, id)
		if !ok || hit.TextSelection == nil {
			t.Fatalf("row %d: terminal did not publish the selection", row)
		}
		left := snap(geometry.left)
		bounds := gfx.Rect{X: left, Y: geometry.top + float32(row)*state.cellHeight, Width: snap(geometry.left+5*state.cellWidth) - left, Height: state.cellHeight}
		if hit.TextSelection.Text != want || !slices.Equal(hit.TextSelection.Bounds, []gfx.Rect{bounds}) {
			t.Fatalf("row %d: selection = %+v, want %q at %+v", row, hit.TextSelection, want, bounds)
		}
		if got := state.terminalTextInputFor(session).Bounds; got != caret {
			t.Fatalf("row %d: selecting output moved the input caret from %+v to %+v", row, caret, got)
		}
	}
	session.term.selection.clear()
	canvas, _ := paintedTexts(state)
	if hit, _ := hitByID(canvas, id); hit.TextSelection != nil {
		t.Fatal("terminal still exposes the cleared selection")
	}
}

func TestTerminalAccessibleBlockSelectionFollowsWideCellsAndScrollback(t *testing.T) {
	state, session, geometry := selectionState()
	screen := session.term.screen
	session.term.write([]byte("A中文X\r\n01234\r\n"))
	selection := &session.term.selection
	selection.beginBlock(screen.PointAt(term.Position{Row: 1, Column: 3}))
	selection.extend(screen.PointAt(term.Position{Row: 0, Column: 2}))
	id := terminalTestHit(state, session)
	paint := func(sensitive bool) *gfx.TextSelection {
		var canvas gfx.Canvas
		state.paintGridWithID(&canvas, session, geometry, id, sensitive)
		hit, _ := hitByID(&canvas, id)
		return hit.TextSelection
	}
	wantBounds := []gfx.Rect{
		{X: geometry.left + state.cellWidth, Y: geometry.top, Width: 4 * state.cellWidth, Height: state.cellHeight},
		{X: geometry.left + 2*state.cellWidth, Y: geometry.top + state.cellHeight, Width: 2 * state.cellWidth, Height: state.cellHeight},
	}
	initial := paint(false)
	if initial == nil || initial.Text != "中文\n23" || !slices.Equal(initial.Bounds, wantBounds) {
		t.Fatalf("rectangular selection = %+v, want the full wide cells and the second row at %+v", initial, wantBounds)
	}
	if paint(false) != initial {
		t.Fatal("an unchanged frame rebuilt the selection")
	}
	session.term.write([]byte("unselected output"))
	if paint(false) != initial {
		t.Fatal("output on a different row invalidated the selected text")
	}
	if paint(true) != nil {
		t.Fatal("sensitive terminal exposed its selection")
	}
	session.term.write([]byte("3\r\n4\r\n5\r\n6\r\n7\r\n"))
	hidden := paint(false)
	if hidden == nil || hidden.Text != initial.Text || len(hidden.Bounds) != 0 {
		t.Fatalf("selection above the viewport = %+v", hidden)
	}
	screen.Scroll(screen.Scrollback())
	if visible := paint(false); visible == nil || !slices.Equal(visible.Bounds, wantBounds) {
		t.Fatalf("selection after scrolling back = %+v", visible)
	}
	// The pane moves, and clips the wide character and the bottom row.
	geometry.area.X += 120
	geometry.left += 120
	geometry.area.Width = geometry.left - geometry.area.X + 3*state.cellWidth
	geometry.area.Height = geometry.top - geometry.area.Y + 1.5*state.cellHeight
	clipped := []gfx.Rect{
		{X: geometry.left + state.cellWidth, Y: geometry.top, Width: 2 * state.cellWidth, Height: state.cellHeight},
		{X: geometry.left + 2*state.cellWidth, Y: geometry.top + state.cellHeight, Width: state.cellWidth, Height: 0.5 * state.cellHeight},
	}
	if visible := paint(false); visible == nil || !slices.Equal(visible.Bounds, clipped) {
		t.Fatalf("selection after moving and clipping the pane = %+v, want %+v", visible, clipped)
	}
	if !slices.Equal(initial.Bounds, wantBounds) {
		t.Fatal("a later frame mutated an already published selection")
	}
}

func TestScrollingAndMovingThePaneReuseTheSelectedScrollbackText(t *testing.T) {
	state, session, geometry := historyState()
	terminal := session.term
	screen := terminal.screen
	screen.Scroll(screen.Scrollback())
	terminal.selection.selectRange(
		screen.PointAt(term.Position{Row: 1, Column: 2}),
		term.Point{Line: screen.RetainedLine(screen.RetainedLines() - 1), Column: 10},
	)
	snapshot := func() *gfx.TextSelection {
		return terminal.accessibleSelection(geometry, state.cellWidth, state.cellHeight, false)
	}
	initial := snapshot()
	if initial == nil || !strings.Contains(initial.Text, "line 60") {
		t.Fatal("the fixture did not select the scrollback")
	}
	screen.Scroll(-1)
	scrolled := snapshot()
	if scrolled == nil || slices.Equal(initial.Bounds, scrolled.Bounds) || unsafe.StringData(scrolled.Text) != unsafe.StringData(initial.Text) {
		t.Fatal("scrolling must update visible rows without rebuilding the selected text")
	}
	geometry.top += state.cellHeight
	moved := snapshot()
	if moved == nil || slices.Equal(moved.Bounds, scrolled.Bounds) || unsafe.StringData(moved.Text) != unsafe.StringData(initial.Text) {
		t.Fatal("moving the pane must update visible rows without rebuilding the selected text")
	}
	// The prompt is on the final selected row. New characters there must be
	// reported even while the selected history is scrolled out of view.
	terminal.write([]byte("new text"))
	if updated := snapshot(); updated == nil || !strings.HasSuffix(updated.Text, "new text") {
		t.Fatalf("selected output did not update after a write: %+v", updated)
	}
}

func TestDoubleClickSelectsAUnicodeWord(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("name 世界 next"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 6, state.cellWidth, state.cellHeight)
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hit,
		X: x, Y: y, Viewport: state.viewport,
	})
	if !result.Handled || !result.Repaint {
		t.Fatalf("double click = %+v", result)
	}
	if copied := state.Shortcut(gfx.KeyEvent{Target: hit, Modifiers: keymap.Primary, Text: "c"}).ClipboardText; copied != "世界" {
		t.Fatalf("copied %q", copied)
	}
	from, to, selected := session.term.selection.span(session.term.screen.LineNumber(0), session.term.screen.Row(0), 20)
	if !selected || from != 5 || to != 9 {
		t.Fatalf("selection span = %d..%d, %v", from, to, selected)
	}
}

func TestDoubleClickCopiesTheWordAcrossASoftWrap(t *testing.T) {
	state, session, geometry := selectionState()
	state.terminalWordSeparators = "."
	session.term.write([]byte(strings.Repeat(" ", 15) + "testaa.java\r\n" + strings.Repeat("x", 20) + "\r\nnext"))
	for _, test := range []struct {
		at   [2]int
		want string
	}{
		{[2]int{0, 19}, "testaa"},
		{[2]int{1, 0}, "testaa"},
		{[2]int{1, 2}, "java"},
		{[2]int{2, 19}, strings.Repeat("x", 20)},
		{[2]int{3, 0}, "next"},
	} {
		gesture(state, session, geometry, 2, test.at)
		copy := state.Shortcut(gfx.KeyEvent{Target: terminalTestHit(state, session), Modifiers: keymap.Primary, Text: "c"})
		if copy.ClipboardText != test.want {
			t.Errorf("double click at %v copied %q, want %q", test.at, copy.ClipboardText, test.want)
		}
	}
}

func TestWordSeparatorsApplyToDoubleClickAndWordDrag(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("path/to-file other"))
	state.terminalWordSeparators = "-"
	gesture(state, session, geometry, 2, [2]int{0, 1})
	if got := selectedText(session); got != "path/to" {
		t.Fatalf("double click selected %q", got)
	}
	gesture(state, session, geometry, 2, [2]int{0, 1}, [2]int{0, 9})
	if got := selectedText(session); got != "path/to-file" {
		t.Fatalf("word drag selected %q", got)
	}
	state.terminalWordSeparators = "-/"
	gesture(state, session, geometry, 2, [2]int{0, 1})
	if got := selectedText(session); got != "path" {
		t.Fatalf("updated separators selected %q", got)
	}
}

func TestTerminalPointerClampsToTheScreensCurrentRows(t *testing.T) {
	tests := []struct {
		name       string
		x, y       func(terminalGeometry, float32, float32) float32
		wantRow    func(int) int
		wantColumn func(int) int
	}{
		{
			name: "below",
			x: func(geometry terminalGeometry, cellWidth, _ float32) float32 {
				return geometry.left + 2.5*cellWidth
			},
			y: func(geometry terminalGeometry, _, cellHeight float32) float32 {
				return geometry.top + 19.5*cellHeight
			},
			wantRow:    func(rows int) int { return rows - 1 },
			wantColumn: func(int) int { return 2 },
		},
		{
			name: "right",
			x: func(geometry terminalGeometry, cellWidth, _ float32) float32 {
				return geometry.left + 39.5*cellWidth
			},
			y: func(geometry terminalGeometry, _, cellHeight float32) float32 {
				return geometry.top + 1.5*cellHeight
			},
			wantRow:    func(int) int { return 1 },
			wantColumn: func(cols int) int { return cols - 1 },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state, session, _ := selectionState()
			state.viewport = gfx.Size{
				Width:  state.viewport.Width + 24*state.cellWidth,
				Height: state.viewport.Height + 24*state.cellHeight,
			}
			geometry := state.terminalWindowLayout(session.ID)
			hit := terminalTestHit(state, session)
			cols, rows := session.term.screen.Size()

			result := state.Pointer(gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
				X: test.x(geometry, state.cellWidth, state.cellHeight),
				Y: test.y(geometry, state.cellWidth, state.cellHeight), Viewport: state.viewport,
			})

			if !result.Handled {
				t.Fatalf("pointer outside the terminal = %+v", result)
			}
			want := session.term.screen.PointAt(term.Position{
				Row: test.wantRow(rows), Column: test.wantColumn(cols),
			})
			if session.term.selection.anchor != want || !session.term.selection.dragging {
				t.Fatalf("selection anchor = %+v, want %+v", session.term.selection.anchor, want)
			}
		})
	}
}

func TestTerminalPointerReturnsTheOriginForAnEmptyScreen(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.screen.Resize(0, 0)
	position := state.terminalPositionAt(session,
		geometry.left+5*state.cellWidth, geometry.top+3*state.cellHeight)
	if position != (term.Position{}) {
		t.Fatalf("empty screen pointer = %+v", position)
	}
}

func TestTerminalChangesClearASelection(t *testing.T) {
	tests := []struct {
		name   string
		change func(*State, *terminal)
	}{
		{"input", func(_ *State, terminal *terminal) { terminal.shell = &fakeShell{}; terminal.send([]byte("x")) }},
		{"resize", func(state *State, _ *terminal) { state.Resize(gfx.Size{Width: 400, Height: 300}) }},
		{"alternate screen", func(_ *State, terminal *terminal) { terminal.write([]byte("\x1b[?1049h")) }},
		{"reset", func(_ *State, terminal *terminal) { terminal.write([]byte("\x1bc")) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state, session, _ := selectionState()
			session.term.screen.Write([]byte("selected\r\n"))
			session.term.selection.selectRange(
				session.term.screen.PointAt(term.Position{Row: 0, Column: 0}),
				session.term.screen.PointAt(term.Position{Row: 0, Column: 3}),
			)
			test.change(state, session.term)
			if session.term.selection.selected {
				t.Fatal("selection survived the terminal change")
			}
		})
	}
}

func TestOutputKeepsTheSelectionOnItsText(t *testing.T) {
	_, session, _ := selectionState()
	session.term.write([]byte("alpha beta\r\ngamma\r\n"))
	session.term.selection.selectRange(
		session.term.screen.PointAt(term.Position{Row: 0, Column: 0}),
		session.term.screen.PointAt(term.Position{Row: 1, Column: 4}),
	)
	// Output arrives and scrolls the screen: the selection stays on its text
	// instead of being erased with the rows that moved.
	session.term.write([]byte("delta\r\nepsilon\r\nzeta\r\neta\r\ntheta\r\n"))
	if !session.term.selection.selected {
		t.Fatal("output cleared the selection")
	}
	if got := selectedText(session); got != "alpha beta\ngamma" {
		t.Fatalf("selection copied %q after output", got)
	}
}

func TestOutputDoesNotBreakASelectionDrag(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("alpha beta\r\ngamma delta\r\n"))
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 2, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 0, 8, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		X: startX, Y: startY, Viewport: state.viewport,
	})
	// The shell speaks while the button is still held; the drag must go on.
	session.term.write([]byte("one\r\ntwo\r\n"))
	if !session.term.selection.dragging {
		t.Fatal("output ended the drag")
	}
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	if got := selectedText(session); got != "pha bet" {
		t.Fatalf("drag selected %q across output", got)
	}
}

func TestOutputTrimsASelectionTheScrollbackDropped(t *testing.T) {
	_, session, _ := selectionState()
	session.term.screen.SetScrollbackLimit(2)
	session.term.write([]byte("keep\r\ndrop\r\nmore\r\n"))
	session.term.selection.selectRange(
		session.term.screen.PointAt(term.Position{Row: 1, Column: 0}),
		session.term.screen.PointAt(term.Position{Row: 2, Column: 3}),
	)
	for _, line := range []string{"x", "y", "z", "w", "v"} {
		session.term.write([]byte(line + "\r\n"))
	}
	if !session.term.selection.selected || selectedText(session) != "more" {
		t.Fatalf("selection after the start was trimmed = %+v, text %q",
			session.term.selection, selectedText(session))
	}
	// The last line it covered has now left the scrollback too.
	session.term.write([]byte("u\r\n"))
	if session.term.selection.selected {
		t.Fatalf("selection outlived its text: %+v", session.term.selection)
	}
}

func TestTerminalMouseReportingSendsCellEvents(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 1, 2, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 3, 5, state.cellWidth, state.cellHeight)

	down := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		Modifiers: gfx.ModifierControl, X: startX, Y: startY, Viewport: state.viewport,
	})
	if !down.Handled || shell.typed() != "\x1b[<16;3;2M" {
		t.Fatalf("down=%+v input=%q", down, shell.typed())
	}
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Target: hit, Captured: true,
		X: startX, Y: startY, Viewport: state.viewport,
	})
	if shell.typed() != "\x1b[<16;3;2M" {
		t.Fatalf("same-cell motion sent %q", shell.typed())
	}
	move := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Target: hit, Captured: true,
		Modifiers: gfx.ModifierAlt, X: endX, Y: endY, Viewport: state.viewport,
	})
	up := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	if !move.Handled || !up.Handled || shell.typed() != "\x1b[<16;3;2M\x1b[<40;6;4M\x1b[<0;6;4m" {
		t.Fatalf("move=%+v up=%+v input=%q", move, up, shell.typed())
	}
}

func TestTerminalMouseReportingMapsAltAndIgnoresMeta(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1000h\x1b[?1006h"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 1, 2, state.cellWidth, state.cellHeight)

	// Alt/Option sets the xterm Meta bit (+8) on clicks and wheel events.
	altDown := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		Modifiers: gfx.ModifierAlt, X: x, Y: y, Viewport: state.viewport,
	})
	altUp := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		Modifiers: gfx.ModifierAlt, X: x, Y: y, Viewport: state.viewport,
	})
	if !altDown.Handled || !altUp.Handled || shell.typed() != "\x1b[<8;3;2M\x1b[<8;3;2m" {
		t.Fatalf("alt click down=%+v up=%+v input=%q", altDown, altUp, shell.typed())
	}

	shell.input = shell.input[:0]
	altWheel := state.Scroll(gfx.ScrollEvent{
		Target: hit, Modifiers: gfx.ModifierAlt, X: x, Y: y, DeltaY: -1, Viewport: state.viewport,
	})
	if !altWheel.Handled || shell.typed() != "\x1b[<72;3;2M" {
		t.Fatalf("alt wheel=%+v input=%q", altWheel, shell.typed())
	}

	// Super/Command (ModifierMeta) must not set the xterm Alt/Meta bit (+8).
	shell.input = shell.input[:0]
	metaDown := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		Modifiers: gfx.ModifierMeta, X: x, Y: y, Viewport: state.viewport,
	})
	metaUp := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		Modifiers: gfx.ModifierMeta, X: x, Y: y, Viewport: state.viewport,
	})
	if !metaDown.Handled || !metaUp.Handled || shell.typed() != "\x1b[<0;3;2M\x1b[<0;3;2m" {
		t.Fatalf("meta click down=%+v up=%+v input=%q", metaDown, metaUp, shell.typed())
	}

	// Control+Alt combines both modifier bits (16 | 8 = 24).
	shell.input = shell.input[:0]
	ctrlAltDown := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		Modifiers: gfx.ModifierControl | gfx.ModifierAlt, X: x, Y: y, Viewport: state.viewport,
	})
	if !ctrlAltDown.Handled || shell.typed() != "\x1b[<24;3;2M" {
		t.Fatalf("ctrl+alt click=%+v input=%q", ctrlAltDown, shell.typed())
	}
}

func TestTerminalPointerExitReleasesRemoteDragAtLastCell(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 2, 4, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		X: x, Y: y, Viewport: state.viewport,
	})
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerExit, Target: hit, Captured: true})
	if !result.Handled || session.term.mouseButton != term.MouseButtonNone || shell.typed() != "\x1b[<0;5;3M\x1b[<0;5;3m" {
		t.Fatalf("result=%+v button=%d input=%q", result, session.term.mouseButton, shell.typed())
	}
}

func TestShiftBypassesTerminalMouseReportingForSelection(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.write([]byte("alpha beta"))
	session.term.screen.Write([]byte("\x1b[?1003h\x1b[?1006h"))
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 1, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 0, 4, state.cellWidth, state.cellHeight)

	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		Modifiers: gfx.ModifierShift, X: startX, Y: startY, Viewport: state.viewport,
	})
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	if shell.typed() != "" || !session.term.selection.selected {
		t.Fatalf("input=%q selection=%+v", shell.typed(), session.term.selection)
	}
}

func TestTerminalAnyMotionReportsOnlyNewCells(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1003h\x1b[?1015h"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 2, 7, state.cellWidth, state.cellHeight)
	event := gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, X: x, Y: y, Viewport: state.viewport}
	if result := state.Pointer(event); !result.Handled {
		t.Fatalf("motion = %+v", result)
	}
	state.Pointer(event)
	if shell.typed() != "\x1b[67;8;3M" {
		t.Fatalf("input=%q", shell.typed())
	}
}

func TestTerminalMouseWheelPrecedesAlternateScroll(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1049h\x1b[?1007h\x1b[?1002h\x1b[?1006h"))
	x, y := cellPoint(geometry, 2, 7, state.cellWidth, state.cellHeight)
	start := state.terminalFontSize
	// While a program reports the mouse, the primary modifier's wheel is forwarded
	// to it with the xterm modifier bits rather than spent resizing the font, so
	// vim or tmux still see the gesture.
	result := state.Scroll(gfx.ScrollEvent{
		Modifiers: keymap.Primary,
		X:         x, Y: y, DeltaX: state.cellWidth, DeltaY: -state.cellHeight,
		Viewport: state.viewport, Target: terminalTestHit(state, session), Precise: true,
	})
	// The wheel keeps its xterm button codes, with the modifier the platform's
	// primary key stands for. Primary is Command on macOS, which xterm has no bit
	// for; on Windows and Linux it is Control, xterm's 16. Neither is the Alt bit.
	want := "\x1b[<64;8;3M\x1b[<67;8;3M"
	if keymap.Primary == gfx.ModifierControl {
		want = "\x1b[<80;8;3M\x1b[<83;8;3M"
	}
	if !result.Handled || result.Repaint || shell.typed() != want {
		t.Fatalf("result=%+v input=%q, want %q", result, shell.typed(), want)
	}
	// And it is spent on the program, not on the font: the size is where it was.
	if state.terminalFontSize != start {
		t.Fatalf("a reported wheel resized the font to %v, want %v", state.terminalFontSize, start)
	}
}

func TestShiftWheelBypassesMouseReportingForScrollback(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	for line := 0; line < 20; line++ {
		session.term.screen.Write([]byte("line\r\n"))
	}
	session.term.screen.Write([]byte("\x1b[?1003h\x1b[?1006h"))
	x, y := cellPoint(geometry, 2, 7, state.cellWidth, state.cellHeight)
	result := state.Scroll(gfx.ScrollEvent{
		Modifiers: gfx.ModifierShift,
		X:         x, Y: y, DeltaY: -state.cellHeight,
		Viewport: state.viewport, Target: terminalTestHit(state, session), Precise: true,
	})
	if !result.Handled || !result.Repaint || shell.typed() != "" || session.term.screen.ViewOffset() != 1 {
		t.Fatalf("result=%+v input=%q offset=%d", result, shell.typed(), session.term.screen.ViewOffset())
	}
}

func TestCopyOnSelectCopiesWhenTheMouseLetsGo(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("alpha beta\r\n"))
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 0, 4, state.cellWidth, state.cellHeight)
	drag := func() gfx.EventResult {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
		return state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	}

	if result := drag(); result.ClipboardText != "" {
		t.Fatalf("a selection was copied without the setting: %q", result.ClipboardText)
	}
	state.terminalCopyOnSelect = true
	if result := drag(); result.ClipboardText != "alpha" {
		t.Fatalf("selected text copied as %q", result.ClipboardText)
	}
	x, y := cellPoint(geometry, 0, 7, state.cellWidth, state.cellHeight)
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hit, X: x, Y: y, Viewport: state.viewport})
	if result.ClipboardText != "beta" {
		t.Fatalf("a double-clicked word copied as %q", result.ClipboardText)
	}
	// A click that selects nothing leaves the clipboard alone.
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
	result = state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: startX, Y: startY, Viewport: state.viewport})
	if result.ClipboardText != "" {
		t.Fatalf("a plain click copied %q", result.ClipboardText)
	}
}

func TestMiddleClickUsesPlatformPasteSource(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?2004h"))
	state.options.ClipboardText = func() (string, error) { return "CLIPBOARD_TEST", nil }
	primaryRead := false
	state.options.PrimarySelection = func() (string, error) { primaryRead = true; return "PRIMARY_TEST", nil }
	state.terminalMenu.open = true
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)

	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
	})

	if !result.Handled || !result.Repaint {
		t.Fatalf("middle click = %+v", result)
	}
	want := "\x1b[200~CLIPBOARD_TEST\x1b[201~"
	if runtime.GOOS == "linux" {
		want = "\x1b[200~PRIMARY_TEST\x1b[201~"
	}
	if got := shell.typed(); got != want {
		t.Fatalf("middle click pasted %q, want %q", got, want)
	}
	if primaryRead != (runtime.GOOS == "linux") {
		t.Fatalf("PRIMARY read = %v on %s", primaryRead, runtime.GOOS)
	}
	if state.terminalMenu.open {
		t.Fatal("middle click opened the terminal menu")
	}
}

func TestMiddleClickPasteOffDoesNotPaste(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?2004h"))
	state.terminalMiddleClick = terminalMiddleClickOff
	clipboardRead, primaryRead := false, false
	state.options.ClipboardText = func() (string, error) { clipboardRead = true; return "CLIPBOARD_TEST", nil }
	state.options.PrimarySelection = func() (string, error) { primaryRead = true; return "PRIMARY_TEST", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)

	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
	})

	if !result.Handled {
		t.Fatalf("middle click off = %+v, want handled", result)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("middle click pasted %q with paste off", got)
	}
	if clipboardRead || primaryRead {
		t.Fatalf("middle click read a paste source with paste off: clipboard=%v primary=%v", clipboardRead, primaryRead)
	}
	if state.terminalMenu.open {
		t.Fatal("middle click opened the terminal menu")
	}
}

func TestMiddleClickPasteOffStillReachesMouseReportingProgram(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	state.terminalMiddleClick = terminalMiddleClickOff
	state.options.ClipboardText = func() (string, error) { return "ls -la", nil }
	state.options.PrimarySelection = func() (string, error) { return "ls -la", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	hit := terminalTestHit(state, session)

	down := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: hit, X: x, Y: y, Viewport: state.viewport})
	up := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonMiddle, Target: hit, X: x, Y: y, Viewport: state.viewport, Captured: true})

	if !down.Handled || !up.Handled {
		t.Fatalf("middle click = down %+v, up %+v", down, up)
	}
	if got, want := shell.typed(), "\x1b[<1;4;1M\x1b[<1;4;1m"; got != want {
		t.Fatalf("middle click sent %q, want %q", got, want)
	}
}

func TestMiddleClickMenuOpensTerminalMenuWithoutClipboardOrPointerUpClose(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.terminalMiddleClick = terminalMiddleClickMenu
	clipboardRead, primaryRead := false, false
	state.options.ClipboardText = func() (string, error) { clipboardRead = true; return "clipboard", nil }
	state.options.PrimarySelection = func() (string, error) { primaryRead = true; return "primary", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	hit := terminalTestHit(state, session)

	down := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: hit, X: x, Y: y, Viewport: state.viewport})
	if !down.Handled || !down.Repaint || !state.terminalMenu.open {
		t.Fatalf("middle menu down = %+v, menu=%v", down, state.terminalMenu.open)
	}
	if clipboardRead || primaryRead || len(shell.input) != 0 {
		t.Fatalf("middle menu touched paste sources: clipboard=%v primary=%v input=%q", clipboardRead, primaryRead, shell.input)
	}
	up := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonMiddle, Target: hit, Captured: true, X: x, Y: y, Viewport: state.viewport})
	if !up.Handled || !state.terminalMenu.open {
		t.Fatalf("middle menu up = %+v, menu=%v", up, state.terminalMenu.open)
	}
}

func TestMiddleClickTerminalMenuDismissBackdropRealWindow(t *testing.T) {
	for _, action := range []terminalMiddleClickAction{terminalMiddleClickPaste, terminalMiddleClickMenu, terminalMiddleClickOff} {
		t.Run(string(action), func(t *testing.T) {
			state, session, geometry := selectionState()
			state.terminalMiddleClick = action
			reads := 0
			state.options.ClipboardText = func() (string, error) { reads++; return "clipboard", nil }
			state.options.PrimarySelection = func() (string, error) { reads++; return "primary", nil }
			x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
			if !state.terminalMenu.open {
				t.Fatal("right click did not open the terminal menu")
			}
			state.viewport = gfx.Size{Width: 1280, Height: 900}
			view, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Motty", Width: 1280, Height: 900, Tree: Tree(), Paint: state.Paint,
				OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
			}), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			if err := view.Driver().Paint(); err != nil {
				t.Fatal(err)
			}
			if err := view.Driver().ClickButton(1200, 850, gfx.PointerButtonMiddle); err != nil {
				t.Fatal(err)
			}
			if state.terminalMenu.open || reads != 0 {
				t.Fatalf("outside middle click left menu=%v or read clipboard %d times", state.terminalMenu.open, reads)
			}
		})
	}
}

func TestShiftMiddleClickMenuOverridesMouseReporting(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	state.terminalMiddleClick = terminalMiddleClickMenu
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	hit := terminalTestHit(state, session)

	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: hit, X: x, Y: y, Viewport: state.viewport})
	if state.terminalMenu.open || !strings.Contains(string(shell.input), "\x1b[<1;") {
		t.Fatalf("ordinary middle click did not report to the program: menu=%v input=%q", state.terminalMenu.open, shell.input)
	}
	shell.input = nil
	state.terminalMenu.open = false
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Modifiers: gfx.ModifierShift, Target: hit, X: x, Y: y, Viewport: state.viewport})
	if !result.Handled || !state.terminalMenu.open || len(shell.input) != 0 {
		t.Fatalf("Shift+middle click did not open menu: result=%+v menu=%v input=%q", result, state.terminalMenu.open, shell.input)
	}
}

func TestMiddleClickEmptyPrimaryDoesNotPasteClipboard(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY paste is Linux-specific")
	}
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "CLIPBOARD_TEST", nil }
	state.options.PrimarySelection = func() (string, error) { return "", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
	if got := shell.typed(); got != "" {
		t.Fatalf("empty PRIMARY pasted %q", got)
	}
}

func TestMiddleClickUnavailablePrimaryDoesNotPasteClipboard(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY paste is Linux-specific")
	}
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "CLIPBOARD_TEST", nil }
	state.options.PrimarySelection = func() (string, error) { return "", app.ErrUnsupported }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
	if got := shell.typed(); got != "" {
		t.Fatalf("unavailable PRIMARY pasted %q", got)
	}
}

func TestMiddleClickMissingPrimaryProviderDoesNotPasteClipboard(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY paste is Linux-specific")
	}
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "CLIPBOARD_TEST", nil }
	state.options.PrimarySelection = nil
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
	if got := shell.typed(); got != "" {
		t.Fatalf("missing PRIMARY provider pasted %q", got)
	}
}

func TestTerminalSelectionDoesNotPublishPrimaryOffLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("non-Linux clipboard behavior")
	}
	state, session, geometry := selectionState()
	session.term.write([]byte("alpha beta"))
	state.options.SetPrimarySelection = func(string) error { t.Fatal("published Linux PRIMARY on a non-Linux platform"); return nil }
	hit := terminalTestHit(state, session)
	x0, y := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	x1, _ := cellPoint(geometry, 0, 4, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: x0, Y: y, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, Captured: true, X: x1, Y: y, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x1, Y: y, Viewport: state.viewport})
}

func TestMiddleClickPrimaryUsesMultilinePasteReview(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY paste is Linux-specific")
	}
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "clipboard one", nil }
	state.options.PrimarySelection = func() (string, error) { return "primary one\nprimary two", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
	if state.modal != modalPasteReview || shell.typed() != "" {
		t.Fatalf("PRIMARY paste modal=%v input=%q", state.modal, shell.typed())
	}
}

func TestTerminalSelectionsPublishPrimaryIndependentlyOfCopySetting(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY publication is Linux-specific")
	}
	for _, copyOnSelect := range []bool{false, true} {
		t.Run(fmt.Sprintf("copy-on-select-%v", copyOnSelect), func(t *testing.T) {
			state, session, geometry := selectionState()
			session.term.write([]byte("alpha beta"))
			state.terminalCopyOnSelect = copyOnSelect
			var primary string
			state.options.SetPrimarySelection = func(value string) error { primary = value; return nil }
			hit := terminalTestHit(state, session)
			x0, y := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
			x1, _ := cellPoint(geometry, 0, 4, state.cellWidth, state.cellHeight)
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: x0, Y: y, Viewport: state.viewport})
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, Captured: true, X: x1, Y: y, Viewport: state.viewport})
			result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x1, Y: y, Viewport: state.viewport})
			if primary != "alpha" {
				t.Fatalf("PRIMARY = %q, want alpha", primary)
			}
			if copyOnSelect && result.ClipboardText != "alpha" {
				t.Fatalf("CLIPBOARD copy result = %q, want alpha", result.ClipboardText)
			}
			if !copyOnSelect && result.ClipboardText != "" {
				t.Fatalf("selection changed CLIPBOARD to %q", result.ClipboardText)
			}
		})
	}
}

func TestTerminalPrimaryOwnershipSurvivesUnrelatedEmptySelections(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY publication is Linux-specific")
	}
	group := NewGroup()
	var primary string
	setPrimary := func(value string) error {
		primary = value
		return nil
	}
	firstWindow := &State{options: Options{Group: group, SetPrimarySelection: setPrimary}}
	secondWindow := &State{options: Options{Group: group, SetPrimarySelection: setPrimary}}
	firstPane, emptyPane, secondWindowTerminal := newTerminal(20, 5), newTerminal(20, 5), newTerminal(20, 5)
	firstPane.write([]byte("pane A"))
	secondWindowTerminal.write([]byte("window B"))
	firstPane.selection.selectRange(term.Point{Line: 0, Column: 0}, term.Point{Line: 0, Column: 5})
	secondWindowTerminal.selection.selectRange(term.Point{Line: 0, Column: 0}, term.Point{Line: 0, Column: 7})

	firstWindow.publishTerminalPrimary(firstPane)
	firstWindow.publishTerminalPrimary(emptyPane)
	if primary != "pane A" {
		t.Fatalf("an empty pane replaced PRIMARY with %q", primary)
	}

	secondWindow.publishTerminalPrimary(secondWindowTerminal)
	firstPane.selection.clear()
	firstWindow.publishTerminalPrimary(firstPane)
	if primary != "window B" {
		t.Fatalf("a previous owner cleared the newer PRIMARY selection: %q", primary)
	}

	secondWindowTerminal.selection.clear()
	secondWindow.publishTerminalPrimary(secondWindowTerminal)
	if primary != "" {
		t.Fatalf("the current owner did not release PRIMARY: %q", primary)
	}
}

func TestDoubleTripleBlockAndShiftSelectionsPublishPrimary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PRIMARY publication is Linux-specific")
	}
	for _, kind := range []string{"double", "triple", "block", "shift"} {
		t.Run(kind, func(t *testing.T) {
			state, session, geometry := selectionState()
			session.term.write([]byte("alpha beta\r\ngamma delta"))
			var primary string
			state.options.SetPrimarySelection = func(value string) error { primary = value; return nil }
			hit := terminalTestHit(state, session)
			at := func(row, col int) (float32, float32) {
				return cellPoint(geometry, row, col, state.cellWidth, state.cellHeight)
			}
			switch kind {
			case "double", "triple":
				x, y := at(0, 1)
				clicks := 2
				want := "alpha"
				if kind == "triple" {
					clicks, want = 3, "alpha beta"
				}
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks, Target: hit, X: x, Y: y, Viewport: state.viewport})
				if primary != want {
					t.Fatalf("PRIMARY = %q, want %q", primary, want)
				}
			case "block":
				x0, y0 := at(0, 0)
				x1, y1 := at(1, 2)
				mods := terminalBlockModifiers()
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: mods, Target: hit, X: x0, Y: y0, Viewport: state.viewport})
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: mods, Target: hit, Captured: true, X: x1, Y: y1, Viewport: state.viewport})
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: mods, Target: hit, Captured: true, X: x1, Y: y1, Viewport: state.viewport})
				if primary != "alp\ngam" {
					t.Fatalf("PRIMARY block = %q", primary)
				}
			case "shift":
				x0, y := at(0, 0)
				x1, _ := at(0, 4)
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: x0, Y: y, Viewport: state.viewport})
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, Captured: true, X: x1, Y: y, Viewport: state.viewport})
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x1, Y: y, Viewport: state.viewport})
				x2, y2 := at(1, 1)
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: gfx.ModifierShift, Target: hit, X: x2, Y: y2, Viewport: state.viewport})
				if primary != "alpha beta\nga" {
					t.Fatalf("PRIMARY after Shift extension = %q", primary)
				}
			}
		})
	}
}

func TestMiddleClickWithTerminalMouseReporting(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	state.options.ClipboardText = func() (string, error) { return "ls -la", nil }
	state.options.PrimarySelection = func() (string, error) { return "ls -la", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)

	down := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
	})
	up := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonMiddle,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
		Captured: true,
	})

	if !down.Handled || !up.Handled {
		t.Fatalf("middle click = down %+v, up %+v", down, up)
	}
	if got, want := shell.typed(), "\x1b[<1;4;1M\x1b[<1;4;1m"; got != want {
		t.Fatalf("middle click sent %q, want %q", got, want)
	}
}

func TestShiftMiddleClickPastesWithTerminalMouseReporting(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	state.options.ClipboardText = func() (string, error) { return "ls -la", nil }
	state.options.PrimarySelection = func() (string, error) { return "ls -la", nil }
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)

	down := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Modifiers: gfx.ModifierShift,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
	})
	up := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonMiddle, Modifiers: gfx.ModifierShift,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
		Captured: true,
	})

	if !down.Handled || !down.Repaint || !up.Handled {
		t.Fatalf("shift middle click = down %+v, up %+v", down, up)
	}
	if got, want := shell.typed(), "ls -la"; got != want {
		t.Fatalf("shift middle click sent %q, want %q", got, want)
	}
}

func TestRightClickPastesOnlyWhenChosenAndShiftKeepsTheMenu(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "ls -la", nil }
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	rightClick := func(modifiers gfx.Modifiers) {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
	}

	rightClick(0)
	if !state.terminalMenu.open || len(shell.input) != 0 {
		t.Fatalf("by default a right click opens the menu: open=%v input=%q", state.terminalMenu.open, shell.input)
	}
	state.terminalMenu.open = false

	state.terminalRightClickPaste = true
	rightClick(0)
	if state.terminalMenu.open || string(shell.input) != "ls -la" {
		t.Fatalf("right click did not paste: open=%v input=%q", state.terminalMenu.open, shell.input)
	}
	rightClick(gfx.ModifierShift)
	if !state.terminalMenu.open {
		t.Fatal("Shift+right click no longer reaches the menu")
	}
}

// A program that tracks the mouse (herdr, vim, tmux) owns the right button: its
// own right-click menu must still open, so "Right-click to paste" must not take
// the press from it even with the setting on. The setting pastes only when the
// program leaves the mouse to the terminal.
func TestRightClickOnAMouseTrackingProgramReachesTheProgram(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "ls -la", nil }
	state.terminalRightClickPaste = true
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	if session.term.screen.Modes().Mouse == term.MouseOff {
		t.Fatal("the fixture did not turn on mouse reporting")
	}
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	if result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
	}); !result.Handled {
		t.Fatalf("right click was not handled: %+v", result)
	}
	got := shell.typed()
	if strings.Contains(got, "ls -la") || !strings.Contains(got, "\x1b[<") {
		t.Fatalf("right click in a mouse-tracking program sent %q, want a mouse report, not the paste", got)
	}
}

// With the setting off, the press still belongs to a program that asked for the
// mouse, so it is reported rather than pasted.
func TestRightClickReportsToTheProgramWhenPasteIsOff(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.ClipboardText = func() (string, error) { return "ls -la", nil }
	state.terminalRightClickPaste = false
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
	})
	if got := shell.typed(); got == "ls -la" || !strings.Contains(got, "\x1b[<") {
		t.Fatalf("right click with paste off sent %q, want a mouse report", got)
	}
}

func TestRightClickCopiesTheSelectionAndTheNextOnePastes(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("hello world"))
	session.term.selection.selectRange(
		session.term.screen.PointAt(term.Position{Row: 0, Column: 0}),
		session.term.screen.PointAt(term.Position{Row: 0, Column: 4}),
	)
	clipboard := "paste"
	state.options.SetClipboardText = func(value string) error { clipboard = value; return nil }
	state.options.ClipboardText = func() (string, error) { return clipboard, nil }
	state.terminalRightClickPaste = true
	x, y := cellPoint(geometry, 0, 8, state.cellWidth, state.cellHeight)
	click := func(modifiers gfx.Modifiers) {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Modifiers: modifiers,
			Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
	}
	click(0)
	if clipboard != "hello" || len(shell.input) != 0 || state.terminalMenu.open {
		t.Fatalf("selected right click: clipboard=%q input=%q menu=%v", clipboard, shell.input, state.terminalMenu.open)
	}
	if session.term.selection.selected {
		t.Fatal("the copy left the selection behind, so the next right click would copy again instead of pasting")
	}
	click(0)
	if string(shell.input) != "hello" {
		t.Fatalf("the second right click did not paste the copy: input=%q", shell.input)
	}
	click(gfx.ModifierShift)
	if !state.terminalMenu.open || string(shell.input) != "hello" {
		t.Fatalf("Shift+right click did not open the menu: menu=%v input=%q", state.terminalMenu.open, shell.input)
	}
}

func TestRightClickPastesAtOnceWithCopyOnSelect(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.write([]byte("alpha beta\r\n"))
	clipboard := ""
	state.options.SetClipboardText = func(value string) error { clipboard = value; return nil }
	state.options.ClipboardText = func() (string, error) { return clipboard, nil }
	state.terminalRightClickPaste, state.terminalCopyOnSelect = true, true
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, 0, 4, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	clipboard = result.ClipboardText
	rightClick := func() {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hit, X: endX, Y: endY, Viewport: state.viewport})
	}
	rightClick()
	if clipboard != "alpha" || string(shell.input) != "alpha" || session.term.selection.selected {
		t.Fatalf("one right click: clipboard=%q input=%q selected=%v", clipboard, shell.input, session.term.selection.selected)
	}

	// Text copied elsewhere after the selection was made is what the user
	// means to paste; the right-click must not copy the selection over it.
	shell.input = nil
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: endX, Y: endY, Viewport: state.viewport})
	clipboard = "from elsewhere"
	rightClick()
	if clipboard != "from elsewhere" || string(shell.input) != "from elsewhere" {
		t.Fatalf("right click recopied the selection: clipboard=%q input=%q", clipboard, shell.input)
	}
}

func TestRightClickCopyKeepsTheSelectionWhenTheClipboardFails(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.screen.Write([]byte("hello world"))
	session.term.selection.selectRange(
		session.term.screen.PointAt(term.Position{Row: 0, Column: 0}),
		session.term.screen.PointAt(term.Position{Row: 0, Column: 4}),
	)
	state.options.SetClipboardText = func(string) error { return errors.New("clipboard busy") }
	state.options.ClipboardText = func() (string, error) { return "paste", nil }
	state.terminalRightClickPaste = true
	x, y := cellPoint(geometry, 0, 8, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport})
	if !session.term.selection.selected || state.status != "clipboard busy" {
		t.Fatalf("failed copy: selected=%v status=%q", session.term.selection.selected, state.status)
	}
	if len(shell.input) != 0 || state.terminalMenu.open {
		t.Fatalf("failed copy pasted or opened the menu: input=%q menu=%v", shell.input, state.terminalMenu.open)
	}
}

func fillHistory(t *testing.T, terminal *terminal, lines int) {
	t.Helper()
	for line := 0; line < lines; line++ {
		terminal.write([]byte(fmt.Sprintf("line %02d\r\n", line)))
	}
}

// A frame arrives when the compositor has one, not exactly on the interval the
// drag asked for. A frame a millisecond early must not cost a whole step, or a
// drag held at the edge scrolls at half the rate it asked for.
func TestFramesArrivingEarlyDoNotHalveTheDragScrollRate(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := session.term
	fillHistory(t, terminal, 300)
	terminal.screen.Scroll(200)
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: x, Y: y, Viewport: state.viewport})
	// Just below the grid: one line per interval, so the count of lines is the
	// rate the pointer asked for.
	belowY := geometry.top + 5*state.cellHeight + state.cellHeight/2
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x, Y: belowY, Viewport: state.viewport})
	if lines := terminal.selection.edge.lines; lines != 1 {
		t.Fatalf("a pointer just below the grid asks for %d lines per step", lines)
	}
	before := terminal.screen.ViewOffset()
	const frames = 21
	var at time.Duration
	for range frames {
		at += selectionScrollInterval - time.Millisecond
		state.stepSelectionScroll(terminal, at)
	}
	if scrolled := before - terminal.screen.ViewOffset(); scrolled < frames-2 {
		t.Fatalf("%d frames %v apart scrolled %d lines", frames, selectionScrollInterval-time.Millisecond, scrolled)
	}
}

func TestDraggingBelowTheGridScrollsAndSelectsHistory(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := session.term
	fillHistory(t, terminal, 30)
	terminal.screen.Scroll(20)
	var primary string
	state.options.SetPrimarySelection = func(value string) error { primary = value; return nil }
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
	first := terminal.screen.RowText(0)

	belowY := geometry.top + 5*state.cellHeight + 3*state.cellHeight
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: startX, Y: belowY, Viewport: state.viewport})
	if terminal.selection.edge.direction != -1 {
		t.Fatalf("a pointer below the grid does not ask to scroll: %+v", terminal.selection.edge)
	}
	before := terminal.screen.ViewOffset()
	for step := 1; step <= 3; step++ {
		state.stepSelectionScroll(terminal, time.Duration(step)*selectionScrollInterval)
	}
	if runtime.GOOS == "linux" && primary != terminal.selection.text(terminal.screen) {
		t.Fatalf("auto-scrolled selection PRIMARY = %q, want %q", primary, terminal.selection.text(terminal.screen))
	}
	if terminal.screen.ViewOffset() >= before {
		t.Fatalf("view stayed at %d", terminal.screen.ViewOffset())
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: startX, Y: belowY, Viewport: state.viewport})

	if terminal.selection.edge.direction != 0 {
		t.Fatal("releasing the button left the auto-scroll armed")
	}
	copied := state.Shortcut(gfx.KeyEvent{Target: hit, Modifiers: keymap.Primary, Text: "c"}).ClipboardText
	if !strings.HasPrefix(copied, strings.TrimSpace(first)) || strings.Count(copied, "\n") < 8 {
		t.Fatalf("selection covers only %q", copied)
	}
}

func TestInterruptedDragDoesNotSelectTextAboveItsFocus(t *testing.T) {
	for _, steps := range []int{0, 3} {
		t.Run(fmt.Sprintf("scrolled_%d", steps), func(t *testing.T) {
			state, session, geometry := selectionState()
			terminal := session.term
			fillHistory(t, terminal, 30)
			terminal.screen.Scroll(20)
			hit := terminalTestHit(state, session)
			startRow := 1
			if steps == 0 {
				startRow = 3
			}
			startX, startY := cellPoint(geometry, startRow, 0, state.cellWidth, state.cellHeight)
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: startX, Y: startY, Viewport: state.viewport})
			belowY := geometry.top + 8*state.cellHeight
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: startX, Y: belowY, Viewport: state.viewport})
			for step := 1; step <= steps; step++ {
				state.stepSelectionScroll(terminal, time.Duration(step)*selectionScrollInterval)
			}
			want := terminal.selection.text(terminal.screen)
			if want == "" {
				t.Fatal("drag did not select text")
			}
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerExit, Target: hit, Captured: true, X: -1, Y: -1, Viewport: state.viewport})
			if got := terminal.selection.text(terminal.screen); got != want {
				t.Fatalf("losing the pointer changed the selection from %q to %q", want, got)
			}
			if terminal.selection.dragging || terminal.selection.edge.direction != 0 {
				t.Fatalf("interrupted drag still active: %+v", terminal.selection)
			}
		})
	}
}

func TestDraggingAboveTheGridScrollsBackIntoHistory(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := session.term
	fillHistory(t, terminal, 30)
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 4, 0, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, X: x, Y: y, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x, Y: geometry.top - 2*state.cellHeight, Viewport: state.viewport})
	for step := 1; step <= 2; step++ {
		state.stepSelectionScroll(terminal, time.Duration(step)*selectionScrollInterval)
	}
	if terminal.screen.ViewOffset() == 0 {
		t.Fatal("view did not scroll back")
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x, Y: geometry.top - 2*state.cellHeight, Viewport: state.viewport})
	copied := terminal.selection.text(terminal.screen)
	if strings.Count(copied, "\n") < 4 {
		t.Fatalf("selection lost the rows scrolled past: %q", copied)
	}
}

func TestDraggingInsideTheActiveGridDoesNotArmAutoScroll(t *testing.T) {
	state, session, geometry := selectionState()
	terminal := session.term
	fillHistory(t, terminal, 30)
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 0, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		X: x, Y: y, Viewport: state.viewport,
	})
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: x + state.cellWidth, Y: y, Viewport: state.viewport,
	})
	if terminal.selection.edge.direction != 0 {
		t.Fatalf("a pointer inside the active grid armed auto-scroll: %+v", terminal.selection.edge)
	}
}

func TestScrollingKeepsTheSelectionOnItsText(t *testing.T) {
	state, session, _ := selectionState()
	terminal := session.term
	fillHistory(t, terminal, 30)
	terminal.selection.selectRange(
		terminal.screen.PointAt(term.Position{Row: 1}),
		terminal.screen.PointAt(term.Position{Row: 2, Column: 5}),
	)
	want := terminal.selection.text(terminal.screen)
	state.Scroll(gfx.ScrollEvent{DeltaY: -3 * state.cellHeight})
	if !terminal.selection.selected || terminal.selection.text(terminal.screen) != want {
		t.Fatalf("scrolling changed the selection: %q, want %q", terminal.selection.text(terminal.screen), want)
	}
}

// macOS reports a slow notch of a classic mouse wheel as a fraction of a line,
// which is a few pixels once scaled: every notch must still move a row.
func TestSlowMouseWheelNotchScrollsOneTerminalRow(t *testing.T) {
	state, session, geometry := selectionState()
	for line := 0; line < 40; line++ {
		session.term.screen.Write([]byte("line\r\n"))
	}
	x, y := cellPoint(geometry, 2, 7, state.cellWidth, state.cellHeight)
	for notch := 1; notch <= 3; notch++ {
		state.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: -1, Viewport: state.viewport, Target: terminalTestHit(state, session)})
		if got := session.term.screen.ViewOffset(); got != notch {
			t.Fatalf("after %d slow notches the view is %d rows back", notch, got)
		}
	}
}

func TestShiftClickStretchesTheSelectionFromTheLastClick(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("alpha beta\r\ngamma delta\r\n"))
	hit := terminalTestHit(state, session)
	press := func(row, column int, modifiers gfx.Modifiers) {
		x, y := cellPoint(geometry, row, column, state.cellWidth, state.cellHeight)
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, Modifiers: modifiers, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, Modifiers: modifiers, X: x, Y: y, Viewport: state.viewport})
	}
	copied := func() string {
		return state.Shortcut(gfx.KeyEvent{Target: hit, Modifiers: keymap.Primary, Text: "c"}).ClipboardText
	}

	// With nothing selected, Shift-click goes from the place last clicked.
	press(0, 2, 0)
	if session.term.selection.selected {
		t.Fatal("a plain click selected something")
	}
	press(1, 4, gfx.ModifierShift)
	if got := copied(); got != "pha beta\ngamma" {
		t.Fatalf("from the last click = %q", got)
	}
	// With a selection, the end nearer the click moves and the far one stays.
	press(1, 1, gfx.ModifierShift)
	if got := copied(); got != "pha beta\nga" {
		t.Fatalf("shrunk at the end = %q", got)
	}
	press(0, 7, gfx.ModifierShift)
	if got := copied(); got != "eta\nga" {
		t.Fatalf("moved the start = %q", got)
	}
	press(0, 0, gfx.ModifierShift)
	if got := copied(); got != "alpha beta\nga" {
		t.Fatalf("grown at the start = %q", got)
	}
}

func TestShiftClickWithoutAnythingToExtendDoesNothing(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("alpha beta\r\n"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, Modifiers: gfx.ModifierShift, X: x, Y: y, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, Modifiers: gfx.ModifierShift, X: x, Y: y, Viewport: state.viewport})
	if session.term.selection.selected {
		t.Fatalf("selection = %+v", session.term.selection)
	}
}

// press, drag and release drive one gesture the way the runtime delivers it: a
// press with its click count, moves captured by the press, then the release.
func gesture(state *State, session *Session, geometry terminalGeometry, clicks int, down [2]int, moves ...[2]int) {
	hit := terminalTestHit(state, session)
	at := func(cell [2]int) (float32, float32) {
		return cellPoint(geometry, cell[0], cell[1], state.cellWidth, state.cellHeight)
	}
	x, y := at(down)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks, Target: hit, X: x, Y: y, Viewport: state.viewport})
	last := down
	for _, cell := range moves {
		x, y = at(cell)
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x, Y: y, Viewport: state.viewport})
		last = cell
	}
	x, y = at(last)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true, X: x, Y: y, Viewport: state.viewport})
}

func selectedText(session *Session) string {
	return session.term.selection.text(session.term.screen)
}

func TestDoubleClickThenDragGrowsTheSelectionByWholeWords(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("one two three four\r\n"))

	gesture(state, session, geometry, 2, [2]int{0, 5})
	if got := selectedText(session); got != "two" {
		t.Fatalf("double click selected %q", got)
	}
	// Pressing inside the word and dragging forward ends on the word under the pointer.
	gesture(state, session, geometry, 2, [2]int{0, 5}, [2]int{0, 9})
	if got := selectedText(session); got != "two three" {
		t.Fatalf("forward drag selected %q", got)
	}
	// Dragging backward keeps the clicked word and takes the word before it.
	gesture(state, session, geometry, 2, [2]int{0, 9}, [2]int{0, 5}, [2]int{0, 1})
	if got := selectedText(session); got != "one two three" {
		t.Fatalf("backward drag selected %q", got)
	}
	// Coming back to the clicked word shrinks to just it.
	gesture(state, session, geometry, 2, [2]int{0, 9}, [2]int{0, 1}, [2]int{0, 10})
	if got := selectedText(session); got != "three" {
		t.Fatalf("returning to the clicked word selected %q", got)
	}
}

func TestTripleClickSelectsTheWholeLineAndDragsByLines(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("first line\r\nsecond line\r\nthird line\r\n"))

	gesture(state, session, geometry, 3, [2]int{1, 3})
	if got := selectedText(session); got != "second line" {
		t.Fatalf("triple click selected %q", got)
	}
	gesture(state, session, geometry, 3, [2]int{1, 3}, [2]int{2, 0})
	if got := selectedText(session); got != "second line\nthird line" {
		t.Fatalf("drag down selected %q", got)
	}
	gesture(state, session, geometry, 3, [2]int{1, 3}, [2]int{0, 9})
	if got := selectedText(session); got != "first line\nsecond line" {
		t.Fatalf("drag up selected %q", got)
	}
}

func TestTripleClickTakesEveryRowOfASoftWrappedLine(t *testing.T) {
	state, session, geometry := selectionState()
	// 45 characters at 20 columns wrap onto three rows; the next line is separate.
	long := strings.Repeat("0123456789", 4) + "abcde"
	session.term.write([]byte(long + "\r\nnext\r\n"))

	gesture(state, session, geometry, 3, [2]int{1, 4})
	if got := selectedText(session); got != long {
		t.Fatalf("triple click on a wrapped row selected %q, want the whole logical line", got)
	}
}

// A program killed before it could restore its modes must not leave them on the
// shell's prompt: moving the pointer would type escape sequences at the prompt,
// and the wheel would walk the line editor's history instead of the scrollback.
// The owning shell's prompt marker is where the terminal is taken back.
func TestTheOwnersPromptTakesBackTheModesAKilledProgramLeft(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	screen := session.term.screen
	screen.SetPromptToken("tok")
	for line := 0; line < 20; line++ {
		screen.Write([]byte("line\r\n"))
	}
	// A prompt, then a full-screen program arming the modes it wants.
	screen.Write([]byte("\x1b]133;A;motty=tok\a$ \x1b]133;B;motty=tok\a\x1b]133;C;motty=tok\a"))
	screen.Write([]byte("\x1b[?1049h\x1b[?1003h\x1b[?1006h"))
	// It is killed: no teardown arrives, and its modes are still armed.
	if modes := screen.Modes(); !modes.AltScreen || modes.Mouse != term.MouseAny {
		t.Fatalf("the program's modes were not taken: %+v", modes)
	}
	screen.Write([]byte("\x1b]133;D;130;motty=tok\a\x1b]133;A;motty=tok\a$ \x1b]133;B;motty=tok\a"))

	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 2, 7, state.cellWidth, state.cellHeight)
	if result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, X: x, Y: y, Target: hit, Viewport: state.viewport,
	}); shell.typed() != "" {
		t.Fatalf("moving the pointer at the prompt typed %q (result=%+v)", shell.typed(), result)
	}
	result := state.Scroll(gfx.ScrollEvent{
		X: x, Y: y, DeltaY: -state.cellHeight,
		Viewport: state.viewport, Target: hit, Precise: true,
	})
	if !result.Handled || !result.Repaint || shell.typed() != "" || screen.ViewOffset() == 0 {
		t.Fatalf("wheel at the prompt: result=%+v input=%q offset=%d", result, shell.typed(), screen.ViewOffset())
	}
}

func TestAPlainClickAfterAWordSelectionGoesBackToCells(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("one two three\r\n"))

	gesture(state, session, geometry, 2, [2]int{0, 5})
	gesture(state, session, geometry, 1, [2]int{0, 0}, [2]int{0, 5})
	if got := selectedText(session); got != "one tw" {
		t.Fatalf("a cell drag after a word selection selected %q", got)
	}
}

// blockGesture drags from down to the last move with modifiers held and
// releases there, the way a block selection is drawn.
func blockGesture(state *State, session *Session, geometry terminalGeometry, modifiers gfx.Modifiers, down [2]int, moves ...[2]int) {
	hit := terminalTestHit(state, session)
	at := func(cell [2]int) (float32, float32) {
		return cellPoint(geometry, cell[0], cell[1], state.cellWidth, state.cellHeight)
	}
	x, y := at(down)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Modifiers: modifiers,
		Target: hit, X: x, Y: y, Viewport: state.viewport,
	})
	last := down
	for _, cell := range moves {
		x, y = at(cell)
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Captured: true, Modifiers: modifiers,
			Target: hit, X: x, Y: y, Viewport: state.viewport,
		})
		last = cell
	}
	x, y = at(last)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Captured: true, Modifiers: modifiers,
		Target: hit, X: x, Y: y, Viewport: state.viewport,
	})
}

func TestBlockDragSelectsTheRectangleAndCopiesIt(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("name    value\r\nalpha   1234\r\nbeta    5678\r\n"))
	blockGesture(state, session, geometry, terminalBlockModifiers(), [2]int{0, 8}, [2]int{1, 10}, [2]int{2, 12})

	hit := terminalTestHit(state, session)
	result := state.Key(gfx.KeyEvent{Target: hit, Modifiers: gfx.ModifierControl | gfx.ModifierShift, Text: "c"})
	if result.ClipboardText != "value\n1234\n5678" {
		t.Fatalf("copy = %q (%+v)", result.ClipboardText, result)
	}

	cols, _ := session.term.screen.Size()
	for row := 0; row < 3; row++ {
		from, to, selected := session.term.selection.span(
			session.term.screen.LineNumber(row), session.term.screen.Row(row), cols)
		if !selected || from != 8 || to != 13 {
			t.Fatalf("row %d span %d..%d, %v", row, from, to, selected)
		}
	}
	if _, _, selected := session.term.selection.span(
		session.term.screen.LineNumber(3), session.term.screen.Row(3), cols); selected {
		t.Fatal("a row below the rectangle is painted as selected")
	}
}

func TestBlockPressWithoutADragStaysAClick(t *testing.T) {
	state, session, geometry := selectionState()
	blockGesture(state, session, geometry, terminalBlockModifiers(), [2]int{1, 2})
	if session.term.selection.selected || session.term.selection.dragging || session.term.selection.block {
		t.Fatalf("click left %+v", session.term.selection)
	}
}

func TestBlockSelectionYieldsToProgramsUsingTheMouse(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	session.term.screen.Write([]byte("\x1b[?1000h"))
	session.term.write([]byte("name    value\r\nalpha   1234\r\nbeta    5678\r\n"))

	blockGesture(state, session, geometry, terminalBlockModifiers(), [2]int{0, 8}, [2]int{2, 12})
	if session.term.selection.selected {
		t.Fatal("the terminal took a drag the program had the mouse for")
	}
	if shell.typed() == "" {
		t.Fatal("the program using the mouse received nothing")
	}
	// Shift takes the press back, and the block chord then selects the rectangle.
	blockGesture(state, session, geometry, gfx.ModifierShift|terminalBlockModifiers(), [2]int{0, 8}, [2]int{2, 12})
	if got := selectedText(session); got != "value\n1234\n5678" {
		t.Fatalf("Shift+block drag selected %q", got)
	}
}

// A program may ask for the whole keyboard as escape sequences (the kitty
// protocol's report-all-keys flag). A bare modifier then reaches it as a key,
// but it is key state, not typing: it must not clear the selection that
// Ctrl+Insert is about to copy.
func TestKeyStateKeepsTheSelectionForCopy(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[=8u")
	state.Wake()
	shell.say("alpha beta\r\n")
	state.Wake()
	session := &state.sessions[0]
	session.term.selection.selectRange(term.Point{Line: 0, Column: 2}, term.Point{Line: 0, Column: 6})

	before := len(shell.input)
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyControlLeft, Modifiers: gfx.ModifierControl})
	if len(shell.input) == before {
		t.Fatal("the shell did not receive the modifier")
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyControlLeft, Modifiers: gfx.ModifierControl, Release: true})
	if got := selectedText(session); got != "pha b" {
		t.Fatalf("a lone Control press or release left the selection as %q", got)
	}
	if copied := key(state, 0, gfx.KeyEvent{Key: gfx.KeyInsert, Modifiers: gfx.ModifierControl}).ClipboardText; copied != "pha b" {
		t.Fatalf("Ctrl+Insert copied %q, want %q", copied, "pha b")
	}
}

// A program that asked for mouse reports (tmux, a full-screen interface) has no
// teardown when the connection drops under it, so the reports stay armed. Once
// the shell has ended nothing reads them: a drag selects and copies the text the
// program left on screen, the alternate screen included, as it does in a
// session that never armed them.
func TestAnEndedSessionSelectsTextAProgramLeftWithMouseReportsOn(t *testing.T) {
	for _, end := range []struct {
		name string
		end  func(*State, *Session, *fakeShell)
	}{
		{"the shell ends", func(state *State, session *Session, shell *fakeShell) {
			shell.end(errors.New("connection lost"))
			state.shellEnded(session)
		}},
		// The connection closing, or the user disconnecting, ends the shell
		// without its stream reporting the end.
		{"the connection closes", func(state *State, session *Session, _ *fakeShell) {
			state.closeDisconnectedShell(session)
		}},
	} {
		t.Run(end.name, func(t *testing.T) {
			selectAfterProgramEnded(t, end.end)
		})
	}
}

func selectAfterProgramEnded(t *testing.T, end func(*State, *Session, *fakeShell)) {
	t.Helper()
	state, session, geometry := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.write([]byte("\x1b[?1049h\x1b[?1002h\x1b[?1006halpha beta gamma"))
	end(state, session, shell)
	if session.term.shell != nil {
		t.Fatal("the shell did not end")
	}
	if !session.term.screen.Modes().AltScreen {
		t.Fatal("the program's screen was left when its shell ended")
	}
	// The end of the session is written under the program's text, which may
	// scroll it: find where it is now.
	row := -1
	for r := range 5 {
		if strings.HasPrefix(session.term.screen.RowText(r), "alpha beta gamma") {
			row = r
		}
	}
	if row < 0 {
		t.Fatal("the program's text is not on screen after its session ended")
	}
	hit := terminalTestHit(state, session)
	startX, startY := cellPoint(geometry, row, 2, state.cellWidth, state.cellHeight)
	endX, endY := cellPoint(geometry, row, 12, state.cellWidth, state.cellHeight)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit,
		X: startX, Y: startY, Viewport: state.viewport,
	})
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: endX, Y: endY, Viewport: state.viewport,
	})
	result := state.Shortcut(gfx.KeyEvent{Target: hit, Modifiers: keymap.Primary, Text: "c"})
	if !strings.HasPrefix(result.ClipboardText, "pha beta g") {
		t.Fatalf("copy after the session ended = %q, want the program's text", result.ClipboardText)
	}
}
