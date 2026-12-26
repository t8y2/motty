package sshconn

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

type sudoStreamBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (buffer *sudoStreamBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.data.Write(data)
}

func (buffer *sudoStreamBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.data.String()
}

func TestExecStreamSudoStreamsCombinedOutputAndExitStatus(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			if !strings.HasPrefix(command, "sudo -S -p ") {
				return
			}
			io.WriteString(channel.Stderr(), "motty-sudo-password:")
			line, err := bufio.NewReader(channel).ReadString('\n')
			if err != nil || line != "pw\n" {
				return
			}
			io.WriteString(channel.Stderr(), "motty-sudo-ready:")
			io.WriteString(channel, "out\n")
			io.WriteString(channel.Stderr(), "err\n")
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{3}))
		}
	})
	h := connect(t, server)
	var output sudoStreamBuffer
	result, err := h.conn.ExecStreamSudo(context.Background(), "extract archive", "pw", &output)
	if err != nil {
		t.Fatalf("ExecStreamSudo: %v", err)
	}
	if result.ExitCode != 3 {
		t.Fatalf("exit status = %d, want 3", result.ExitCode)
	}
	got := output.String()
	if !strings.Contains(got, "out\n") || !strings.Contains(got, "err\n") {
		t.Fatalf("streamed output = %q, want both stdout and stderr", got)
	}
	if strings.Contains(got, "motty-sudo") {
		t.Fatalf("streamed output kept the sudo handshake: %q", got)
	}
}

func TestRunSudoCommandInputSendsScriptAfterReady(t *testing.T) {
	payload := "# script\n" + strings.Repeat("echo line\n", 1400)
	var gotCommand, gotPassword, gotScript string
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			gotCommand = command
			io.WriteString(channel.Stderr(), "motty-sudo-password:")
			reader := bufio.NewReader(channel)
			pw, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			gotPassword = pw
			io.WriteString(channel.Stderr(), "motty-sudo-ready:")
			data, err := io.ReadAll(reader)
			if err != nil {
				return
			}
			gotScript = string(data)
			io.WriteString(channel, "ok\n")
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		}
	})
	h := connect(t, server)
	out, err := h.conn.RunSudoCommandInput(context.Background(), "exec /bin/sh -s", []byte(payload), "pw", 4096)
	if err != nil {
		t.Fatalf("RunSudoCommandInput: %v", err)
	}
	if len(gotCommand) >= 256 {
		t.Fatalf("exec command length = %d, want short command without script body: %q", len(gotCommand), gotCommand)
	}
	if gotPassword != "pw\n" {
		t.Fatalf("password sent = %q, want %q", gotPassword, "pw\n")
	}
	if gotScript != payload {
		t.Fatalf("script length = %d, want %d", len(gotScript), len(payload))
	}
	if string(out) != "ok\n" {
		t.Fatalf("output = %q, want %q", out, "ok\n")
	}
}

func TestStreamSudoCommandInputSendsScriptAfterReady(t *testing.T) {
	payload := "# sampler\n" + strings.Repeat("x=1\n", 3200)
	var gotCommand, gotPassword, gotScript string
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			gotCommand = command
			io.WriteString(channel.Stderr(), "motty-sudo-password:")
			reader := bufio.NewReader(channel)
			pw, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			gotPassword = pw
			io.WriteString(channel.Stderr(), "motty-sudo-ready:")
			data, err := io.ReadAll(reader)
			if err != nil {
				return
			}
			gotScript = string(data)
			io.WriteString(channel, "first\nsecond\n")
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		}
	})
	h := connect(t, server)
	var lines []string
	err := h.conn.StreamSudoCommandInput(context.Background(), "exec /bin/sh -s", []byte(payload), "pw", 4096, func(line []byte) bool {
		lines = append(lines, strings.TrimSuffix(string(line), "\n"))
		return true
	})
	if err != nil {
		t.Fatalf("StreamSudoCommandInput: %v", err)
	}
	if len(gotCommand) >= 256 {
		t.Fatalf("exec command length = %d, want short command without script body: %q", len(gotCommand), gotCommand)
	}
	if gotPassword != "pw\n" {
		t.Fatalf("password sent = %q, want %q", gotPassword, "pw\n")
	}
	if gotScript != payload {
		t.Fatalf("script length = %d, want %d", len(gotScript), len(payload))
	}
	if len(lines) != 2 || lines[0] != "first" || lines[1] != "second" {
		t.Fatalf("lines = %q, want [first second]", lines)
	}
}

func TestRunSudoCommandInputMissingSudoKeepsConnectionAlive(t *testing.T) {
	payload := strings.Repeat("echo line\n", 1400)
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			if len(command) >= 256 {
				t.Errorf("command too long: %d bytes", len(command))
			}
			if strings.HasPrefix(command, "sudo -S -p ") {
				io.WriteString(channel.Stderr(), "sh: line 0: sudo: not found\n")
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{127}))
				return
			}
			io.WriteString(channel, "alive\n")
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		}
	})
	h := connect(t, server)
	_, err := h.conn.RunSudoCommandInput(context.Background(), "exec /bin/sh -s", []byte(payload), "pw", 4096)
	if err == nil || !strings.Contains(err.Error(), "sudo: not found") {
		t.Fatalf("RunSudoCommandInput err = %v, want missing sudo diagnostic", err)
	}
	out, err := h.conn.RunCommand(context.Background(), "echo alive", 64)
	if err != nil || string(out) != "alive\n" {
		t.Fatalf("follow-up RunCommand = %q, %v, want alive", out, err)
	}
}
