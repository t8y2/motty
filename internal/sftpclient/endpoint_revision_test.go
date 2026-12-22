package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
	"testing"
	"time"
)

type endpointVerifierStub struct {
	id string
}

func (e endpointVerifierStub) NeedsReverify(bool) bool  { return false }
func (e endpointVerifierStub) EndpointIdentity() string { return e.id }

type memTransferFile struct {
	mu     sync.Mutex
	owner  *memTransferRemote
	path   string
	buf    []byte
	offset int64
}

func (f *memTransferFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.offset >= int64(len(f.buf)) {
		return 0, io.EOF
	}
	n := copy(p, f.buf[f.offset:])
	f.offset += int64(n)
	return n, nil
}
func (f *memTransferFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	end := int(f.offset) + len(p)
	if end > len(f.buf) {
		grown := make([]byte, end)
		copy(grown, f.buf)
		f.buf = grown
	}
	n := copy(f.buf[f.offset:], p)
	f.offset += int64(n)
	return n, nil
}
func (f *memTransferFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch whence {
	case io.SeekStart:
		f.offset = offset
	case io.SeekCurrent:
		f.offset += offset
	case io.SeekEnd:
		f.offset = int64(len(f.buf)) + offset
	}
	return f.offset, nil
}
func (f *memTransferFile) Sync() error { return nil }
func (f *memTransferFile) Truncate(size int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if size < int64(len(f.buf)) {
		f.buf = f.buf[:size]
	}
	return nil
}
func (f *memTransferFile) Stat() (os.FileInfo, error) {
	return memInfo{name: f.path, size: int64(len(f.buf))}, nil
}
func (f *memTransferFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owner.mu.Lock()
	f.owner.files[f.path] = append([]byte(nil), f.buf...)
	f.owner.mu.Unlock()
	return nil
}

type memInfo struct {
	name string
	size int64
}

func (m memInfo) Name() string       { return m.name }
func (m memInfo) Size() int64        { return m.size }
func (m memInfo) Mode() fs.FileMode  { return 0o644 }
func (m memInfo) ModTime() time.Time { return time.Unix(1700000000, 0) }
func (m memInfo) IsDir() bool        { return false }
func (m memInfo) Sys() any           { return nil }

type memTransferRemote struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (r *memTransferRemote) Getwd() (string, error)                { return "/", nil }
func (r *memTransferRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (r *memTransferRemote) Open(path string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, ok := r.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}
func (r *memTransferRemote) Close() error { return nil }
func (r *memTransferRemote) Lstat(path string) (os.FileInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, ok := r.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return memInfo{name: path, size: int64(len(data))}, nil
}
func (r *memTransferRemote) OpenTransferFile(path string, flags int) (TransferFile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var initial []byte
	if flags&os.O_TRUNC == 0 {
		initial = append([]byte(nil), r.files[path]...)
	}
	return &memTransferFile{owner: r, path: path, buf: initial}, nil
}
func (r *memTransferRemote) Mkdir(string) error { return nil }
func (r *memTransferRemote) Rename(oldPath, newPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[newPath] = append([]byte(nil), r.files[oldPath]...)
	delete(r.files, oldPath)
	return nil
}
func (r *memTransferRemote) PosixRename(oldPath, newPath string) error {
	return r.Rename(oldPath, newPath)
}
func (r *memTransferRemote) Remove(path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, path)
	return nil
}
func (r *memTransferRemote) Chmod(string, os.FileMode) error { return nil }

func TestSaveTextRejectsEndpointMismatchEvenWithSameContent(t *testing.T) {
	bastion := &memTransferRemote{files: map[string][]byte{"/notes.txt": []byte("same\n")}}
	asset := &memTransferRemote{files: map[string][]byte{"/notes.txt": []byte("same\n")}}

	var current Remote = WithEndpoint(bastion, endpointVerifierStub{id: "host-bastion"})
	worker := NewWorker(func() (Remote, error) { return current, nil }, func() {})
	defer worker.Close()

	if !worker.OpenText("/notes.txt") {
		t.Fatal("OpenText failed")
	}
	opened := waitWorkerResult(t, worker, OperationOpenText)
	if opened.Err != nil {
		t.Fatalf("open failed: %v", opened.Err)
	}
	if opened.Document.Revision.EndpointID != "host-bastion" {
		t.Fatalf("got Revision.EndpointID=%q, want host-bastion", opened.Document.Revision.EndpointID)
	}

	// Simulate silent endpoint switch to asset with identical file content.
	current = WithEndpoint(asset, endpointVerifierStub{id: "host-asset"})
	worker.DropIdleClient()

	if !worker.SaveText("/notes.txt", "overwrite\n", opened.Document.Revision, false) {
		t.Fatal("SaveText enqueue failed")
	}
	saved := waitWorkerResult(t, worker, OperationSaveText)
	if !errors.Is(saved.Err, ErrEndpointChanged) {
		t.Fatalf("expected ErrEndpointChanged, got %v", saved.Err)
	}
	if got := string(asset.files["/notes.txt"]); got != "same\n" {
		t.Fatalf("asset file was overwritten: got %q", got)
	}
}

