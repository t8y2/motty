package term

import (
	"unicode"
	"unicode/utf8"
)

// Moving the shell's cursor to a clicked cell. A terminal has no way to place
// another program's cursor, so the owner sends cursor keys, and the shell's own
// line editor decides what they do. That is only sound while the cursor is on
// the line being edited, which the shell's OSC 133 markers delimit: B, the end
// of the prompt, is where the input starts, and A, C and D end it.

// maxInputMove bounds the cursor keys one click may ask for, so a line pasted
// from a huge buffer cannot turn a click into a flood.
const maxInputMove = 4096

// markPromptStart records the cursor at OSC 133 A as the start of the shell's
// prompt. The shell's line editor redraws the prompt after a resize from the
// rows it last drew it on, so reflowing those rows would make it draw a second
// copy; a resize leaves the prompt and input alone while this is set. Only the
// owning shell's marker counts, and a cursor with a pending wrap has no settled
// position yet.
func (t *Terminal) markPromptStart(own bool) {
	t.promptActive, t.promptDrawing, t.promptWrote, t.promptStale = false, false, false, false
	t.ResetInputSawText()
	t.editReset = false
	t.EndMultilineInput()
	t.dropPromptRows()
	if !own || t.onAlt || t.pend {
		return
	}
	t.promptLine = t.scrolled + uint64(t.cy) + 1
	t.promptStart = t.cx
	t.promptDrawing = true
	t.promptActive = true
}

// notePromptWrite records the column where the prompt's own text begins on its
// first row. OSC 133 A is printed from PROMPT_COMMAND/precmd before PS1 is
// expanded, so a prefix inside PS1 — such as the first-prompt line clear
// (\r\e[2K) after SSH injection, or a prompt that returns to column zero — moves
// the cursor left before any character of the prompt is written.
func (t *Terminal) notePromptWrite() {
	if !t.promptDrawing || t.onAlt || int(t.promptLine)-1-int(t.scrolled) != t.cy {
		return
	}
	if !t.promptWrote || t.cx < t.promptStart {
		t.promptStart = t.cx
		t.promptWrote = true
	}
}

// notePromptColumn follows leftward cursor motion on the prompt's first row
// before any prompt text is written, so an empty or newline-leading PS1 after
// \r\e[2K still records column zero rather than the pre-clear cursor column.
func (t *Terminal) notePromptColumn() {
	if t.promptDrawing && !t.promptWrote && !t.onAlt && !t.pend &&
		int(t.promptLine)-1-int(t.scrolled) == t.cy && t.cx < t.promptStart {
		t.promptStart = t.cx
	}
}

// markInputStart records the cursor at OSC 133 B as the start of the input. Only
// the owning shell's marker counts: a program that echoes the sequence must not
// be taken for a prompt. A cursor with a pending wrap has no settled position
// yet, so it records nothing.
func (t *Terminal) markInputStart(own bool) {
	start := Point{Line: t.scrolled + uint64(t.cy) + 1, Column: t.cx}
	if !t.inputStartSet || start != t.inputStart {
		t.EndMultilineInput()
	}
	t.inputStartSet = false
	t.ResetInputSawText()
	t.editReset = false
	t.editRowDepth = 0
	if own {
		t.notePromptColumn()
		t.promptDrawing = false
	}
	if !own || t.onAlt || t.pend {
		return
	}
	if !t.promptActive {
		t.promptLine = t.scrolled + uint64(t.cy) + 1
		t.promptStart = 0
		t.promptWrote = true
		t.promptActive = true
	}
	t.inputStart = start
	t.inputStartSet = true
	t.inputFirstWrite = -1
}

// InputEmpty reports whether the live cursor stands at the OSC 133 B input
// start of an active token-bound prompt with no non-space text or soft wrap
// after it on that logical line. It inspects the live screen directly,
// independent of the scrollback view offset.
func (t *Terminal) InputEmpty() bool {
	return t.inputEmpty(false)
}

