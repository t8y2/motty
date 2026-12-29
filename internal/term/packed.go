package term

import (
	"slices"
	"unsafe"
)

// The live grid supports random writes. History is read mostly in order:
// keep a glyph per column and the ends of equal-color spans. The ordinary
// cell representation remains available for tabs and fragmented styles.
// Combining marks and OSC 8 links keep their original column indices.
type packedLine struct {
	chars []historyGlyph
	runs  []styleRun // nil for default text
}

// The Unicode scalar and the cell attributes fit in one word. Wide
// heads and tails alternate on every CJK glyph and must not create a
// separate style run for each column.
type historyGlyph uint32

const runeBits = 21
const glyphMask = 1<<runeBits - 1

func glyphOf(c *Cell) historyGlyph { return historyGlyph(c.R) | historyGlyph(c.Attr)<<runeBits }
func (g historyGlyph) cell() Cell  { return Cell{R: rune(g & glyphMask), Attr: Attr(g >> runeBits)} }

type styleRun struct {
	fg, bg Color
	end    uint16 // exclusive, bounded by maxCols
}

const (
	packedHeader = int(unsafe.Sizeof(packedLine{}))
	styleBytes   = int(unsafe.Sizeof(styleRun{}))
)

func (p *packedLine) bytes() int {
	return packedHeader + cap(p.chars)*4 + cap(p.runs)*styleBytes
}

// Very short rows cost almost as much in headers as they save in
// payload. Keep their cell buffer through ordinary length jitter.
func worthPacking(n int) bool { return n*(historyCellBytes/2-4) >= packedHeader }

// pack stores src independently or leaves the caller to store regular cells.
// Do not spend more on a compact representation than the cells it replaces.
func (l *line) pack(src []Cell) bool {
	l.packedPairs = false
	if !worthPacking(len(src)) {
		return false
	}
	// The common steady state is eviction of a plain row for another
	// plain row. Copy and check for exceptional attributes in one pass.
	if p := l.packed; p != nil && len(p.runs) == 0 && cap(p.chars) >= len(src) && !historyCellCapExcess(cap(p.chars), len(src)) && p.bytes() < len(src)*historyCellBytes {
		chars := p.chars[:len(src)]
		var flags uint32
		for i := range src {
			c := &src[i]
			chars[i] = glyphOf(c)
			flags |= uint32(c.FG|c.BG) | uint32(c.Attr)>>(32-runeBits) | uint32(c.tab)
		}
		if flags == 0 {
			p.chars = chars
			return true
		}
	}
	var prev styleRun
	n := 0
	for i := range src {
		c := &src[i]
		if c.tab != 0 || c.Attr>>(32-runeBits) != 0 {
			return false
		}
		if c.FG != prev.fg || c.BG != prev.bg {
			prev = styleRun{fg: c.FG, bg: c.BG}
			n++
		}
	}
	if n != 0 && src[0].FG == 0 && src[0].BG == 0 {
		n++
	}
	p := l.packedStorage(len(src), n)
	if p == nil {
		return false
	}
	if n == 0 {
		for i := range src {
			c := &src[i]
			p.chars[i] = glyphOf(c)
		}
	} else {
		prev = styleRun{fg: src[0].FG, bg: src[0].BG}
		for i := range src {
			c := &src[i]
			p.chars[i] = glyphOf(c)
			if c.FG != prev.fg || c.BG != prev.bg {
				prev.end = uint16(i)
				p.runs = append(p.runs, prev)
				prev = styleRun{fg: c.FG, bg: c.BG}
			}
		}
		prev.end = uint16(len(src))
		p.runs = append(p.runs, prev)
	}
	l.cells, l.packed = nil, p
	return true
}

func (l *line) cellCount() int {
	if l.packed != nil {
		return len(l.packed.chars)
	}
	return len(l.cells)
}

func (l *line) cellAt(i int) Cell {
	if l.packed == nil {
		return l.cells[i]
	}
	return l.packed.cellAt(i)
}

func (p *packedLine) cellAt(i int) Cell {
	c := p.chars[i].cell()
	if len(p.runs) > 0 {
		lo, hi := 0, len(p.runs)-1
		for lo < hi {
			mid := (lo + hi) / 2
			if i < int(p.runs[mid].end) {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		run := p.runs[lo]
		c.FG, c.BG = run.fg, run.bg
	}
	return c
}

func (l *line) appendCells(dst []Cell, width int) []Cell {
	p := l.packed
	if p == nil {
		return append(dst, l.cells[:width]...)
	}
	dst = slices.Grow(dst, width)
	start := 0
	for _, r := range p.runs {
		end := min(width, int(r.end))
		for _, ch := range p.chars[start:end] {
			c := ch.cell()
			c.FG, c.BG = r.fg, r.bg
			dst = append(dst, c)
		}
		if end == width {
			return dst
		}
		start = end
	}
	for _, ch := range p.chars[start:width] {
		dst = append(dst, ch.cell())
	}
	return dst
}

func (l *line) unpack() {
	if l.packed != nil {
		l.cells = l.appendCells(make([]Cell, 0, l.cellCount()), l.cellCount())
		l.packed = nil
	}
}

// Keep at most one viewport of immutable decoded rows. A view handed out
// before a scroll must remain readable until the next write or resize.
type decodedRow struct {
	id      uint64
	version uint32
	cells   []Cell
}

func (t *Terminal) packedCells(l *line) []Cell {
	if len(t.decoded) != t.rows {
		t.decoded = make([]decodedRow, t.rows)
	}
	slot := &t.decoded[l.id%uint64(t.rows)]
	if slot.id != l.id || slot.version != l.version || slot.cells == nil {
		*slot = decodedRow{l.id, l.version, l.appendCells(nil, min(t.cols, l.cellCount()))}
	}
	return slot.cells
}

// packedStorage applies the same history byte budget to live cells and
// to style spans split directly from compact history during a resize.
func (l *line) packedStorage(width, n int) *packedLine {
	if !worthPacking(width) || packedHeader+n*styleBytes >= width*(historyCellBytes-4) {
		return nil
	}
	p := l.packed
	if p == nil {
		p = &packedLine{}
	}
	if cap(p.chars) < width || historyCellCapExcess(cap(p.chars), width) || packedHeader+4*cap(p.chars)+styleBytes*n >= historyCellBytes*width {
		p.chars = make([]historyGlyph, width)
	}
	p.chars = p.chars[:width]
	if cap(p.runs) < n || p.bytes() >= width*historyCellBytes || cap(p.runs) > 2*n {
		p.runs = make([]styleRun, 0, n)
	}
	p.runs = p.runs[:0]
	return p
}
