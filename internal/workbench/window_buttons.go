package workbench

// windowButtonStyle is how the minimize, maximize and close buttons in the
// titlebar look on Windows and Linux, where Motty draws them itself. macOS
// draws its own traffic lights, so the choice does nothing there.
type windowButtonStyle uint8

const (
	// windowButtonsDesktop is the look of the desktop environment's theme: the
	// glyphs alone, or a circle under the pointer.
	windowButtonsDesktop windowButtonStyle = iota
	// windowButtonsTrafficLights is macOS's three colored circles.
	windowButtonsTrafficLights
)

// saved is the style as the state file keeps it: the default as nothing.
func (s windowButtonStyle) saved() string {
	if s == windowButtonsTrafficLights {
		return "traffic_lights"
	}
	return ""
}

func windowButtonStyleFromString(value string) windowButtonStyle {
	if value == "traffic_lights" {
		return windowButtonsTrafficLights
	}
	return windowButtonsDesktop
}
