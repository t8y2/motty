package term

import "unicode/utf8"

// LogicalLineText reads the logical line containing view row, joining only
// soft-wrapped rows, including those in scrollback. id names its first row.
// Empty padding at a wide-character wrap is omitted; spaces actually written
// before a wrap are preserved. ok is false for an invalid row or a line longer
// than maxBytes, so consumers of untrusted output can bound their work.
func (t *Terminal) LogicalLineText(row, maxBytes int) (text string, id uint64, ok bool) {
	return t.logicalLineText(t.ViewLine(row), maxBytes, false)
}

// LiveLineText reads the logical line under the live cursor, independently of
// scrollback viewing. Written trailing spaces are preserved, so prompt regexes
// can match them. The identity survives soft wraps and terminal resizing.
func (t *Terminal) LiveLineText(maxBytes int) (text string, id uint64, ok bool) {
	index := t.cy + t.activeHistory().histCount
	text, _, ok = t.logicalLineText(index, maxBytes, true)
	return text, t.scr.lines[t.cy].logical, ok
}

// LiveLogicalLineAbove reads the logical line directly above the live cursor's
// logical line, independently of scrollback viewing. It returns ok == false
// when the live cursor line is the first line in the buffer or is itself
// soft-wrapped from the previous row.
func (t *Terminal) LiveLogicalLineAbove(maxBytes int) (text string, ok bool) {
	if t == nil || t.cy < 0 || t.cy >= len(t.scr.lines) {
		return "", false
	}
	index := t.cy + t.activeHistory().histCount
	if index <= 0 || t.bufferLine(index-1).wrapped {
		return "", false
	}
	text, _, ok = t.logicalLineText(index-1, maxBytes, false)
	return text, ok
}

func (t *Terminal) logicalLineText(index, maxBytes int, preserveSpaces bool) (text string, id uint64, ok bool) {
	if index < 0 || maxBytes <= 0 {
		return "", 0, false
	}
	first, last := index, index
	for first > 0 && t.bufferLine(first-1).wrapped {
		first--
		if last-first >= maxBytes {
			return "", 0, false
		}
	}
	for last+1 < t.bufferLineCount() && t.bufferLine(last).wrapped {
		last++
		if last-first >= maxBytes {
			return "", 0, false
		}
	}
	var scratch [256]byte
	data := scratch[:0]
	for index := first; index <= last; index++ {
		line := t.bufferLine(index)
		end := min(line.used, line.cellCount(), t.cols)
		marked := 0
		if len(line.marks) > 0 {
			marked = int(line.marks[len(line.marks)-1].Col) + 1
		}
		for end > marked {
			cell := line.cellAt(end - 1)
			if cell.Attr&WideTail != 0 || cell.R != 0 && (preserveSpaces || index != last || cell.R != ' ') {
				break
			}
			end--
		}
		mark := 0
		for x := 0; x < end; x++ {
			cell := line.cellAt(x)
			if cell.Attr&WideTail != 0 {
				continue
			}
			r := cell.R
			if r == 0 {
				r = ' '
			}
			data = utf8.AppendRune(data, r)
			if len(data) > maxBytes {
				return "", 0, false
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) < x {
				mark++
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) == x {
				data = utf8.AppendRune(data, line.marks[mark].R)
				if len(data) > maxBytes {
					return "", 0, false
				}
				mark++
			}
		}
	}
	return string(data), t.bufferLine(first).id, true
}

// ForEachLogLiveLineChunk emits the logical line under the live main-screen
// cursor in bounded UTF-8 chunks without dropping lines longer than the buffer.
// Written trailing spaces are preserved. Returns the line's logical identity.
func (t *Terminal) ForEachLogLiveLineChunk(emit func(chunk []byte, id uint64)) (id uint64, ok bool) {
	if t == nil || t.onAlt || t.cy < 0 || t.cy >= len(t.scr.lines) {
		return 0, false
	}
	id = t.scr.lines[t.cy].logical
	index := t.cy + t.activeHistory().histCount
	first, last := index, index
	for first > 0 && t.bufferLine(first-1).wrapped {
		first--
	}
	for last+1 < t.bufferLineCount() && t.bufferLine(last).wrapped {
		last++
	}
	var scratch [4096]byte
	data := scratch[:0]
	flush := func() {
		if len(data) > 0 {
			emit(data, id)
			data = scratch[:0]
		}
	}
	for i := first; i <= last; i++ {
		line := t.bufferLine(i)
		end := min(line.used, line.cellCount(), t.cols)
		marked := 0
		if len(line.marks) > 0 {
			marked = int(line.marks[len(line.marks)-1].Col) + 1
		}
		for end > marked {
			cell := line.cellAt(end - 1)
			if cell.Attr&WideTail != 0 || cell.R != 0 {
				break
			}
			end--
		}
		mark := 0
		for x := 0; x < end; x++ {
			cell := line.cellAt(x)
			if cell.Attr&WideTail != 0 {
				continue
			}
			r := cell.R
			if r == 0 {
				r = ' '
			}
			if len(data)+utf8.UTFMax > len(scratch) {
				flush()
			}
			data = utf8.AppendRune(data, r)
			for mark < len(line.marks) && int(line.marks[mark].Col) < x {
				mark++
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) == x {
				if len(data)+utf8.UTFMax > len(scratch) {
					flush()
				}
				data = utf8.AppendRune(data, line.marks[mark].R)
				mark++
			}
		}
	}
	flush()
	return t.scr.lines[t.cy].logical, true
}

