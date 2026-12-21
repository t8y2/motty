//go:build js && wasm

package workbench

import "os/exec"

// prepareTriggerCommand has no process group to place a browser-side command
// in. A browser cannot start a local program; the caller sees the failure
// when it starts the command.
func prepareTriggerCommand(*exec.Cmd) {}
