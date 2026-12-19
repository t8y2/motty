package sshconn

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestBashIntegrationFiltersAssistantWrapperFromHistory checks that the shell
// hooks keep the assistant's wrapper line out of Bash's history while ordinary
// user commands are still recorded.
func TestBashIntegrationFiltersAssistantWrapperFromHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	home := t.TempDir()
	runtimeDir := t.TempDir()
	rc := filepath.Join(home, ".bashrc")
	script := `HISTFILE=$HOME/.bash_history
HISTSIZE=100
HISTFILESIZE=100
_motty_runtime=` + shellQuote(runtimeDir) + "\n" +
		bashHooks(directoryReportFunction(false), false) + "\n" +
		"PS1='P> '\n"
	if err := os.WriteFile(rc, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	input := "{ : __MOTTY_AI__; echo hidden\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n" +
		"echo keep\nexit\n"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "--noprofile", "--rcfile", rc, "-i")
	cmd.Env = append(os.Environ(), "HOME="+home, "TERM=dumb")
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash failed: %v\n%s", err, out)
	}
	history, err := os.ReadFile(filepath.Join(home, ".bash_history"))
	if err != nil {
		t.Fatalf("reading history: %v", err)
	}
	text := string(history)
	if strings.Contains(text, "__MOTTY_AI__") || strings.Contains(text, "GOPAI_") {
		t.Fatalf("assistant wrapper entered Bash history: %q", text)
	}
	if !strings.Contains(text, "echo keep") {
		t.Fatalf("ordinary user command missing from Bash history: %q", text)
	}
}

// TestBashPrivateHistoryIntegrationSavesNothing checks that an assistant-owned
// terminal's Bash shell does not write its commands to ~/.bash_history.
func TestBashPrivateHistoryIntegrationSavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	args := IntegrationArgsPrivateHistory(bash, "ai-history-token")
	if args == nil {
		t.Fatal("IntegrationArgsPrivateHistory returned nil for bash")
	}
	home := t.TempDir()
	historyPath := filepath.Join(home, ".bash_history")
	if err := os.WriteFile(historyPath, []byte("OLD_HISTORY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", args...)
	cmd.Env = append(os.Environ(), "HOME="+home, "TERM=dumb")
	cmd.Stdin = strings.NewReader("echo hidden\nhistory\nexit\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("private bash failed: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "OLD_HISTORY") {
		t.Fatalf("private assistant shell loaded existing history: %q", out)
	}
	history, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatalf("reading history: %v", err)
	}
	if string(history) != "OLD_HISTORY\n" {
		t.Fatalf("private assistant shell rewrote history: %q", history)
	}
}

// TestIntegrationHistoryGuardsMentionTheWrapperTag keeps the shell-side
// patterns in step with capture.HistoryTag without importing the capture
// package from the transport layer.
func TestIntegrationHistoryGuardsMentionTheWrapperTag(t *testing.T) {
	if !strings.Contains(bashHooks(directoryReportFunction(false), false), "*__MOTTY_AI__*") {
		t.Fatal("bash integration has no assistant wrapper history guard")
	}
	zsh := zshIntegration(directoryReportFunction(true))
	if !strings.Contains(zsh, "*__MOTTY_AI__*") || !strings.Contains(zsh, "return 0") {
		t.Fatal("zsh integration has no assistant wrapper history guard that keeps ordinary commands")
	}
	wslPrivate := WSLIntegrationScriptPrivateHistory("tok", "MOTTY_WSL_DIR")
	if !strings.Contains(wslPrivate, "unset HISTFILE") {
		t.Fatal("private WSL integration does not turn history off")
	}
	if strings.Contains(WSLIntegrationScript("tok", "MOTTY_WSL_DIR"), "unset HISTFILE") {
		t.Fatal("ordinary WSL integration unexpectedly turned history off")
	}
	if !strings.Contains(zshIntegration(directoryReportFunction(true), true), "zshaddhistory() { return 1; }") {
		t.Fatal("private zsh integration does not discard history")
	}
	privBash := bashHooks(directoryReportFunction(false), false, true)
	if !strings.Contains(privBash, "set +o history") || !strings.Contains(privBash, "unset _motty_hist_on") {
		t.Fatal("private bash integration does not turn history off across injection")
	}
	if !strings.Contains(PowerShellActivationPrivateHistory("tok", "", 0), "HistorySaveStyle SaveNothing") {
		t.Fatal("private PowerShell integration does not stop PSReadLine saving")
	}
}
