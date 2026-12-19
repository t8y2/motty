package sshconn

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// forbiddenComplianceTokens lists shell history manipulation constructs that
// enterprise HIDS / audit rules (MITRE T1562.003) flag as non-compliant.
var forbiddenComplianceTokens = []string{
	"set +o history",
	"set -o history",
	"history -d",
	"history 1",
	"history ",
	"HISTTIMEFORMAT",
	"HISTFILE",
	"HISTCONTROL",
	"fc -p",
	"fc -P",
	"_motty_hist",
}

func assertNoHistoryManipulation(t *testing.T, label, script string) {
	t.Helper()
	if strings.HasPrefix(script, " ") {
		t.Errorf("%s: compliance script must not start with a leading space (ignorespace evasion): %q", label, script)
	}
	trimmed := strings.TrimSuffix(script, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Errorf("%s: compliance activation script should be a single physical line: %q", label, script)
	}
	for _, forbidden := range forbiddenComplianceTokens {
		if strings.Contains(script, forbidden) {
			t.Errorf("%s: compliance script must not contain %q; got:\n%s", label, forbidden, script)
		}
	}
}

func TestIntegrationComplianceNoHistoryOperations(t *testing.T) {
	const token = "compliance2098"
	opts := IntegrationOptions{PreserveHistory: true}

	t.Run("bash upload activation and body", func(t *testing.T) {
		const dir = "/tmp/motty-shell.testbash"
		body := uploadIntegrationBody("bash", token, "/srv/app")
		line := integrationActivation("bash", token, dir+"/init", dir, opts.PreserveHistory)
		assertNoHistoryManipulation(t, "bash activation", line)
		if !bytes.Contains([]byte(line), IntegrationEchoTag(token)) {
			t.Errorf("bash activation missing echo tag: %q", line)
		}
		if !strings.Contains(line, "motty-ready;"+token) {
			t.Errorf("bash activation missing ready marker: %q", line)
		}
		for _, forbidden := range forbiddenComplianceTokens {
			if strings.Contains(body, forbidden) {
				t.Errorf("bash uploaded body must not contain %q", forbidden)
			}
		}
	})

	t.Run("zsh upload activation and body", func(t *testing.T) {
		const dir = "/tmp/motty-shell.testzsh"
		body := uploadIntegrationBody("zsh", token, "/srv/app")
		line := integrationActivation("zsh", token, dir+"/init", dir, opts.PreserveHistory)
		assertNoHistoryManipulation(t, "zsh activation", line)
		if !bytes.Contains([]byte(line), IntegrationEchoTag(token)) {
			t.Errorf("zsh activation missing echo tag: %q", line)
		}
		if !strings.Contains(line, "motty-ready;"+token) {
			t.Errorf("zsh activation missing ready marker: %q", line)
		}
		for _, forbidden := range forbiddenComplianceTokens {
			if strings.Contains(body, forbidden) {
				t.Errorf("zsh uploaded body must not contain %q", forbidden)
			}
		}
	})

	t.Run("pty directory integration", func(t *testing.T) {
		line := PtyDirectoryIntegration(token, "/srv/app", opts)
		if line == "" {
			t.Fatal("PtyDirectoryIntegration returned empty line")
		}
		assertNoHistoryManipulation(t, "pty directory", line)
		if !bytes.Contains([]byte(line), IntegrationEchoTag(token)) {
			t.Errorf("pty directory line missing echo tag: %q", line)
		}
		if !strings.Contains(line, "motty-ready;"+token) {
			t.Errorf("pty directory line missing ready marker: %q", line)
		}
		if !strings.Contains(line, "cd -- '/srv/app'") {
			t.Errorf("pty directory line missing start directory cd: %q", line)
		}
		conn := &Conn{
			status: Status{ServerVersion: "SSH-2.0-OpenSSH_9.6p1", System: SystemLinux},
		}
		connLine, ok := conn.PtyShellIntegration(token, "/srv/app", opts)
		if !ok || connLine != line {
			t.Fatalf("PtyShellIntegration = (%q, %v), want (%q, true)", connLine, ok, line)
		}
	})

	t.Run("subshell directory integration (manual su)", func(t *testing.T) {
		line := SubshellDirectoryIntegration(token, opts)
		if line == "" {
			t.Fatal("SubshellDirectoryIntegration returned empty line")
		}
		assertNoHistoryManipulation(t, "subshell directory", line)
		if !bytes.Contains([]byte(line), IntegrationEchoTag(token)) {
			t.Errorf("subshell directory line missing echo tag: %q", line)
		}
		if !strings.Contains(line, "777;motty-cwd;"+token+";su;") {
			t.Errorf("subshell directory line missing session-bound su cwd report: %q", line)
		}
		if !strings.Contains(line, "motty-ready;"+token) {
			t.Errorf("subshell directory line missing ready marker: %q", line)
		}
	})

	t.Run("powershell activation", func(t *testing.T) {
		line := PowerShellActivation(token, "/C:/Users/admin", 3)
		if line == "" {
			t.Fatal("PowerShellActivation returned empty line")
		}
		for _, forbidden := range forbiddenComplianceTokens {
			if strings.Contains(line, forbidden) {
				t.Errorf("PowerShell activation must not contain %q", forbidden)
			}
		}
	})

	t.Run("unsupported shells stay uninjected", func(t *testing.T) {
		conn := &Conn{}
		for _, shellPath := range []string{"/bin/sh", "/bin/dash", "/bin/ksh", "/bin/tcsh", "/usr/bin/fish", "/usr/bin/nu", "cmd.exe"} {
			line, err := conn.UploadIntegration(context.Background(), shellPath, token, "", opts)
			if !errors.Is(err, ErrIntegrationUnsupported) || line != "" {
				t.Errorf("UploadIntegration(%q) = (%q, %v), want (\"\", ErrIntegrationUnsupported)", shellPath, line, err)
			}
		}
	})
}

