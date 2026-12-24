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
