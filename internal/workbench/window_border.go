package workbench

import "github.com/vivaui/viva/app"

// WindowBorderColor is the color of the system-drawn border around the main
// window: the palette's window edge, the same line every detached window is
// drawn with, so the main window reads as an object on the desktop too. The
// color is opaque because Windows composites the border over the desktop; the
// window's own surface would let the desktop show through it. Viva reads it at
// every paint, so a theme change reaches it.
func (state *State) WindowBorderColor() app.Color {
	return windowClearColor(state.pal.windowStroke)
}
