package workbench

import (
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
)

// historyState is a five-row terminal with sixty numbered lines behind it.
func historyState() (*State, *Session, terminalGeometry) {
	state, session, geometry := selectionState()
	var text strings.Builder
	for line := 0; line < 65; line++ {
		fmt.Fprintf(&text, "line %d\r\n", line)
	}
	session.term.write([]byte(text.String()))
	return state, session, geometry
}

// terminalBarPress delivers one pointer event to the terminal's bar through the
// canvas, with the press held on pressed, so viva's scrollbar gesture - which
// reads the canvas rather than the window - sees a press the runtime still
// reports.
func terminalBarPress(state *State, session *Session, geometry terminalGeometry, canvas *gfx.Canvas, pressed gfx.ID, kind gfx.PointerEventKind, x, y float32) {
	event := gfx.PointerEvent{
		Kind: kind, Button: gfx.PointerButtonPrimary, Target: terminalTestScrollbar(session),
		Captured: kind != gfx.PointerDown, X: x, Y: y, Viewport: state.viewport,
	}
	canvas.DeliverPointer(event, state.viewport, func(c *gfx.Canvas, size gfx.Size) {
		c.SetInteraction(gfx.ID{}, pressed, gfx.ID{}, false)
		state.paintGrid(c, session, geometry)
	})
}

// barAlpha paints the terminal with the pointer over hover and returns how
// opaque its scrollbar is.
func barAlpha(canvas *gfx.Canvas, state *State, session *Session, geometry terminalGeometry, at time.Duration, hover gfx.ID) float32 {
	canvas.SetClock(func() time.Duration { return at })
	canvas.SetInteraction(hover, gfx.ID{}, gfx.ID{}, false)
	canvas.BeginFrame()
	state.paintGrid(canvas, session, geometry)
	canvas.EndFrame()
	return state.terminalBarFade(canvas, session)
}
