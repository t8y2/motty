package workbench

import (
	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
	"testing"
)

func TestKittyVirtualPreviewPaint(t *testing.T) {
	screen := term.New(12, 3, 0)
	screen.Write([]byte("\x1b_Ga=T,U=1,i=42,f=24,s=2,v=1,c=4,r=2;/wAAAP8A\x1b\\\x1b[2;5H\x1b[38;5;42m\U0010eeee\u030d\u030d\U0010eeee"))
	screen.WaitImages()
	line := screen.Row(1)
	var cache rowCache
	cache.begin()
	if entry := cache.row(line, 12, -1, cellSpan{}, &palette{}, false); len(entry.runs) != 0 {
		t.Fatalf("placeholder became text %q", entry.text)
	}
	var canvas gfx.Canvas
	screen.KittySpans(line, func(span term.KittySpan) { paintKittySpan(&canvas, span, 10, 40, 8, 16) })
	images := canvas.Images()
	// A 2:1 source fits a square in its middle half. Only cells (1,1)
	// and (2,1) appear; the missing first column stays uncovered.
	want := gfx.Rect{X: 34, Y: 32, Width: 32, Height: 16}
	clip := gfx.Rect{X: 42, Y: 40, Width: 16, Height: 16}
	if len(images) != 1 || images[0].Bounds != want || !images[0].HasClip || images[0].ClipOf != clip || len(canvas.Clips()) != 0 {
		t.Fatalf("preview = %+v", images)
	}
}
