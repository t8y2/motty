//go:build !windows && !js

package workbench

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLocalContainerFilesExecutorExec(t *testing.T) {
	executor := localContainerFilesExecutor{}
	result, err := executor.Exec(context.Background(), "printf out; printf err >&2; exit 3", 64)
	if err != nil {
		t.Fatalf("Exec returned error: %v", err)
	}
	if string(result.Stdout) != "out" || string(result.Stderr) != "err" || result.ExitCode != 3 {
		t.Fatalf("Exec result = stdout %q stderr %q code %d", result.Stdout, result.Stderr, result.ExitCode)
	}
	if !strings.Contains(string(result.Output), "out") || !strings.Contains(string(result.Output), "err") {
		t.Fatalf("Exec Output = %q, want stdout and stderr", result.Output)
	}
	truncated, err := executor.Exec(context.Background(), "printf 1234567890", 4)
	if err != nil {
		t.Fatalf("Exec truncated: %v", err)
	}
	if !truncated.Truncated || string(truncated.Stdout) != "1234" {
		t.Fatalf("truncated result = %+v", truncated)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := executor.Exec(ctx, "sleep 5", 64); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Exec timeout err = %v, want context.DeadlineExceeded", err)
	}
}

func TestLocalContainerFilesExecutorPipeCommand(t *testing.T) {
	executor := localContainerFilesExecutor{}
	var out bytes.Buffer
	if err := executor.PipeCommand(context.Background(), "cat", strings.NewReader("payload"), &out); err != nil {
		t.Fatalf("PipeCommand: %v", err)
	}
	if out.String() != "payload" {
		t.Fatalf("piped output = %q", out.String())
	}
	reader, writer := io.Pipe()
	go func() {
		_ = writer.Close()
	}()
	if err := executor.PipeCommand(context.Background(), "cat", reader, io.Discard); err != nil {
		t.Fatalf("PipeCommand empty: %v", err)
	}
}