// RowIsWrapped reports whether view row is part of a soft-wrapped line
// (either it continues on the next row, or the row before it wrapped into it).
func (t *Terminal) RowIsWrapped(row int) bool {
	if t == nil {
		return false
	}
	index := t.ViewLine(row)
	if index < 0 || index >= t.bufferLineCount() {
		return false
	}
	if t.bufferLine(index).wrapped {
		return true
	}
	return index > 0 && t.bufferLine(index-1).wrapped
}

// LogicalLineRows returns the slice of visible or retained Rows that form the
// soft-wrapped logical line containing view row, including any rows in scrollback.
func (t *Terminal) LogicalLineRows(row int) []Row {
	if t == nil {
		return nil
	}
	index := t.ViewLine(row)
	if index < 0 || index >= t.bufferLineCount() {
		return nil
	}
	first, last := index, index
	for first > 0 && t.bufferLine(first-1).wrapped {
		first--
	}
	for last+1 < t.bufferLineCount() && t.bufferLine(last).wrapped {
		last++
	}
	count := last - first + 1
	if count <= 1 {
		return []Row{t.Row(row)}
	}
	rows := make([]Row, count)
	for i := 0; i < count; i++ {
		rows[i] = t.rowOf(t.bufferLine(first + i))
	}
	return rows
}

// LogicalLineRange returns the retained-buffer bounds of the logical line at a
// view row, clipped to the retained lines from through to. The walk stops at
// the clip, so a line soft-wrapped across the whole history costs only the rows
// the caller asked about.
func (t *Terminal) LogicalLineRange(row, from, to int) (first, last int, ok bool) {
	if t == nil {
		return 0, 0, false
	}
	index := t.ViewLine(row)
	from, to = max(from, 0), min(to, t.bufferLineCount()-1)
	if index < from || index > to {
		return 0, 0, false
	}
	first, last = index, index
	for first > from && t.bufferLine(first-1).wrapped {
		first--
	}
	for last < to && t.bufferLine(last).wrapped {
		last++
	}
	return first, last, true
}

// logicalNumberCache is the logical line number of one buffer row, kept from one
// gutter frame to the next so LogicalLineNumbers counts only the rows the view
// moved over instead of walking the whole scrollback. A write cannot move it:
// the rows before the first visible row are history rows, which do not change,
// so only a drop from the oldest end, a reflow or a clear can invalidate it;
// those paths adjust or clear it. See LogicalLineNumbers.
type logicalNumberCache struct {
	row    int    // the buffer row the number is for
	number uint64 // the logical line number of that row
	id     uint64 // the row's identity, so a buffer shift invalidates the cache
	valid  bool
}

// dropOldest moves the cache down one row after a line left the oldest end of the buffer,
// or drops it when its own row did. The rows that stay keep their numbers.
func (c *logicalNumberCache) dropOldest() {
	if !c.valid {
		return
	}
	if c.row == 0 {
		c.valid = false
		return
	}
	c.row--
}

// lineHead reports whether buffer row i begins a logical line:
// row 0 when the last dropped line did not wrap into it, every other row whose predecessor did not wrap.
func (t *Terminal) lineHead(i int) bool {
	return i == 0 && !t.droppedWrapped || i > 0 && !t.bufferLine(i-1).wrapped
}

// logicalLineNumber returns the number of the logical line buffer row i belongs to,
// counting every line the buffer has dropped and every line head up to i.
// It moves the cache to i, so the next frame counts only the rows the view moved
// over and the cost of a frame does not grow with the scrollback.
func (t *Terminal) logicalLineNumber(i int) uint64 {
	cache := &t.logicalNumbers
	if !cache.valid || cache.row >= t.bufferLineCount() || (cache.row >= 0 && t.bufferLine(cache.row).id != cache.id) {
		cache.row, cache.number = -1, t.scrolled-uint64(t.histCount)-t.droppedContinuations
	}
	for cache.row < i {
		cache.row++
		if t.lineHead(cache.row) {
			cache.number++
		}
	}
	for cache.row > i {
		if t.lineHead(cache.row) {
			cache.number--
		}
		cache.row--
	}
	cache.id, cache.valid = t.bufferLine(cache.row).id, true
	return cache.number
}