func TestIntegrationStandardModeRegression(t *testing.T) {
	const token = "std2098"
	std := IntegrationOptions{}

	bashLine := integrationActivation("bash", token, "/tmp/d/init", "/tmp/d", std.PreserveHistory)
	if !strings.HasPrefix(bashLine, " : motty-"+token+"; ") {
		t.Errorf("standard bash activation lost leading space/tag: %q", bashLine)
	}
	if !strings.Contains(bashLine, "set +o history") || !strings.Contains(bashLine, "history -d") {
		t.Errorf("standard bash activation lost history guard: %q", bashLine)
	}

	zshLine := integrationActivation("zsh", token, "/tmp/d/init", "/tmp/d", std.PreserveHistory)
	if !strings.HasPrefix(zshLine, " : motty-"+token+"; ") {
		t.Errorf("standard zsh activation lost leading space/tag: %q", zshLine)
	}
	if !strings.Contains(zshLine, "fc -p") || !strings.Contains(zshLine, "fc -P") {
		t.Errorf("standard zsh activation lost fc history guard: %q", zshLine)
	}

	ptyLine := PtyDirectoryIntegration(token, "", std)
	if !strings.HasPrefix(ptyLine, " : motty-"+token+"; ") || !strings.Contains(ptyLine, "set +o history") || !strings.Contains(ptyLine, "fc -p") {
		t.Errorf("standard pty directory integration lost history guard: %q", ptyLine)
	}

	suLine := SubshellDirectoryIntegration(token, std)
	if !strings.HasPrefix(suLine, " : motty-"+token+"; ") || !strings.Contains(suLine, "set +o history") || !strings.Contains(suLine, "fc -p") || !strings.Contains(suLine, "777;motty-cwd;"+token+";su;") {
		t.Errorf("standard subshell directory integration lost history guard or su marker: %q", suLine)
	}
}

