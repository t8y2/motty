package workbench

import (
	"math"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// A terminal cell is a whole number of device pixels wide at every display scale. With a
// fractional width, two neighbouring cells shared a pixel column on Windows and the later one's
// color covered a glyph that fills its cell, such as a powerline arrow, with a line the height of
// the row (#279).
func TestTerminalCellsAreWholeDevicePixelsAtEveryScale(t *testing.T) {
	state := newTestState(t, Options{})
	for _, scale := range []float32{1, 1.25, 1.5, 1.75, 2, 2.25, 3} {
		var canvas gfx.Canvas
		canvas.SetPixelScale(scale)
		state.Paint(&canvas, gfx.Size{Width: 1000, Height: 700})
		device := float64(state.cellWidth) * float64(scale)
		if state.cellWidth <= 0 || math.Abs(device-math.Round(device)) > 1e-3 {
			t.Errorf("at %vx a terminal cell is %v device pixels wide", scale, device)
		}
	}
}

// A cell's background must end on the same device pixel where the cell glyph
// that fills it begins, at any display scale. On a fractional scale (125%, 150%,
// 300%) the terminal used to round the background to half a logical point and
// then to a device pixel again, while the cell glyph rounded once, so a column
// where the two disagreed showed the terminal's background through a one-pixel
// seam (#2032).
func TestTerminalCellBackgroundMeetsTheCellGlyphAtFractionalScales(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.setTerminalFontSize(12)
	state.setTerminalGutter(gutterNumbers)
	shell.say("\x1b[?25l\x1b[2J\x1b[H")
	for n := 14; n <= 24; n++ {
		shell.say("\x1b[48;2;250;179;135;38;2;17;17;27m" + strings.Repeat(" ", n) +
			"\x1b[0m\x1b[38;2;250;179;135m\ue0b4\x1b[0m\r\n")
	}
	state.Wake()

	var invalidator app.Invalidator
	const scale = 3
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 800, Height: 620, Invalidator: &invalidator, Paint: state.Paint,
	}), nil, headless.Options{Scale: scale})
	if err != nil {
		t.Skipf("headless view unavailable: %v", err)
	}
	defer view.Close()
	img, err := view.Image()
	if err != nil {
		t.Skipf("headless image unavailable: %v", err)
	}

	geometry := state.layoutForSession(state.sessions[0].ID)
	salmon := img.RGBAAt(
		int(math.Round(float64(geometry.left+2*state.cellWidth)*scale)),
		int(math.Round(float64(geometry.top+0.5*state.cellHeight)*scale)))
	for n := 14; n <= 24; n++ {
		row := n - 14
		// The cell glyph starts where the background span ends: the device pixel
		// before the glyph's cell is the background's last.
		glyphCell := int(math.Floor(float64(geometry.left+float32(n)*state.cellWidth)*scale + 0.5))
		y := int(math.Round((float64(geometry.top) + (float64(row)+0.5)*float64(state.cellHeight)) * scale))
		for _, x := range []int{glyphCell - 1, glyphCell - 2} {
			if got := img.RGBAAt(x, y); math.Abs(float64(got.R)-float64(salmon.R)) > 8 ||
				math.Abs(float64(got.G)-float64(salmon.G)) > 8 || math.Abs(float64(got.B)-float64(salmon.B)) > 8 {
				t.Fatalf("row %d: pixel %d,%d between the background and the glyph is %v, not the background %v",
					n, x, y, got, salmon)
			}
		}
	}
}
