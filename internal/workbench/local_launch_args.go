package workbench

import (
	"path/filepath"
	"strings"
)

// LocalTerminalLaunch asks for one local shell. Empty fields use the user's
// default shell and normal starting directory.
type LocalTerminalLaunch struct {
	Shell       string
	Directory   string
	ReuseWindow bool
}

// ParseLocalTerminalLaunch recognizes an entire local-terminal command line.
// Resolve the directory here, while a relative path still belongs to the caller.
func ParseLocalTerminalLaunch(args []string) (LocalTerminalLaunch, bool) {
	var request LocalTerminalLaunch
	var hasShell, hasDir bool
	for len(args) > 0 {
		name, value, attached := strings.Cut(args[0], "=")
		args = args[1:]
		switch name {
		case "--reuse-window":
			if request.ReuseWindow || attached {
				return LocalTerminalLaunch{}, false
			}
			request.ReuseWindow = true
		case "--local-shell":
			if hasShell || (attached && value == "") {
				return LocalTerminalLaunch{}, false
			}
			request.Shell, hasShell = value, true
		case "--dir":
			if hasDir {
				return LocalTerminalLaunch{}, false
			}
			if !attached {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return LocalTerminalLaunch{}, false
				}
				value, args = args[0], args[1:]
			}
			request.Directory, hasDir = value, true
		default:
			return LocalTerminalLaunch{}, false
		}
	}
	if request.Directory != "" {
		// An unavailable working directory falls back like a missing folder.
		request.Directory, _ = filepath.Abs(request.Directory)
	}
	return request, hasShell || hasDir
}

// Arguments carries a parsed request to another instance without re-splitting
// names or paths at spaces.
func (request LocalTerminalLaunch) Arguments() []string {
	shell := "--local-shell"
	if request.Shell != "" {
		shell += "=" + request.Shell
	}
	args := []string{shell}
	if request.ReuseWindow {
		args = append(args, "--reuse-window")
	}
	if request.Directory != "" {
		args = append(args, "--dir="+request.Directory)
	}
	return args
}
