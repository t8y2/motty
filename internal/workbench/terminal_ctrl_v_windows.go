//go:build windows

package workbench

// defaultPlatformPastesOnCtrlV is true on Windows: Windows Terminal pastes on
// Control+V, so a focused terminal pastes there too, and vim keeps Ctrl+Q for
// blockwise visual mode as it does in Windows Terminal. Turning the setting
// off sends Control+V to the program; Control+Shift+V and Shift+Insert paste
// either way.
func defaultPlatformPastesOnCtrlV() bool { return true }
