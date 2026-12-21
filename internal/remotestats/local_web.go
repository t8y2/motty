//go:build js && wasm

package remotestats

import (
	"context"
	"os/exec"
)

// localCommand builds the local monitor command. A browser cannot start one;
// the caller sees the failure when it starts the process.
func localCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}
