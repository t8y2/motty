//go:build windows

package localshell

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"
	"motty/internal/term"
)

// A real distribution, where this Windows has one: the shell starts through
// wsl.exe, reports its folder as a Windows path, and follows a cd.
func TestWSLShellReportsItsFolderAsAWindowsPath(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	choices := InstalledWSL(ctx)
	if len(choices) == 0 {
		t.Skip("no WSL distribution installed")
	}
	distro, _ := WSLDistro(choices[0].Path)
	shell, wakes := startWindows(t, Config{
		Shell: choices[0].Path, Cols: 120, Rows: 30,
		WSLScript:    sshconn.WSLIntegrationScript("test-token", WSLDirectoryVariable),
		WSLDirectory: "/tmp",
	})
	screen := term.New(120, 30, 0)
	screen.SetPromptToken("test-token")
	ready := 0
	screen.SetPromptReady(func() { ready++ })
	wait := func(what string, done func(path string) bool) {
		t.Helper()
		deadline := time.NewTimer(40 * time.Second)
		defer deadline.Stop()
		for {
			screen.Write(shell.Drain(nil))
			cwd, ok := screen.WorkingDirectory()
			if ok && ready > 0 && done(cwd.Path) {
				return
			}
			select {
			case <-wakes:
			case <-deadline.C:
				t.Fatalf("waiting for %s, folder %q; screen: %q", what, cwd.Path, screen.Text())
			}
		}
	}
	inDistro := func(linux string) func(string) bool {
		return func(path string) bool {
			path = strings.ToLower(path)
			for _, prefix := range wslUNCPrefixes {
				if path == strings.ToLower(prefix+distro)+strings.ReplaceAll(linux, "/", `\`) {
					return true
				}
			}
			return false
		}
	}
	wait("the start folder", inDistro("/tmp"))
	if !shell.Write([]byte("cd /usr/lib\r")) {
		t.Fatal("shell refused input")
	}
	wait("the folder after cd", inDistro(`/usr/lib`))
}

// Closing an integrated WSL tab must hang up the Linux session leader so its
// foreground process group terminates instead of staying behind as an orphan
// (issue #2742).
func TestWSLShellCloseTerminatesForegroundProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	choices := InstalledWSL(ctx)
	if len(choices) == 0 {
		t.Skip("no WSL distribution installed")
	}
	distro, _ := WSLDistro(choices[0].Path)
	marker := fmt.Sprintf("motty_wsl_close_%d", time.Now().UnixNano())

	shell, wakes := startWindows(t, Config{
		Shell:        choices[0].Path,
		Cols:         120,
		Rows:         30,
		WSLScript:    sshconn.WSLIntegrationScript("test-token", WSLDirectoryVariable),
		WSLDirectory: "/tmp",
	})
	if !shell.Write([]byte("echo $((1000+2742))\r")) {
		t.Fatal("shell refused readiness command")
	}
	untilWindows(t, shell, wakes, "3742")

	command := fmt.Sprintf("sh -c 'printf \"READY_%%s\\n\" \"$1\"; sleep 120' sh %s\r", marker)
	if !shell.Write([]byte(command)) {
		t.Fatal("shell refused foreground command")
	}
	untilWindows(t, shell, wakes, "READY_"+marker)

	shell.Close()
	select {
	case <-shell.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("closing did not end the WSL shell")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		psCtx, psCancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, err := exec.CommandContext(psCtx, "wsl.exe", "-d", distro, "--", "ps", "-eo", "pid,ppid,pgid,sid,tty,stat,args").CombinedOutput()
		psCancel()
		if err != nil {
			t.Fatalf("ps in WSL failed: %v\n%s", err, out)
		}
		var survivors []string
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, marker) && !strings.Contains(line, "grep") {
				survivors = append(survivors, strings.TrimSpace(line))
			}
		}
		if len(survivors) == 0 {
			return
		}
		if time.Now().After(deadline) {
			_ = exec.Command("wsl.exe", "-d", distro, "--", "pkill", "-f", marker).Run()
			t.Fatalf("foreground WSL process survived shell.Close():\n%s", strings.Join(survivors, "\n"))
		}
		time.Sleep(250 * time.Millisecond)
	}
}