func TestIntegrationComplianceRunsCleanlyInBashAndZsh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX shells")
	}
	const token = "exec2098"
	opts := IntegrationOptions{PreserveHistory: true}

	t.Run("bash upload activation", func(t *testing.T) {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skipf("bash unavailable: %v", err)
		}
		dir := t.TempDir()
		initDir := filepath.Join(dir, "motty-shell")
		if err := os.Mkdir(initDir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := uploadIntegrationBody("bash", token, "")
		if err := os.WriteFile(filepath.Join(initDir, "init"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		line := integrationActivation("bash", token, filepath.Join(initDir, "init"), initDir, opts.PreserveHistory)
		script := line + "__motty_report\nprintf '<<FIRST>>%s<<MID>>' \"$PS1\"\n__motty_report\nprintf '<<SECOND>>%s\\n' \"$PS1\"\n"
		var stderr strings.Builder
		cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("bash failed: %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("bash stderr = %q, want empty", stderr.String())
		}
		if !bytes.Contains(out, IntegrationReadyMarker(token)) {
			t.Errorf("bash output missing ready marker: %q", out)
		}
		if !strings.Contains(string(out), "\x1b]133;A;motty="+token+"\x07") {
			t.Errorf("bash output missing OSC 133;A: %q", out)
		}
		if !strings.Contains(string(out), "\x1b]7;file://") {
			t.Errorf("bash output missing OSC 7: %q", out)
		}
		text := string(out)
		_, first, ok := strings.Cut(text, "<<FIRST>>")
		if !ok {
			t.Fatalf("bash missing FIRST marker: %q", text)
		}
		first, rest, ok := strings.Cut(first, "<<MID>>")
		if !ok || !strings.Contains(first, "motty-first-prompt") {
			t.Errorf("bash first prompt missing erase marker: %q", first)
		}
		_, second, ok := strings.Cut(rest, "<<SECOND>>")
		if !ok || strings.Contains(second, "motty-first-prompt") {
			t.Errorf("bash second prompt kept erase marker: %q", second)
		}
		if _, err := os.Stat(initDir); !os.IsNotExist(err) {
			t.Errorf("uploaded temp dir %q was not cleaned up", initDir)
		}
	})

	t.Run("zsh upload activation", func(t *testing.T) {
		zsh, err := exec.LookPath("zsh")
		if err != nil {
			t.Skipf("zsh unavailable: %v", err)
		}
		dir := t.TempDir()
		initDir := filepath.Join(dir, "motty-shell")
		if err := os.Mkdir(initDir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := uploadIntegrationBody("zsh", token, "")
		if err := os.WriteFile(filepath.Join(initDir, "init"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		line := integrationActivation("zsh", token, filepath.Join(initDir, "init"), initDir, opts.PreserveHistory)
		script := line + "__motty_report\nprint -rn -- \"<<FIRST>>$PS1<<MID>>\"\n__motty_report\nprint -r -- \"<<SECOND>>$PS1\"\n"
		var stderr strings.Builder
		cmd := exec.Command(zsh, "-f", "-c", script)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("zsh failed: %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("zsh stderr = %q, want empty", stderr.String())
		}
		if !bytes.Contains(out, IntegrationReadyMarker(token)) {
			t.Errorf("zsh output missing ready marker: %q", out)
		}
		if !strings.Contains(string(out), "\x1b]133;A;motty="+token+"\x07") {
			t.Errorf("zsh output missing OSC 133;A: %q", out)
		}
		if !strings.Contains(string(out), "\x1b]7;file://") {
			t.Errorf("zsh output missing OSC 7: %q", out)
		}
		text := string(out)
		_, first, ok := strings.Cut(text, "<<FIRST>>")
		if !ok {
			t.Fatalf("zsh missing FIRST marker: %q", text)
		}
		first, rest, ok := strings.Cut(first, "<<MID>>")
		if !ok || !strings.Contains(first, "motty-first-prompt") {
			t.Errorf("zsh first prompt missing erase marker: %q", first)
		}
		_, second, ok := strings.Cut(rest, "<<SECOND>>")
		if !ok || strings.Contains(second, "motty-first-prompt") {
			t.Errorf("zsh second prompt kept erase marker: %q", second)
		}
		if _, err := os.Stat(initDir); !os.IsNotExist(err) {
			t.Errorf("uploaded temp dir %q was not cleaned up", initDir)
		}
	})

	t.Run("pty directory integration in bash", func(t *testing.T) {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skipf("bash unavailable: %v", err)
		}
		line := PtyDirectoryIntegration(token, "", opts)
		script := line + "__motty_oscdir\nprintf '<<FIRST>>%s<<MID>>' \"$PS1\"\n__motty_oscdir\nprintf '<<SECOND>>%s\\n' \"$PS1\"\n"
		assertPromptRun(t, bash, script)
	})

	t.Run("pty directory integration in zsh", func(t *testing.T) {
		zsh, err := exec.LookPath("zsh")
		if err != nil {
			t.Skipf("zsh unavailable: %v", err)
		}
		line := PtyDirectoryIntegration(token, "", opts)
		script := line + "__motty_oscdir\nprint -rn -- \"<<FIRST>>$PS1<<MID>>\"\n__motty_oscdir\nprint -r -- \"<<SECOND>>$PS1\"\n"
		var stderr strings.Builder
		cmd := exec.Command(zsh, "-f", "-c", script)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("zsh pty directory failed: %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("zsh pty directory stderr = %q, want empty", stderr.String())
		}
		if !bytes.Contains(out, IntegrationReadyMarker(token)) {
			t.Errorf("zsh pty directory missing ready marker: %q", out)
		}
		if !strings.Contains(string(out), "\x1b]7;file://") {
			t.Errorf("zsh pty directory missing OSC 7: %q", out)
		}
		text := string(out)
		_, first, ok := strings.Cut(text, "<<FIRST>>")
		if !ok {
			t.Fatalf("zsh pty missing FIRST marker: %q", text)
		}
		first, rest, ok := strings.Cut(first, "<<MID>>")
		if !ok || !strings.Contains(first, "motty-first-prompt") {
			t.Errorf("zsh pty first prompt missing erase marker: %q", first)
		}
		_, second, ok := strings.Cut(rest, "<<SECOND>>")
		if !ok || strings.Contains(second, "motty-first-prompt") {
			t.Errorf("zsh pty second prompt kept erase marker: %q", second)
		}
	})

	t.Run("subshell directory integration (manual su) in bash and zsh", func(t *testing.T) {
		for _, name := range []string{"bash", "zsh"} {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s unavailable: %v", name, err)
			}
			line := SubshellDirectoryIntegration(token, opts)
			var stderr strings.Builder
			cmd := exec.Command(shell, "-f", "-c", line+"__motty_oscdir\n")
			cmd.Dir = "/"
			cmd.Env = append(cmd.Environ(), "HOSTNAME=host")
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s subshell directory failed: %v\nstdout: %s\nstderr: %s", name, err, out, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("%s subshell directory stderr = %q, want empty", name, stderr.String())
			}
			if !bytes.Contains(out, IntegrationReadyMarker(token)) {
				t.Errorf("%s subshell directory missing ready marker: %q", name, out)
			}
			if !strings.Contains(string(out), "\x1b]777;motty-cwd;"+token+";su;file://host/\a") || strings.Contains(string(out), "\x1b]7;") {
				t.Errorf("%s subshell directory report = %q", name, out)
			}
		}
	})
}
