package sshconn

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// lineWriter hands each line written to it to a channel.
type lineWriter struct{ lines chan string }

func (writer lineWriter) Write(data []byte) (int, error) {
	for _, line := range strings.SplitAfter(string(data), "\n") {
		if line != "" {
			writer.lines <- strings.TrimSuffix(line, "\n")
		}
	}
	return len(data), nil
}

func pipeServer(t *testing.T) *harness {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			status := uint32(0)
			switch command {
			case "echo-lines":
				scanner := bufio.NewScanner(channel)
				for scanner.Scan() {
					io.WriteString(channel, "got "+scanner.Text()+"\n")
				}
			case "exit-early":
				status = 3
			case "hang":
				io.Copy(io.Discard, channel)
			}
			channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		}
	})
	return connect(t, server)
}

func TestMonitorSessionsSharedByTransport(t *testing.T) {
	h := pipeServer(t)
	child := share(t, h.conn, nil)
	release, ok := h.conn.TryReserveMonitorSessions(4)
	if !ok {
		t.Fatal("first allocation refused")
	}
	if _, ok := child.TryReserveMonitorSessions(3); ok {
		t.Fatal("shared tab exceeded the transport's monitor limit")
	}
	releaseChild, ok := child.TryReserveMonitorSessions(2)
	if !ok {
		t.Fatal("failed allocation consumed capacity")
	}
	if _, ok := h.conn.TryReserveMonitorSessions(1); ok {
		t.Fatal("owner ignored shared tab's allocation")
	}
	if _, err := h.conn.RunCommand(t.Context(), "queue", 1024); err != nil {
		t.Fatalf("ordinary command at monitor limit: %v", err)
	}
	for range 4 {
		release()
	}
	for range 2 {
		releaseChild()
	}
	if h.conn.monitorSessions != 0 {
		t.Fatal("session reservations leaked")
	}
}

func TestPipeCommandTalksToALongLivedCommand(t *testing.T) {
	h := pipeServer(t)
	input, inputWriter := io.Pipe()
	output := lineWriter{lines: make(chan string, 4)}
	done := make(chan error, 1)
	go func() { done <- h.conn.PipeCommand(context.Background(), "echo-lines", input, output) }()
	for _, name := range []string{"grafana.lab", "influx.lab"} {
		io.WriteString(inputWriter, name+"\n")
		select {
		case line := <-output.lines:
			if line != "got "+name {
				t.Fatalf("answer %q, want got %s", line, name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no answer for %s while the command runs", name)
		}
	}
	inputWriter.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PipeCommand = %v, want the command's clean exit once its input ended", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommand still running after its input ended")
	}
}

func TestStreamCommandInputFeedsStdin(t *testing.T) {
	h := pipeServer(t)
	var lines []string
	err := h.conn.StreamCommandInput(context.Background(), "echo-lines", []byte("alpha\nbeta\n"), 4096, func(line []byte) bool {
		lines = append(lines, strings.TrimSuffix(string(line), "\n"))
		return true
	})
	if err != nil {
		t.Fatalf("StreamCommandInput = %v, want the command's clean exit once its input ended", err)
	}
	if len(lines) != 2 || lines[0] != "got alpha" || lines[1] != "got beta" {
		t.Fatalf("streamed lines = %q, want both stdin lines echoed back", lines)
	}
}

func TestPipeCommandReturnsWhenTheCommandExitsWithItsInputStillOpen(t *testing.T) {
	h := pipeServer(t)
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	done := make(chan error, 1)
	go func() { done <- h.conn.PipeCommand(context.Background(), "exit-early", input, io.Discard) }()
	select {
	case err := <-done:
		var exit *ssh.ExitError
		if !errors.As(err, &exit) || exit.ExitStatus() != 3 {
			t.Fatalf("PipeCommand = %v, want the exit status 3", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommand waits for its caller's input after the command exited")
	}
}

func TestPipeCommandEndsWithItsContext(t *testing.T) {
	h := pipeServer(t)
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.conn.PipeCommand(ctx, "hang", input, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("PipeCommand = %v, want the context's cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommand still running after its context ended")
	}
}

func TestPipeCommandReportsAClosedConnectionAsCanceled(t *testing.T) {
	h := pipeServer(t)
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	done := make(chan error, 1)
	go func() { done <- h.conn.PipeCommand(context.Background(), "hang", input, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	h.conn.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCanceled) {
			t.Fatalf("PipeCommand on a closed connection = %v, want ErrCanceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommand still running after the connection closed")
	}
}
