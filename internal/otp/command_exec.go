package otp

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// maxCommandOutput keeps a misbehaving helper from filling memory. A one-time
// code is small; anything larger is not a code and is rejected.
const maxCommandOutput = 64 << 10

type limitedOutput struct {
	buf       bytes.Buffer
	remaining int
	overflow  bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > b.remaining {
		b.overflow = true
		return 0, errCommandOutputTooLarge
	}
	n, err := b.buf.Write(p)
	b.remaining -= n
	return n, err
}

var errCommandOutputTooLarge = fmt.Errorf("%w: output exceeds %d bytes", ErrCommandOutput, maxCommandOutput)

// runCommandWithTimeout runs one helper with a bounded lifetime. The process tree is
// terminated on timeout so a child that keeps stdout open cannot hold the
// caller past commandTimeout.
func runCommandWithTimeout(command string, env []string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := os.Getenv("COMSPEC")
		if shell == "" {
			shell = "cmd.exe"
		}
		cmd = exec.CommandContext(ctx, shell, "/D", "/S", "/C", command)
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		cmd = exec.CommandContext(ctx, shell, "-c", command)
	}
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	out := &limitedOutput{remaining: maxCommandOutput}
	cmd.Stdout = out
	cmd.Stderr = nil
	prepareCommand(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("otp command: timed out after %s", timeout)
	}
	if out.overflow {
		return "", errCommandOutputTooLarge
	}
	if err != nil {
		return "", fmt.Errorf("otp command: %w", err)
	}
	return out.buf.String(), nil
}
