package workbench

import (
	"math"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

// terminalRenderInterval caps how often the terminal grid uploads newly
// scrolled rows while output is continuously backlogged (for example, `tail -f`
// on a fast-growing log). Parsing in pumpFor keeps running on every Wake so
// throughput is unaffected; between paint intervals the cached row snapshot is
// re-emitted with identical TextIdentity and runs so Viva reuses its existing
// textures and skips Direct2D rasterization.
const terminalRenderInterval = time.Second / 30

type heldGridRow struct {
	id    uint64
	text  string
	runs  []gfx.TextRun
	spans []bgSpan
}

type renderThrottleKey struct {
	cols, rows   int
	cellWidth    float32
	cellHeight   float32
	fontSize     float32
	fontFace     gfx.MonoFace
	fg, bg       gfx.Color
	cursorColor  gfx.Color
	ligaturesOff bool
	inactive     bool
	focused      bool
	area         gfx.Rect
	left, top    float32
	dark         bool
	epoch        uint16
	hideAppBG    bool
}

type terminalRenderThrottle struct {
	flooding  bool
	valid     bool
	lastPaint time.Duration
	key       renderThrottleKey
	cursor    term.Cursor
	caretX    int
	blinkOn   bool
	block     bool
	labelW    float32
	rows      []heldGridRow
}

func (rt *terminalRenderThrottle) notePump(outputPending bool) {
	rt.flooding = outputPending
}

func (rt *terminalRenderThrottle) reset() {
	rt.flooding = false
	rt.valid = false
	rt.rows = rt.rows[:0]
}

func (rt *terminalRenderThrottle) shouldHold(now time.Duration, key renderThrottleKey, eligible bool) (time.Duration, bool) {
	if !eligible || !rt.flooding || !rt.valid || rt.key != key {
		return 0, false
	}
	elapsed := now - rt.lastPaint
	if elapsed < 0 || elapsed >= terminalRenderInterval {
		return 0, false
	}
	return max(terminalRenderInterval-elapsed, time.Millisecond), true
}

func (rt *terminalRenderThrottle) beginCapture(now time.Duration, key renderThrottleKey, rows int, cursor term.Cursor, caretX int, blinkOn, block bool, labelW float32) {
	rt.valid = true
	rt.lastPaint = now
	rt.key = key
	rt.cursor = cursor
	rt.caretX = caretX
	rt.blinkOn = blinkOn
	rt.block = block
	rt.labelW = labelW
	if cap(rt.rows) < rows {
		rt.rows = make([]heldGridRow, rows)
	} else {
		rt.rows = rt.rows[:rows]
	}
}

func (rt *terminalRenderThrottle) captureRow(row int, entry *rowEntry) {
	if row < 0 || row >= len(rt.rows) {
		return
	}
	dst := &rt.rows[row]
	dst.id = entry.id
	dst.text = entry.text
	dst.runs = append(dst.runs[:0], entry.runs...)
	dst.spans = append(dst.spans[:0], entry.spans...)
}

func (state *State) paintHeldGrid(canvas *gfx.Canvas, session *Session, geometry terminalGeometry, id gfx.ID, sensitive, focused, declareHit bool, pal *palette, style gfx.TextStyle) {
	t := session.term
	rt := &t.renderThrottle
	cols, rows := rt.key.cols, rt.key.rows
	cellWidth, cellHeight := rt.key.cellWidth, rt.key.cellHeight
	inactive := rt.key.inactive

	canvas.Clip(geometry.area)
	for row := 0; row < rows && row < len(rt.rows); row++ {
		entry := &rt.rows[row]
		y := geometry.top + float32(row)*cellHeight
		for _, span := range entry.spans {
			from := geometry.left + float32(span.from)*cellWidth
			to := geometry.left + float32(span.to)*cellWidth
			canvas.Fill(gfx.Rect{X: from, Y: y, Width: to - from, Height: cellHeight}, span.color)
		}
	}
	for row := 0; row < rows && row < len(rt.rows); row++ {
		entry := &rt.rows[row]
		if len(entry.runs) == 0 {
			continue
		}
		last := entry.runs[len(entry.runs)-1]
		rowCols := min(int(last.Column+last.Cells)+1, cols)
		rowWidth := min(float32(math.Ceil(float64(float32(rowCols)*cellWidth)))+1, rt.labelW)
		identity := gfx.TextIdentity{}
		if entry.id != 0 {
			identity = gfx.TextIdentity{Owner: session.ID, Item: entry.id}
		}
		y := geometry.top + float32(row)*cellHeight
		canvas.LabelRunsWithIdentity(identity, entry.text, gfx.Rect{X: geometry.left, Y: y, Width: rowWidth, Height: cellHeight}, style, cellWidth, entry.runs)
	}
	cursor := rt.cursor
	if cursor.Visible && cursor.Y < rows {
		cursorColor := pal.cursor
		if inactive {
			cursorColor.Alpha *= 0.45
		}
		x := geometry.left + float32(rt.caretX)*cellWidth
		y := geometry.top + float32(cursor.Y)*cellHeight
		switch {
		case !rt.blinkOn:
		case cursor.Style == term.CursorUnderline:
			underline := state.terminalCursorThickness.underline()
			canvas.Fill(gfx.Rect{X: x, Y: y + cellHeight - underline, Width: cellWidth, Height: underline}, cursorColor)
		case cursor.Style == term.CursorBar:
			canvas.Fill(gfx.Rect{X: x, Y: y, Width: state.terminalCursorThickness.bar(), Height: cellHeight}, cursorColor)
		case !focused:
			canvas.Fill(gfx.Rect{X: x, Y: y, Width: cellWidth, Height: 1}, cursorColor)
			canvas.Fill(gfx.Rect{X: x, Y: y + cellHeight - 1, Width: cellWidth, Height: 1}, cursorColor)
			canvas.Fill(gfx.Rect{X: x, Y: y, Width: 1, Height: cellHeight}, cursorColor)
			canvas.Fill(gfx.Rect{X: x + cellWidth - 1, Y: y, Width: 1, Height: cellHeight}, cursorColor)
		}
	}
	canvas.Unclip()

	if declareHit {
		canvas.HitWithOptions(id, geometry.area, t.accessibleName(state.messages.LabelTerminalFmt, session.Address), gfx.HitOptions{
			Role: gfx.RoleTerminal, Cursor: t.pointerCursor(), Autofocus: session.ID == state.activeSessionID,
			TextSelection: t.accessibleSelection(geometry, cellWidth, cellHeight, sensitive),
		})
	}
}
