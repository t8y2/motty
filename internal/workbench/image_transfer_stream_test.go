package workbench

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"motty/internal/sshconn"
)

type fakePipeConn struct {
	run func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error)
}

func (f fakePipeConn) PipeCommandResult(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
	return f.run(ctx, command, stdin, stdout)
}

func TestStreamImageSuccess(t *testing.T) {
	var received bytes.Buffer
	source := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		if command != "docker save img:1" || stdin != nil {
			return sshconn.ExecResult{}, errors.New("unexpected source call")
		}
		for _, chunk := range []string{"hello ", "tar ", "world"} {
			if _, err := stdout.Write([]byte(chunk)); err != nil {
				return sshconn.ExecResult{}, err
			}
		}
		return sshconn.ExecResult{ExitCode: 0}, nil
	}}
	target := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		if command != "docker load" {
			return sshconn.ExecResult{}, errors.New("unexpected target call")
		}
		if _, err := io.Copy(&received, stdin); err != nil {
			return sshconn.ExecResult{}, err
		}
		return sshconn.ExecResult{ExitCode: 0}, nil
	}}
	var progress int64
	var progressMu sync.Mutex
	delivered, err := streamImage(context.Background(), source, "docker save img:1", target, "docker load", imageStreamOptions{
		onProgress: func(total int64) {
			progressMu.Lock()
			progress = total
			progressMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("streamImage: %v", err)
	}
	if delivered != 15 || received.String() != "hello tar world" {
		t.Fatalf("delivered = %d, received = %q", delivered, received.String())
	}
	progressMu.Lock()
	if progress != 15 {
		t.Fatalf("progress = %d, want 15", progress)
	}
	progressMu.Unlock()
}

func TestStreamImageSourceFailureCancelsTarget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	source := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		_, _ = stdout.Write([]byte("partial"))
		return sshconn.ExecResult{ExitCode: 1, Stderr: []byte("Error: image not found\n")}, nil
	}}
	target := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		_, err := io.Copy(io.Discard, stdin)
		if err != nil {
			return sshconn.ExecResult{}, err
		}
		return sshconn.ExecResult{ExitCode: 0}, nil
	}}
	_, err := streamImage(ctx, source, "docker save gone", target, "docker load", imageStreamOptions{})
	var side *imageTransferSideError
	if !errors.As(err, &side) || side.side != "source" || side.stderr != "Error: image not found" {
		t.Fatalf("err = %#v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("stream did not finish on its own")
	}
}

func TestStreamImageTargetFailureCancelsSource(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	source := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		chunk := bytes.Repeat([]byte("x"), 32<<10)
		for i := 0; i < 200; i++ {
			if _, err := stdout.Write(chunk); err != nil {
				return sshconn.ExecResult{}, err
			}
		}
		return sshconn.ExecResult{ExitCode: 0}, nil
	}}
	target := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{ExitCode: 1, Stderr: []byte("write /var/lib/docker: no space left on device\n")}, nil
	}}
	_, err := streamImage(ctx, source, "docker save img:1", target, "docker load", imageStreamOptions{})
	var side *imageTransferSideError
	if !errors.As(err, &side) || side.side != "target" || side.stderr != "write /var/lib/docker: no space left on device" {
		t.Fatalf("err = %#v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("stream did not finish on its own")
	}
}

func TestStreamImageCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	source := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		close(started)
		<-ctx.Done()
		return sshconn.ExecResult{}, ctx.Err()
	}}
	target := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		_, err := io.Copy(io.Discard, stdin)
		if err != nil {
			return sshconn.ExecResult{}, err
		}
		return sshconn.ExecResult{}, ctx.Err()
	}}
	done := make(chan error, 1)
	go func() {
		_, err := streamImage(ctx, source, "docker save img:1", target, "docker load", imageStreamOptions{})
		done <- err
	}()
	<-started
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("streamImage did not stop on cancel")
	}
}

func TestStreamImageStallWatchdog(t *testing.T) {
	source := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		<-ctx.Done()
		return sshconn.ExecResult{}, ctx.Err()
	}}
	target := fakePipeConn{run: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
		_, err := io.Copy(io.Discard, stdin)
		return sshconn.ExecResult{}, err
	}}
	started := time.Now()
	_, err := streamImage(context.Background(), source, "docker save img:1", target, "docker load", imageStreamOptions{stall: 120 * time.Millisecond})
	if !errors.Is(err, errImageTransferStalled) {
		t.Fatalf("err = %v, want stalled", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("stall watchdog took too long")
	}
}
