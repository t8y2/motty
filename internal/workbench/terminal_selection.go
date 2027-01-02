package workbench

import (
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/term"
)

// terminalSelection is anchored to buffer lines, not view rows, so it stays on
// the same text while the view scrolls under a drag.
type terminalSelection struct {
	anchor, focus term.Point
	dragging      bool
	selected      bool
	edge          selectionEdge
	// mark is where the last press was, kept after a click that selected nothing
	// so that a Shift-click can select from it to another point, however far the
	// view was scrolled in between.
	mark   term.Point
	marked bool
	// unit is how far one step of a drag reaches: a cell, or, after a double or
	// triple click, a whole word or line. origin is the word or line that was
	// clicked; the drag keeps it selected whichever way it goes.
	unit   selectionUnit
	origin [2]term.Point
	// block selects the rectangle between anchor and focus instead of the text
	// between them. It is set by the press that began the selection and kept by
	// the drags and Shift-clicks that continue it.
	block bool
	// copied is the text copy-on-select last put on the clipboard for this
	// selection, so a right-click does not copy it again over whatever the user
	// copied since. Empty means this selection has not been copied automatically.
	copied string
}

type terminalPrimaryOwner struct {
	terminal *terminal
}

// terminalBlockModifiers is the chord held to start a block selection, by the
// platform's own terminal: Option on macOS (Terminal), Alt on Windows (Windows
// Terminal), and Ctrl+Alt on Linux (Konsole and Ghostty), where a window
// manager usually takes Alt+drag for moving the window.
func terminalBlockModifiers() gfx.Modifiers {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return gfx.ModifierAlt
	}
	return gfx.ModifierControl | gfx.ModifierAlt
}

// selectionUnit is the granularity a drag snaps to.
type selectionUnit uint8

const (
	unitCell selectionUnit = iota
	unitWord
	unitLine
)

// selectionEdge is the auto-scroll a drag asks for while the pointer is held
// beyond the top or bottom of the grid.
type selectionEdge struct {
	direction int // +1 scrolls back into history, -1 toward the live screen, 0 rests
	lines     int // lines per step, growing with the distance from the grid
	column    int // the column the focus keeps while the view moves under it
	last      time.Duration
	stepped   bool
}

const (
	selectionScrollInterval = 50 * time.Millisecond
	selectionScrollMaxLines = 8
	// selectionScrollMaxSteps caps what one frame may pay back after a stall.
	selectionScrollMaxSteps = 4
)

func (selection *terminalSelection) clear() bool {
	changed := selection.dragging || selection.selected
	*selection = terminalSelection{}
	return changed
}

// dismiss drops a selection that came to nothing, a click, and keeps where the
// click was.
func (selection *terminalSelection) dismiss() bool {
	mark, marked := selection.mark, selection.marked
	changed := selection.clear()
	selection.mark, selection.marked = mark, marked
	return changed
}

// trim follows the scrollback as it drops its oldest lines. A selection whose
// later end went with them is gone; one whose earlier end did starts at the
// oldest line the buffer still holds, column zero, which is where its first
// surviving text is. Points a drag or a later Shift-click can still reach move
// the same way. It reports whether anything changed.
func (selection *terminalSelection) trim(screen *term.Terminal) bool {
	if !selection.selected && !selection.dragging && !selection.marked {
		return false
	}
	first, ok := screen.RetainedFrom()
	if !ok {
		return selection.clear()
	}
	if selection.selected {
		start, end := selection.anchor, selection.focus
		if pointBefore(end, start) {
			start, end = end, start
		}
		if end.Line < first {
			return selection.clear()
		}
	}
	changed := false
	clamp := func(point *term.Point) {
		if point.Line < first {
			*point = term.Point{Line: first}
			changed = true
		}
	}
	clamp(&selection.anchor)
	clamp(&selection.focus)
	clamp(&selection.mark)
	for i := range selection.origin {
		clamp(&selection.origin[i])
	}
	if changed && selection.selected {
		selection.selected = selection.anchor != selection.focus
	}
	return changed
}

// beginUnit selects the word or line at point and leaves the drag running, so
// that holding the button and moving on grows the selection by words or lines.
func (selection *terminalSelection) beginUnit(screen *term.Terminal, point term.Point, unit selectionUnit) {
	selection.clear()
	selection.unit = unit
	selection.origin[0], selection.origin[1] = selection.unitRange(screen, point)
	selection.anchor, selection.focus = selection.origin[0], selection.origin[1]
	selection.dragging, selection.selected = true, true
	selection.mark, selection.marked = selection.origin[0], true
}

// unitRange is the word or line around point, by the selection's unit.
func (selection *terminalSelection) unitRange(screen *term.Terminal, point term.Point) (term.Point, term.Point) {
	if selection.unit == unitLine {
		return screen.LineRange(point)
	}
	return screen.WordRange(point)
}

// extendUnit moves the drag's focus to point, snapped to whole words or lines.
// The clicked word or line stays inside the selection: dragging before it
// anchors at its end, and dragging after it anchors at its start.
func (selection *terminalSelection) extendUnit(screen *term.Terminal, point term.Point) bool {
	if selection.unit == unitCell {
		return selection.extend(point)
	}
	if !selection.dragging {
		return false
	}
	start, end := selection.unitRange(screen, point)
	anchor, focus := selection.origin[0], end
	if pointBefore(point, selection.origin[0]) {
		anchor, focus = selection.origin[1], start
	}
	if selection.anchor == anchor && selection.focus == focus {
		return false
	}
	selection.anchor, selection.focus = anchor, focus
	return true
}

