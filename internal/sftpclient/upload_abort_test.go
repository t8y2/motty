package sftpclient

import (
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gate holds the server's end of a protocol worker: once `after` bytes have gone
// through it the server stops reading until the gate is opened. The client's
// writes then block on the pipe, which pins an upload at a known point without
// depending on timing.
type gate struct {
	after   int64
	seen    atomic.Int64
	reached chan struct{}
	opened  chan struct{}
	reach   sync.Once
	open    sync.Once
}

func newGate(after int64) *gate {
	return &gate{after: after, reached: make(chan struct{}), opened: make(chan struct{})}
}

func (g *gate) Open() { g.open.Do(func() { close(g.opened) }) }

type gatedConn struct {
	net.Conn
	gate *gate
}

func (c gatedConn) Read(p []byte) (int, error) {
	if c.gate.seen.Load() >= c.gate.after {
		c.gate.reach.Do(func() { close(c.gate.reached) })
		<-c.gate.opened
	}
	n, err := c.Conn.Read(p)
	c.gate.seen.Add(int64(n))
	return n, err
}

// gatedWorker is newProtocolWorker with the gate between client and server.
func gatedWorker(t *testing.T, after int64) (*Worker, string, *gate) {
	t.Helper()
	g := newGate(after)
	worker, root := newProtocolWorkerOn(t, func(conn net.Conn) net.Conn { return gatedConn{Conn: conn, gate: g} }, nil)
	t.Cleanup(g.Open)
	return worker, root, g
}

func randomFile(t *testing.T, size int) (string, []byte) {
	t.Helper()
	content := make([]byte, size)
	random := rand.New(rand.NewPCG(1, 2))
	for i := range content {
		content[i] = byte(random.Uint32())
	}
	path := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, content
}

func waitSignal(t *testing.T, what string, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func resultWithin(t *testing.T, worker *Worker, limit time.Duration) Result {
	t.Helper()
	select {
	case result := <-worker.Results():
		return result
	case <-time.After(limit):
		t.Fatal("the worker did not finish in time")
		return Result{}
	}
}

func requireExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Stat(path)
	if (err == nil) != want {
		t.Fatalf("%s exists=%v (%v), want %v", path, err == nil, err, want)
	}
}

// holeyRemote fails the write at one offset after later offsets have been
// written, which is what a concurrent upload leaves behind when a request fails
// while others are in flight.
type holeyRemote struct {
	remote
	failAt     atomic.Int64 // -1 when nothing fails
	beyond     atomic.Int32 // writes past failAt that have landed
	needBeyond int32
}

func (r *holeyRemote) OpenTransferFile(path string, flags int) (TransferFile, error) {
	file, err := r.remote.OpenTransferFile(path, flags)
	if err != nil {
		return nil, err
	}
	return &holeyFile{TransferFile: file, remote: r}, nil
}

type holeyFile struct {
	TransferFile
	remote *holeyRemote
}

var errInjected = errors.New("injected write failure")

func (f *holeyFile) WriteAt(p []byte, off int64) (int, error) {
	r := f.remote
	failAt := r.failAt.Load()
	if failAt >= 0 && off == failAt {
		deadline := time.Now().Add(10 * time.Second)
		for r.beyond.Load() < r.needBeyond && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		return 0, errInjected
	}
	n, err := f.TransferFile.(io.WriterAt).WriteAt(p, off)
	if failAt >= 0 && off > failAt && err == nil {
		r.beyond.Add(1)
	}
	return n, err
}

func generationOf(worker *Worker) uint64 {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return worker.generation
}