func TestSaveTextAllowsBothEmptyEndpointIdentity(t *testing.T) {
	host := &memTransferRemote{files: map[string][]byte{"/notes.txt": []byte("before\n")}}
	worker := NewWorker(func() (Remote, error) { return host, nil }, func() {})
	defer worker.Close()

	if !worker.OpenText("/notes.txt") {
		t.Fatal("OpenText failed")
	}
	opened := waitWorkerResult(t, worker, OperationOpenText)
	if opened.Err != nil {
		t.Fatalf("open failed: %v", opened.Err)
	}
	if !worker.SaveText("/notes.txt", "after\n", opened.Document.Revision, false) {
		t.Fatal("SaveText enqueue failed")
	}
	saved := waitWorkerResult(t, worker, OperationSaveText)
	if saved.Err != nil {
		t.Fatalf("expected save to succeed with unknown identity on both sides, got %v", saved.Err)
	}
	if got := string(host.files["/notes.txt"]); got != "after\n" {
		t.Fatalf("unexpected file contents: %q", got)
	}
}

func TestSaveTextRejectsReplacedEmptyEndpointWithSameContent(t *testing.T) {
	remoteA := &memTransferRemote{files: map[string][]byte{"/notes.txt": []byte("same\n")}}
	remoteB := &memTransferRemote{files: map[string][]byte{"/notes.txt": []byte("same\n")}}

	var current Remote = remoteA
	worker := NewWorker(func() (Remote, error) { return current, nil }, func() {})
	defer worker.Close()

	if !worker.OpenText("/notes.txt") {
		t.Fatal("OpenText failed")
	}
	opened := waitWorkerResult(t, worker, OperationOpenText)
	if opened.Err != nil {
		t.Fatalf("open failed: %v", opened.Err)
	}
	if opened.Document.Revision.EndpointID != "" {
		t.Fatalf("expected empty EndpointID, got %q", opened.Document.Revision.EndpointID)
	}
	if opened.Document.Revision.Epoch == 0 {
		t.Fatal("expected non-zero Epoch on opened revision")
	}

	// Simulate an unverified worker replacement from A to B (both empty IDs,
	// identical initial file bytes).
	current = remoteB
	worker.DropIdleClient()

	if !worker.SaveText("/notes.txt", "overwrite\n", opened.Document.Revision, false) {
		t.Fatal("SaveText enqueue failed")
	}
	saved := waitWorkerResult(t, worker, OperationSaveText)
	if !errors.Is(saved.Err, ErrEndpointChanged) {
		t.Fatalf("expected ErrEndpointChanged, got %v", saved.Err)
	}
	if got := string(remoteB.files["/notes.txt"]); got != "same\n" {
		t.Fatalf("remote B file was overwritten: got %q", got)
	}
	if got := string(remoteA.files["/notes.txt"]); got != "same\n" {
		t.Fatalf("remote A file unexpectedly changed: got %q", got)
	}
}

func TestWithEndpointOnSudoRemotePreservesCapabilities(t *testing.T) {
	sr := sudoRemote{remote: remote{liveness: &remoteLiveness{}}}
	wrapped := WithEndpoint(sr, endpointVerifierStub{id: "host-sudo"})
	if _, ok := wrapped.(transferRemote); !ok {
		t.Fatal("WithEndpoint dropped transferRemote from sudoRemote")
	}
	if _, ok := wrapped.(Sharer); !ok {
		t.Fatal("WithEndpoint dropped Sharer from sudoRemote")
	}
	if got := endpointIdentity(wrapped); got != "host-sudo" {
		t.Fatalf("got endpointIdentity=%q, want host-sudo", got)
	}
}

func waitWorkerResult(t *testing.T, w *Worker, op Operation) Result {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case res := <-w.Results():
			if res.Operation == op {
				return res
			}
		case <-deadline:
			t.Fatalf("timed out waiting for operation %v", op)
		}
	}
}