func (selection *terminalSelection) begin(point term.Point) bool {
	changed := selection.clear()
	selection.anchor = point
	selection.focus = point
	selection.dragging = true
	selection.mark, selection.marked = point, true
	return changed
}

// beginBlock starts a rectangular selection at point and leaves the drag
// running. A rectangle of one cell selects nothing, exactly as a linear
// selection of one cell does, so a press that never moves stays a click: on
// macOS that keeps Option+click moving the input cursor.
func (selection *terminalSelection) beginBlock(point term.Point) bool {
	changed := selection.begin(point)
	selection.block = true
	return changed
}

// extendTo is a Shift-click: the selection, or failing one the last press, is
// stretched to point, as terminals have always done. With a selection the end
// nearer to point moves and the other stays, so it grows or shrinks from either
// side; the drag that may follow goes on adjusting the same end. It reports false
// when there is nothing to extend from.
func (selection *terminalSelection) extendTo(point term.Point) (changed, ok bool) {
	var anchor term.Point
	switch {
	case selection.selected:
		start, end := selection.anchor, selection.focus
		if pointBefore(end, start) {
			start, end = end, start
		}
		switch {
		case pointBefore(point, start):
			anchor = end
		case pointBefore(end, point):
			anchor = start
		case closerToStart(point, start, end):
			anchor = end
		default:
			anchor = start
		}
	case selection.marked:
		anchor = selection.mark
	default:
		return false, false
	}
	previous := *selection
	selection.anchor, selection.focus = anchor, point
	selection.unit = unitCell
	selection.dragging = true
	selection.selected = anchor != point
	selection.mark, selection.marked = anchor, true
	selection.edge = selectionEdge{}
	return previous.anchor != anchor || previous.focus != point || previous.selected != selection.selected, true
}

func pointBefore(left, right term.Point) bool {
	return left.Line < right.Line || left.Line == right.Line && left.Column < right.Column
}

// closerToStart reports whether point, lying inside start..end, is nearer to start
// than to end: by lines first, then by columns when it is level with both.
func closerToStart(point, start, end term.Point) bool {
	fromStart, toEnd := point.Line-start.Line, end.Line-point.Line
	if fromStart != toEnd {
		return fromStart < toEnd
	}
	return point.Column-start.Column < end.Column-point.Column
}

func (selection *terminalSelection) extend(point term.Point) bool {
	if !selection.dragging || selection.focus == point {
		return false
	}
	selection.focus = point
	selection.selected = selection.anchor != selection.focus
	return true
}

func (selection *terminalSelection) selectRange(anchor, focus term.Point) {
	selection.anchor = anchor
	selection.focus = focus
	selection.dragging = false
	selection.selected = true
	selection.unit = unitCell
	selection.block = false
	selection.edge = selectionEdge{}
	selection.copied = ""
}

// selectAll highlights the terminal's complete retained output, including
// scrollback history and the active screen.
func (t *terminal) selectAll() bool {
	if t == nil || t.screen == nil {
		return false
	}
	cols, _ := t.screen.Size()
	count := t.screen.RetainedLines()
	firstLine, ok := t.screen.RetainedFrom()
	if !ok || cols <= 0 || count <= 0 {
		return false
	}
	lastLine := t.screen.RetainedLine(count - 1)
	t.selection.selectRange(
		term.Point{Line: firstLine, Column: 0},
		term.Point{Line: lastLine, Column: cols - 1},
	)
	return true
}

// selectAllTerminal applies the copy-on-select preference to every Select All
// entry point. A failed copy keeps the selection so the user can try again.
func (state *State) selectAllTerminal(session *Session) bool {
	if session == nil || !session.term.selectAll() {
		return false
	}
	if state.terminalCopyOnSelect {
		state.copyTerminalOnSelect(session.term)
	}
	state.publishTerminalPrimary(session.term)
	return true
}

// copyTerminalOnSelect records only accepted writes. A delayed completion
// must not mark a later selection as already copied.
func (state *State) copyTerminalOnSelect(t *terminal) {
	selected := t.selection
	value := selected.visibleText(t)
	state.writeClipboardText(value, func() {
		if t.selection == selected {
			t.selection.copied = value
		}
	}, func(err error) {
		state.showActionFailure(state.messages.MenuCopy, err, state.messages.ActionFeedback.ClipboardFailed)
	})
}

// Native event results write to the originating window's clipboard. In a
// browser we need the Promise result before treating the copy as successful.
func (state *State) copyTerminalSelectionEvent(t *terminal) string {
	if state.options.SetClipboardTextAsync != nil {
		state.copyTerminalOnSelect(t)
		return ""
	}
	t.selection.copied = t.selection.visibleText(t)
	return t.selection.copied
}

