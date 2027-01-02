package workbench

import (
	"github.com/vivaui/viva/base"
	"motty/internal/term"
)

// A fragment is a physical terminal row placed in a logical display line.
// Source indexes the presented rows: the command layout when active,
// otherwise rows relative to the PTY viewport (including retained history).
type wrapFragment struct {
	source, x, y, width int
}

type unwrappedView struct {
	enabled           bool
	offset, limit     int
	drag              base.ScrollState
	fragments         []wrapFragment
	caret, match      term.BufferPosition
	version           uint64
	commandGeneration uint64
	snapshot          bool
	topY              int
	wheel             float32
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
	if t.sync == nil {
		return t.liveUnwrapActive()
	}
	if t.sync.commands.valid {
		return t.sync.commands.unwrapped
	}
	return t.unwrapped.enabled && !t.programOwnsGrid()
}

func (t *terminal) liveUnwrapActive() bool {
	if !t.unwrapped.enabled {
		return false
	}
	modes := t.screen.Modes()
	return !modes.AltScreen && modes.Mouse == term.MouseOff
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
		if !t.rawRowLayout(first - 1).Wrapped {
			rows--
			if rows == 0 {
				break
			}
		}
		first--
	}
	return first
}

// rawRowLayout measures a fragment outside the command projection. Held
// rows must be measured against the snapshot, never the live buffer.
func (t *terminal) rawRowLayout(row int) term.RowLayout {
	if t.sync == nil {
		return t.screen.RetainedRowLayout(t.screen.ViewLine(0) + row)
	}
	line := t.presentedRow(row)
	measure := term.RowLayout{Width: t.sync.cols, Used: line.Used, Wrapped: line.Wrapped}
	if line.Wrapped && row+t.sync.visible+1 < len(t.sync.lines) {
		measure.Width = t.screen.WrapWidth(line, t.presentedRow(row+1))
	}
	return measure
}

func (t *terminal) layoutUnwrapped(cols, rows int, cursor term.Cursor) {
	v := &t.unwrapped
	if !t.unwrapActive() || rows < 1 || cols < 1 {
		v.fragments = v.fragments[:0]
		v.limit = 0
		return
	}
	var commands *terminalCommandLayout
	var generation uint64
	baseLine := t.presentedScrollback() - t.presentedViewOffset()
	caret := term.BufferPosition{Line: baseLine + cursor.Y, Column: cursor.X}
	if t.commandBlocksActive() {
		commands = t.commandLayout(rows)
		generation = commands.generation
		caret.Line = commands.rowAt(cursor.Y).retained
	}
	match := term.BufferPosition{Line: -1}
	if t.sync == nil && t.find.open && t.find.active >= 0 && t.find.active < len(t.find.matches) {
		match = t.find.matches[t.find.active].Start
	}
	if len(v.fragments) > 0 && v.version == t.screen.Version() && v.commandGeneration == generation && v.snapshot == (t.sync != nil) && caret == v.caret && match == v.match {
		return
	}
	v.commandGeneration = generation
	v.version, v.snapshot = t.screen.Version(), t.sync != nil
	v.fragments = v.fragments[:0]
	v.limit = 0
	var first, last int
	if commands != nil {
		// The command viewport already holds whole logical lines, including
		// their history fragments and excluding any folded output.
		last = len(commands.lines) - 1
	} else {
		first = t.unwrapStart(rows)
		_, last = t.wrapBounds()
	}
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
		retained := row + baseLine
		var measure term.RowLayout
		if commands != nil {
			retained = commands.lines[row].retained
			measure = commands.lines[row].measure
		} else {
			measure = t.rawRowLayout(row)
		}
		v.fragments = append(v.fragments, wrapFragment{row, x, y, measure.Width})
		used := measure.Used
		if cursor.Visible && row == cursor.Y {
			used = max(used, cursor.X+1)
		}
		v.limit = max(v.limit, x+used-cols)
		if follow.Line >= 0 && retained == follow.Line {
			pos := x + follow.Column
			end := pos + 1
			if match.Line >= 0 {
				if e := t.find.matches[t.find.active].End; e.Line == match.Line {
					end = min(pos+cols, x+e.Column)
				}
			} else if x == 0 && !measure.Wrapped {
				// The whole line fits. Reveal its start too, or following a
				// long command leaves the next prompt clipped at the caret.
				pos = 0
			}
			v.offset = max(end-cols, min(v.offset, pos))
		}
		if measure.Wrapped {
			x += measure.Width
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

// caretLayout gives text input and popovers the same origin as the
// painted cursor, including any hidden output and horizontal scrolling.
func (t *terminal) caretLayout(g terminalGeometry, cw, ch float32) (term.Cursor, terminalGeometry) {
	cursor := t.presentedCursor()
	if t.unwrapActive() {
		cols, rows := t.presentedSize()
		t.layoutUnwrapped(cols, rows, cursor)
		g = t.caretGeometry(g, cursor.Y, cw, ch)
	}
	return cursor, g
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
		if !t.rawRowLayout(row).Wrapped {
			lines--
		}
	}
	for lines < 0 && row < hi {
		if !t.rawRowLayout(row).Wrapped {
			lines++
		}
		row++
	}
	return t.screen.Scroll(rows - 1 - row)
}
