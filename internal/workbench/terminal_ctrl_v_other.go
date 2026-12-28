//go:build !windows && !linux

package workbench

import "github.com/vivaui/viva/gfx"

// The same WebAssembly build runs on every OS. Follow Viva's host shortcut
// convention so Mac browsers keep Command+V and pass Control+V to the shell.
func defaultPlatformPastesOnCtrlV() bool {
	return browserPlatform() && primaryModifier == gfx.ModifierControl
}
