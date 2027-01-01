package sftpclient

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/device"
)

type nopDeviceWriteCloser struct{}

func (nopDeviceWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopDeviceWriteCloser) Close() error                { return nil }

type recordingDeviceRunner struct {
	mu         sync.Mutex
	existing   map[string]bool
	modes      []device.WriteMode
	legacyMode []bool
	readCtx    context.Context
}

func (runner *recordingDeviceRunner) Run(command string) ([]byte, error) {
	if !strings.Contains(command, "ls -ld") {
		return nil, errors.New("unexpected command")
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for path := range runner.existing {
		if strings.Contains(command, path) {
			name := path[strings.LastIndex(path, "/")+1:]
			return []byte("-rw-r--r-- 1 root root 5 2026-12-06 11:00 " + name + "\n"), nil
		}
	}
	return nil, errors.New("ls: cannot access: No such file or directory")
}

func (runner *recordingDeviceRunner) OpenRead(string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("data")), nil
}

func (runner *recordingDeviceRunner) OpenReadContext(ctx context.Context, _ string) (io.ReadCloser, error) {
	runner.mu.Lock()
	runner.readCtx = ctx
	runner.mu.Unlock()
	return io.NopCloser(strings.NewReader("data")), nil
}

func (runner *recordingDeviceRunner) OpenWrite(_ string, appendMode bool) (io.WriteCloser, error) {
	runner.mu.Lock()
	runner.legacyMode = append(runner.legacyMode, appendMode)
	runner.mu.Unlock()
	return nopDeviceWriteCloser{}, nil
}

func (runner *recordingDeviceRunner) OpenWriteMode(_ context.Context, _ string, mode device.WriteMode) (io.WriteCloser, error) {
	runner.mu.Lock()
	runner.modes = append(runner.modes, mode)
	runner.mu.Unlock()
	return nopDeviceWriteCloser{}, nil
}

func (runner *recordingDeviceRunner) lastMode() (device.WriteMode, bool) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.modes) == 0 {
		return 0, false
	}
	return runner.modes[len(runner.modes)-1], true
}