// InputContinuesBelow reports whether the shell's edit buffer still has
// text on a lower row, even if the user erased the prompt's first line.
func (t *Terminal) InputContinuesBelow() bool {
	cursor, ok := t.CursorPoint()
	return ok && t.inputStartSet && t.inputBottom(t.lineBase(), uint64(t.bufferLineCount()), cursor) > cursor.Line
}

// InputEmptyIgnoringRightPrompt checks the editable part of a fresh prompt.
// Callers must already know no input has been sent since the prompt appeared.
func (t *Terminal) InputEmptyIgnoringRightPrompt() bool {
	return t.inputEmpty(true)
}

// AtInputStart reports whether the live cursor is at the owning shell's
// input marker on an unwrapped row, without inspecting text to its right.
func (t *Terminal) AtInputStart() bool {
	if !t.promptActive || !t.inputStartSet || t.onAlt || t.pend {
		return false
	}
	if t.cy < 0 || t.cy >= len(t.scr.lines) || t.cx < 0 || t.cx > t.cols {
		return false
	}
	cursor := Point{Line: t.scrolled + uint64(t.cy) + 1, Column: t.cx}
	return cursor == t.inputStart && !t.scr.lines[t.cy].wrapped
}

// FreshRightPrompt recognizes a right prompt painted before the first key.
// Zsh can mark input from zle-line-init after drawing both prompt segments.
// In that case there is no first write after the marker to identify the gap.
func (t *Terminal) FreshRightPrompt() bool {
	if t.inputFirstWrite >= 0 {
		return t.inputFirstWrite > t.cx && t.InputEmptyIgnoringRightPrompt()
	}
	if !t.AtInputStart() {
		return false
	}
	l := t.scr.lines[t.cy]
	for x := t.cx; x < min(l.used, len(l.cells)); x++ {
		c := l.cells[x]
		if c.R != 0 || c.Attr&WideTail != 0 || c.tab != 0 {
			return x > t.cx && inputFirstRowWidth(l, x) >= t.cols-1
		}
	}
	return false
}

func (t *Terminal) inputEmpty(ignoreRightPrompt bool) bool {
	if !t.AtInputStart() {
		return false
	}
	l := t.scr.lines[t.cy]
	end := t.cols
	// Zsh moves across unwritten cells to draw its right prompt, normally
	// leaving the final column blank. Keep the original boundary even if
	// edited text later touches that prompt or its first cell is erased.
	if first := t.inputFirstWrite; ignoreRightPrompt && first > t.cx &&
		inputFirstRowWidth(l, first) >= t.cols-1 {
		end = first
	}
	limit := min(len(l.cells), end)
	for x := t.cx; x < limit; x++ {
		c := l.cells[x]
		if c.Attr&WideTail != 0 {
			continue
		}
		if c.R != 0 && c.R != ' ' {
			return false
		}
	}
	for _, mark := range l.marks {
		if int(mark.Col) >= t.cx && int(mark.Col) < end {
			return false
		}
	}
	return true
}

// LiveCursorRow returns the text on the live cursor's row up to the cursor and
// the full trimmed text of that row, independent of the scrollback view offset.
// ok is false when the cursor is at column zero, outside the live screen, or
// splits a wide character.
func (t *Terminal) LiveCursorRow() (before, full string, ok bool) {
	if t.cy < 0 || t.cy >= len(t.scr.lines) || t.cx <= 0 || t.cx > t.cols {
		return "", "", false
	}
	l := t.scr.lines[t.cy]
	if t.cx < t.cols && t.cx < len(l.cells) && l.cells[t.cx].Attr&WideTail != 0 {
		return "", "", false
	}
	var dst []byte
	for x := 0; x < t.cx; x++ {
		var c Cell
		if x < len(l.cells) {
			c = l.cells[x]
		}
		if c.Attr&WideTail != 0 {
			continue
		}
		r := c.R
		if r == 0 {
			r = ' '
		}
		dst = utf8.AppendRune(dst, r)
		for _, mark := range l.marks {
			if int(mark.Col) == x {
				dst = utf8.AppendRune(dst, mark.R)
			}
		}
	}
	return string(dst), l.text(t.cols), true
}

