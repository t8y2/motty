package workbench

import (
	"path/filepath"
	"strings"
)

// LocalTerminalLaunch asks for one local shell. Empty fields use the user's
// default shell, normal starting directory and no command.
type LocalTerminalLaunch struct {
	Shell     string
	Directory string
	// ExtraDirectories holds additional directories when a single external launch
	// opens multiple folders at once; each opens as an extra tab in the same window.
	ExtraDirectories []string
	// Command is one line typed into the shell when it is ready, as if the user
	// had typed it; the shell stays open afterwards. It overrides the shell's
	// saved startup command for this terminal only.
	Command     string
	ReuseWindow bool
}

// ParseLocalTerminalLaunch recognizes an entire local-terminal command line.
// Resolve the directory here, while a relative path still belongs to the caller.
func ParseLocalTerminalLaunch(args []string) (LocalTerminalLaunch, bool) {
	var request LocalTerminalLaunch
	var hasShell, hasDir, hasCommand bool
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
			if !attached {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return LocalTerminalLaunch{}, false
				}
				value, args = args[0], args[1:]
			}
			if !hasDir {
				request.Directory, hasDir = value, true
			} else {
				request.ExtraDirectories = append(request.ExtraDirectories, value)
			}
		case "--command":
			if hasCommand {
				return LocalTerminalLaunch{}, false
			}
			if !attached {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return LocalTerminalLaunch{}, false
				}
				value, args = args[0], args[1:]
			}
			command := strings.TrimSpace(value)
			if command == "" || !validSingleLineCommand(command) {
				return LocalTerminalLaunch{}, false
			}
			request.Command, hasCommand = command, true
		default:
			return LocalTerminalLaunch{}, false
		}
	}
	if request.Directory != "" {
		// An unavailable working directory falls back like a missing folder.
		request.Directory, _ = filepath.Abs(request.Directory)
	}
	for i, dir := range request.ExtraDirectories {
		if dir != "" {
			request.ExtraDirectories[i], _ = filepath.Abs(dir)
		}
	}
	return request, hasShell || hasDir || hasCommand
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
	for _, dir := range request.ExtraDirectories {
		if dir != "" {
			args = append(args, "--dir="+dir)
		}
	}
	if request.Command != "" {
		args = append(args, "--command="+request.Command)
	}
	return args
}
