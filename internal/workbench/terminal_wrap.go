package workbench

import (
	"github.com/vivaui/viva/base"
	"motty/internal/term"
)

// A fragment is a physical terminal row placed in a logical display line.
// Source rows are relative to the PTY viewport, including retained history.
type wrapFragment struct {
	source, x, y, width int
}

type unwrappedView struct {
	enabled       bool
	offset, limit int
	drag          base.ScrollState
	fragments     []wrapFragment
	caret, match  term.BufferPosition
	version       uint64
	snapshot      bool
	topY          int
	wheel         float32
}

func (state *State) toggleTerminalWordWrap() {
	state.setTerminalWordWrap(!state.terminalWordWrapOff)
	state.save()
}

func (state *State) setTerminalWordWrap(off bool) {
	state.terminalWordWrapOff = off
	for i := range state.sessions {
		if t := state.sessions[i].term; t != nil {
			t.setUnwrapped(off)
		}
	}
}

func (t *terminal) setUnwrapped(enabled bool) {
	if t.unwrapped.enabled != enabled {
		t.screen.Scroll(0)
		t.unwrapped = unwrappedView{enabled: enabled}
		t.links.clear()
	}
}

func (t *terminal) programOwnsGrid() bool {
	return t.presentedAltScreen() || t.screen.Modes().Mouse != term.MouseOff
}

func (t *terminal) unwrapActive() bool {
	return t.unwrapped.enabled && !t.programOwnsGrid() && !t.commandBlocksActive()
}

func (t *terminal) wrapBounds() (int, int) {
	if t.sync != nil {
		return -t.sync.visible, len(t.sync.lines) - 1 - t.sync.visible
	}
	_, rows := t.screen.Size()
	return -t.screen.ViewLine(0), rows - 1 + t.screen.ViewOffset()
}

// Start at the bottom of the physical viewport so a prompt stays in sight
// even when a single line extends far into history. At the oldest retained
// line, fill any remaining space from below the viewport.
func (t *terminal) unwrapStart(rows int) int {
	lo, _ := t.wrapBounds()
	first := rows - 1
	for first > lo {
		if !t.presentedRow(first - 1).Wrapped {
			rows--
			if rows == 0 {
				break
			}
		}
		first--
	}
	return first
}

func (t *terminal) layoutUnwrapped(cols, rows int, cursor term.Cursor) {
	v := &t.unwrapped
	if !t.unwrapActive() || rows < 1 || cols < 1 {
		v.fragments = v.fragments[:0]
		v.limit = 0
		return
	}
	baseLine := t.presentedScrollback() - t.presentedViewOffset()
	caret := term.BufferPosition{Line: baseLine + cursor.Y, Column: cursor.X}
	match := term.BufferPosition{Line: -1}
	if t.sync == nil && t.find.open && t.find.active >= 0 && t.find.active < len(t.find.matches) {
		match = t.find.matches[t.find.active].Start
	}
	if len(v.fragments) > 0 && v.version == t.screen.Version() && v.snapshot == (t.sync != nil) && caret == v.caret && match == v.match {
		return
	}
	v.version, v.snapshot = t.screen.Version(), t.sync != nil
	v.fragments = v.fragments[:0]
	v.limit = 0
	first := t.unwrapStart(rows)
	_, last := t.wrapBounds()
	follow := term.BufferPosition{Line: -1}
	if match.Line >= 0 && match != v.match {
		follow = match
	} else if match.Line < 0 && cursor.Visible && caret != v.caret && t.presentedViewOffset() == 0 {
		follow = caret
	}
	v.match, v.caret = match, caret
	x, y := 0, 0
	for row := first; row <= last && y < rows; row++ {
		if row == 0 {
			v.topY = y
		}
		line := t.presentedRow(row)
		width := cols
		if line.Wrapped && row < last {
			width = t.screen.WrapWidth(line, t.presentedRow(row+1))
		}
		v.fragments = append(v.fragments, wrapFragment{row, x, y, width})
		used := line.Used
		if cursor.Visible && row == cursor.Y {
			used = max(used, cursor.X+1)
		}
		v.limit = max(v.limit, x+used-cols)
		if follow.Line >= 0 && row+baseLine == follow.Line {
			pos := x + follow.Column
			end := pos + 1
			if match.Line >= 0 {
				if e := t.find.matches[t.find.active].End; e.Line == match.Line {
					end = min(pos+cols, x+e.Column)
				}
			} else if x == 0 && !line.Wrapped {
				// The whole line fits. Reveal its start too, or following a
				// long command leaves the next prompt clipped at the caret.
				pos = 0
			}
			v.offset = max(end-cols, min(v.offset, pos))
		}
		if line.Wrapped {
			x += width
		} else {
			x = 0
			y++
		}
	}
	v.offset = min(v.limit, max(0, v.offset))
}

func (v *unwrappedView) position(x, y int) term.Position {
	x += v.offset
	var p term.Position
	for _, f := range v.fragments {
		if f.y > y {
			break
		}
		p = term.Position{Row: f.source, Column: min(f.width-1, max(0, x-f.x))}
		if f.y == y && x < f.x+f.width {
			break
		}
	}
	return p
}

func (t *terminal) fragment(i int) wrapFragment {
	if t.unwrapActive() {
		return t.unwrapped.fragments[i]
	}
	return wrapFragment{source: i, y: i}
}

func (t *terminal) fragmentGeometry(g terminalGeometry, f wrapFragment, cw, ch float32) terminalGeometry {
	if t.unwrapActive() {
		g.left += float32(f.x-t.unwrapped.offset) * cw
		g.top += float32(f.y-f.source) * ch
	}
	return g
}

func (t *terminal) caretGeometry(g terminalGeometry, row int, cw, ch float32) terminalGeometry {
	if t.unwrapActive() && len(t.unwrapped.fragments) > 0 {
		i := row - t.unwrapped.fragments[0].source
		if i >= 0 && i < len(t.unwrapped.fragments) {
			return t.fragmentGeometry(g, t.unwrapped.fragments[i], cw, ch)
		}
	}
	return g
}

func (t *terminal) scrollLines(lines int) bool {
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		return t.commandScrollBy(lines, rows)
	}
	if !t.unwrapActive() || t.sync != nil {
		return t.screen.Scroll(lines)
	}
	_, rows := t.screen.Size()
	lo, hi := t.wrapBounds()
	row := rows - 1
	for lines > 0 && row > lo {
		row--
		if !t.presentedRow(row).Wrapped {
			lines--
		}
	}
	for lines < 0 && row < hi {
		if !t.presentedRow(row).Wrapped {
			lines++
		}
		row++
	}
	return t.screen.Scroll(rows - 1 - row)
}
