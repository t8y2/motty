//go:build !windows

package tailscale

import "os/exec"

func configureCommand(command *exec.Cmd) {}
