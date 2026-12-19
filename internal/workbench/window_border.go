package workbench

import "github.com/vivaui/viva/app"

// WindowBorderColor is the main window's edge color: the palette's window
// stroke, shared with detached windows so the main window reads as an object on
// the desktop too. Viva uses the system border on Windows 11 and an inner
// content edge on macOS. The opaque color keeps either outline visible across
// themes, and Viva reads it at every paint so theme changes reach it.
func (state *State) WindowBorderColor() app.Color {
	return windowClearColor(state.pal.windowStroke)
}
