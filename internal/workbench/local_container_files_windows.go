//go:build windows

package workbench

import (
	"os/exec"
	"syscall"
)

// configureLocalContainerCommand hides the console a local helper would flash.
// Local Windows sessions do not offer POSIX container files, so this path is
// only here to keep the package building on Windows.
func configureLocalContainerCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
