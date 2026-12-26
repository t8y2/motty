package workbench

import (
	"runtime"

	"github.com/vivaui/viva/app"
)

// WindowBorderColor is the main window's edge color: the palette's window
// stroke on Windows so the window reads as an object on the desktop. On macOS
// the native window frame already provides edge contrast, so returning a
// transparent color disables the extra 1px inner layer border.
func (state *State) WindowBorderColor() app.Color {
	if runtime.GOOS == "darwin" {
		return app.Color{}
	}
	return windowClearColor(state.pal.windowStroke)
}
