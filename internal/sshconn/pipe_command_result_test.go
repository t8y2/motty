package sshconn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func resultPipeServer(t *testing.T) *harness {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			status := uint32(0)
			switch command {
			case "binary":
				io.WriteString(channel.Stderr(), "warning on stderr\n")
				_, _ = channel.Write([]byte{0x00, 0x01, 0xff, '\n', 't', 'a', 'r'})
				io.WriteString(channel.Stderr(), "trailing stderr\n")
			case "cat":
				_, _ = io.Copy(channel, channel)
			case "fail":
				io.WriteString(channel.Stderr(), "Error: no such image\n")
				status = 5
			case "exit-early":
				status = 3
			case "hang":
				_, _ = io.Copy(io.Discard, channel)
			case "noisy-stderr":
				line := strings.Repeat("e", 1023) + "\n"
				for range 80 {
					io.WriteString(channel.Stderr(), line)
				}
			case "flood":
				chunk := bytes.Repeat([]byte("x"), 32<<10)
				for range 32 {
					if _, err := channel.Write(chunk); err != nil {
						break
					}
				}
			case "echo-lines":
				scanner := bufio.NewScanner(channel)
				for scanner.Scan() {
					io.WriteString(channel, "got "+scanner.Text()+"\n")
				}
			}
			channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		}
	})
	return connect(t, server)
}

func TestPipeCommandResultStreamsStdoutAndCapturesStderrSeparately(t *testing.T) {
	h := resultPipeServer(t)
	var stdout bytes.Buffer
	result, err := h.conn.PipeCommandResult(context.Background(), "binary", nil, &stdout)
	if err != nil {
		t.Fatalf("PipeCommandResult = %v, want the command's clean exit", err)
	}
	want := []byte{0x00, 0x01, 0xff, '\n', 't', 'a', 'r'}
	if !bytes.Equal(stdout.Bytes(), want) {
		t.Fatalf("stdout = %q, want %q", stdout.Bytes(), want)
	}
	if string(result.Stderr) != "warning on stderr\ntrailing stderr\n" {
		t.Fatalf("stderr = %q, want both stderr writes", result.Stderr)
	}
	if len(result.Output) != 0 || len(result.Stdout) != 0 {
		t.Fatalf("result retained streamed output: %+v", result)
	}
	if result.Truncated || result.ExitCode != 0 {
		t.Fatalf("result = %+v, want the clean exit without truncation", result)
	}
}

func TestPipeCommandResultCopiesStdinToStdoutAndClosesItAtEOF(t *testing.T) {
	h := resultPipeServer(t)
	input := strings.Repeat("0123456789abcdef", 16<<10)
	var stdout bytes.Buffer
	result, err := h.conn.PipeCommandResult(context.Background(), "cat", strings.NewReader(input), &stdout)
	if err != nil {
		t.Fatalf("PipeCommandResult = %v", err)
	}
	if stdout.String() != input {
		t.Fatalf("stdout carried %d bytes, want the %d bytes sent", stdout.Len(), len(input))
	}
	if len(result.Stderr) != 0 || result.ExitCode != 0 {
		t.Fatalf("result = %+v, want no stderr and a clean exit", result)
	}
}

func TestPipeCommandResultReportsANonZeroExitAsAResult(t *testing.T) {
	h := resultPipeServer(t)
	result, err := h.conn.PipeCommandResult(context.Background(), "fail", nil, nil)
	if err != nil {
		t.Fatalf("PipeCommandResult = %v, want the exit status as a result", err)
	}
	if result.ExitCode != 5 {
		t.Fatalf("ExitCode = %d, want 5", result.ExitCode)
	}
	if !strings.Contains(string(result.Stderr), "no such image") {
		t.Fatalf("Stderr = %q, want the command's error text", result.Stderr)
	}
}

func TestPipeCommandResultBoundsStderrAndReportsTruncation(t *testing.T) {
	h := resultPipeServer(t)
	result, err := h.conn.PipeCommandResult(context.Background(), "noisy-stderr", nil, io.Discard)
	if err != nil {
		t.Fatalf("PipeCommandResult = %v", err)
	}
	if len(result.Stderr) != maxCommandStderr || !result.Truncated {
		t.Fatalf("retained %d stderr bytes, truncated %v; want %d and true", len(result.Stderr), result.Truncated, maxCommandStderr)
	}
	if len(result.Output) != 0 || len(result.Stdout) != 0 {
		t.Fatalf("result retained streamed output: %+v", result)
	}
}

func TestPipeCommandResultPropagatesAStdinReadError(t *testing.T) {
	h := resultPipeServer(t)
	abort := errors.New("source stream aborted")
	done := make(chan error, 1)
	go func() {
		_, err := h.conn.PipeCommandResult(context.Background(), "hang", &abortingReader{err: abort}, io.Discard)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, abort) {
			t.Fatalf("PipeCommandResult = %v, want the stdin read error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommandResult waited for a command whose stdin had failed")
	}
}

func TestPipeCommandResultPropagatesAStdoutWriteError(t *testing.T) {
	h := resultPipeServer(t)
	failed := errors.New("target stream closed")
	done := make(chan error, 1)
	go func() {
		_, err := h.conn.PipeCommandResult(context.Background(), "flood", nil, failingWriter{err: failed})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, failed) {
			t.Fatalf("PipeCommandResult = %v, want the stdout write error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommandResult waited for a command whose stdout nobody read")
	}
}

func TestPipeCommandResultReturnsWhenTheCommandExitsWithItsInputStillOpen(t *testing.T) {
	h := resultPipeServer(t)
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	type outcome struct {
		result ExecResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := h.conn.PipeCommandResult(context.Background(), "exit-early", input, io.Discard)
		done <- outcome{result, err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("PipeCommandResult = %v, want the exit status 3", got.err)
		}
		if got.result.ExitCode != 3 {
			t.Fatalf("ExitCode = %d, want 3", got.result.ExitCode)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommandResult waits for its caller's input after the command exited")
	}
}

func TestPipeCommandResultEndsOnlyItsCommandWithTheContext(t *testing.T) {
	h := resultPipeServer(t)
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.conn.PipeCommandResult(ctx, "hang", input, io.Discard)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("PipeCommandResult = %v, want the context's cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommandResult still running after its context ended")
	}

	var stdout bytes.Buffer
	if _, err := h.conn.PipeCommandResult(context.Background(), "cat", strings.NewReader("still here\n"), &stdout); err != nil || stdout.String() != "still here\n" {
		t.Fatalf("command after cancel = %q, %v; want the connection to stay up", stdout.String(), err)
	}
}

func TestPipeCommandResultReportsAClosedConnectionAsCanceled(t *testing.T) {
	h := resultPipeServer(t)
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	done := make(chan error, 1)
	go func() {
		_, err := h.conn.PipeCommandResult(context.Background(), "hang", input, io.Discard)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	h.conn.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCanceled) {
			t.Fatalf("PipeCommandResult on a closed connection = %v, want ErrCanceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PipeCommandResult still running after the connection closed")
	}
}

// abortingReader hands out a little input and then fails, as a source stream
// breaking midway does.
type abortingReader struct {
	sent bool
	err  error
}

func (reader *abortingReader) Read(data []byte) (int, error) {
	if !reader.sent {
		reader.sent = true
		return copy(data, "partial tar"), nil
	}
	return 0, reader.err
}

type failingWriter struct{ err error }

func (writer failingWriter) Write([]byte) (int, error) { return 0, writer.err }
