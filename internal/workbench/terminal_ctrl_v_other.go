//go:build !windows && !linux

package workbench

// defaultPlatformPastesOnCtrlV is false on every other platform: macOS
// terminals paste on Command+V and send Control+V to the foreground program
// (vim's blockwise visual mode, the shell's quoted-insert), so a focused
// terminal here does the same.
func defaultPlatformPastesOnCtrlV() bool { return false }
