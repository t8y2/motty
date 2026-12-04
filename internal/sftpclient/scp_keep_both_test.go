package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"motty/internal/scpclient"
)

// Run the commands that normally go over SSH in a temporary directory. Both
// stat and the SCP handshake, filename and payload go through the real tools.
func TestSCPKeepBothUploadsToTheNextNumberedFile(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires a POSIX shell for the remote commands")
	}
	if _, err := exec.LookPath("scp"); err != nil {
		t.Skip("requires an SCP receiver")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	original, occupied, numbered := "inbox/report.txt", "inbox/report (1).txt", "inbox/report (2).txt"
	for name, contents := range map[string]string{original: "original", occupied: "first copy"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const payload = "new contents"
	source := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(source, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	var worker *Worker
	var inProgress TransferSnapshot
	remote := NewSCP(func(command string) (scpclient.Channel, error) {
		if strings.HasPrefix(command, "scp -t ") {
			if history := worker.Transfers(nil); len(history) == 1 {
				inProgress = history[0]
			}
		}
		return startLocalSCPCommand(t, sh, root, command)
	})
	worker = NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	id, queued := worker.QueueUpload(source, original, false, ExistingFail)
	if !queued {
		t.Fatal("upload was not queued")
	}
	if got := waitTransferResult(t, worker); got.TransferID != id || !errors.Is(got.Err, ErrDestinationExists) {
		t.Fatalf("initial SCP conflict = %+v", got)
	}
	if !worker.Retry(id, ExistingKeepBoth) {
		t.Fatal("Keep Both retry was not queued")
	}
	got := waitTransferResult(t, worker)
	if inProgress.ID != id || inProgress.State != TransferRunning || inProgress.Destination != numbered {
		t.Errorf("SCP transfer while sending = %+v", inProgress)
	}
	if got.TransferID != id || got.Err != nil || got.Path != numbered || got.Files != 1 || got.Bytes != int64(len(payload)) {
		t.Errorf("SCP result: path=%q files=%d bytes=%d err=%v", got.Path, got.Files, got.Bytes, got.Err)
	}
	history := worker.Transfers(nil)
	if len(history) != 1 || history[0].ID != id || history[0].State != TransferCompleted ||
		history[0].Destination != numbered || history[0].FilesDone != 1 || history[0].BytesDone != int64(len(payload)) {
		t.Errorf("completed SCP transfer = %+v", history)
	}
	for name, want := range map[string]string{original: "original", occupied: "first copy", numbered: payload} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", name, data, err, want)
		}
	}
}

func startLocalSCPCommand(t *testing.T, sh, root, command string) (scpclient.Channel, error) {
	cmd := exec.CommandContext(t.Context(), sh, "-c", command)
	cmd.Dir = root
	ch := &localSCPCommand{cmd: cmd}
	cmd.Stderr = &ch.stderr
	var err error
	if ch.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if ch.stdout, err = cmd.StdoutPipe(); err != nil {
		_ = ch.stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = ch.stdout.Close()
		_ = ch.stdin.Close()
		return nil, err
	}
	return ch, nil
}

// localSCPCommand exposes the same stdio and exit status as a command channel.
type localSCPCommand struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr bytes.Buffer
	wait   sync.Once
	err    error
}

func (c *localSCPCommand) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *localSCPCommand) Write(p []byte) (int, error) { return c.stdin.Write(p) }
func (c *localSCPCommand) CloseWrite() error           { return c.stdin.Close() }
func (c *localSCPCommand) Stderr() string              { return c.stderr.String() }
func (c *localSCPCommand) Wait() error {
	c.wait.Do(func() { c.err = c.cmd.Wait() })
	return c.err
}
func (c *localSCPCommand) Close() error {
	_ = c.stdin.Close()
	_ = c.stdout.Close()
	_ = c.cmd.Process.Kill()
	_ = c.Wait()
	return nil
}
