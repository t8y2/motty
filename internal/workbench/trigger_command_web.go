//go:build js && wasm

package workbench

import "os/exec"

// prepareLocalShellCommand has no process group to place a browser-side command
// in. A browser cannot start a local program; the caller sees the failure
// when it starts the command.
func prepareLocalShellCommand(*exec.Cmd) {}