// publishTerminalPrimary mirrors the terminal's current selection into X11
// PRIMARY independently of the optional CLIPBOARD copy-on-select preference.
func (state *State) publishTerminalPrimary(terminal *terminal) {
	if runtime.GOOS != "linux" || terminal == nil || state.options.SetPrimarySelection == nil {
		return
	}
	if terminal.selection.selected {
		if value := terminal.selection.visibleText(terminal); value != "" {
			if err := state.options.SetPrimarySelection(value); err == nil {
				*state.primaryOwnerRef() = terminalPrimaryOwner{terminal: terminal}
			}
			return
		}
	}
	state.releaseTerminalPrimary(terminal)
}

func (state *State) primaryOwnerRef() *terminalPrimaryOwner {
	if state.options.Group != nil {
		return &state.options.Group.primaryOwner
	}
	return &state.primaryOwner
}

func (state *State) releaseTerminalPrimary(terminal *terminal) {
	owner := state.primaryOwnerRef()
	if owner.terminal != terminal {
		return
	}
	if state.options.SetPrimarySelection != nil {
		_ = state.options.SetPrimarySelection("")
	}
	*owner = terminalPrimaryOwner{}
}

func (state *State) releaseTerminalPrimaryOwner() {
	owner := state.primaryOwnerRef()
	if owner.terminal == nil {
		return
	}
	if state.options.Group != nil {
		found := false
		for index := range state.sessions {
			if state.sessions[index].term == owner.terminal {
				found = true
				break
			}
		}
		if !found {
			return
		}
	}
	state.releaseTerminalPrimary(owner.terminal)
}

// text is the selected text, wherever in the retained buffer it lies.
func (selection terminalSelection) text(screen *term.Terminal) string {
	if selection.block {
		return screen.BlockRange(selection.anchor, selection.focus)
	}
	return screen.SelectedRange(selection.anchor, selection.focus)
}

