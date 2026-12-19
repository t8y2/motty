package remotestats

import (
	"context"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// localCommand runs the same PowerShell command a remote monitor runs. Keeping
// it the owned process lets cancellation stop the sampler.
func localCommand(ctx context.Context, command string) *exec.Cmd {
	process := exec.CommandContext(ctx, "powershell.exe")
	process.SysProcAttr = &syscall.SysProcAttr{CmdLine: command, HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return process
}
