package workbench

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/base"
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

func frontMostHitAt(hits []gfx.Hit, x, y float32) (gfx.Hit, bool) {
	for i := len(hits) - 1; i >= 0; i-- {
		hit := hits[i]
		if hit.Container || hit.ID.IsZero() {
			continue
		}
		if pointInRect(x, y, hit.Bounds) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func TestPaintScrollbarBarTakesEdge(t *testing.T) {
	theme := gfx.Theme{
		Border:          gfx.Color{Red: 0.5, Green: 0.5, Blue: 0.5, Alpha: 1},
		MutedForeground: gfx.Color{Red: 0.8, Green: 0.8, Blue: 0.8, Alpha: 1},
		Ring:            gfx.Color{Red: 0.2, Green: 0.5, Blue: 0.9, Alpha: 1},
	}
	bounds := gfx.Rect{Width: 400, Height: 300}
	content := gfx.Size{Width: 900, Height: 900}
	id := gfx.Item(42)

	for _, size := range []struct {
		name string
		bar  scrollbarSize
	}{
		{"wide", scrollbarWide},
		{"medium", scrollbarMedium},
		{"thin", scrollbarThin},
	} {
		for _, vertical := range []bool{false, true} {
			axis := "horizontal"
			if vertical {
				axis = "vertical"
			}
			t.Run(size.name+"/"+axis, func(t *testing.T) {
				geometry := base.LayoutScrollArea(bounds, content, base.ScrollAreaLayout{BarSize: size.bar.pixels()})

				var hidden gfx.Canvas
				hidden.BeginFrame()
				paintScrollbarBar(&hidden, theme, geometry, vertical, id, "Scroll", "", false, false)
				hidden.EndFrame()
				if len(hidden.Hits()) != 0 {
					t.Fatalf("hidden scrollbar emitted hits: %+v", hidden.Hits())
				}

				transparent := theme
				transparent.Border.Alpha = 0
				transparent.MutedForeground.Alpha = 0
				var faded gfx.Canvas
				faded.BeginFrame()
				paintScrollbarBar(&faded, transparent, geometry, vertical, id, "Scroll", "", true, false)
				faded.EndFrame()
				if hits := faded.Hits(); len(hits) != 1 || hits[0].TakesEdge {
					t.Fatalf("transparent scrollbar must leave the resize edge available: %+v", hits)
				}

				var shown gfx.Canvas
				shown.BeginFrame()
				paintScrollbarBar(&shown, theme, geometry, vertical, id, "Scroll", "10", true, false)
				shown.EndFrame()
				if len(shown.Hits()) != 1 {
					t.Fatalf("shown scrollbar emitted %d hits, want 1", len(shown.Hits()))
				}
				hit := shown.Hits()[0]
				if hit.ID != id || hit.Role != gfx.RoleSeparator || hit.Value != "10" || hit.Focusable || !hit.TakesEdge {
					t.Fatalf("scrollbar hit = %+v, want ID=%v Role=Separator Value=10 Focusable=false TakesEdge=true", hit, id)
				}
			})
		}
	}
}

func TestTerminalScrollbarsClaimWindowEdgeAcrossSizes(t *testing.T) {
	for _, tc := range []struct {
		name string
		size scrollbarSize
		want float32
	}{
		{"wide", scrollbarWide, base.ScrollAreaBarSize},
		{"medium", scrollbarMedium, 6},
		{"thin", scrollbarThin, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			session.host.System = sshconn.SystemLinux
			state.terminalBottomRows = 0
			state.terminalScrollbarSize = tc.size
			state.setTerminalWordWrap(true)
			view := openWorkbenchHeadless(t, state)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			check(view.Resize(880, 600))
			longLine := strings.Repeat("W", 240)
			shell.say(strings.Repeat("line\r\n", 120) + longLine)
			state.Wake()
			check(view.Frame())

			term := session.term
			if !term.unwrapActive() || term.unwrapped.limit <= 0 {
				t.Fatalf("expected horizontal overflow, unwrapActive=%v limit=%d", term.unwrapActive(), term.unwrapped.limit)
			}
			if term.presentedScrollback() <= 0 {
				t.Fatalf("expected scrollback history, got %d", term.presentedScrollback())
			}

			grid := paintedRect(t, view, terminalTestHit(state, session))
			check(view.Move(grid.X+grid.Width/2, grid.Y+grid.Height/2))
			check(view.Rest())
			hits := view.Snapshot().Hits
			hID := terminalControlParts(session.ID).At(terminalPartHorizontalScrollbar)
			vID := terminalTestScrollbar(session)
			hTrack := paintedRect(t, view, hID)
			vTrack := paintedRect(t, view, vID)
			if hTrack.Height != tc.want || vTrack.Width != tc.want {
				t.Fatalf("bar thicknesses = (h:%g, v:%g), want %g", hTrack.Height, vTrack.Width, tc.want)
			}
			if hTrack.Bottom() != grid.Bottom() || vTrack.Right() != grid.Right() {
				t.Fatalf("tracks = (h:%+v, v:%+v), grid = %+v", hTrack, vTrack, grid)
			}

			// The terminal body itself must leave TakesEdge false so window borders
			// outside the scrollbars keep resizing.
			gridX, gridY := grid.X+grid.Width/2, grid.Y+grid.Height/2
			gridHit, ok := frontMostHitAt(hits, gridX, gridY)
			if !ok || gridHit.ID != terminalTestHit(state, session) || gridHit.TakesEdge {
				t.Fatalf("interior grid hit = %+v (ok=%v), want terminal hit with TakesEdge=false", gridHit, ok)
			}

			// Vertical bar along the right edge must be front-most and claim the edge.
			vx, vy := vTrack.Right()-2, vTrack.Y+vTrack.Height/2
			vHit, ok := frontMostHitAt(hits, vx, vy)
			if !ok || vHit.ID != vID || !vHit.TakesEdge {
				t.Fatalf("vertical edge hit at (%g,%g) = %+v (ok=%v), want %v with TakesEdge=true", vx, vy, vHit, ok, vID)
			}

			// Horizontal bar along the bottom edge (within the 6px EdgeBorder strip)
			// must be front-most and claim the edge, and dragging the thumb scrolls horizontally.
			if hTrack.Bottom() != 600 {
				t.Fatalf("horizontal track bottom = %g, want window bottom 600", hTrack.Bottom())
			}
			hy := hTrack.Bottom() - 2
			if hy < 600-6 {
				t.Fatalf("horizontal test point y=%g is not within bottom 6px edge strip of height 600", hy)
			}
			var thumb gfx.Rect
			for _, p := range view.Snapshot().Primitives {
				if p.Radius > 0 && p.Color.Alpha > 0 && p.Bounds.Bottom() <= hTrack.Bottom() && p.Bounds.Y >= hTrack.Y &&
					p.Bounds.X >= hTrack.X && p.Bounds.Right() <= hTrack.Right() {
					thumb = p.Bounds
					if p.Clipped {
						thumb = intersectRect(thumb, p.Clip)
					}
				}
			}
			if thumb.Width <= 0 || !pointInRect(thumb.X+thumb.Width/2, hy, thumb) {
				t.Fatalf("painted horizontal thumb = %+v does not span y=%g inside track %+v", thumb, hy, hTrack)
			}
			hx := thumb.X + thumb.Width/2
			hHit, ok := frontMostHitAt(hits, hx, hy)
			if !ok || hHit.ID != hID || !hHit.TakesEdge {
				t.Fatalf("horizontal edge hit at (%g,%g) = %+v (ok=%v), want %v with TakesEdge=true", hx, hy, hHit, ok, hID)
			}

			startOffset := term.unwrapped.offset
			dragTo := hTrack.X + hTrack.Width/2
			returnTo := hTrack.X
			wantReturn := 0
			if startOffset > term.unwrapped.limit/2 {
				returnTo = hTrack.Right()
				wantReturn = term.unwrapped.limit
			}
			check(view.Press(hx, hy))
			check(view.Move(dragTo, hy))
			if mid := term.unwrapped.offset; mid == startOffset || mid <= 0 || mid >= term.unwrapped.limit {
				t.Fatalf("dragging horizontal thumb from %d (x=%g) to x=%g reached offset=%d of %d", startOffset, hx, dragTo, mid, term.unwrapped.limit)
			}
			check(view.Move(returnTo, hy))
			check(view.Release(returnTo, hy))
			if term.unwrapped.offset != wantReturn {
				t.Fatalf("dragging horizontal thumb to x=%g left offset=%d, want %d", returnTo, term.unwrapped.offset, wantReturn)
			}
		})
	}
}