func TestDeviceRemoteDistinguishesWriteModesAndPassesContext(t *testing.T) {
	runner := &recordingDeviceRunner{existing: map[string]bool{"/data/existing": true}}
	remote := OpenDevice(runner).(*deviceRemote)
	ctx := context.Background()

	openExclusive := func(path string) (TransferFile, error) {
		return remote.OpenTransferFileContext(ctx, path, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	}
	file, err := openExclusive("/data/new")
	if err != nil {
		t.Fatalf("exclusive create of a new file: %v", err)
	}
	_ = file.Close()
	if mode, ok := runner.lastMode(); !ok || mode != device.WriteExclusive {
		t.Fatalf("exclusive create mode = %v, %v", mode, ok)
	}
	if _, err := openExclusive("/data/existing"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create of an existing file = %v, want os.ErrExist", err)
	}
	if mode, _ := runner.lastMode(); mode != device.WriteExclusive {
		t.Fatalf("existing exclusive create opened a writer: %v", mode)
	}

	file, err = remote.OpenTransferFileContext(ctx, "/data/missing", os.O_WRONLY|os.O_CREATE)
	if err != nil {
		t.Fatalf("append open of a missing file: %v", err)
	}
	_ = file.Close()
	if mode, _ := runner.lastMode(); mode != device.WriteAppend {
		t.Fatalf("append open mode = %v, want append", mode)
	}

	file, err = remote.OpenTransferFileContext(ctx, "/data/existing", os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatalf("truncate open: %v", err)
	}
	_ = file.Close()
	if mode, _ := runner.lastMode(); mode != device.WriteTruncate {
		t.Fatalf("truncate open mode = %v, want truncate", mode)
	}

	type ctxKey struct{}
	readCtx := context.WithValue(context.Background(), ctxKey{}, "transfer")
	reader, err := remote.OpenContext(readCtx, "/data/file")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(reader)
	_ = reader.Close()
	runner.mu.Lock()
	gotCtx := runner.readCtx
	runner.mu.Unlock()
	if gotCtx == nil || gotCtx.Value(ctxKey{}) != "transfer" {
		t.Fatalf("OpenReadContext did not receive the transfer context: %v", gotCtx)
	}
}

func TestDeviceRemoteExclusiveCreatesSucceedForSaveAndWriteFilePaths(t *testing.T) {
	runner := &recordingDeviceRunner{existing: map[string]bool{"/data/existing": true}}
	remote := OpenDevice(runner).(*deviceRemote)

	file, target, err := openEditTemporary(remote, "/data/doc.txt")
	if err != nil {
		t.Fatalf("openEditTemporary: %v", err)
	}
	if !strings.HasPrefix(target, "/data/.motty.edit-") {
		t.Fatalf("temporary path = %q", target)
	}
	if _, err := file.Write([]byte("text")); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if mode, ok := runner.lastMode(); !ok || mode != device.WriteExclusive {
		t.Fatalf("editor temporary open mode = %v, %v", mode, ok)
	}
	runner.mu.Lock()
	readCtx := runner.readCtx
	runner.mu.Unlock()
	if readCtx != nil {
		t.Fatal("exclusive create tried to receive the missing destination")
	}

	if err := WriteFile(remote, "/data/new.txt", []byte("new"), false); err != nil {
		t.Fatalf("WriteFile creating a new file: %v", err)
	}
	if err := WriteFile(remote, "/data/existing", []byte("new"), false); !errors.Is(err, ErrExists) {
		t.Fatalf("WriteFile over an existing file = %v, want ErrExists", err)
	}
}

// A transport that only has the old OpenWrite signature still gets exclusive
// create instead of append: the device backend refuses an existing path and
// opens a new one with the truncating form.
type legacyDeviceRunner struct {
	mu          sync.Mutex
	existing    map[string]bool
	appendCalls []bool
}

func (runner *legacyDeviceRunner) Run(command string) ([]byte, error) {
	if !strings.Contains(command, "ls -ld") {
		return nil, errors.New("unexpected command")
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for path := range runner.existing {
		if strings.Contains(command, path) {
			name := path[strings.LastIndex(path, "/")+1:]
			return []byte("-rw-r--r-- 1 root root 5 2026-12-06 11:00 " + name + "\n"), nil
		}
	}
	return nil, errors.New("ls: cannot access: No such file or directory")
}

func (runner *legacyDeviceRunner) OpenRead(string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("data")), nil
}

func (runner *legacyDeviceRunner) OpenWrite(_ string, appendMode bool) (io.WriteCloser, error) {
	runner.mu.Lock()
	runner.appendCalls = append(runner.appendCalls, appendMode)
	runner.mu.Unlock()
	return nopDeviceWriteCloser{}, nil
}

func TestDeviceRemoteLegacyRunnerExclusiveCreateDoesNotAppend(t *testing.T) {
	runner := &legacyDeviceRunner{existing: map[string]bool{"/data/existing": true}}
	remote := OpenDevice(runner).(*deviceRemote)
	if _, err := remote.OpenTransferFile("/data/new", os.O_WRONLY|os.O_CREATE|os.O_EXCL); err != nil {
		t.Fatalf("exclusive create of a new file: %v", err)
	}
	if len(runner.appendCalls) != 1 || runner.appendCalls[0] {
		t.Fatalf("legacy OpenWrite append modes = %v, want [false]", runner.appendCalls)
	}
	if _, err := remote.OpenTransferFile("/data/existing", os.O_WRONLY|os.O_CREATE|os.O_EXCL); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create of an existing file = %v, want os.ErrExist", err)
	}
	if len(runner.appendCalls) != 1 {
		t.Fatalf("existing exclusive create called OpenWrite: %v", runner.appendCalls)
	}
	if _, err := remote.OpenTransferFile("/data/missing", os.O_WRONLY|os.O_CREATE); err != nil {
		t.Fatalf("append open of a missing file: %v", err)
	}
	if len(runner.appendCalls) != 2 || !runner.appendCalls[1] {
		t.Fatalf("legacy append open modes = %v, want [false true]", runner.appendCalls)
	}
}

type blockingDeviceRunner struct {
	started  chan struct{}
	canceled chan struct{}
	once     sync.Once
	cancel   sync.Once
}

func (runner *blockingDeviceRunner) Run(command string) ([]byte, error) {
	if strings.Contains(command, "ls -ld") {
		return []byte("-rw-r--r-- 1 root root 5 2026-12-06 11:00 file\n"), nil
	}
	return nil, errors.New("unexpected command")
}

func (runner *blockingDeviceRunner) OpenRead(string) (io.ReadCloser, error) {
	return nil, errors.New("not used")
}

func (runner *blockingDeviceRunner) OpenReadContext(ctx context.Context, _ string) (io.ReadCloser, error) {
	runner.once.Do(func() { close(runner.started) })
	<-ctx.Done()
	runner.cancel.Do(func() { close(runner.canceled) })
	return nil, ctx.Err()
}

func (runner *blockingDeviceRunner) OpenWrite(string, bool) (io.WriteCloser, error) {
	return nil, ErrUnsupported
}

func TestWorkerCancelEndsBlockedDeviceDownload(t *testing.T) {
	runner := &blockingDeviceRunner{started: make(chan struct{}), canceled: make(chan struct{})}
	worker := NewWorker(func() (Remote, error) { return OpenDevice(runner), nil }, nil)
	defer worker.Close()
	local := filepath.Join(t.TempDir(), "file")
	if !worker.Download("/remote/file", local) {
		t.Fatal("download was not queued")
	}
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("device download did not start")
	}
	snapshots := worker.Transfers(nil)
	if len(snapshots) != 1 {
		t.Fatalf("transfers = %#v, want one", snapshots)
	}
	if !worker.CancelTransfer(snapshots[0].ID) {
		t.Fatal("CancelTransfer returned false")
	}
	select {
	case <-runner.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled transfer left the device receive running")
	}
	result := waitResult(t, worker)
	if !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("download result error = %v, want ErrCanceled", result.Err)
	}
}
