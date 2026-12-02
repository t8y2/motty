package workbench

import (
	"math"
	"time"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/gfx"
)

// terminalBarLinger is how long the scrollbar stays after the view last moved.
const terminalBarLinger = 1000 * time.Millisecond

type scrollbarSize uint8

const (
	scrollbarWide scrollbarSize = iota
	scrollbarMedium
	scrollbarThin
)

func (s scrollbarSize) String() string {
	switch s {
	case scrollbarThin:
		return "thin"
	case scrollbarMedium:
		return "medium"
	default:
		return ""
	}
}

func scrollbarSizeFromString(value string) scrollbarSize {
	switch value {
	case "thin":
		return scrollbarThin
	case "medium":
		return scrollbarMedium
	default:
		return scrollbarWide
	}
}

func (s scrollbarSize) pixels() float32 {
	switch s {
	case scrollbarThin:
		return 4
	case scrollbarMedium:
		return 6
	default:
		return base.ScrollAreaBarSize
	}
}

// terminalScrollbarShown reports whether the presented terminal has history to
// scroll through. The alternate screen has none; during a synchronized update
// the bar stays visible against the held snapshot so progress bars using DEC
// mode 2026 do not flicker the scrollbar or drop its fade animation.
func (t *terminal) terminalScrollbarShown() bool {
	if t.presentedAltScreen() {
		return false
	}
	if t.sync != nil || !t.foldsActive() || !t.hasFolds() {
		return t.presentedScrollback() > 0
	}
	_, rows := t.screen.Size()
	total, _ := t.displayScroll(rows)
	return total > rows
}

// paintTerminalScrollbar paints the bar over the right edge of the grid, in the
// terminal's own colors since the application theme has no say in what the
// terminal's ground looks like. fade scales the bar's opacity, 0 being hidden.
func (state *State) paintTerminalScrollbar(canvas *gfx.Canvas, session *Session, geometry terminalGeometry) {
	if !session.term.terminalScrollbarShown() || state.cellHeight <= 0 {
		return
	}
	fade := state.terminalBarFade(canvas, session)
	theme := state.Theme()
	theme.Border = withAlpha(state.termPal.termFG, 0.22*fade)
	theme.MutedForeground = withAlpha(state.termPal.termFG, 0.55*fade)
	session.term.pageIdentity(session.ID)
	id := session.term.parts.At(terminalPartScrollbar)
	bar := state.terminalScrollGeometry(session, geometry.area)
	paintScrollbarBar(canvas, theme, bar, true, id, state.messages.Tools.ScrollbarLabel, "", true, false)
	state.dragTerminalScrollbar(canvas, session, geometry)
}

// dragTerminalScrollbar hands the press on the bar to viva's scrollbar: a press on
// the thumb drags it, and a press beside it pages towards the pointer, one page at
// a time, repeating while it is held and stopping when the thumb reaches the
// pointer. The terminal keeps its view in the screen, so the gesture's offset is
// read back as rows and applied there.
func (state *State) dragTerminalScrollbar(canvas *gfx.Canvas, session *Session, geometry terminalGeometry) {
	t := session.term
	if state.modal != modalNone || state.activeSection != sectionTerminal || state.cellHeight <= 0 {
		return
	}
	screen := t.screen
	// The bar's own geometry already relates the content to the viewport the way
	// LayoutScrollArea measured them, padding included, so the gesture reads the
	// same numbers the bar was painted with instead of counting rows again.
	area := state.terminalScrollGeometry(session, geometry.area)
	t.scrollDrag.Content = area.Content.Height
	t.scrollDrag.Viewport = area.Viewport.Height
	t.scrollDrag.Offset = area.OffsetY
	before := t.scrollDrag.Offset
	frame := base.Frame{Surface: canvas}
	frame.DragScrollbar(&t.scrollDrag, t.parts.At(terminalPartScrollbar), area, base.AxisY)
	if t.scrollDrag.Offset == before {
		// The gesture did not move the thumb, so there is nothing to apply.
		// Reading the offset back anyway would relate the presented snapshot
		// to the live scrollback. While a synchronized update holds a frame
		// the two grow apart: history inserted behind the held frame (a
		// program streaming output with DEC 2026) would scroll the live view
		// back by that many lines and leave the program's input line out of
		// sight.
		return
	}
	rows := int(math.Round(float64(t.scrollDrag.Offset / state.cellHeight)))
	var want int
	if t.foldsActive() && t.hasFolds() {
		_, screenRows := screen.Size()
		total, _ := t.displayScroll(screenRows)
		want = max(total-screenRows, 0) - rows
	} else {
		want = screen.Scrollback() - rows
	}
	if want != t.displayOffset {
		t.scrollDisplay(want - t.displayOffset)
	}
}

// terminalBarFade is how opaque the scrollbar is in this frame. The bar is lit
// while the pointer is anywhere over the terminal or its bar and while it is
// dragged, and fades out when the pointer leaves. A view moved by the keyboard
// lights it for terminalBarLinger, since the pointer may be elsewhere. It asks
// for the frame that starts the fade.
func (state *State) terminalBarFade(canvas *gfx.Canvas, session *Session) float32 {
	t := session.term
	session.term.pageIdentity(session.ID)
	id := session.term.parts.At(terminalPartScrollbar)
	now := canvas.Now()
	offset := t.presentedViewOffset()
	if t.foldsActive() && t.hasFolds() {
		offset = t.displayOffset
	}
	hovered := canvas.Hovered()
	over := t.scrollDrag.Dragging() || canvas.Pressed() == id || hovered == id || hovered == session.term.controlID
	if offset != t.barOffset {
		t.barOffset, t.barSince, t.barLit = offset, now, true
	}
	target := float32(0)
	if over {
		target = 1
	} else if t.barLit {
		if remaining := terminalBarLinger - (now - t.barSince); remaining > 0 {
			target = 1
			canvas.RequestFrameIn(remaining)
		} else {
			t.barLit = false
		}
	}
	return canvas.Animate(id, 0, target, gfx.DefaultMotion())
}

// terminalScrollGeometry is the terminal bar's geometry without painting it.
// The bar is as thick as the full-size scroll area the component draws.
func (state *State) terminalScrollGeometry(session *Session, area gfx.Rect) base.ScrollAreaGeometry {
	t := session.term
	scrollback, offset := t.presentedScrollback(), t.presentedScrollback()-t.presentedViewOffset()
	if t.foldsActive() && t.hasFolds() {
		_, rows := t.screen.Size()
		total, displayOffset := t.displayScroll(rows)
		scrollback, offset = max(total-rows, 0), displayOffset
	}
	history := float32(max(scrollback, 0)) * state.cellHeight
	return base.LayoutScrollArea(area, gfx.Size{Width: area.Width, Height: area.Height + history},
		base.ScrollAreaLayout{
			OffsetY: float32(max(offset, 0)) * state.cellHeight,
			BarSize: state.terminalScrollbarSize.pixels(),
		})
}
