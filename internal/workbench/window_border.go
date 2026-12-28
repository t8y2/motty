package workbench

import (
	"runtime"

	"github.com/vivaui/viva/app"
)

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