// LogicalLineNumbers fills numbers and heads for every view row: numbers[row]
// is the 1-based number of the row's logical line among every line the main
// buffer has produced, counting a soft-wrapped run as one line, and heads[row]
// says whether the row begins that line. A continuation row carries its line's
// number and shows nothing of its own, so rewrapping a line into more or fewer
// rows moves no number: the rows around it keep what they had. Numbers count
// past dropped history the way LineNumber does. It returns the slices, grown
// to the row count. A call costs the rows on screen plus the rows the view
// moved over since the last call, not the scrollback. On the alternate screen,
// where the numbers are not meaningful, every row is numbered as LineNumber
// numbers it.
func (t *Terminal) LogicalLineNumbers(numbers []uint64, heads []bool) ([]uint64, []bool) {
	rows := t.ViewRows()
	if len(numbers) < rows {
		numbers = make([]uint64, rows)
	}
	if len(heads) < rows {
		heads = make([]bool, rows)
	}
	numbers, heads = numbers[:rows], heads[:rows]
	if t.onAlt {
		for row := range numbers {
			numbers[row], heads[row] = t.LineNumber(row), true
		}
		return numbers, heads
	}
	top := t.histCount - t.view
	count := t.logicalLineNumber(top)
	for i := top; i < top+rows; i++ {
		head := t.lineHead(i)
		if i > top && head {
			count++
		}
		numbers[i-top], heads[i-top] = count, head
	}
	return numbers, heads
}

// LogicalLineNumberAt returns the same number and head flag LogicalLineNumbers
// reports for a retained buffer row. A projection that omits some rows uses
// this to number the rows it does show without pretending the omitted rows do
// not exist.
func (t *Terminal) LogicalLineNumberAt(index int) (number uint64, head, ok bool) {
	if t == nil || index < 0 || index >= t.bufferLineCount() {
		return 0, false, false
	}
	if t.onAlt {
		return t.RetainedLine(index), true, true
	}
	return t.logicalLineNumber(index), t.lineHead(index), true
}

// RetainedLogicalIndex maps a retained row to a zero-based logical line.
// The first retained row counts even when the beginning of its line was
// evicted. The exclusive end maps to the number of retained logical lines.
func (t *Terminal) RetainedLogicalIndex(row int) int {
	n := t.bufferLineCount()
	if row < 0 || row > n {
		return -1
	}
	if t.onAlt || row == 0 {
		return row
	}
	if row == n {
		return t.RetainedLogicalIndex(n-1) + 1
	}
	first := t.scrolled - uint64(t.histCount) - t.droppedContinuations
	if !t.droppedWrapped {
		first++
	}
	return int(t.logicalLineNumber(row) - first)
}

// RetainedLogicalStart returns the first retained row of a logical line.
// Walk from the number cache so following output only visits the viewport.
// Logical identities need not be ordered after a program inserts rows.
func (t *Terminal) RetainedLogicalStart(index int) int {
	n := t.bufferLineCount()
	if index < 0 || index >= n {
		return -1
	}
	if t.onAlt || index == 0 {
		return index
	}
	row := min(max(t.logicalNumbers.row, 0), n-1)
	current := t.RetainedLogicalIndex(row)
	for current < index && row+1 < n {
		row++
		if t.lineHead(row) {
			current++
		}
	}
	for row > 0 && (current > index || !t.lineHead(row)) {
		if t.lineHead(row) {
			current--
		}
		row--
	}
	if current != index {
		return -1
	}
	return row
}

// RowLayout describes a physical fragment of a logical line. Width omits
// the unused column before a wide character that wrapped to the next row.
type RowLayout struct {
	Width, Used int
	Wrapped     bool
}

// RetainedRowLayout measures a row without decoding packed history. Most
// fragments of a long line are outside the horizontal viewport.
func (t *Terminal) RetainedRowLayout(index int) RowLayout {
	if index < 0 || index >= t.bufferLineCount() {
		return RowLayout{}
	}
	l := t.bufferLine(index)
	result := RowLayout{Width: t.cols, Used: min(t.cols, l.used, l.cellCount()), Wrapped: l.wrapped}
	if l.wrapped && index+1 < t.bufferLineCount() {
		next := t.bufferLine(index + 1)
		if next.cellCount() > 0 {
			var last Cell
			if l.cellCount() >= t.cols {
				last = l.cellAt(t.cols - 1)
			}
			result.Width = wrapWidth(t.cols, last, next.cellAt(0))
		}
	}
	return result
}

// RetainedRow returns a read-only row in the retained buffer.
func (t *Terminal) RetainedRow(index int) (Row, bool) {
	if t == nil || index < 0 || index >= t.bufferLineCount() {
		return Row{}, false
	}
	return t.rowOf(t.bufferLine(index)), true
}
