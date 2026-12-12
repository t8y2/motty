package sftpclient

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// The subsystem reads INIT, returns VERSION and then stops replying, even to
// EOF. The SSH transport still processes a full channel close independently.
func silentFileService(t *testing.T) (*ssh.Client, <-chan struct{}) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	client, _ := sshFileServer(t, false, func(ch ssh.Channel, req *ssh.Request) bool {
		if err := req.Reply(true, nil); err != nil {
			return true
		}
		var init [9]byte
		if _, err := io.ReadFull(ch, init[:]); err != nil || init[4] != 1 {
			return true
		}
		init[4] = 2
		if _, err := ch.Write(init[:]); err != nil {
			return true
		}
		var size uint32
		if err := binary.Read(ch, binary.BigEndian, &size); err != nil {
			return true
		}
		if _, err := io.CopyN(io.Discard, ch, int64(size)); err != nil {
			return true
		}
		close(entered)
		<-release
		return true
	})
	return client, entered
}

func TestCancelListingWhileQueued(t *testing.T) {
	started := make(chan struct{})
	resume := make(chan struct{})
	worker := NewWorker(func() (Remote, error) {
		close(started)
		<-resume
		return &fakeRemote{closed: make(chan struct{})}, nil
	}, nil)
	defer worker.Close()
	worker.ListWithID("/", 1)
	waitSignal(t, "first listing", started)
	worker.ListWithID("/skip", 2)
	worker.CancelListing(2)
	worker.ListWithID("/keep", 3)
	close(resume)
	for id := uint64(1); id <= 3; id++ {
		r := waitResult(t, worker)
		if r.ListID != id || (id == 2 && !errors.Is(r.Err, ErrCanceled)) || (id != 2 && r.Err != nil) {
			t.Fatalf("listing %d = %+v", id, r)
		}
	}
}

func TestCancelListingWhileOpening(t *testing.T) {
	entered, closed := make(chan struct{}), make(chan struct{})
	client, _ := sshFileServer(t, false, func(ch ssh.Channel, req *ssh.Request) bool {
		close(entered)
		_, _ = io.Copy(io.Discard, ch)
		close(closed)
		return true
	})
	worker := NewWorkerContext(func(ctx context.Context) (Remote, error) {
		return OpenContext(ctx, client)
	}, nil)
	defer worker.Close()
	worker.ListWithID("", 1)
	waitSignal(t, "subsystem request", entered)
	worker.CancelListing(1)
	if r := waitResult(t, worker); !errors.Is(r.Err, ErrCanceled) {
		t.Fatalf("cancel = %v", r.Err)
	}
	waitSignal(t, "stale subsystem to close", closed)
	worker.ListWithID("", 2)
	if r := waitResult(t, worker); r.Err != nil || len(r.Entries) != 1 {
		t.Fatalf("refresh = %+v", r)
	}
}

func TestCancelListingPreservesConcurrentDownload(t *testing.T) {
	// Hold requests right after INIT. The listing and download both use
	// this channel when the cancellation arrives.
	g := newGate(9)
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn {
		return gatedConn{Conn: conn, gate: g}
	}, func(r remote) Remote {
		r.liveness = &remoteLiveness{activity: make(chan struct{}, 1)}
		return r
	})
	defer g.Open()
	if err := os.WriteFile(filepath.Join(root, "item"), []byte("present"), 0600); err != nil {
		t.Fatal(err)
	}
	worker.ListWithID("", 7)
	waitSignal(t, "listing", g.reached)
	waitFor(t, "file channel", func() bool {
		worker.mu.Lock()
		defer worker.mu.Unlock()
		return worker.client != nil
	})
	dst := filepath.Join(t.TempDir(), "item")
	if _, ok := worker.QueueDownload("item", dst, false, ExistingFail); !ok {
		t.Fatal("download rejected")
	}
	waitFor(t, "shared channel", func() bool {
		worker.mu.Lock()
		defer worker.mu.Unlock()
		return worker.otherUsers != 0
	})
	worker.CancelListing(7)
	waitFor(t, "waiting for download", func() bool {
		worker.mu.Lock()
		defer worker.mu.Unlock()
		return worker.unshared != nil
	})
	g.Open()
	for range 2 {
		r := resultWithin(t, worker, 5*time.Second)
		if r.Operation == OperationList && !errors.Is(r.Err, ErrCanceled) || r.Operation == OperationDownload && r.Err != nil {
			t.Fatalf("operation %d: %v", r.Operation, r.Err)
		}
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "present" {
		t.Fatalf("download = %q, %v", data, err)
	}
}

func TestCloseStopsSilentListWithoutEndingSSH(t *testing.T) {
	sshClient, entered := silentFileService(t)
	worker := NewWorker(func() (Remote, error) { return Open(sshClient) }, nil)
	defer worker.Close()
	if !worker.List("") {
		t.Fatal("listing rejected")
	}
	waitSignal(t, "REALPATH", entered)
	worker.Close()
	select {
	case <-worker.Done():
	case <-time.After(time.Second):
		t.Fatal("worker still waiting for the silent reply after Close")
	}
	next, err := Open(sshClient)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if _, err := next.Getwd(); err != nil {
		t.Fatal(err)
	}
}

func TestListStopsSilentRequestBeforeRefresh(t *testing.T) {
	for _, byUser := range []bool{false, true} {
		t.Run(map[bool]string{false: "timeout", true: "cancel"}[byUser], func(t *testing.T) {
			client, entered := silentFileService(t)
			worker := NewWorker(func() (Remote, error) { return Open(client) }, nil)
			defer worker.Close()
			want := error(context.DeadlineExceeded)
			if byUser {
				want = ErrCanceled
			} else {
				worker.listTimeout = 150 * time.Millisecond
			}
			if !worker.ListWithID("", 7) {
				t.Fatal("listing rejected")
			}
			waitSignal(t, "REALPATH", entered)
			if byUser {
				worker.CancelListing(7)
			}
			select {
			case r := <-worker.Results():
				if r.ListID != 7 || !errors.Is(r.Err, want) {
					t.Fatalf("first list = %+v, want %v", r, want)
				}
			case <-time.After(time.Second):
				t.Fatal("request is still waiting on the server")
			}
			if !worker.ListWithID("", 8) {
				t.Fatal("refresh rejected")
			}
			r := waitResult(t, worker)
			if r.ListID != 8 || r.Err != nil || len(r.Entries) != 1 {
				t.Fatalf("refresh = %+v", r)
			}
		})
	}
}
