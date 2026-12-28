package workbench

import (
	"math"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func borderRects(canvas *gfx.Canvas) []gfx.Rectangle {
	var out []gfx.Rectangle
	for _, rect := range canvas.Rectangles() {
		if rect.Layer == windowBorderLayer {
			out = append(out, rect)
		}
	}
	return out
}

func TestPaintWindowBorderEdgesAndThemes(t *testing.T) {
	tests := []struct {
		name  string
		color gfx.Color
		scale float32
		size  gfx.Size
	}{
		{
			name:  "light windowed 1x",
			color: lightPalette.windowStroke,
			scale: 1,
			size:  gfx.Size{Width: 1000, Height: 700},
		},
		{
			name:  "dark windowed 1x",
			color: darkPalette.windowStroke,
			scale: 1,
			size:  gfx.Size{Width: 1000, Height: 700},
		},
		{
			name:  "fractional 1.5x keeps 1 device pixel",
			color: gfx.Color{Red: 0.5, Green: 0.6, Blue: 0.7, Alpha: 0.4},
			scale: 1.5,
			size:  gfx.Size{Width: 800, Height: 600},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var canvas gfx.Canvas
			canvas.SetPixelScale(tt.scale)
			paintWindowBorder(&canvas, tt.size, tt.color, false, false)

			rects := borderRects(&canvas)
			if len(rects) != 4 {
				t.Fatalf("got %d border rects, want 4", len(rects))
			}
			pixel := canvas.BorderWidth(1)
			wantColor := gfx.Color{Red: tt.color.Red, Green: tt.color.Green, Blue: tt.color.Blue, Alpha: 1}
			for i, r := range rects {
				if r.Color != wantColor {
					t.Fatalf("rect[%d].Color = %+v, want %+v", i, r.Color, wantColor)
				}
			}
			if got := rects[0].Bounds; got.X != 0 || got.Y != 0 || got.Width != tt.size.Width || math.Abs(float64(got.Height-pixel)) > 1e-3 {
				t.Fatalf("top edge = %+v, want x=0 y=0 w=%v h=%v", got, tt.size.Width, pixel)
			}
			if got := rects[1].Bounds; got.X != 0 || math.Abs(float64(got.Y-(tt.size.Height-pixel))) > 1e-3 || got.Width != tt.size.Width || math.Abs(float64(got.Height-pixel)) > 1e-3 {
				t.Fatalf("bottom edge = %+v, want x=0 y=%v w=%v h=%v", got, tt.size.Height-pixel, tt.size.Width, pixel)
			}
			if got := rects[2].Bounds; got.X != 0 || math.Abs(float64(got.Y-pixel)) > 1e-3 || math.Abs(float64(got.Width-pixel)) > 1e-3 || math.Abs(float64(got.Height-(tt.size.Height-pixel*2))) > 1e-3 {
				t.Fatalf("left edge = %+v, want x=0 y=%v w=%v h=%v", got, pixel, pixel, tt.size.Height-pixel*2)
			}
			if got := rects[3].Bounds; math.Abs(float64(got.X-(tt.size.Width-pixel))) > 1e-3 || math.Abs(float64(got.Y-pixel)) > 1e-3 || math.Abs(float64(got.Width-pixel)) > 1e-3 || math.Abs(float64(got.Height-(tt.size.Height-pixel*2))) > 1e-3 {
				t.Fatalf("right edge = %+v, want x=%v y=%v w=%v h=%v", got, tt.size.Width-pixel, pixel, pixel, tt.size.Height-pixel*2)
			}
		})
	}
}

func TestPaintWindowBorderHiddenWhenMaximizedOrFullscreen(t *testing.T) {
	cases := []struct {
		name       string
		maximized  bool
		fullscreen bool
	}{
		{name: "maximized", maximized: true},
		{name: "fullscreen", fullscreen: true},
		{name: "both", maximized: true, fullscreen: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var canvas gfx.Canvas
			paintWindowBorder(&canvas, gfx.Size{Width: 1000, Height: 700}, lightPalette.windowStroke, tc.maximized, tc.fullscreen)
			if rects := borderRects(&canvas); len(rects) != 0 {
				t.Fatalf("got %d border rects, want 0", len(rects))
			}
		})
	}
}

func TestWindowBorderStateAttachChainsAndResets(t *testing.T) {
	var maxCalls []bool
	var fullCalls []bool
	var b windowBorderState
	cfg := app.Config{
		Maximized:    true,
		OnMaximize:   func(v bool) { maxCalls = append(maxCalls, v) },
		OnFullscreen: func(v bool) { fullCalls = append(fullCalls, v) },
	}
	b.attach(&cfg)
	if !b.maximized || b.fullscreen {
		t.Fatalf("initial state = %+v, want maximized=true fullscreen=false", b)
	}
	cfg.OnMaximize(false)
	cfg.OnFullscreen(true)
	if b.maximized || !b.fullscreen {
		t.Fatalf("after callbacks state = %+v, want maximized=false fullscreen=true", b)
	}
	if len(maxCalls) != 1 || maxCalls[0] || len(fullCalls) != 1 || !fullCalls[0] {
		t.Fatalf("chained callbacks max=%v full=%v", maxCalls, fullCalls)
	}

	reopen := app.Config{}
	b.attach(&reopen)
	if b.maximized || b.fullscreen {
		t.Fatalf("after reattach state = %+v, want zeroed", b)
	}
}

func TestSetWindowMaximizedTracksLiveStateWithoutRemember(t *testing.T) {
	state := &State{}
	state.SetWindowMaximized(true)
	if !state.winChrome.windowMaximized {
		t.Fatal("windowMaximized = false, want true even when remember=false")
	}
	if state.winChrome.maximized {
		t.Fatal("persisted maximized = true, want false when remember=false")
	}
	state.SetWindowMaximized(false)
	if state.winChrome.windowMaximized {
		t.Fatal("windowMaximized = true, want false after unmaximize")
	}
}
