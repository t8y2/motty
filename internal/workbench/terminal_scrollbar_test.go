package workbench

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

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

func TestTerminalScrollbarBottomGap(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bottom    int
		short     bool
		container string
	}{
		{"none", 0, false, ""},
		{"five rows", 5, false, ""},
		{"short split", 5, true, ""},
		{"container", 5, false, "demo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			session.host.System = sshconn.SystemLinux
			session.containerName = tc.container
			state.terminalBottomRows = tc.bottom
			view := openWorkbenchHeadless(t, state)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			height, reserved := 600, tc.bottom
			if tc.short {
				if !state.splitActivePane(layoutcore.Vertical) || !state.ActivatePane(session.ID) {
					t.Fatal("could not split the terminal")
				}
				// Leave room for just two spare rows above the minimum.
				reserved = 2
				pad := state.terminalPad.padding()
				cells := (float32(minTerminalRows+reserved) + 0.5) * state.cellHeight
				height = int(windowBarHeight) + 2*int(infoBarHeight+pad.top+pad.bottom+cells)
			}
			check(view.Resize(880, height))
			shell.say(strings.Repeat("line\r\n", 220))
			state.Wake()
			check(view.Frame())

			g := state.layout()
			grid := paintedRect(t, view, terminalTestHit(state, session))
			track := paintedRect(t, view, terminalTestScrollbar(session))
			if g.bottomGap != float32(reserved)*state.cellHeight || grid != g.area {
				t.Fatalf("terminal input = %+v, layout = %+v, want %d reserved rows", grid, g, reserved)
			}
			bottom := grid.Bottom() + g.bottomGap
			if track.Y != grid.Y || track.Bottom() != bottom || track.Right() != grid.Right() {
				t.Fatalf("track = %+v, grid = %+v, want bottom %g", track, grid, bottom)
			}
			pty := state.terminalSize(g.cols, g.rows)
			resizes := shell.resizeCount()
			term := session.term
			history := term.presentedScrollback()
			x, y := track.X+track.Width/2, bottom-8
			check(view.Move(x, y))
			check(view.Rest())
			var thumb gfx.Rect
			for _, p := range view.Snapshot().Primitives {
				if p.Radius > 0 && p.Color.Alpha > 0 && pointInRect(x, y, p.Bounds) {
					thumb = p.Bounds
					if p.Clipped {
						thumb = intersectRect(thumb, p.Clip)
					}
				}
			}
			// Allow for the scrollbar's one-pixel inset and pixel snapping.
			if thumb.Bottom() < bottom-2 || thumb.Bottom() > bottom {
				t.Fatalf("painted thumb = %+v, want bottom near %g", thumb, bottom)
			}

			// Grab the bottom of the thumb by coordinate, through the page's hit
			// testing. With a margin this point is below the terminal input.
			check(view.Press(x, y))
			check(view.Move(x, track.Y+track.Height/2))
			if offset := term.presentedViewOffset(); offset <= 0 || offset >= history {
				t.Fatalf("drag from the bottom reached offset %d of %d", offset, history)
			}
			check(view.Move(x, y))
			check(view.Release(x, y))
			if term.presentedViewOffset() != 0 || term.presentedClip() != 0 {
				t.Fatal("dragging back to the bottom did not reach the latest output")
			}

			// Scroll back into history and page down through the same point.
			check(view.Scroll(gfx.ScrollEvent{
				X: g.left + 1, Y: g.top + 1, Precise: true, DeltaY: -float32(history/2) * state.cellHeight,
			}))
			before := term.presentedViewOffset()
			check(view.Click(x, y))
			page := int(math.Round(float64(grid.Height / state.cellHeight)))
			if after := term.presentedViewOffset(); after <= 0 || after != before-page {
				t.Fatalf("track click moved %d -> %d, want one page of %d rows", before, after, page)
			}
			if shell.lastSize() != pty || shell.resizeCount() != resizes || term.presentedScrollback() != history {
				t.Fatalf("scrolling changed PTY or history: %+v, %d lines", shell.lastSize(), term.presentedScrollback())
			}
		})
	}
}
