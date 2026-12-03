package sshconn

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestASudoShellStartsItsCommandAfterThePassword covers the whole startup: the
// prompt and everything sudo printed on the way stay out of the terminal, the
// password answers the prompt, and input reaches the command afterwards.
func TestASudoShellStartsItsCommandAfterThePassword(t *testing.T) {
	harness := connectedCommandHarness(t, func(command string, channel ssh.Channel) {
		if !strings.Contains(command, "sudo -S -p") || !strings.Contains(command, "stty -echo") ||
			!strings.Contains(command, "stty echo") || !strings.Contains(command, "exec sh -c") ||
			!strings.Contains(command, "docker exec -it web sh") {
			t.Errorf("command = %q", command)
		}
		reader := bufio.NewReader(channel)
		_, _ = io.WriteString(channel.Stderr(), "motty: starting")
		_, _ = io.WriteString(channel.Stderr(), sudoPrompt+" ")
		password, err := reader.ReadString('\n')
		if err != nil || password != "secret\n" {
			t.Errorf("password = %q, %v", password, err)
			return
		}
		_, _ = io.WriteString(channel.Stderr(), "unrelated startup text")
		_, _ = io.WriteString(channel.Stderr(), sudoReady+"inside\r\n")
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if strings.Contains(line, "exit") {
				channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				channel.Close()
				return
			}
		}
	})
	w := openShellWith(t, harness, ShellConfig{
		Cols: 80, Rows: 24, Command: "docker exec -it web sh",
		Sudo: true, SudoPassword: "secret",
	})
	output := w.until("the command's output", func(output string) bool { return strings.Contains(output, "inside") })
	for _, hidden := range []string{sudoPrompt, sudoReady, "unrelated startup text", "motty: starting"} {
		if strings.Contains(output, hidden) {
			t.Fatalf("startup output %q reached the terminal: %q", hidden, output)
		}
	}
	if !w.shell.Write([]byte("exit\n")) {
		t.Fatal("the shell no longer takes input")
	}
	w.waitDone()
}

func TestASudoShellWithoutAPasswordWaitsForItsMarker(t *testing.T) {
	harness := connectedCommandHarness(t, func(_ string, channel ssh.Channel) {
		_, _ = io.WriteString(channel.Stderr(), sudoReady+"ready\r\n")
		channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		channel.Close()
	})
	w := openShellWith(t, harness, ShellConfig{
		Cols: 80, Rows: 24, Command: "docker exec -it web sh", Sudo: true,
	})
	if output := w.until("the command's output", func(output string) bool { return strings.Contains(output, "ready") }); strings.Contains(output, sudoReady) {
		t.Fatalf("the marker reached the terminal: %q", output)
	}
	w.waitDone()
}

func TestASudoShellReportsARefusedPassword(t *testing.T) {
	harness := connectedCommandHarness(t, func(_ string, channel ssh.Channel) {
		reader := bufio.NewReader(channel)
		_, _ = io.WriteString(channel.Stderr(), sudoPrompt)
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		_, _ = io.WriteString(channel.Stderr(), "\r\nSorry, try again.\r\n"+sudoPrompt)
		_, _ = io.Copy(io.Discard, channel)
	})
	_, err := harness.conn.OpenShell(ShellConfig{
		Cols: 80, Rows: 24, Command: "docker exec -it web sh",
		Sudo: true, SudoPassword: "wrong",
	})
	if !errors.Is(err, ErrSudoPasswordRefused) {
		t.Fatalf("error = %v, want a refused password", err)
	}
}

func TestASudoShellReportsWhatStoppedItBeforeTheMarker(t *testing.T) {
	harness := connectedCommandHarness(t, func(_ string, channel ssh.Channel) {
		_, _ = io.WriteString(channel, "sudo: a password is required\n")
		channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
		channel.Close()
	})
	_, err := harness.conn.OpenShell(ShellConfig{
		Cols: 80, Rows: 24, Command: "docker exec -it web sh", Sudo: true,
	})
	if err == nil || !strings.Contains(err.Error(), "sudo: a password is required") {
		t.Fatalf("error = %v, want the shell's own message", err)
	}
}

func TestAPrivilegedShellNeedsACommand(t *testing.T) {
	harness := connectedCommandHarness(t, func(string, ssh.Channel) {})
	if _, err := harness.conn.OpenShell(ShellConfig{Cols: 80, Rows: 24, Sudo: true}); err == nil {
		t.Fatal("a privileged login shell was started")
	}
	for _, password := range []string{"split\nline", "interrupt\x03", "erase\x7f"} {
		if _, err := harness.conn.OpenShell(ShellConfig{
			Cols: 80, Rows: 24, Command: "docker exec -it web sh", Sudo: true, SudoPassword: password,
		}); err == nil {
			t.Fatalf("a password with a terminal control (%q) was sent through the pty", password)
		}
	}
}
