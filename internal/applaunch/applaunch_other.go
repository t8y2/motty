//go:build !windows && !darwin

package applaunch

import "os/exec"

func command(executable, path string) *exec.Cmd {
	return exec.Command(executable, path)
}
