package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
)

func (state *State) paintADBStartupNotice(canvas *gfx.Canvas, session *Session, bounds gfx.Rect) {
	shell, ok := session.term.shell.(*adbStartupShell)
	if !ok {
		return
	}
	shell.mu.Lock()
	waiting, hintAt := !shell.ready, shell.hintAt
	shell.mu.Unlock()
	if !waiting {
		return
	}
	if delay := time.Until(hintAt); delay > 0 {
		canvas.RequestFrameIn(delay)
		return
	}
	width := min(float32(340), bounds.Width-16)
	if width <= 0 || bounds.Height < 1 {
		return
	}
	height := min(float32(28), bounds.Height)
	panel := gfx.Rect{
		X:      bounds.X + bounds.Width - width - 8,
		Y:      bounds.Y + min(float32(44), max(0, bounds.Height-height-8)),
		Width:  width,
		Height: height,
	}
	paintRoundedBorder(canvas, panel, radius.control, 1, state.pal.line, state.pal.surface)
	canvas.LabelCenter(state.messages.Tools.ADBPreparing, gfx.Rect{
		X: panel.X + 8, Y: panel.Y, Width: width - 16, Height: height,
	}, gfx.TextStyle{Size: 12, Color: state.pal.text})
}
