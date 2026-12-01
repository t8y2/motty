package workbench

import (
	"math"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestTerminalPaintReservesLeftOverhangCell(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[?25l\x1b[2J\x1b[H")
	shell.say("Last login\r\n")
	shell.say("\U0001f3f7\ufe0f ~ \u25cf base")
	state.Wake()

	var canvas gfx.Canvas
	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 800, Height: 300})

	geometry := state.layoutForSession(state.sessions[0].ID)
	leftPad := float32(terminalLeftOverhangCells) * state.cellWidth
	wantX := geometry.left - leftPad

	foundRow0, foundRow1 := false, false
	for _, text := range canvas.Texts() {
		runs := canvas.TextRuns(text)
		if len(runs) == 0 {
			continue
		}
		if text.Value == "Last login" {
			foundRow0 = true
			if math.Abs(float64(text.Bounds.X-wantX)) > 0.01 {
				t.Errorf("row 0 label X = %v, want %v (geometry.left %v - leftPad %v)", text.Bounds.X, wantX, geometry.left, leftPad)
			}
			if runs[0].Column != terminalLeftOverhangCells {
				t.Errorf("row 0 first run column = %d, want %d", runs[0].Column, terminalLeftOverhangCells)
			}
		}
		if strings.HasPrefix(text.Value, "\U0001f3f7") {
			foundRow1 = true
			if math.Abs(float64(text.Bounds.X-wantX)) > 0.01 {
				t.Errorf("row 1 label X = %v, want %v", text.Bounds.X, wantX)
			}
			if runs[0].Column != terminalLeftOverhangCells {
				t.Errorf("row 1 icon run column = %d, want %d", runs[0].Column, terminalLeftOverhangCells)
			}
		}
	}
	if !foundRow0 || !foundRow1 {
		t.Fatalf("expected both painted terminal rows (foundRow0=%v, foundRow1=%v)", foundRow0, foundRow1)
	}

	// Shifting runs for paint must not mutate the cached rowEntry runs.
	entry := state.sessions[0].term.cache.row(state.sessions[0].term.presentedRow(1), geometry.cols, -1, cellSpan{}, &state.termPal, false)
	if len(entry.runs) == 0 || entry.runs[0].Column != 0 {
		t.Errorf("cached entry.runs[0].Column = %+v, want 0", entry.runs)
	}
}

func TestTerminalColumnZeroGlyphNotClippedOnLeft(t *testing.T) {
	for _, pad := range []terminalPad{padNormal, padCompact} {
		t.Run(pad.String(), func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.setTerminalPadding(pad)
			shell.say("\x1b[?25l\x1b[2J\x1b[H")
			shell.say("Last login: Tue Dec  1 15:49:40 2026 from 192.168.28.23\r\n")
			shell.say("\U0001f3f7\ufe0f ~ \u25cf base\r\n")
			shell.say("  \U0001f3f7\ufe0f ~ \u25cf base\r\n")
			shell.say("\u2b22 gxy \u276f\r\n")
			shell.say("  \u2b22 gxy \u276f")
			state.Wake()

			var invalidator app.Invalidator
			view, err := headless.Open(state.WindowConfig(app.Config{
				Width: 800, Height: 300, Invalidator: &invalidator, Paint: state.Paint,
			}), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Skipf("headless view unavailable: %v", err)
			}
			defer view.Close()

			img, err := view.Image()
			if err != nil {
				t.Skipf("headless image unavailable: %v", err)
			}

			geometry := state.layoutForSession(state.sessions[0].ID)
			bg := img.RGBAAt(int(geometry.left+60*state.cellWidth), int(geometry.top+2))
			inkBounds := func(row, minX, maxX int) (firstX, lastX int) {
				firstX, lastX = maxX, minX-1
				y0 := int(math.Floor(float64(geometry.top + float32(row)*state.cellHeight)))
				y1 := int(math.Ceil(float64(geometry.top + float32(row+1)*state.cellHeight)))
				for y := y0; y < y1; y++ {
					for x := minX; x < maxX; x++ {
						px := img.RGBAAt(x, y)
						dr := int(px.R) - int(bg.R)
						dg := int(px.G) - int(bg.G)
						db := int(px.B) - int(bg.B)
						if dr*dr+dg*dg+db*db > 300 {
							if x < firstX {
								firstX = x
							}
							if x > lastX {
								lastX = x
							}
						}
					}
				}
				return firstX, lastX
			}

			leftEdge := int(math.Round(float64(geometry.left)))
			c2Start := int(math.Round(float64(geometry.left + 2*state.cellWidth)))

			// Color emoji path (🏷️)
			c0Min, c0Max := inkBounds(1, int(geometry.area.X), leftEdge+int(2*state.cellWidth))
			c2Min, c2Max := inkBounds(2, leftEdge, c2Start+int(2*state.cellWidth))
			if w0, w2 := c0Max-c0Min+1, c2Max-c2Min+1; w2 <= 0 || w0 < w2-1 {
				t.Errorf("pad=%s col 0 tag emoji clipped on the left: width=%d (ink=[%d,%d], cell0=%d), col 2 width=%d (ink=[%d,%d], cell2=%d)",
					pad, w0, c0Min, c0Max, leftEdge, w2, c2Min, c2Max, c2Start)
			}

			// Monochrome / LCD path (⬢)
			h0Min, h0Max := inkBounds(3, int(geometry.area.X), leftEdge+int(2*state.cellWidth))
			h2Min, h2Max := inkBounds(4, leftEdge, c2Start+int(2*state.cellWidth))
			if w0, w2 := h0Max-h0Min+1, h2Max-h2Min+1; w2 <= 0 || w0 < w2-1 {
				t.Errorf("pad=%s col 0 hexagon clipped on the left: width=%d (ink=[%d,%d], cell0=%d), col 2 width=%d (ink=[%d,%d], cell2=%d)",
					pad, w0, h0Min, h0Max, leftEdge, w2, h2Min, h2Max, c2Start)
			}
		})
	}
}
