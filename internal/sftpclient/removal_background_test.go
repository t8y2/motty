package sftpclient

import (
	"errors"
	"os"
	"testing"
	"time"
)

// gatedTreeRemote holds every removal until the gate closes, and says when
// the first one arrived, so a test can act while a removal is on the server.
type gatedTreeRemote struct {
	*treeRemote
	gate    chan struct{}
	started chan struct{}
}

func (remote *gatedTreeRemote) hold() {
	select {
	case remote.started <- struct{}{}:
	default:
	}
	<-remote.gate
}

func (remote *gatedTreeRemote) Remove(name string) error {
	remote.hold()
	return remote.treeRemote.Remove(name)
}

func (remote *gatedTreeRemote) RemoveDirectory(name string) error {
	remote.hold()
	return remote.treeRemote.RemoveDirectory(name)
}

func newGatedTreeRemote() *gatedTreeRemote {
	tree := newTreeRemote(map[string][]os.FileInfo{
		"/data":     {fakeInfo{name: "big", mode: os.ModeDir | 0o755}},
		"/data/big": {fakeInfo{name: "a.txt", size: 1}, fakeInfo{name: "b.txt", size: 1}},
		"/other":    {fakeInfo{name: "c.txt", size: 1}},
	}, nil)
	return &gatedTreeRemote{treeRemote: tree, gate: make(chan struct{}), started: make(chan struct{}, 1)}
}

func waitStarted(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the removal never reached the server")
	}
}

// A large folder takes minutes to remove over SFTP. A listing asked for in
// the meantime must be answered without waiting for the removal (#2293).
func TestWorkerServesAListingWhileARemovalRuns(t *testing.T) {
	remote := newGatedTreeRemote()
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	defer close(remote.gate)

	if !worker.RemoveDirectory("/data/big") {
		t.Fatal("the removal was not queued")
	}
	waitStarted(t, remote.started)
	if !worker.List("/other") {
		t.Fatal("the listing was not queued")
	}
	result := waitResult(t, worker)
	if result.Operation != OperationList || result.Err != nil || len(result.Entries) != 1 {
		t.Fatalf("first result while the removal is held = %+v, want the listing", result)
	}
}

// Canceling a removal stops only the removal: the subsystem stays open for the
// listings and transfers that share it, and what was not removed stays.
func TestWorkerCancelRemovalsStopsOnlyTheRemoval(t *testing.T) {
	remote := newGatedTreeRemote()
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveDirectory("/data/big") {
		t.Fatal("the removal was not queued")
	}
	waitStarted(t, remote.started)
	worker.CancelRemovals()
	close(remote.gate)
	result := waitResult(t, worker)
	if result.Operation != OperationRemoveDirectory || !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("canceled removal result = %+v", result)
	}
	select {
	case <-remote.closed:
		t.Fatal("canceling a removal closed the subsystem")
	default:
	}
	remote.mu.Lock()
	_, folderLeft := remote.dirs["/data/big"]
	remote.mu.Unlock()
	if !folderLeft {
		t.Fatal("the canceled removal still removed the folder")
	}

	// The next removal is asked for under the new epoch and runs to the end.
	if !worker.RemoveDirectory("/data/big") {
		t.Fatal("the second removal was not queued")
	}
	result = waitResult(t, worker)
	if result.Err != nil {
		t.Fatalf("removal after a cancel = %+v", result)
	}
	if progress := worker.RemovalProgress(); progress != result.Removed || progress == 0 {
		t.Fatalf("removal progress = %d, result removed %d", progress, result.Removed)
	}
}

// A removal canceled before it started removes nothing.
func TestWorkerCancelRemovalsBeforeTheStart(t *testing.T) {
	remote := newGatedTreeRemote()
	close(remote.gate)
	// The subsystem opens only when the test says so, so the removal cannot
	// start before the cancel.
	opening := make(chan struct{})
	worker := NewWorker(func() (Remote, error) { <-opening; return remote, nil }, nil)
	defer worker.Close()

	if !worker.RemoveFile("/other/c.txt") {
		t.Fatal("the removal was not queued")
	}
	worker.CancelRemovals()
	close(opening)
	result := waitResult(t, worker)
	if !errors.Is(result.Err, ErrCanceled) || result.Removed != 0 {
		t.Fatalf("removal canceled before it started = %+v", result)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if len(remote.removed) != 0 {
		t.Fatalf("a removal canceled before it started removed %q", remote.removed)
	}
}
