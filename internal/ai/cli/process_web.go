//go:build js && wasm

package cli

import "os/exec"

// configureProcess has no process group to place a browser-side command in.
func configureProcess(*exec.Cmd) {}
