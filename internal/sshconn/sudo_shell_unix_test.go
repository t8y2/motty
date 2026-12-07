//go:build !windows

package sshconn

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
)

// TestIntegrationSudoShellKeepsThePasswordOffTheTerminal runs the wrapper on a
// real pty against a sudo stand-in: the password has to reach sudo, and the
// bytes the client sent must never come back as terminal output, even though
// the command behind sudo echoes what it is given.
func TestIntegrationSudoShellKeepsThePasswordOffTheTerminal(t *testing.T) {
	bin := t.TempDir()
	sudo := filepath.Join(bin, "sudo")
	// sudo -S -p <prompt> -- sh -c <startup>: answer the prompt from stdin, then
	// run the startup line the wrapper passed.
	stand := "#!/bin/sh\n" +
		"printf '%s' \"$3\"\n" +
		"IFS= read -r password\n" +
		"if [ \"$password\" != \"secret\" ]; then\n" +
		"\tprintf '\\nSorry, try again.\\n'\n" +
		"\tprintf '%s' \"$3\"\n" +
		"\tIFS= read -r password\n" +
		"\texit 1\n" +
		"fi\n" +
		"exec sh -c \"$7\"\n"
	if err := os.WriteFile(sudo, []byte(stand), 0700); err != nil {
		t.Fatal(err)
	}
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_9.6"
		server.command = func(command string, channel ssh.Channel) {
			runCommandOnAPty(t, bin, command, channel)
		}
	})
	h := connect(t, server)
	command := `printf 'inside\n'; read line; printf 'got:%s\n' "$line"`
	w := openShellWith(t, h, ShellConfig{
		Cols: 80, Rows: 24, Command: command, Sudo: true, SudoPassword: "secret",
	})
	w.until("the command's greeting", func(output string) bool { return strings.Contains(output, "inside") })
	if strings.Contains(string(w.buffer), "secret") {
		t.Fatalf("the password was printed: %q", w.buffer)
	}
	if !w.shell.Write([]byte("hello\r")) {
		t.Fatal("the shell no longer takes input")
	}
	w.until("the command's answer", func(output string) bool { return strings.Contains(output, "got:hello") })
	if strings.Contains(string(w.buffer), "secret") {
		t.Fatalf("the password was printed later: %q", w.buffer)
	}
}

// runCommandOnAPty runs one exec request on a real pty, the way sshd runs a
// command on a terminal, with the test's sudo first on PATH.
func runCommandOnAPty(t *testing.T, bin, command string, channel ssh.Channel) {
	t.Helper()
	defer channel.Close()
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TERM=xterm-256color", "LANG=en_US.UTF-8")
	master, err := pty.Start(cmd)
	if err != nil {
		t.Errorf("real command pty: %v", err)
		return
	}
	defer master.Close()
	inputDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(master, channel)
		master.Close()
		close(inputDone)
	}()
	_, _ = io.Copy(channel, master)
	_ = cmd.Wait()
	channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	<-inputDone
}
