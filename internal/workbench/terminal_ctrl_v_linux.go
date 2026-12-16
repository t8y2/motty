//go:build linux

package workbench

// defaultPlatformPastesOnCtrlV is true on Linux: Motty has always pasted on
// Control+V there, as cross-platform editors and terminal clients do, and
// users rely on it. Turning the setting off sends Control+V to the foreground
// program instead (vim's blockwise visual mode), as GNOME Terminal does;
// Control+Shift+V and Shift+Insert paste either way.
func defaultPlatformPastesOnCtrlV() bool { return true }
