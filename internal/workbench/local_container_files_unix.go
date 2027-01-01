//go:build !windows && !js

package workbench

import (
	"os/exec"
	"syscall"
	"time"
)

// configureLocalContainerCommand puts a local container-file command in its
// own process group so cancellation ends the whole shell and container CLI.
func configureLocalContainerCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
}