// LiveCursorStamp returns the stable identity and content version of the row
// the live cursor stands on, independent of the scrollback view offset.
// Non-content sequences such as window-title OSC updates leave both unchanged.
func (t *Terminal) LiveCursorStamp() (id, version uint64) {
	if t.cy < 0 || t.cy >= len(t.scr.lines) {
		return 0, 0
	}
	l := t.scr.lines[t.cy]
	return l.id, uint64(l.version)
}

// noteInputText records when printable non-space text is written into the
// shell's editable input region (at or after inputStart), so a fast type-and-erase
// arriving within a single Write call is still observed as having echoed text.
func (t *Terminal) noteInputText(endCol int, nonSpace bool) {
	if t.inputSawText || !nonSpace || !t.promptActive || !t.inputStartSet || t.onAlt {
		return
	}
	line := t.scrolled + uint64(t.cy) + 1
	if line > t.inputStart.Line || (line == t.inputStart.Line && endCol > t.inputStart.Column) {
		if line == t.inputStart.Line && t.inputFirstWrite < 0 {
			t.inputFirstWrite = t.cx
			// A separate run of leading spaces (e.g. before a color
			// change) is input, not a cursor jump to the right prompt.
			if start := t.inputStart.Column; t.cx > start && inputFirstRowWidth(t.scr.lines[t.cy], start) != start {
				t.inputFirstWrite = start
			}
		}
		if start := t.inputStart.Column; line == t.inputStart.Line && t.cx <= start && start < len(t.scr.lines[t.cy].cells) {
			t.inputEchoStart = t.scr.lines[t.cy].cells[start].R
		}
		t.inputSawText = true
	}
}

// InputEchoed reports whether the first text since the last reset matched r
// at the prompt's input position, even if it was erased in the same write.
func (t *Terminal) InputEchoed(r rune) bool {
	return t.inputSawText && r != 0 && !unicode.IsSpace(r) && t.inputEchoStart == r
}

// ResetInputSawText clears the latched record of non-space input written after
// OSC 133 B.
func (t *Terminal) ResetInputSawText() { t.inputSawText, t.inputEchoStart = false, 0 }

// TakeInputSawText reports and clears whether non-space printable text was
// written into the OSC 133 B input region since the last reset or prompt marker.
func (t *Terminal) TakeInputSawText() bool {
	saw := t.inputSawText
	t.ResetInputSawText()
	return saw
}

// BeginMultilineInput lets InputMove cross explicit newlines in the shell's
// editing buffer after a bracketed multiline paste. Ordinary output and PS2
// prompts can contain hard line breaks too, so a break by itself is ambiguous.
func (t *Terminal) BeginMultilineInput() {
	if t.inputStartSet && t.modes.BracketedPaste && !t.onAlt {
		t.multilineInputBottom = max(t.multilineInputBottom, t.scrolled+uint64(t.cy)+1)
	}
}

// noteEditedWrite follows the rows the line editor paints while editing the
// input. Recalling a multiline history entry repaints the buffer across
// hard-broken rows, and some line editors leave the cursor on the first row
// afterwards (zsh's up-line-or-beginning-search calls end-of-line there). Those
// lower rows are still part of the edit buffer. Rows the editor writes on the
// input row or its prompt after them are a redraw over a temporary display,
// such as a completion list, and are not buffer rows. A continuation prompt
// (PS2) ends the previous edit session in bracketed paste mode before it is
// printed, so rows below it are not taken for input.
func (t *Terminal) noteEditedWrite() {
	if !t.inputStartSet || !t.promptActive || t.onAlt || !t.modes.BracketedPaste || t.editReset {
		return
	}
	line := t.scrolled + uint64(t.cy) + 1
	if line > t.inputStart.Line {
		t.editRowDepth = max(t.editRowDepth, line)
	} else {
		t.editRowDepth = 0
	}
}

