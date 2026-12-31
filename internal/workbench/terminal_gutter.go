package workbench

import (
	"strconv"
	"time"

	"motty/internal/term"

	"github.com/vivaui/viva/gfx"
)

// terminalGutter is what the strip at the left of the terminal shows for each
// line: its number, the time its content was written, both, or nothing. The
// strip belongs to logical lines: a soft-wrapped run paints its number and
// time once, on the row that begins it, so a resize that rewraps the text into
// more or fewer rows skips the extra rows and moves no number or time around
// it. A program that repaints a line in place (top, a progress bar) moves that
// line's time forward with every write.
//
// The gutter takes its width from the terminal's columns, auto-sizing its
// line-number block per terminal from gutterMinNumberChars up to
// gutterMaxNumberChars as the line count crosses powers of ten. The grid, the
// pty size the remote is told, selection, links, find and mouse coordinates all
// start at geometry.left, so moving that edge keeps every one of them consistent
// with no overlay and no second coordinate system.
//
// The alternate screen omits line numbers even with local history. It uses
// the whole width, but with margins preserved the strip stays blank.
type terminalGutter uint8

const (
	gutterOff terminalGutter = iota
	gutterNumbers
	gutterTime
	gutterBoth
)

const (
	gutterMinNumberChars = 4 // 1..9999 without resizing: an ordinary session never crosses it
	gutterMaxNumberChars = 6 // up to 999999, then the low digits
	gutterRuleGap        = float32(16)
)

// The layouts use fixed-width fields, so their lengths also give the
// number of cells to reserve for the timestamp.
func (state *State) gutterTimeLayout() string {
	switch {
	case state.terminalGutterDate && state.terminalGutterMillis:
		return time.DateTime + ".000"
	case state.terminalGutterDate:
		return time.DateTime
	case state.terminalGutterMillis:
		return time.TimeOnly + ".000"
	default:
		return time.TimeOnly
	}
}

func (gutter terminalGutter) String() string {
	switch gutter {
	case gutterNumbers:
		return "numbers"
	case gutterTime:
		return "time"
	case gutterBoth:
		return "both"
	}
	return "off"
}

func terminalGutterFromString(value string) terminalGutter {
	switch value {
	case "numbers":
		return gutterNumbers
	case "time":
		return gutterTime
	case "both":
		return gutterBoth
	}
	return gutterOff
}

func (gutter terminalGutter) numbers() bool { return gutter == gutterNumbers || gutter == gutterBoth }
func (gutter terminalGutter) times() bool   { return gutter == gutterTime || gutter == gutterBoth }

// gutterNumberDigits is the cell count needed to show line, clamped to the
// gutter's minimum and maximum digit width. Lines past 999999 wrap to their
// low six digits, so the column stays at gutterMaxNumberChars once reached.
func gutterNumberDigits(line uint64) int {
	digits := 1
	for ; line >= 10 && digits < gutterMaxNumberChars; line /= 10 {
		digits++
	}
	return max(digits, gutterMinNumberChars)
}

// gutterNumberChars is the digit columns reserved for t's line numbers. It
// grows monotonically at powers of ten up to gutterMaxNumberChars and never
// advances from the alternate screen or mid-synchronized update, so a program's
// momentary rows or a scrolling history do not jump the digit column.
func (t *terminal) gutterNumberChars() int {
	if t == nil {
		return gutterMinNumberChars
	}
	chars := max(t.gutterDigits, gutterMinNumberChars)
	if t.screen == nil || t.screen.Modes().AltScreen || t.sync != nil {
		return chars
	}
	if needed := gutterNumberDigits(t.cursorLine()); needed > chars {
		chars = needed
		t.gutterDigits = chars
	}
	return chars
}

// chars is the gutter's text width in cells for a number column of numberChars digits.
func (gutter terminalGutter) chars(numberChars, timeChars int) int {
	n := 0
	if gutter.numbers() {
		n += numberChars
	}
	if gutter.times() {
		n += timeChars
	}
	if gutter.numbers() && gutter.times() {
		n++ // a cell between the two
	}
	return n
}

// gutterWidthFor is the pixels the gutter takes from the left of t's grid in a
// pane of paneWidth. A paneWidth of 0 leaves the strip at its full size. Narrow
// panes keep minTerminalCols of the grid, so drawing, hit-testing and the PTY
// all start from this same width.
func (state *State) gutterWidthFor(t *terminal, paneWidth float32) float32 {
	if state.terminalGutter == gutterOff || state.cellWidth <= 0 || state.expandAlternateScreen(t) {
		return 0
	}
	numberChars := 0
	if state.terminalGutter.numbers() {
		numberChars = t.gutterNumberChars()
	}
	chars := state.terminalGutter.chars(numberChars, len(state.gutterTimeLayout()))
	if chars == 0 {
		return 0
	}
	width := snap(float32(chars)*state.cellWidth) + gutterRuleGap
	if paneWidth <= 0 {
		return width
	}
	pad := state.terminalPad.padding()
	maxWidth := paneWidth - 2*pad.x - float32(minTerminalCols)*state.cellWidth
	if maxWidth < 0 {
		maxWidth = 0
	}
	if width > maxWidth {
		return maxWidth
	}
	return width
}

