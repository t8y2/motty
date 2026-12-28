package workbench

import (
	"math"
	"runtime"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// windowBorderLayer sits above workbench overlays (including tooltips and
// toasts) and below Viva's windowControlsLayer (math.MaxUint16).
const windowBorderLayer = math.MaxUint16 - 1

// WindowBorderColor is read on each paint, including after a theme switch.
// In dark mode on macOS the native rim already highlights the content edge.
// An extra stroke underneath it makes the outline too bright. Keep the opaque
// border on Windows so the desktop cannot show through the frame.
func (state *State) WindowBorderColor() app.Color {
	if runtime.GOOS == "darwin" && state.pal.dark {
		return app.Color{}
	}
	return windowClearColor(state.pal.windowStroke)
}

// windowBorderState tracks a standalone window's live maximized and fullscreen
// state so Linux custom-titlebar windows can draw a 1px outer frame only in
// windowed mode (Viva ignores WindowBorderColor on Linux).
type windowBorderState struct {
	maximized  bool
	fullscreen bool
}

func (b *windowBorderState) attach(config *app.Config) {
	if config == nil {
		return
	}
	*b = windowBorderState{maximized: config.Maximized}
	onMaximize := config.OnMaximize
	config.OnMaximize = func(maximized bool) {
		b.maximized = maximized
		if onMaximize != nil {
			onMaximize(maximized)
		}
	}
	onFullscreen := config.OnFullscreen
	config.OnFullscreen = func(fullscreen bool) {
		b.fullscreen = fullscreen
		if onFullscreen != nil {
			onFullscreen(fullscreen)
		}
	}
}

func (b *windowBorderState) paint(canvas *gfx.Canvas, size gfx.Size, color gfx.Color) {
	if runtime.GOOS != "linux" {
		return
	}
	paintWindowBorder(canvas, size, color, b.maximized, b.fullscreen)
}

func (state *State) paintWindowBorder(canvas *gfx.Canvas, size gfx.Size) {
	if runtime.GOOS != "linux" {
		return
	}
	paintWindowBorder(canvas, size, state.pal.windowStroke, state.winChrome.windowMaximized, state.winChrome.fullscreen)
}

// paintWindowBorder draws a crisp 1px opaque edge inside the viewport bounds on
// windowBorderLayer while the window is neither maximized nor fullscreen.
func paintWindowBorder(canvas *gfx.Canvas, size gfx.Size, color gfx.Color, maximized, fullscreen bool) {
	if canvas == nil || maximized || fullscreen || color.Alpha <= 0 || size.Width <= 0 || size.Height <= 0 {
		return
	}
	pixel := canvas.BorderWidth(1)
	if pixel <= 0 {
		return
	}
	stroke := gfx.Color{Red: color.Red, Green: color.Green, Blue: color.Blue, Alpha: 1}
	canvas.PushLayer(windowBorderLayer)
	canvas.Fill(gfx.Rect{X: 0, Y: 0, Width: size.Width, Height: pixel}, stroke)
	if size.Height > pixel {
		canvas.Fill(gfx.Rect{X: 0, Y: size.Height - pixel, Width: size.Width, Height: pixel}, stroke)
	}
	if inner := size.Height - pixel*2; inner > 0 {
		canvas.Fill(gfx.Rect{X: 0, Y: pixel, Width: pixel, Height: inner}, stroke)
		if size.Width > pixel {
			canvas.Fill(gfx.Rect{X: size.Width - pixel, Y: pixel, Width: pixel, Height: inner}, stroke)
		}
	}
	canvas.PopLayer()
}
