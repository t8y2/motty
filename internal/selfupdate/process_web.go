//go:build js && wasm

package selfupdate

import (
	"context"
	"errors"
	"os/exec"
)

// detach has nothing to detach in a browser: the page owns no process.
func detach(*exec.Cmd) {}

// waitExit cannot observe another process from a page.
func waitExit(context.Context, int) error {
	return errors.New("self-update is not available in a browser")
}
