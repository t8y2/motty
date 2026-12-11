//go:build !windows

package workbench

// defaultTerminalPastesOnCtrlV is false everywhere else: GNOME Terminal and the
// macOS terminals send Control+V to the foreground program (vim's blockwise
// visual mode, the shell's quoted-insert) and paste on Control+Shift+V or
// Shift+Insert, so a focused terminal here does the same.
func defaultTerminalPastesOnCtrlV() bool { return false }
