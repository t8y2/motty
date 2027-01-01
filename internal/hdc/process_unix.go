//go:build !windows

package hdc

import "os/exec"

func configureCommand(command *exec.Cmd) {}
