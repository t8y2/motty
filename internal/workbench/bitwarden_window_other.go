//go:build !windows

package workbench

import "os/exec"

// hideBitwardenWindow is a no-op where a console window is not a thing.
func hideBitwardenWindow(*exec.Cmd) {}
