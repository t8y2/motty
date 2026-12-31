package workbench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"motty/internal/sshconn"
)

// localContainerFilesExecutor runs the fixed container-file commands on this
// computer through /bin/sh. It is only used for local sessions on POSIX
// systems; Windows local sessions do not offer container files.
type localContainerFilesExecutor struct{}

type localCappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *localCappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if remaining := b.limit - b.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (localContainerFilesExecutor) Exec(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
	if limit <= 0 {
		limit = 1 << 20
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	configureLocalContainerCommand(cmd)
	output := &localCappedBuffer{limit: limit}
	stdout := &localCappedBuffer{limit: limit}
	stderr := &localCappedBuffer{limit: 64 << 10}
	cmd.Stdout = io.MultiWriter(stdout, output)
	cmd.Stderr = io.MultiWriter(stderr, output)
	err := cmd.Run()
	result := sshconn.ExecResult{
		Output:    append([]byte(nil), output.buf.Bytes()...),
		Stdout:    append([]byte(nil), stdout.buf.Bytes()...),
		Stderr:    append([]byte(nil), stderr.buf.Bytes()...),
		Truncated: stdout.truncated || output.truncated,
	}
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
			result.ExitCode = exitErr.ExitCode()
			return result, nil
		}
		return result, err
	}
	return result, nil
}

func (localContainerFilesExecutor) PipeCommand(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) error {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	configureLocalContainerCommand(cmd)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	stderr := &localCappedBuffer{limit: 64 << 10}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if message := strings.TrimSpace(stderr.buf.String()); message != "" {
			return fmt.Errorf("container command: %w: %s", err, message)
		}
		return err
	}
	return nil
}