// noteEditedRow extends the multiline edit range to the row the shell's line
// editor left the cursor on and to the rows it painted below the input in this
// edit. Temporary rows the editor draws below the input (a completion list)
// leave the cursor back on the input row and repaint that row, which clears
// editRowDepth.
func (t *Terminal) noteEditedRow() {
	if !t.inputStartSet || !t.promptActive || t.onAlt {
		return
	}
	line := t.scrolled + uint64(t.cy) + 1
	if t.multilineInputBottom != 0 {
		t.multilineInputBottom = max(t.multilineInputBottom, line, t.editRowDepth)
		return
	}
	if t.editReset || !t.modes.BracketedPaste {
		return
	}
	bottom := max(line, t.editRowDepth)
	if bottom <= t.inputStart.Line {
		return
	}
	t.multilineInputBottom = bottom
}

// EndMultilineInput stops treating hard line breaks as part of the current input.
func (t *Terminal) EndMultilineInput() {
	t.multilineInputBottom = 0
	t.editRowDepth = 0
}

// InputMove is the number of characters the shell's editing cursor has to move
// to stand on the cell at position: negative to the left, zero when it already
// is there. ok is false whenever the move cannot be derived from the screen:
// the shell is not at a prompt it reported, or the cell is outside the input.
// A click beyond the text on an input row means the end of that row.
//
// Characters are counted, not cells, because that is what cursor keys step
// over: the second cell of a wide character is skipped.
func (t *Terminal) InputMove(position Position) (moves int, ok bool) {
	if !t.inputStartSet || t.onAlt || t.pend ||
		position.Row < 0 || position.Row >= t.rows || position.Column < 0 || position.Column >= t.cols {
		return 0, false
	}
	return t.inputMovePoint(t.PointAt(position), false)
}

func (t *Terminal) inputMovePoint(target Point, strict bool) (moves int, ok bool) {
	if !t.inputStartSet || t.onAlt || t.pend || target.Column < 0 || target.Column > t.cols {
		return 0, false
	}
	original := target
	base, count := t.lineBase(), uint64(t.bufferLineCount())
	cursor := Point{Line: t.scrolled + uint64(t.cy) + 1, Column: t.cx}
	start := t.inputStart
	last := max(target.Line, cursor.Line)
	if pointLess(target, start) || pointLess(cursor, start) || start.Line < base || last-base >= count {
		return 0, false
	}
	bottom := t.inputBottom(base, count, cursor)
	for line := start.Line; line < last; line++ {
		if !t.bufferLine(int(line-base)).wrapped && line >= bottom {
			return 0, false
		}
	}
	rowIndex := int(target.Line - base)
	row := t.bufferLine(rowIndex)
	if row.wrapped && strict {
		target.Column = min(target.Column, t.inputWrappedRowEnd(row, rowIndex))
	} else if !row.wrapped {
		var limit int
		if target.Line <= bottom {
			limit = t.inputRowEnd(row, target.Line, cursor)
		} else {
			limit = row.contentWidth()
			if cursor.Line == target.Line {
				limit = max(limit, cursor.Column)
			}
		}
		target.Column = min(target.Column, limit)
	}
	if target.Column < row.cellCount() && row.cellAt(target.Column).Attr&WideTail != 0 && target.Column > 0 {
		target.Column--
	}
	// A partial tab is a screen-cell position the shell cannot address.
	if strict && target.Column < row.cellCount() && row.cellAt(target.Column).tab < 0 {
		return 0, false
	}
	if pointLess(target, start) || (strict && target != original) {
		return 0, false
	}
	sign, from, to := 1, cursor, target
	if pointLess(target, cursor) {
		sign, from, to = -1, target, cursor
	}
	moves, ok = t.charactersBetween(from, to, base, cursor, strict && sign > 0)
	if !ok || moves > maxInputMove {
		return 0, false
	}
	return sign * moves, true
}

// inputBottom is the last row of the multiline edit buffer, or zero when the
// input is a single logical line. The shell's cursor can move back up and
// delete the last rows (zsh clears them with EL and moves on), so the rows the
// cursor has reached are only an upper bound: trailing rows below the cursor
// that hold nothing are not part of the buffer any more.
func (t *Terminal) inputBottom(base, count uint64, cursor Point) uint64 {
	bottom := t.multilineInputBottom
	for bottom > cursor.Line && bottom-base < count && t.bufferLine(int(bottom-base)).contentWidth() == 0 {
		bottom--
	}
	return bottom
}

