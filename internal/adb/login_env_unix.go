//go:build !windows

package adb

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"sync"
	"time"
)

const loginEnvTimeout = 3 * time.Second

// loginShellEnv reads the user's login shell environment once. A GUI app
// started from the Finder, Dock, or a desktop launcher inherits a minimal
// environment that omits PATH, ANDROID_HOME, and ANDROID_SDK_ROOT configured
// in the user's shell profile or rc files.
var loginShellEnv = sync.OnceValue(func() shellEnv { return readLoginEnv(loginShell()) })

// readLoginEnv asks shell for its environment the way an interactive terminal
// would, so profile and rc files that export PATH or Android SDK variables are
// sourced. Shell startup may print noise, so only the relevant KEY=VALUE lines
// are parsed.
func readLoginEnv(shell string) shellEnv {
	ctx, cancel := context.WithTimeout(context.Background(), loginEnvTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, shell, "-ilc", "env")
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return shellEnv{}
	}
	return parseShellEnv(out.String())
}

func loginShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	if _, err := os.Stat("/bin/zsh"); err == nil {
		return "/bin/zsh"
	}
	return "/bin/sh"
}
