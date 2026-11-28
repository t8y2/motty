//go:build darwin && !ios

package applaunch

import "os/exec"

// command is how a program is started on macOS. An application bundle is a
// folder, not an executable, so it goes through the system's open: that is the
// only way to hand a path to a packaged application. open is a launcher, and the
// launch waits for nothing here: what it reports is the handoff, and a handoff to
// an application that is already running is answered when that application gets
// around to it.
func command(executable, path string) *exec.Cmd {
	if looksLikeBundle(executable) {
		return exec.Command("/usr/bin/open", "-a", executable, path)
	}
	return exec.Command(executable, path)
}
