//go:build windows

package localshell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsBatchProgramRecognizesCommandScripts(t *testing.T) {
	for program, want := range map[string]bool{
		`C:\msys64\msys2_shell.cmd`: true,
		`C:\tools\start.BAT`:        true,
		`C:\msys64\usr\bin\zsh.exe`: false,
		`C:\Users\me\zsh`:           false,
	} {
		if got := isBatchProgram(program); got != want {
			t.Errorf("isBatchProgram(%q) = %v, want %v", program, got, want)
		}
	}
}

// A batch shell is started through cmd.exe, with its path and arguments
// arriving intact even when they contain spaces, and its configured
// environment reaches the script.
func TestBatchShellStartsThroughTheCommandInterpreter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shell dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "probe shell.cmd")
	const content = "@echo off\r\n" +
		"echo args=[%~1][%~2]\r\n" +
		"echo env=[%MOTTY_TEST_BATCH%]\r\n" +
		"exit /b 0\r\n"
	if err := os.WriteFile(script, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	shell, wakes := startWindows(t, Config{
		Shell:    script,
		UserArgs: []string{"one", "two words"},
		Env:      []string{"MOTTY_TEST_BATCH=yes"},
	})
	output := untilWindows(t, shell, wakes, "env=[yes]")
	if !strings.Contains(output, "args=[one][two words]") {
		t.Fatalf("batch arguments did not arrive intact: %q", output)
	}
}