// gutterWidth is the pixels the gutter takes for a default (minimum-width) terminal.
func (state *State) gutterWidth() float32 {
	return state.gutterWidthFor(nil, 0)
}

func (state *State) wallMillis() int64 {
	if state.wallClock != nil {
		return state.wallClock()
	}
	return time.Now().UnixMilli()
}

// stampTerminal turns line timestamps on or off for a terminal. Off, the
// emulator records nothing.
func (state *State) stampTerminal(t *terminal) {
	if state.terminalGutter.times() {
		t.screen.SetClockMillis(state.wallMillis)
	} else {
		t.screen.SetClockMillis(nil)
	}
}

func (state *State) setTerminalGutter(gutter terminalGutter) bool {
	if state.terminalGutter == gutter {
		return false
	}
	state.terminalGutter = gutter
	if !gutter.times() {
		state.terminalGutterDate = false
		state.terminalGutterMillis = false
	}
	state.applyTerminalGutter()
	return true
}

func (state *State) setTerminalGutterDate(date bool) bool {
	return state.setGutterTimeOption(&state.terminalGutterDate, date)
}

func (state *State) setTerminalGutterMillis(millis bool) bool {
	return state.setGutterTimeOption(&state.terminalGutterMillis, millis)
}

// Enabling either timestamp option also shows the time, keeping any
// line numbers already on screen.
func (state *State) setGutterTimeOption(option *bool, enabled bool) bool {
	if *option == enabled && (!enabled || state.terminalGutter.times()) {
		return false
	}
	*option = enabled
	if enabled {
		switch state.terminalGutter {
		case gutterOff:
			state.terminalGutter = gutterTime
		case gutterNumbers:
			state.terminalGutter = gutterBoth
		}
	}
	state.applyTerminalGutter()
	return true
}

// toggleTerminalGutterDate shows or hides the date in the strip's
// timestamps, turning the timestamps themselves on if they were hidden.
func (state *State) toggleTerminalGutterDate() {
	if state.setTerminalGutterDate(!state.terminalGutterDate) {
		state.save()
	}
}

// toggleTerminalGutterMillis shows or hides the milliseconds in the strip's
// timestamps, turning the timestamps themselves on if they were hidden.
func (state *State) toggleTerminalGutterMillis() {
	if state.setTerminalGutterMillis(!state.terminalGutterMillis) {
		state.save()
	}
}

// toggleTerminalGutterNumbers shows or hides the line numbers in the strip,
// leaving the timestamps as they were.
func (state *State) toggleTerminalGutterNumbers() {
	gutter := gutterOff
	switch {
	case state.terminalGutter.numbers() && state.terminalGutter.times():
		gutter = gutterTime
	case state.terminalGutter.numbers():
		gutter = gutterOff
	case state.terminalGutter.times():
		gutter = gutterBoth
	default:
		gutter = gutterNumbers
	}
	if state.setTerminalGutter(gutter) {
		state.save()
	}
}

// toggleTerminalGutterTime shows or hides the timestamps in the strip, leaving
// the line numbers as they were.
func (state *State) toggleTerminalGutterTime() {
	gutter := gutterOff
	switch {
	case state.terminalGutter.numbers() && state.terminalGutter.times():
		gutter = gutterNumbers
	case state.terminalGutter.times():
		gutter = gutterOff
	case state.terminalGutter.numbers():
		gutter = gutterBoth
	default:
		gutter = gutterTime
	}
	if state.setTerminalGutter(gutter) {
		state.save()
	}
}

// applyTerminalGutter applies the strip the page's choice already wrote to the
// terminals that are open and refits them to its width. Hiding the timestamps
// also clears the date and millisecond flags, whichever control wrote the mode.
func (state *State) applyTerminalGutter() {
	if !state.terminalGutter.times() {
		state.terminalGutterDate = false
		state.terminalGutterMillis = false
	}
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil {
			state.stampTerminal(t)
		}
	}
	state.fitTerminals()
}

// gutterEntry caches the text of one row's gutter so a repaint of unchanged
// rows formats nothing.
type gutterEntry struct {
	number uint64
	at     int64
	mode   terminalGutter
	layout string
	// line is the number as digits, written is the time of day; either is empty
	// when the mode leaves it out or the row has not been written.
	line    string
	written string
}

