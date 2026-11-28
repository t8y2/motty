//go:build windows

package applaunch

import (
	"os/exec"
	"syscall"
)

// detachedProcess starts the child in a session of its own, so closing Motty
// ends nothing the user opened. It must not be accompanied by HideWindow: that
// puts SW_HIDE in the child's STARTUPINFO, and Windows applies it to the first
// window the child shows, so an editor would start with its main window hidden —
// running, invisible, and looking hung. A console child has no console either
// way, which is what the window it would otherwise flash up for is avoided by.
const detachedProcess = 0x00000008

func command(executable, path string) *exec.Cmd {
	process := exec.Command(executable, path)
	process.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	return process
}
