package workbench

import (
	"github.com/vivaui/viva/gfx"
)

func (state *State) paintTerminalLink(canvas *gfx.Canvas, terminal *terminal, geometry terminalGeometry, row int) {
	link, ok := terminal.links.hoveredLink(terminal.screen)
	if !ok {
		return
	}
	line := terminal.screen.ViewLine(0) + row
	if terminal.commandBlocksActive() {
		line = terminal.presentedRetainedIndex(row)
	}
	from, to, ok := link.RowSpan(line, geometry.cols)
	if !ok {
		return
	}
	left := geometry.left + float32(from)*state.cellWidth
	right := geometry.left + float32(to)*state.cellWidth
	y := geometry.top + float32(row+1)*state.cellHeight - 1
	canvas.Fill(gfx.Rect{X: left, Y: y, Width: right - left, Height: 1}, state.pal.text)
}