// visibleText returns the ordinary selected range minus rows hidden by folded
// command output. Splitting at hidden rows keeps the terminal's own tab,
// wide-cell and soft-wrap extraction inside each visible run.
func (selection terminalSelection) visibleText(t *terminal) string {
	if t == nil {
		return ""
	}
	if !t.commandBlocksActive() || len(t.commandView.collapsed) == 0 {
		return selection.text(t.screen)
	}
	_, rowCount := t.screen.Size()
	rows := t.commandLayout(rowCount)
	if len(rows.hidden) == 0 {
		return selection.text(t.screen)
	}
	start, end := selection.anchor, selection.focus
	if selection.block {
		if start.Line > end.Line {
			start.Line, end.Line = end.Line, start.Line
		}
		if start.Column > end.Column {
			start.Column, end.Column = end.Column, start.Column
		}
	} else if start.Line > end.Line || (start.Line == end.Line && start.Column > end.Column) {
		start, end = end, start
	}
	base, ok := t.screen.RetainedFrom()
	if !ok {
		return ""
	}
	from, to := start.Line-base, end.Line-base
	type visibleRange struct{ first, last int }
	var ranges []visibleRange
	cursor := int(from)
	for _, hidden := range rows.hidden {
		if hidden.to <= cursor {
			continue
		}
		if hidden.from > int(to) {
			break
		}
		if hidden.from > cursor {
			ranges = append(ranges, visibleRange{first: cursor, last: min(hidden.from-1, int(to))})
		}
		cursor = max(cursor, hidden.to)
		if cursor > int(to) {
			break
		}
	}
	if cursor <= int(to) {
		ranges = append(ranges, visibleRange{first: cursor, last: int(to)})
	}
	cols, _ := t.screen.Size()
	var parts []string
	for _, span := range ranges {
		first := max(span.first, int(from))
		last := min(span.last, int(to))
		if last < first || last < 0 || first > int(to) {
			continue
		}
		pointStart := term.Point{Line: base + uint64(first), Column: 0}
		pointEnd := term.Point{Line: base + uint64(last), Column: cols - 1}
		if selection.block {
			pointStart.Column, pointEnd.Column = start.Column, end.Column
		} else {
			if first == int(from) {
				pointStart.Column = start.Column
			}
			if last == int(to) {
				pointEnd.Column = end.Column
			}
		}
		text := ""
		if selection.block {
			text = t.screen.BlockRange(pointStart, pointEnd)
		} else {
			text = t.screen.SelectedRange(pointStart, pointEnd)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// terminalSelectionMatches finds the completed selection in the visible pane.
func terminalSelectionMatches(t *terminal) []term.SearchMatch {
	selection := t.selection
	if !selection.selected || selection.dragging || t.sync != nil || t.find.open {
		return nil
	}
	if selection.anchor.Line != selection.focus.Line {
		// A hard newline cannot match. Soft wraps depend on the starting column,
		// so the same text may fit in fewer rows elsewhere in the pane.
		anchor, anchorOK := t.screen.LogicalAt(selection.anchor.Line)
		focus, focusOK := t.screen.LogicalAt(selection.focus.Line)
		if selection.block || !anchorOK || !focusOK || anchor != focus {
			return nil
		}
	}
	key := terminalSelectionMatchKey{
		text: terminalSelectionTextKey{
			anchor: selection.anchor, focus: selection.focus, block: selection.block, bufferVersion: t.screen.BufferVersion(),
		},
		viewOffset: t.screen.ViewOffset(), rows: t.screen.ViewRows(), commandGeneration: t.commandView.generation,
	}
	if key != t.selectionMatchKey {
		var query string
		if selection.block {
			query = selection.visibleText(t)
		} else {
			query = t.screen.SelectedDisplayRange(selection.anchor, selection.focus)
		}
		t.selectionMatches = t.screen.SearchView(t.selectionMatches, query)
		t.selectionMatchKey = key
	}
	return t.selectionMatches
}

func (t *terminal) selectedRowBounds(geometry terminalGeometry, row, cols int, cellWidth, cellHeight float32) gfx.Rect {
	from, to, ok := t.selection.span(t.presentedLineNumber(row), t.presentedRow(row), cols)
	if !ok {
		return gfx.Rect{}
	}
	left := geometry.left + float32(from)*cellWidth
	right := geometry.left + float32(to)*cellWidth
	return intersectRect(gfx.Rect{
		X: left, Y: geometry.top + float32(row)*cellHeight, Width: right - left, Height: cellHeight,
	}, geometry.area)
}

type terminalSelectionTextKey struct {
	anchor, focus term.Point
	block         bool
	bufferVersion uint64
}

type terminalSelectionMatchKey struct {
	rows              int
	text              terminalSelectionTextKey
	viewOffset        int
	commandGeneration uint64
}

type terminalSelectionKey struct {
	unwrapped             bool
	offset                int
	commandGeneration     uint64
	text                  terminalSelectionTextKey
	viewOffset            int
	geometry              terminalGeometry
	cellWidth, cellHeight float32
}

// accessibleSelection describes the same cells the grid paints and Copy reads.
// Reuse an immutable snapshot across paints, especially when Select All includes
// a long scrollback. During synchronized output the live text can be newer than
// the held frame; publish it once the screen is presented.
func (t *terminal) accessibleSelection(geometry terminalGeometry, cellWidth, cellHeight float32, sensitive bool) *gfx.TextSelection {
	if !t.selection.selected || t.sync != nil || sensitive {
		t.selectionSnapshot = nil
		return nil
	}
	geometry = t.viewGeometry(geometry, cellHeight)
	key := terminalSelectionKey{
		unwrapped: t.unwrapActive(), offset: t.unwrapped.offset,
		commandGeneration: t.commandView.generation,
		text: terminalSelectionTextKey{
			anchor: t.selection.anchor, focus: t.selection.focus, block: t.selection.block, bufferVersion: t.screen.BufferVersion(),
		},
		viewOffset: t.screen.ViewOffset(), geometry: geometry, cellWidth: cellWidth, cellHeight: cellHeight,
	}
	if t.selectionSnapshot != nil && key == t.selectionSnapshotKey {
		return t.selectionSnapshot
	}
	selection := &gfx.TextSelection{}
	if t.selectionSnapshot != nil && key.text == t.selectionSnapshotKey.text {
		selection.Text = t.selectionSnapshot.Text
	} else {
		selection.Text = t.selection.visibleText(t)
	}
	cols, rows := t.screen.Size()
	rows = t.screen.ViewRows()
	if t.unwrapActive() {
		t.layoutUnwrapped(cols, rows, t.presentedCursor())
		rows = len(t.unwrapped.fragments)
		geometry.area.X, geometry.area.Width = geometry.left, float32(cols)*cellWidth
	}
	for i := range rows {
		f := t.fragment(i)
		g := t.fragmentGeometry(geometry, f, cellWidth, cellHeight)
		if bounds := t.selectedRowBounds(g, f.source, cols, cellWidth, cellHeight); bounds.Width > 0 {
			selection.Bounds = append(selection.Bounds, bounds)
		}
	}
	t.selectionSnapshotKey = key
	// The shell can update unselected rows. Preserve a reader's existing
	// range when the selected output and its position are unchanged.
	if prev := t.selectionSnapshot; prev == nil || prev.Text != selection.Text || !slices.Equal(prev.Bounds, selection.Bounds) {
		t.selectionSnapshot = selection
	}
	return t.selectionSnapshot
}

// span is the part of one displayed row the selection covers; lineNumber is the
// buffer line that row shows.
func (selection terminalSelection) span(lineNumber uint64, line term.Row, cols int) (int, int, bool) {
	if !selection.selected {
		return 0, 0, false
	}
	start, end := selection.anchor, selection.focus
	if end.Line < start.Line || end.Line == start.Line && end.Column < start.Column {
		start, end = end, start
	}
	if lineNumber < start.Line || lineNumber > end.Line {
		return 0, 0, false
	}
	from, to := 0, cols
	if selection.block {
		from, to = min(start.Column, end.Column), max(start.Column, end.Column)+1
	} else {
		if lineNumber == start.Line {
			from = start.Column
		}
		if lineNumber == end.Line {
			to = end.Column + 1
		}
	}
	if from < len(line.Cells) && line.Cells[from].Attr&term.WideTail != 0 && from > 0 {
		from--
	}
	if to > 0 && to <= len(line.Cells) && line.Cells[to-1].Attr&term.WideHead != 0 {
		to++
	}
	return max(from, 0), min(to, cols), from < to
}

// pasteFromRightClick runs the "Right-click to paste" action on the press. It
// copies the selection, or pastes when there is none, following copy-on-select:
// without it the right-click is the copy and the next one pastes; with it the
// selection is already on the clipboard, so the right-click pastes at once. A
// failed copy keeps the selection and pastes nothing, so nothing is silently
// replaced.
func (state *State) pasteFromRightClick(session *Session) gfx.EventResult {
	terminal := session.term
	selection := &terminal.selection
	state.terminalMenu.open = false
	if selection.selected {
		text := selection.visibleText(terminal)
		if !state.terminalCopyOnSelect || text != selection.copied {
			selected, paste := *selection, state.terminalCopyOnSelect
			id, token := session.ID, terminal.folderToken
			state.writeClipboardText(text, func() {
				if *selection != selected {
					return
				}
				selection.clear()
				if paste {
					// The just-written text is known. A second clipboard
					// request would need a new browser user gesture.
					if current := state.clipboardPasteSession(id, terminal, token); current != nil {
						state.pasteTerminalText(current, text)
					}
				}
			}, nil)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		selection.clear()
	}
	state.pasteIntoTerminal(session)
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) terminalPointer(session *Session, event gfx.PointerEvent) gfx.EventResult {
	terminal := session.term
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
		if block := state.commandFoldAt(session, event.X, event.Y); block != 0 {
			if state.toggleCommandBlock(session, block) {
				terminal.links.clear()
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
	}
	terminal.screen.SetWordSeparators(state.terminalWordSeparators)
	terminal.screen.SetLinkDetection(!state.terminalLinkDetectionOff)
	selection := &terminal.selection
	position := state.terminalPositionAt(session, event.X, event.Y)
	adjusted := position
	if row := terminal.screen.Row(adjusted.Row); adjusted.Column < len(row.Cells) &&
		row.Cells[adjusted.Column].Attr&term.WideTail != 0 && adjusted.Column > 0 {
		adjusted.Column--
	}
	linkPosition := terminalLinkPosition(terminal.screen, adjusted)
	mouseFree := terminal.screen.Modes().Mouse == term.MouseOff
	linkShortcut := terminalLinkShortcut(event.Modifiers)
	// A program that tracks the mouse owns every click on the grid except the
	// platform's link shortcut: Cmd/Ctrl+click on a link stays the terminal's,
	// while the program keeps the plain clicks and drags its own interface
	// needs. Plain-click links are a convenience only while the program leaves
	// the mouse to the terminal.
	linksEnabled := linkShortcut || mouseFree && state.terminalLinkOpens(event.Modifiers)
	pressChanged := false
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary &&
		!mouseFree && linkShortcut && event.ClickCount <= 1 {
		pressChanged = terminal.links.press(terminal.screen, linkPosition)
		if terminal.links.pressing {
			state.terminalMenu.open = false
			return gfx.EventResult{Handled: true, Repaint: pressChanged}
		}
	}
	// The mouse belongs to a program that asked for it. A program that tracks
	// the mouse (herdr, vim, tmux) receives the press first, the right button
	// included, so its own right-click menu still opens: the terminal's
	// "Right-click to paste" is a convenience only for a program that leaves
	// the mouse to the terminal, handled below. Shift keeps the terminal's own
	// menu one press away in both cases.
	if result, handled := state.terminalMousePointer(session, event, position, linkPosition); handled {
		if event.Kind != gfx.PointerMove {
			pressChanged = terminal.links.clear() || pressChanged
		}
		result.Repaint = pressChanged || result.Repaint
		return result
	}
	// The program left the mouse to the terminal, so this right-click is the
	// terminal's own action: paste (copying a selection first, following
	// copy-on-select) when the user chose that.
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonSecondary &&
		state.terminalRightClickPaste && event.Modifiers&gfx.ModifierShift == 0 {
		terminal.links.clear()
		return state.pasteFromRightClick(session)
	}
	previous := *selection
	defer func() {
		if selection.selected != previous.selected || selection.anchor != previous.anchor ||
			selection.focus != previous.focus || selection.block != previous.block {
			state.publishTerminalPrimary(terminal)
		}
	}()
	position = adjusted
	// The hover underline and hand pointer show over a link without the
	// shortcut modifier, so a link says it can be followed before the user
	// knows to hold Cmd/Ctrl, and they stay when a program tracks the mouse:
	// the shortcut click below remains the terminal's. Shift is the terminal's
	// selection modifier and never marks a link.
	linkHover := event.Modifiers&gfx.ModifierShift == 0
	switch event.Kind {
	case gfx.PointerDown:
		if event.Button == gfx.PointerButtonMiddle {
			switch state.terminalMiddleClickAction() {
			case terminalMiddleClickMenu:
				return state.openTerminalMenuAt(session, terminal, position, event.Y)
			case terminalMiddleClickOff:
				wasOpen := state.terminalMenu.open
				state.terminalMenu.open = false
				return gfx.EventResult{Handled: true, Repaint: wasOpen}
			}
			// The paste choice is the historical middle-click behavior. It is the
			// only choice that reads a platform clipboard source.
			state.terminalMenu.open = false
			if runtime.GOOS == "linux" {
				if state.options.PrimarySelection != nil {
					if value, err := state.options.PrimarySelection(); err == nil {
						state.pasteTerminalText(session, value)
					}
				}
			} else {
				state.pasteIntoTerminal(session)
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if event.Button == gfx.PointerButtonSecondary {
			// What reaches here is a Shift+right-click, or the setting off with a
			// program that leaves the mouse to the terminal: the menu is the
			// terminal's own.
			return state.openTerminalMenuAt(session, terminal, position, event.Y)
		}
		if event.Button != gfx.PointerButtonPrimary && event.Button != gfx.PointerButtonNone {
			return gfx.EventResult{}
		}
		state.terminalMenu.open = false
		if event.ClickCount >= 2 {
			terminal.links.clear()
			// A double click takes the word, a triple click the whole line, soft
			// wraps included. The button is still down, so the drag goes on by
			// the same unit.
			unit := unitWord
			if event.ClickCount >= 3 {
				unit = unitLine
			}
			selection.beginUnit(terminal.screen, terminal.screen.PointAt(position), unit)
			result := gfx.EventResult{Handled: true, Repaint: true}
			if state.terminalCopyOnSelect {
				result.ClipboardText = state.copyTerminalSelectionEvent(terminal)
			}
			return result
		}
		linkChanged := terminal.links.clear()
		if event.Modifiers&gfx.ModifierShift != 0 {
			// Shift-click stretches the selection to here. It is the terminal's own
			// selection even when a program has the mouse, which Shift hands back.
			if changed, ok := selection.extendTo(terminal.screen.PointAt(position)); ok {
				return gfx.EventResult{Handled: true, Repaint: changed || linkChanged}
			}
		}
		// The chord rides on a press the terminal owns: a program using the mouse
		// keeps it unless Shift above took the press back. The press starts the
		// rectangle and the drag that continues it keeps the same mode; a press
		// that never moves is still a click, links included.
		if chord := terminalBlockModifiers(); event.Modifiers&chord == chord {
			state.expandTerminalCommands(terminal)
			if linksEnabled && event.Button == gfx.PointerButtonPrimary {
				linkChanged = terminal.links.press(terminal.screen, linkPosition) || linkChanged
			}
			return gfx.EventResult{Handled: true, Repaint: selection.beginBlock(terminal.screen.PointAt(position)) || linkChanged}
		}
		if linksEnabled && event.Button == gfx.PointerButtonPrimary {
			linkChanged = terminal.links.press(terminal.screen, linkPosition) || linkChanged
		}
		return gfx.EventResult{Handled: true, Repaint: selection.begin(terminal.screen.PointAt(position)) || linkChanged}
	case gfx.PointerMove:
		if !selection.dragging || !event.Captured {
			if !linkHover {
				return gfx.EventResult{Repaint: terminal.links.clear()}
			}
			changed := terminal.links.hover(terminal.screen, linkPosition)
			_, hovered := terminal.links.hoveredLink(terminal.screen)
			return gfx.EventResult{Handled: hovered, Repaint: changed}
		}
		changed := selection.extendUnit(terminal.screen, terminal.screen.PointAt(position))
		state.armSelectionScroll(session, event, position.Column)
		if changed {
			changed = terminal.links.clear() || changed
		}
		return gfx.EventResult{Handled: true, Repaint: changed}
	case gfx.PointerUp, gfx.PointerExit:
		if !selection.dragging {
			if event.Kind == gfx.PointerUp && linksEnabled && event.Button == gfx.PointerButtonPrimary {
				target, open, linkChanged := terminal.links.release(terminal.screen, linkPosition)
				if open && terminal.openLink != nil {
					terminal.openLink(target)
				}
				return gfx.EventResult{Handled: event.Captured || open, Repaint: linkChanged}
			}
			changed := terminal.links.clear()
			return gfx.EventResult{Handled: event.Captured, Repaint: changed}
		}
		changed := false
		if event.Kind == gfx.PointerUp {
			changed = selection.extendUnit(terminal.screen, terminal.screen.PointAt(position))
		}
		selection.dragging = false
		selection.edge = selectionEdge{}
		open := false
		target := ""
		if !selection.selected {
			changed = selection.dismiss() || changed
			if event.Kind == gfx.PointerUp && linksEnabled && event.Button == gfx.PointerButtonPrimary {
				var linkChanged bool
				pressed := terminal.links.pressing
				target, open, linkChanged = terminal.links.release(terminal.screen, linkPosition)
				changed = changed || linkChanged
				// Underlined text that names a file stands in for the link a
				// program could not make; only the modifier click takes it, as a
				// plain click on underlined text may mean nothing of the kind.
				if !pressed && event.Modifiers == keymap.Primary && state.openUnderlinedFile(session, position) {
					changed = true
				}
			}
			// A link the click opens is not also a cursor move.
			if !open && !state.terminalInputClickOff && terminalInputClick(event) && state.moveInputCursor(session, position) {
				return gfx.EventResult{Handled: true, Repaint: changed}
			}
		} else {
			changed = terminal.links.clear() || changed
		}
		if event.Kind == gfx.PointerExit {
			changed = terminal.links.clear() || changed
			open = false
		}
		if open && terminal.openLink != nil {
			terminal.openLink(target)
		}
		// Finishing a selection can show matches even when its bounds did not move.
		result := gfx.EventResult{Handled: true, Repaint: changed || selection.selected}
		if state.terminalCopyOnSelect && selection.selected {
			result.ClipboardText = state.copyTerminalSelectionEvent(terminal)
		}
		return result
	}
	return gfx.EventResult{}
}

// armSelectionScroll decides from where a drag's pointer is whether the view
// has to follow it. A pointer held above or below the grid keeps scrolling
// even when it stops moving, so the steps come from the frames paint asks for
// (see stepSelectionScroll), not from further pointer events.
func (state *State) armSelectionScroll(session *Session, event gfx.PointerEvent, column int) {
	selection := &session.term.selection
	geometry := state.terminalWindowLayout(session.ID)
	_, rows := session.term.screen.Size()
	scrollback, offset := session.term.screen.Scrollback(), session.term.screen.ViewOffset()
	if session.term.commandBlocksActive() {
		_, rows = session.term.presentedSize()
		scrollback, offset = session.term.presentedScrollback(), session.term.presentedViewOffset()
	}
	bottom := geometry.top + float32(rows)*state.cellHeight
	if session.term.unwrapActive() && state.cellWidth > 0 {
		column = min(geometry.cols-1, max(0, int((event.X-geometry.left)/state.cellWidth)))
	}
	edge := selectionEdge{column: column, last: selection.edge.last, stepped: selection.edge.stepped}
	var distance float32
	switch {
	case event.Y < geometry.top && offset < scrollback:
		edge.direction, distance = 1, geometry.top-event.Y
	case event.Y >= bottom && offset > 0:
		edge.direction, distance = -1, event.Y-bottom
	default:
		selection.edge = selectionEdge{}
		return
	}
	if state.cellHeight > 0 {
		edge.lines = min(1+int(distance/state.cellHeight), selectionScrollMaxLines)
	} else {
		edge.lines = 1
	}
	selection.edge = edge
}

// stepSelectionScroll scrolls a dragging terminal toward the pointer, at the
// rate the edge asked for, and moves the selection's focus onto the row it
// uncovers. It runs from Wake, where state may change, on the frames paint
// asked for. A frame arrives when the compositor has one, so how many intervals
// have passed decides the step: a frame a little early is not a lost step, and
// a stalled one is not paid back all at once.
func (state *State) stepSelectionScroll(terminal *terminal, now time.Duration) {
	selection := &terminal.selection
	edge := selection.edge
	if !selection.dragging || edge.direction == 0 {
		return
	}
	steps, next := 1, now
	if edge.stepped {
		elapsed := now - edge.last
		if elapsed < selectionScrollInterval {
			return
		}
		steps = min(int(elapsed/selectionScrollInterval), selectionScrollMaxSteps)
		next = edge.last + time.Duration(steps)*selectionScrollInterval
	}
	if !terminal.scrollLines(edge.direction * edge.lines * steps) {
		selection.edge = selectionEdge{}
		return
	}
	row := 0
	if edge.direction < 0 {
		_, rows := terminal.screen.Size()
		if terminal.commandBlocksActive() {
			_, rows = terminal.presentedSize()
		}
		row = rows - 1
	}
	selection.edge.last, selection.edge.stepped = next, true
	position := term.Position{Row: row, Column: edge.column}
	if terminal.unwrapActive() && terminal.sync == nil {
		cols, rows := terminal.screen.Size()
		terminal.layoutUnwrapped(cols, rows, terminal.presentedCursor())
		position = terminal.unwrapped.position(edge.column, row)
	}
	point := terminal.pointAtPresented(position.Row, position.Column)
	if selection.extendUnit(terminal.screen, point) {
		state.publishTerminalPrimary(terminal)
	}
}

// pointerCursor is the pointer over the grid. It is text the user selects, so
// the I-beam, as over any terminal; a link under the pointer is the hand, as a
// link is everywhere else on the desktop, even while a program owns the mouse
// because the shortcut click on it is still the terminal's; a program that
// asked for mouse reports (a multiplexer, a full-screen interface) owns the
// other clicks and the pointer over its interface is the default arrow. A part
// painted over the control (the scrollbar, the accept-suggestion badge)
// declares its own.
func (terminal *terminal) pointerCursor() gfx.PointerCursor {
	if _, ok := terminal.links.hoveredLink(terminal.screen); ok {
		return gfx.PointerCursorHand
	}
	if terminal.screen.Modes().Mouse != term.MouseOff {
		return gfx.PointerCursorDefault
	}
	return gfx.PointerCursorText
}

// openTerminalMenuAt opens the terminal context menu at the already-adjusted
// cell position and records command and link actions for that same cell.
func (state *State) openTerminalMenuAt(session *Session, terminal *terminal, position term.Position, y float32) gfx.EventResult {
	state.openTerminalMenu(session)
	if terminal.commandBlocksActive() {
		state.terminalMenu.block = state.finishedCommandAt(terminal, state.terminalWindowLayout(session.ID), y)
	}
	state.offerActionsAt(session, position)
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) terminalMousePointer(session *Session, event gfx.PointerEvent, position term.Position, linkPosition term.BufferPosition) (gfx.EventResult, bool) {
	terminal := session.term
	if terminal.selection.dragging {
		return gfx.EventResult{}, false
	}
	modes := terminal.screen.Modes()
	switch event.Kind {
	case gfx.PointerDown:
		if modes.Mouse == term.MouseOff || event.Modifiers&gfx.ModifierShift != 0 {
			return gfx.EventResult{}, false
		}
		button, ok := terminalMouseButton(event.Button)
		if !ok {
			return gfx.EventResult{}, false
		}
		terminal.mouseButton = button
		terminal.mousePosition = position
		terminal.mousePositionValid = true
		repaint := terminal.sendMouse(term.MouseEvent{
			Kind: term.MousePress, Button: button, Modifiers: terminalMouseModifiers(event.Modifiers),
			Column: position.Column, Row: position.Row,
		})
		return gfx.EventResult{Handled: true, Repaint: repaint}, true
	case gfx.PointerMove:
		button := terminal.mouseButton
		if button == term.MouseButtonNone {
			// A link press belongs to the terminal until its release, so the
			// motion only moves the link hover and is not reported as a drag.
			if terminal.links.pressing {
				return gfx.EventResult{}, false
			}
			if modes.Mouse != term.MouseAny || event.Modifiers&gfx.ModifierShift != 0 {
				return gfx.EventResult{}, false
			}
		}
		// With any-motion reporting the terminal forwards the move; the link
		// hover is still read from the cell under the pointer, so the underline
		// and hand show over a link the shortcut click can follow.
		hoverChanged := false
		if button == term.MouseButtonNone {
			hoverChanged = terminal.links.hover(terminal.screen, linkPosition)
		}
		if terminal.mousePositionValid && terminal.mousePosition == position {
			return gfx.EventResult{Handled: true, Repaint: hoverChanged}, true
		}
		terminal.mousePosition = position
		terminal.mousePositionValid = true
		repaint := terminal.sendMouse(term.MouseEvent{
			Kind: term.MouseMotion, Button: button, Modifiers: terminalMouseModifiers(event.Modifiers),
			Column: position.Column, Row: position.Row,
		})
		return gfx.EventResult{Handled: true, Repaint: hoverChanged || repaint}, true
	case gfx.PointerUp:
		button := terminal.mouseButton
		if button == term.MouseButtonNone {
			return gfx.EventResult{}, false
		}
		terminal.mouseButton = term.MouseButtonNone
		terminal.mousePosition = position
		terminal.mousePositionValid = true
		repaint := terminal.sendMouse(term.MouseEvent{
			Kind: term.MouseRelease, Button: button, Modifiers: terminalMouseModifiers(event.Modifiers),
			Column: position.Column, Row: position.Row,
		})
		return gfx.EventResult{Handled: true, Repaint: repaint}, true
	case gfx.PointerExit:
		button := terminal.mouseButton
		if button == term.MouseButtonNone {
			return gfx.EventResult{}, false
		}
		terminal.mouseButton = term.MouseButtonNone
		if terminal.mousePositionValid {
			position = terminal.mousePosition
		}
		repaint := terminal.sendMouse(term.MouseEvent{
			Kind: term.MouseRelease, Button: button, Modifiers: terminalMouseModifiers(event.Modifiers),
			Column: position.Column, Row: position.Row,
		})
		return gfx.EventResult{Handled: true, Repaint: repaint}, true
	}
	return gfx.EventResult{}, false
}

func (terminal *terminal) sendMouse(event term.MouseEvent) bool {
	report, ok := term.AppendMouse(terminal.mouseReport[:0], terminal.screen.Modes(), event)
	if !ok {
		return false
	}
	repaint := terminal.selection.selected || terminal.scrolledBack()
	terminal.send(report)
	return repaint
}

func terminalMouseButton(button gfx.PointerButton) (term.MouseEventButton, bool) {
	switch button {
	case gfx.PointerButtonPrimary:
		return term.MouseButtonLeft, true
	case gfx.PointerButtonMiddle:
		return term.MouseButtonMiddle, true
	case gfx.PointerButtonSecondary:
		return term.MouseButtonRight, true
	default:
		return term.MouseButtonNone, false
	}
}

func terminalMouseModifiers(modifiers gfx.Modifiers) term.MouseModifiers {
	var result term.MouseModifiers
	if modifiers&gfx.ModifierShift != 0 {
		result |= term.MouseModifierShift
	}
	if modifiers&gfx.ModifierAlt != 0 {
		result |= term.MouseModifierMeta
	}
	if modifiers&gfx.ModifierControl != 0 {
		result |= term.MouseModifierControl
	}
	return result
}

func (state *State) terminalPositionAt(session *Session, x, y float32) term.Position {
	geometry := state.terminalWindowLayout(session.ID)
	terminal := session.term
	if terminal == nil {
		return term.Position{}
	}
	// The visible grid can lead the buffer's resize while a window changes.
	// Clamp against both so a click in the painted pane stays in the screen.
	cols, rows := terminal.screen.Size()
	geometry = terminal.viewGeometry(geometry, state.cellHeight)
	rows = terminal.screen.ViewRows()
	if cols <= 0 || rows <= 0 || geometry.cols <= 0 || geometry.rows <= 0 {
		return term.Position{}
	}
	column, row := 0, 0
	if state.cellWidth > 0 {
		column = int(math.Floor(float64((x - geometry.left) / state.cellWidth)))
	}
	if state.cellHeight > 0 {
		row = int(math.Floor(float64((y - geometry.top) / state.cellHeight)))
	}
	if terminal.unwrapActive() && terminal.sync == nil {
		terminal.layoutUnwrapped(cols, rows, terminal.presentedCursor())
		return terminal.bufferPositionAt(terminal.unwrapped.position(min(cols-1, max(0, column)), min(rows-1, max(0, row))))
	}
	position := term.Position{
		Row:    min(max(row, 0), min(geometry.rows, rows)-1),
		Column: min(max(column, 0), min(geometry.cols, cols)-1),
	}
	return terminal.bufferPositionAt(position)
}