// gutterStyles are the two tones of the strip. Both take the scheme's bright
// cyan, so the strip reads as part of the terminal's palette and follows the
// scheme, with the time a step quieter than the line number. Mono matters: a plain label
// is set in the proportional face, where digits differ in width and the time
// column wobbles; MonoFace alone only picks which fixed-pitch font Mono uses.
func gutterStyles(size float32, face gfx.MonoFace, pal *palette) (number, written gfx.TextStyle) {
	cyan := gfx.RGB(pal.ansi[14][0], pal.ansi[14][1], pal.ansi[14][2])
	// Cyan thinned over a light background loses contrast fast, so a scheme with
	// dark text gets a firmer tone.
	numberAlpha, writtenAlpha := float32(0.85), float32(0.65)
	if fg := pal.termFG; fg.Red+fg.Green+fg.Blue < 1.5 {
		numberAlpha, writtenAlpha = 1, 0.85
	}
	number = gfx.TextStyle{Size: size, Color: withAlpha(cyan, numberAlpha), Mono: true, MonoFace: face}
	written = number
	written.Color = withAlpha(cyan, writtenAlpha)
	return number, written
}

// rowHasGutterContent reports whether row still holds visible content or wraps
// onto the next row, so cursor-up progress redraws keep numbering lines below
// the active cursor without revealing untouched or erased blank rows at the
// bottom of the grid.
func rowHasGutterContent(line term.Row) bool {
	if line.Wrapped || len(line.Marks) > 0 {
		return true
	}
	limit := min(line.Used, len(line.Cells))
	for _, cell := range line.Cells[:limit] {
		if (cell.R != 0 && cell.R != ' ') || cell.BG != 0 || cell.Attr&(term.Underline|term.Inverse|term.Strike) != 0 {
			return true
		}
	}
	return false
}

// paintGutter draws the strip for row. entry is the row's cache entry. The
// number is right-aligned against the rule's side of its block so the digits
// line up whatever their count; the time starts after it.
// A row that continues the line above it shows nothing: the line keeps the number
// and time of the row that begins it, so rewrapping leaves the strip as it was.
func (state *State) paintGutter(canvas *gfx.Canvas, entry *rowEntry, t *terminal, geometry terminalGeometry, row int, y float32, number, written gfx.TextStyle) {
	numbers, heads := t.presentedGutter()
	var lineNumber uint64
	if t.commandBlocksActive() {
		item := t.presentedCommandRow(row)
		if !item.logicalHead {
			return
		}
		lineNumber = item.logicalNumber
	} else if t.unwrapActive() && len(numbers) > 0 {
		index := row - t.unwrapped.fragments[0].source
		lineNumber = numbers[0] + uint64(t.unwrapped.fragments[index].y) - uint64(t.unwrapped.topY)
	} else if row < 0 || row >= len(heads) || row >= len(numbers) || !heads[row] {
		return
	} else {
		lineNumber = numbers[row]
	}

	mode := state.terminalGutter
	layout := state.gutterTimeLayout()
	line := t.presentedRow(row)
	cached := &entry.gutter
	if cached.mode != mode || cached.layout != layout || cached.number != lineNumber || cached.at != line.WrittenMillis || (cached.line == "" && cached.written == "") {
		cached.number, cached.at, cached.mode, cached.layout = lineNumber, line.WrittenMillis, mode, layout
		cached.line, cached.written = formatGutter(mode, layout, lineNumber, line.WrittenMillis)
	}
	numberChars := t.gutterNumberChars()
	gutterWidth := state.gutterWidthFor(t, geometry.area.Width)
	left := geometry.left - gutterWidth
	clipRight := geometry.left - gutterRuleGap/2
	if clipRight <= left {
		return
	}
	canvas.Clip(gfx.Rect{X: left, Y: y, Width: clipRight - left, Height: state.cellHeight})
	defer canvas.Unclip()
	if cached.line != "" {
		width := float32(numberChars) * state.cellWidth
		canvas.LabelAligned(cached.line, gfx.Rect{X: left, Y: y, Width: width, Height: state.cellHeight}, number, gfx.AlignRight)
		left += width + state.cellWidth
	}
	if cached.written != "" {
		canvas.Label(cached.written, gfx.Rect{X: left, Y: y, Width: float32(len(layout))*state.cellWidth + 1, Height: state.cellHeight}, written)
	}
}

// formatGutter is the two texts of a gutter: the line number and the time.
func formatGutter(mode terminalGutter, layout string, number uint64, written int64) (line, at string) {
	if mode.numbers() {
		var scratch [gutterMaxNumberChars]byte
		line = string(strconv.AppendUint(scratch[:0], number%1000000, 10))
	}
	if mode.times() && written != 0 {
		var scratch [len(time.DateTime + ".000")]byte
		at = string(time.UnixMilli(written).AppendFormat(scratch[:0], layout))
	}
	return line, at
}
