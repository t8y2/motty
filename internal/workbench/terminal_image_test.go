package workbench

import (
	"bytes"
	"encoding/base64"
	"image"
	stdcolor "image/color"
	"image/png"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// settleImages waits for the background image decode and applies it, then
// wakes the window so the next paint sees the placement.
func settleImages(t testing.TB, state *State) {
	t.Helper()
	for index := range state.sessions {
		if screen := state.sessions[index].term; screen != nil {
			screen.screen.WaitImages()
		}
	}
	state.Wake()
}

func TestTerminalImagesReachVifBitmapCanvasAndSteadyPaintAllocatesNothing(t *testing.T) {
	if raceDetector {
		t.Skip("allocation counts are not comparable under the race detector")
	}
	state, _, _, shell := liveSession(t)
	picture := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	picture.SetNRGBA(0, 0, stdcolor.NRGBA{R: 255, A: 255})
	picture.SetNRGBA(1, 0, stdcolor.NRGBA{B: 255, A: 255})
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, picture); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pngData.Bytes())
	shell.say("\x1b]1337;File=inline=1;width=40px;height=20px:" + encoded + "\x07")
	state.Wake()
	settleImages(t, state)

	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	paint()
	images := canvas.Images()
	if len(images) != 1 || images[0].Bounds.Width != 40 || images[0].Bounds.Height != 20 || images[0].Bitmap.Width != 2 {
		t.Fatalf("canvas images = %+v", images)
	}
	if got := images[0].Bitmap.Pix; len(got) != 8 || got[2] != 255 || got[4] != 255 {
		t.Fatalf("canvas BGRA pixels = %v", got)
	}
	paint()
	if allocs := testing.AllocsPerRun(50, paint); allocs != 0 {
		t.Fatalf("unchanged terminal image paint allocates %v times", allocs)
	}
}

func TestTerminalKittyCropAndEraseDisplayPaint(t *testing.T) {
	state, _, _, shell := liveSession(t)
	// 4x4 RGB image with 4 distinct rows (red, green, blue, yellow).
	bands := [4][3]byte{{255, 0, 0}, {0, 200, 0}, {0, 80, 255}, {255, 220, 0}}
	raw := make([]byte, 0, 4*4*3)
	for _, band := range bands {
		for col := 0; col < 4; col++ {
			raw = append(raw, band[0], band[1], band[2])
		}
	}
	encoded := base64.StdEncoding.EncodeToString(raw)

	// Upload image and place 4 cropped rows with lowercase x/y.
	shell.say("\x1b_Ga=t,f=24,s=4,v=4,i=42,q=2;" + encoded + "\x1b\\" +
		"\x1b[1;1H\x1b_Ga=p,i=42,p=10,x=0,y=0,w=4,h=1,c=8,r=1,C=1,q=2\x1b\\" +
		"\x1b[2;1H\x1b_Ga=p,i=42,p=11,x=0,y=1,w=4,h=1,c=8,r=1,C=1,q=2\x1b\\" +
		"\x1b[3;1H\x1b_Ga=p,i=42,p=12,x=0,y=2,w=4,h=1,c=8,r=1,C=1,q=2\x1b\\" +
		"\x1b[4;1H\x1b_Ga=p,i=42,p=13,x=0,y=3,w=4,h=1,c=8,r=1,C=1,q=2\x1b\\")
	state.Wake()
	settleImages(t, state)

	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	canvas.Reset()
	state.Paint(&canvas, size)
	images := canvas.Images()
	if len(images) != 4 {
		t.Fatalf("cropped canvas images = %d, want 4", len(images))
	}
	for row := 0; row < 4; row++ {
		if images[row].Source.X != 0 || images[row].Source.Y != float32(row) || images[row].Source.Width != 4 || images[row].Source.Height != 1 {
			t.Fatalf("row %d canvas source = %+v, want (0,%d 4x1)", row, images[row].Source, row)
		}
	}

	// Now draw a single 4-row image and clear the screen with ESC[2J.
	shell.say("\x1b[2J\x1b[HStep 1\r\n\x1b_Ga=T,f=24,s=4,v=4,i=43,c=8,r=4,C=1,q=2;" + encoded + "\x1b\\")
	state.Wake()
	settleImages(t, state)
	canvas.Reset()
	state.Paint(&canvas, size)
	if got := len(canvas.Images()); got != 1 {
		t.Fatalf("images before ESC[2J = %d, want 1", got)
	}

	shell.say("\x1b[2J\x1b[HStep 2\r\n")
	state.Wake()
	settleImages(t, state)
	canvas.Reset()
	state.Paint(&canvas, size)
	if got := len(canvas.Images()); got != 0 {
		t.Fatalf("images after ESC[2J = %d, want 0 (%+v)", got, canvas.Images())
	}
}

func BenchmarkPaintTerminalImageUnchanged(b *testing.B) {
	state, _, _, shell := liveSession(&testing.T{})
	raw := base64.StdEncoding.EncodeToString([]byte{255, 0, 0, 255})
	shell.say("\x1b_Ga=T,f=32,s=1,v=1,c=20,r=10;" + raw + "\x1b\\")
	state.Wake()
	settleImages(&testing.T{}, state)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}
