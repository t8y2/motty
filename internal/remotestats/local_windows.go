package remotestats

import (
	"context"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// localCommand runs a local command through PowerShell. Keeping it the owned
// process lets cancellation stop it. The resource monitor does not use this on
// Windows: StartWindows samples in process instead.
func localCommand(ctx context.Context, command string) *exec.Cmd {
	process := exec.CommandContext(ctx, "powershell.exe")
	process.SysProcAttr = &syscall.SysProcAttr{CmdLine: command, HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return process
}
