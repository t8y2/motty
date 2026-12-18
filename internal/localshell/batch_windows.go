//go:build windows

package localshell

import (
	"os/exec"
	"path/filepath"
	"strings"
)

// isBatchProgram reports whether program is a command script Windows cannot
// hand to CreateProcess itself: a .cmd or .bat file is run by the command
// interpreter.
func isBatchProgram(program string) bool {
	switch strings.ToLower(filepath.Ext(program)) {
	case ".cmd", ".bat":
		return true
	}
	return false
}

// commandInterpreter is the cmd.exe that runs a batch script: the one named by
// the environment the shell is starting with, else the one Windows ships.
func commandInterpreter(environment []string) string {
	if comspec := strings.Trim(strings.TrimSpace(environmentValue(environment, "COMSPEC")), `"`); comspec != "" && filepath.IsAbs(comspec) {
		return comspec
	}
	if path, err := exec.LookPath("cmd.exe"); err == nil {
		return path
	}
	if root := environmentValue(environment, "SystemRoot"); root != "" {
		return filepath.Join(root, "System32", "cmd.exe")
	}
	return "cmd.exe"
}
