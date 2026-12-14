package workbench

import (
	"bytes"
	"encoding/base64"
	"image"
	stdcolor "image/color"
	"image/png"
	"strconv"
	"strings"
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
	// The 40x20 picture is in the screen's device pixels; the canvas shows one
	// of them per device pixel, however many layout pixels that is.
	scale := canvas.PixelScale()
	if scale <= 0 {
		scale = 1
	}
	images := canvas.Images()
	if len(images) != 1 || images[0].Bounds.Width != 40/scale || images[0].Bounds.Height != 20/scale || images[0].Bitmap.Width != 2 {
		t.Fatalf("canvas images = %+v at scale %v", images, scale)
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

// previewPictures is the output of the picture viewers an SSH client meets: a
// Sixel picture, the spaces yazi clears its preview area with, and the Kitty
// picture viu sends in chunks (#3015).
func previewSixel(width, height int) string {
	var b strings.Builder
	b.WriteString("\x1b[?80l\x1bP0;1;0q\"1;1;" + strconv.Itoa(width) + ";" + strconv.Itoa(height) + "#0;2;100;0;0")
	for y := 0; y < height; y++ {
		b.WriteString("#0!" + strconv.Itoa(width) + string(rune('?'+1<<(y%6))) + "$")
		if y%6 == 5 {
			b.WriteString("-")
		}
	}
	b.WriteString("\x1b\\")
	return b.String()
}

func previewErase(x, y, cols, rows int) string {
	var b strings.Builder
	for row := y; row < y+rows; row++ {
		b.WriteString("\x1b[" + strconv.Itoa(row+1) + ";" + strconv.Itoa(x+1) + "H" + strings.Repeat(" ", cols))
	}
	return b.String()
}

func paintedImages(t testing.TB, state *State, canvas *gfx.Canvas, size gfx.Size) []gfx.Image {
	t.Helper()
	state.Wake()
	settleImages(t, state)
	canvas.Reset()
	state.Paint(canvas, size)
	return canvas.Images()
}

func TestTerminalPicturePreviewsReplaceOneAnother(t *testing.T) {
	state, _, _, shell := liveSession(t)
	var session *Session
	for index := range state.sessions {
		if state.sessions[index].term != nil {
			session = &state.sessions[index]
		}
	}
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	cell := state.cellHeight
	if state.cellPixelHeight <= 0 || cell <= 0 {
		t.Skip("cell pixels not measured")
	}

	// chafa: the prompt lands under the picture.
	shell.say("root:~$ chafa a.png\r\n" + previewSixel(400, 200) + "\nroot:~$ ")
	images := paintedImages(t, state, &canvas, size)
	if len(images) != 1 {
		t.Fatalf("sixel canvas images = %d, want 1", len(images))
	}
	if row := promptRow(t, state, session, images[0]); row < 0 {
		t.Fatalf("the prompt is drawn inside the picture (row %d)", row)
	}

	// yazi: spaces over the preview area replace the picture, by a shorter one
	// and then by text.
	shell.say("\x1b[H\x1b[2J\x1b[3;1H" + previewSixel(600, 300))
	if images = paintedImages(t, state, &canvas, size); len(images) != 1 || images[0].Bitmap.Height != 300 {
		t.Fatalf("first preview = %+v", images)
	}
	rows := int((float32(300)+cell-1)/cell) + 1
	shell.say(previewErase(0, 2, int(images[0].Bounds.Width/state.cellWidth)+1, rows) + "\x1b[3;1H" + previewSixel(600, 100))
	if images = paintedImages(t, state, &canvas, size); len(images) != 1 || images[0].Bitmap.Height != 100 {
		t.Fatalf("the shorter preview stacks on the cleared one: %+v", images)
	}
	shell.say(previewErase(0, 2, 60, rows) + "\x1b[3;1HChr00   53725   53726")
	if images = paintedImages(t, state, &canvas, size); len(images) != 0 {
		t.Fatalf("text preview stacks on the cleared picture: %+v", images)
	}

	// viu: one chunked Kitty picture stays while the next prompt clears its line.
	raw := base64.StdEncoding.EncodeToString(make([]byte, 4*200*100))
	shell.say("\x1b[H\x1b[2J\x1b[1;1H\x1b_Gf=32,a=T,t=d,s=200,v=100,c=40,r=5,m=1;" + raw[:4096] + "\x1b\\" +
		"\x1b_Gm=1;" + raw[4096:8192] + "\x1b\\" + "\x1b_Gm=0;" + raw[8192:] + "\x1b\\")
	if images = paintedImages(t, state, &canvas, size); len(images) != 1 {
		t.Fatalf("chunked kitty canvas images = %d, want 1", len(images))
	}
	anchor, _ := session.term.screen.ImageRow(session.term.screen.Images()[0].LineID)
	// viuer adds the linefeed a picture that stops short of the right edge leaves
	// to the terminal.
	shell.say("\n\r\x1b[2Kroot:~$ ")
	if images = paintedImages(t, state, &canvas, size); len(images) != 1 {
		t.Fatalf("the prompt's line clear removed the kitty picture: %d images", len(images))
	}
	if row, _ := session.term.screen.ImageRow(session.term.screen.Images()[0].LineID); row != anchor {
		t.Fatalf("the prompt's line clear moved the kitty picture from row %d to %d", anchor, row)
	}
	if row := promptRow(t, state, session, images[0]); row < 0 {
		t.Fatalf("the prompt is drawn inside the kitty picture (row %d)", row)
	}
}

// promptRow is the row of the live cursor below the painted picture's last
// row, or negative when the cursor is still inside the picture.
func promptRow(t testing.TB, state *State, session *Session, image gfx.Image) int {
	t.Helper()
	screen := session.term.screen
	for _, placement := range screen.Images() {
		if placement.Image != nil && placement.Image.ID == image.Bitmap.ID {
			anchor, ok := screen.ImageRow(placement.LineID)
			if !ok {
				t.Fatalf("picture anchored to a row that is gone: %+v", placement)
			}
			return screen.Cursor().Y - (anchor + int((image.Bounds.Height+state.cellHeight-1)/state.cellHeight))
		}
	}
	t.Fatalf("painted picture %d has no placement", image.Bitmap.ID)
	return 0
}
