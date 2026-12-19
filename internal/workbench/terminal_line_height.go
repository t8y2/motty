package workbench

import (
	"math"
	"strconv"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/termsize"
)

// The spacing between terminal rows: how tall each line is drawn, as a percentage
// of the font's own line box. 100 is that box exactly, so the default looks as it
// always has; less packs more onto the screen, more gives the text room.
const (
	terminalLineHeightMin     = 90
	terminalLineHeightMax     = 150
	terminalLineHeightStep    = 5
	terminalLineHeightDefault = 100
)

// terminalLineHeightFactor is the multiplier a row's height is drawn at on top of
// the font's cell. A value outside the slider's range (a damaged file) is clamped.
func (state *State) terminalLineHeightFactor() float32 {
	return min(max(state.terminalLineHeight.Value, terminalLineHeightMin), terminalLineHeightMax) / 100
}

// restoreTerminalLineHeight reads the saved spacing. Files written before the
// slider stored one of three names instead of a percentage; those keep the spacing
// they chose.
func (state *State) restoreTerminalLineHeight(saved savedState) {
	percent := saved.TerminalLineHeightPercent
	if percent == 0 {
		switch saved.TerminalLineHeight {
		case "compact":
			percent = 90
		case "roomy":
			percent = 125
		default:
			percent = terminalLineHeightDefault
		}
	}
	state.terminalLineHeight.Value = float32(min(max(percent, terminalLineHeightMin), terminalLineHeightMax))
}

func (state *State) paintTerminalLineHeightSetting(page *settingsPage) {
	slider := &state.terminalLineHeight
	label := state.messages.Tools.LineHeightRow
	// No label association: a slider is dragged, so the row's blank space must not press it.
	page.editing("terminal_line_height", "terminal_line_height_percent")
	page.lineFor(gfx.ID{}, label, "", 182, func() {
		ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
			wasDragging := slider.Dragging()
			control := ui.Slider(slider).Range(terminalLineHeightMin, terminalLineHeightMax).Step(terminalLineHeightStep).
				Label(label).Hit(hitTerminalLineHeight, label).Grow(1).Shrink(1)
			// The page routes slider keys by the state ID; match the explicit row hit.
			slider.ID = hitTerminalLineHeight
			changed := control.Changed()
			if !slider.Dragging() && (wasDragging || changed) {
				state.save()
			}
			ui.Text(strconv.Itoa(int(slider.Value)) + "%").FontSize(metrics.FontSizeS).Color(state.pal.muted).MinWidth(metrics.ScaledText(36)).Shrink(0).TextEnd()
		})
	})
}

// measureTerminalCell is the terminal's cell at the current font, size and line
// spacing, measured on the window's own canvas: its text engine knows the advance
// and the line box of the font that draws the terminal, so the columns and rows are
// the ones that font gives. Until the first paint the cell is the reference estimate
// the state was made with. A changed cell refits every terminal, whichever setting
// (font, size, spacing, display scale, installed fonts) moved it.
func (state *State) measureTerminalCell(canvas *gfx.Canvas) {
	width, height := canvas.MonoCellSize(state.terminalFontSize, state.terminalFontFace)
	height *= state.terminalLineHeightFactor()
	if width == state.cellWidth && height == state.cellHeight {
		state.syncCellPixels()
		return
	}
	state.cellWidth, state.cellHeight = width, height
	state.fitTerminals()
	state.syncCellPixels()
}

// cellPixels is one character cell in device pixels: the cell the font measured,
// in the units a pty's window size and the terminal's pixel size reports use. A
// HiDPI display draws each logical pixel as more than one, and a program sizing
// an image by the cell is asking about the screen it is shown on, not about the
// layout's units.
func (state *State) cellPixels() (width, height int) {
	scale := state.pixelScale
	if scale <= 0 {
		scale = 1
	}
	return int(math.Round(float64(state.cellWidth) * float64(scale))),
		int(math.Round(float64(state.cellHeight) * float64(scale)))
}

// terminalSize is the size of a cols×rows grid at the current cell.
func (state *State) terminalSize(cols, rows int) termsize.Size {
	width, height := state.cellPixels()
	return termsize.Size{Cols: cols, Rows: rows, PixelWidth: cols * width, PixelHeight: rows * height}
}

// syncCellPixels hands the cell in device pixels to every screen, whose size
// reports answer from it, and re-tells every shell whose text area in pixels
// moved. A font, line-spacing or display-scale change moves the pixels even when
// the grid stays the same, and a program that lays images out by the cell would
// otherwise keep the old one until the next window resize.
func (state *State) syncCellPixels() {
	width, height := state.cellPixels()
	if width == state.cellPixelWidth && height == state.cellPixelHeight {
		return
	}
	state.cellPixelWidth, state.cellPixelHeight = width, height
	for index := range state.sessions {
		session := &state.sessions[index]
		state.retellPixels(session.term, state.terminalOnScreen(session))
	}
	if login := state.ai.login; login != nil {
		state.retellPixels(login.term, true)
	}
}

// retellPixels gives one terminal the current cell and tells its shell the text
// area that cell gives. A shell already waiting to hear a size is left to
// settle, which takes the pixels as they are then; a terminal that is not on
// screen queues its size until it is painted.
func (state *State) retellPixels(t *terminal, onScreen bool) {
	if t == nil || t.screen == nil {
		return
	}
	t.screen.SetCellPixels(state.cellPixelWidth, state.cellPixelHeight)
	if t.shell == nil || t.ended || t.shellWaiting {
		return
	}
	cols, rows := t.screen.Size()
	if onScreen {
		if size := state.terminalSize(cols, rows); size != t.shellSize {
			state.tellShellSize(t, size)
		}
		return
	}
	state.queueShellSize(t, cols, rows)
}
