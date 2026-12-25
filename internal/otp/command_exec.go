package otp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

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
	prepareCommand(cmd)
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("otp command: timed out after %s", timeout)
	}
	if err != nil {
		return "", fmt.Errorf("otp command: %w", err)
	}
	return string(output), nil
}
