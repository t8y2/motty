//go:build !windows

package adb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadLoginEnvIgnoresShellNoise(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "shell")
	script := "#!/bin/sh\necho 'motd noise'\necho 'PATH=/opt/homebrew/bin:/usr/bin'\necho 'ANDROID_HOME=/Users/zjf/Library/Android/sdk'\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got := readLoginEnv(shell)
	want := shellEnv{
		path:        "/opt/homebrew/bin:/usr/bin",
		androidHome: "/Users/zjf/Library/Android/sdk",
	}
	if got != want {
		t.Fatalf("readLoginEnv() = %#v, want %#v", got, want)
	}
}
