//go:build windows

package workbench

// defaultTerminalPastesOnCtrlV is true on Windows: Windows Terminal pastes on
// Control+V, so a focused terminal pastes there too, and vim keeps Ctrl+Q for
// blockwise visual mode as it does in Windows Terminal.
func defaultTerminalPastesOnCtrlV() bool { return true }
