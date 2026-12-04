package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type numberedUploadRemote struct {
	remote
	root                string
	sawSymlinkCandidate bool
}

func (r *numberedUploadRemote) Lstat(name string) (os.FileInfo, error) {
	if name == "a (3).txt" {
		// A symlink appears between the probe and the ordinary upload's Lstat.
		if r.sawSymlinkCandidate {
			return fakeInfo{name: name, mode: os.ModeSymlink}, nil
		}
		r.sawSymlinkCandidate = true
		return nil, os.ErrNotExist
	}
	info, err := r.remote.Lstat(name)
	if name == "a (2).txt" && errors.Is(err, os.ErrNotExist) {
		// The next name is taken after the initial probe but before the upload.
		if writeErr := os.WriteFile(filepath.Join(r.root, name), []byte("late arrival"), 0600); writeErr != nil {
			return nil, writeErr
		}
	}
	return info, err
}

func (*numberedUploadRemote) Chmod(string, os.FileMode) error { return os.ErrPermission }

func TestUploadKeepBothUsesTheNextAvailableNumber(t *testing.T) {
	server := &numberedUploadRemote{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote { server.remote = base; return server })
	server.root = root
	source := filepath.Join(t.TempDir(), "a.txt")
	for name, value := range map[string]string{
		source: "upload", filepath.Join(root, "a.txt"): "original", filepath.Join(root, "a (1).txt"): "first copy",
	} {
		if err := os.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, queued := worker.QueueUpload(source, "a.txt", false, ExistingFail)
	if result := queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
		t.Fatalf("initial conflict: %+v", result)
	}
	if !worker.Retry(id, ExistingKeepBoth) {
		t.Fatal("keep both did not queue the upload")
	}
	result := waitResult(t, worker)
	if result.Err != nil || result.TransferID != id || result.Path != "a (4).txt" {
		t.Fatalf("numbered upload: %+v", result)
	}
	snapshot := worker.Transfers(nil)[0]
	if snapshot.Destination != result.Path || snapshot.BytesDone != int64(len("upload")) {
		t.Fatalf("completed transfer: %+v", snapshot)
	}
	for name, want := range map[string]string{"a.txt": "original", "a (1).txt": "first copy", "a (2).txt": "late arrival", "a (4).txt": "upload"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Errorf("%s: got %q, %v; want %q", name, data, err, want)
		}
	}
}

type heldUploadRemote struct {
	remote
	holdPath string
	opened   chan struct{}
	release  chan struct{}
}

func (r *heldUploadRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	if name == r.holdPath {
		close(r.opened)
		<-r.release
	}
	return r.remote.OpenTransferFile(name, flags)
}

func TestUploadKeepBothReservesNumberUntilTheFileAppears(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	opened, release := make(chan struct{}), make(chan struct{})
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return &heldUploadRemote{base, remotePartialPath("a (1).txt", source), opened, release}
	})
	releaseFirst := sync.OnceFunc(func() { close(release) })
	defer releaseFirst()
	// Both spellings can name the same file on the remote filesystem.
	for _, name := range []string{"a.txt", "A.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	worker.SetParallel(2)
	first, queued := worker.QueueUpload(source, "a.txt", false, ExistingKeepBoth)
	if !queued {
		t.Fatal("first upload was not queued")
	}
	select {
	case <-opened:
	case <-time.After(3 * time.Second):
		t.Fatal("first upload did not open its partial file")
	}
	second, queued := worker.QueueUpload(other, "A.txt", false, ExistingKeepBoth)
	result := queueResult(t, second, queued, worker)
	if result.Err != nil || result.Path != "A (2).txt" {
		t.Fatalf("concurrent upload: %+v", result)
	}
	releaseFirst()
	if result := waitResult(t, worker); result.Err != nil || result.TransferID != first || result.Path != "a (1).txt" {
		t.Fatalf("first upload: %+v", result)
	}
	for name, want := range map[string]string{"a.txt": "original", "a (1).txt": "first", "A (2).txt": "second"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Errorf("%s: got %q, %v; want %q", name, data, err, want)
		}
	}
}

func TestContinueUploadKeepBothWhenTheNumberWasTakenWhileDisconnected(t *testing.T) {
	worker, root := newProtocolWorker(t)
	source := filepath.Join(t.TempDir(), ".env")
	for name, value := range map[string]string{source: "upload", filepath.Join(root, ".env"): "original", filepath.Join(root, ".env (1)"): "taken while disconnected"} {
		if err := os.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, queued := worker.ContinueUpload(TransferSnapshot{Operation: OperationUpload, Source: source, Destination: ".env (1)", keepBothBase: ".env"})
	if result := queueResult(t, id, queued, worker); result.Err != nil || result.Path != ".env (2)" {
		t.Fatalf("continued upload: %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(root, ".env (1)")); err != nil || string(data) != "taken while disconnected" {
		t.Fatalf("the occupied numbered file: %q, %v", data, err)
	}
}
