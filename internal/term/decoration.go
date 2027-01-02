package term

import (
	"strings"
	"unicode/utf8"
)

// Decoration changes retained cells, so it follows normal scrolling and
// reflow and disappears when a program overwrites those cells.
type Decoration struct {
	Foreground, Background *Color
	Hyperlink              string
	WholeLine              bool
}

// DecorateLogical applies a regex byte range within a retained logical line.
// expected is the line at match time. If it has been rewritten or evicted,
// nothing is changed. A partial match can still be decorated after more text
// was appended. Wide characters and their combining marks form one cell span.
func (t *Terminal) DecorateLogical(logical uint64, expected string, from, to int, decoration Decoration) bool {
	if t.onAlt || from < 0 || to < from || to > len(expected) {
		return false
	}
	lineNumber, ok := t.FirstLineOfLogical(logical)
	if !ok {
		return false
	}
	first := int(lineNumber - t.lineBase())
	current, _, ok := t.logicalLineText(first, 16*1024, true)
	if !ok || !strings.HasPrefix(current, expected) {
		return false
	}
	token := uint32(0)
	if decoration.Hyperlink != "" {
		token = t.internHyperlink([]byte(decoration.Hyperlink))
		if token == 0 {
			return false
		}
	}
	position, changed, histGrew := 0, false, false
	for index := first; index < t.bufferLineCount(); index++ {
		line := t.bufferLine(index)
		inHistory := index < t.histCount
		beforeBytes := 0
		if inHistory {
			beforeBytes = lineHistoryBytes(line)
			line.unpack()
		}
		end := min(line.used, len(line.cells), t.cols)
		marked := 0
		if len(line.marks) > 0 {
			marked = int(line.marks[len(line.marks)-1].Col) + 1
		}
		for end > marked && line.cells[end-1].R == 0 && line.cells[end-1].Attr&WideTail == 0 {
			end--
		}
		columns := end
		if decoration.WholeLine {
			columns = t.cols
			if len(line.cells) < columns {
				stored := len(line.cells)
				if cap(line.cells) >= columns {
					line.cells = line.cells[:columns]
					clear(line.cells[stored:])
				} else {
					cells := make([]Cell, columns)
					copy(cells, line.cells)
					line.cells = cells
				}
				line.restoreSpaces(stored)
				line.fitHyperlinks(columns)
			}
			line.span(0, columns)
		}
		mark := 0
		rowChanged := false
		for column := 0; column < columns; column++ {
			cell := &line.cells[column]
			if cell.Attr&WideTail != 0 {
				continue
			}
			start := position
			if column < end {
				r := cell.R
				if r == 0 {
					r = ' '
				}
				position += utf8.RuneLen(r)
				for mark < len(line.marks) && int(line.marks[mark].Col) <= column {
					if int(line.marks[mark].Col) == column {
						position += utf8.RuneLen(line.marks[mark].R)
					}
					mark++
				}
			}
			if !decoration.WholeLine && (position <= from || start >= to) {
				continue
			}
			width := 1
			if cell.Attr&WideHead != 0 && column+1 < len(line.cells) {
				width = 2
			}
			for offset := range width {
				cell := &line.cells[column+offset]
				if decoration.Foreground != nil {
					cell.FG = *decoration.Foreground
				}
				if decoration.Background != nil {
					cell.BG = *decoration.Background
				}
				if token != 0 {
					line.setHyperlink(column+offset, token)
				}
			}
			rowChanged = true
		}
		if rowChanged {
			line.version++
			changed = true
		}
		if inHistory {
			line.pack(line.cells)
			if delta := lineHistoryBytes(line) - beforeBytes; delta != 0 {
				t.histBytes += delta
				if delta > 0 {
					histGrew = true
				}
			}
		}
		if !line.wrapped {
			break
		}
	}
	if histGrew {
		t.historyRing.trimHistory(t)
	}
	if changed {
		t.version++
	}
	return changed
}

// SetTitle updates the terminal title using the same filtering as OSC 0/2.
func (t *Terminal) SetTitle(value string) { t.setTitle([]byte(value)) }
