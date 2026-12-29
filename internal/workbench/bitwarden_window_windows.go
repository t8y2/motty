package workbench

import (
	"os/exec"
	"syscall"
)

// hideBitwardenWindow keeps a bw helper from flashing a console window over the
// application: a GUI program has no console of its own, so starting the bw.cmd
// shim (or node, for the CLI) would otherwise open one.
func hideBitwardenWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