// inputRowEnd is one past the last column of the editable text in a hard-broken
// row of a multiline input. The shell's cursor is always inside its buffer, so
// it bounds the row from below.
//
// Past the first row, the text ends at the row's last written cell: a line
// editor skips unchanged cells with cursor motion rather than rewriting them,
// so an empty cell between written ones is an indent or a gap inside the
// text, not the end of it. Only the row the prompt ends on can carry a right
// prompt, painted after a gap of cells the shell never wrote.
func (t *Terminal) inputRowEnd(row *line, number uint64, cursor Point) int {
	var end int
	if number == t.inputStart.Line {
		end = inputFirstRowWidth(row, t.inputStart.Column)
	} else {
		end = row.contentWidth()
	}
	if number == cursor.Line {
		end = max(end, cursor.Column)
	}
	return end
}

// inputFirstRowWidth finds the end of the editable text on the row the input
// starts on. Shells can move across unwritten cells to paint a right prompt,
// so the first unwritten cell after the input start ends the text.
func inputFirstRowWidth(row *line, first int) int {
	end := min(row.used, row.cellCount())
	for column := first; column < end; column++ {
		cell := row.cellAt(column)
		if cell.R == 0 && cell.Attr&WideTail == 0 && cell.tab == 0 {
			return column
		}
	}
	return max(first, end)
}

// inputWrappedRowEnd excludes the spare cell before a wide character wraps.
func (t *Terminal) inputWrappedRowEnd(row *line, index int) int {
	return min(row.contentWidth(), t.RetainedRowLayout(index).Width)
}

// charactersBetween counts characters between buffer points. Crossing an
// explicit newline takes one step, and crossing a screen wrap adds none.
// A strict move to the right cannot step through a possible shell suggestion:
// the shell may accept it instead of moving the cursor one character.
func (t *Terminal) charactersBetween(from, to Point, base uint64, cursor Point, rejectSuggestion bool) (int, bool) {
	total := 0
	for line := from.Line; line <= to.Line; line++ {
		first := 0
		if line == from.Line {
			first = from.Column
		}
		index := int(line - base)
		row := t.bufferLine(index)
		stop := to.Column
		if line != to.Line {
			if row.wrapped {
				stop = t.inputWrappedRowEnd(row, index)
			} else {
				stop = t.inputRowEnd(row, line, cursor)
				total++
			}
		}
		for column := first; column < stop; column++ {
			var cell Cell
			if column < row.cellCount() {
				cell = row.cellAt(column)
			}
			if rejectSuggestion && cell.R != 0 && t.IsSuggestionCell(cell) {
				return 0, false
			}
			if cell.Attr&WideTail == 0 && cell.tab >= 0 {
				total++
			}
		}
	}
	return total, true
}

// InputSelectionDelete measures a linear selection inside the shell's current
// editable input, including both endpoint cells, like SelectedRange. Move to
// its end, then erase count characters with Backspace.
// Strict endpoints prevent a selection extending into padding or a right prompt
// from silently becoming a different edit. Buffer points also work in scrollback.
func (t *Terminal) InputSelectionDelete(start, end Point) (move, count int, ok bool) {
	if pointLess(end, start) {
		start, end = end, start
	}
	// Selection endpoints name included cells. Cursor positions name the gap
	// before a cell, so advance past the final selected character first.
	base, retained := t.lineBase(), uint64(t.bufferLineCount())
	if end.Line < base || end.Line-base >= retained || end.Column < 0 || end.Column >= t.cols {
		return 0, 0, false
	}
	row := t.bufferLine(int(end.Line - base))
	if end.Column < row.cellCount() && row.cellAt(end.Column).Attr&WideHead != 0 {
		end.Column++
	}
	end.Column++
	from, fromOK := t.inputMovePoint(start, true)
	to, toOK := t.inputMovePoint(end, true)
	if !fromOK || !toOK || to <= from {
		return 0, 0, false
	}
	return to, to - from, true
}
