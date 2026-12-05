//go:build !windows

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestModelProtocolReapsItsProcessGroup(t *testing.T) {
	path, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell unavailable")
	}
	for _, completed := range []bool{false, true} {
		t.Run(strconv.FormatBool(completed), func(t *testing.T) {
			dir := t.TempDir()
			marker := filepath.Join(dir, "pid")
			script := `sleep 30 & child=$!; echo "$child" > "$1"; `
			if completed {
				script += `echo '{"ok":true}'; `
			}
			script += `wait`
			ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
			defer cancel()
			err := queryModelProtocol(ctx, command{program: path, args: []string{"-c", script, "models", marker}, dir: dir}, map[string]string{"type": "metadata"}, func([]byte, func(any) error) (bool, error) { return true, nil })
			if completed && err != nil || !completed && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for syscall.Kill(pid, 0) == nil {
				if time.Now().After(deadline) {
					t.Fatal("discovery left a descendant running", pid)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
