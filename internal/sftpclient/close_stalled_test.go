package sftpclient

import (
	"io"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// stallingLink carries a real SFTP session between a client and a server, and
// can go silent: from then on nothing crosses in either direction and neither
// side is told, as on a link whose packets stop arriving. Ending it closes the
// client's side, as the SSH connection under a channel ending does.
type stallingLink struct {
	mu      sync.Mutex
	silent  bool
	toUser  *io.PipeWriter
	fromApp *io.PipeReader
}

func (link *stallingLink) quiet() bool {
	link.mu.Lock()
	defer link.mu.Unlock()
	return link.silent
}

func (link *stallingLink) stall() {
	link.mu.Lock()
	link.silent = true
	link.mu.Unlock()
}

// end is the connection giving up: the client's reads and writes fail.
func (link *stallingLink) end() {
	_ = link.toUser.Close()
	_ = link.fromApp.Close()
}

// relay copies from src to dst until the link goes silent, then swallows.
func (link *stallingLink) relay(dst io.WriteCloser, src io.Reader) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := src.Read(buffer)
		if n > 0 && !link.quiet() {
			if _, werr := dst.Write(buffer[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if !link.quiet() {
				_ = dst.Close()
			}
			return
		}
	}
}

// closeWatch reports when the subsystem's own Close has returned.
type closeWatch struct {
	Remote
	closed chan struct{}
}

func (watch closeWatch) Close() error {
	err := watch.Remote.Close()
	close(watch.closed)
	return err
}

func serveStallingSFTP(t *testing.T) (*stallingLink, func() (Remote, error), chan struct{}) {
	t.Helper()
	appReader, appWriter := io.Pipe()   // client writes, link reads
	userReader, userWriter := io.Pipe() // link writes, client reads
	serverInR, serverInW := io.Pipe()   // link writes, server reads
	serverOutR, serverOutW := io.Pipe() // server writes, link reads
	link := &stallingLink{toUser: userWriter, fromApp: appReader}
	go link.relay(serverInW, appReader)
	go link.relay(userWriter, serverOutR)
	server, err := sftp.NewServer(struct {
		io.Reader
		io.WriteCloser
	}{serverInR, serverOutW}, sftp.WithServerWorkingDirectory(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(func() {
		link.end()
		_ = server.Close()
	})
	closed := make(chan struct{})
	open := func() (Remote, error) {
		client, err := sftp.NewClientPipe(userReader, appWriter)
		if err != nil {
			return nil, err
		}
		return closeWatch{Remote: remote{Client: client}, closed: closed}, nil
	}
	return link, open, closed
}

// Closing a tab closes its file worker on the window thread. A subsystem whose
// link has gone silent cannot be closed until the connection gives up, and the
// window must not wait for that (#2197): Close returns at once and the
// subsystem is still ended once the connection under it is.
func TestWorkerCloseDoesNotWaitForAStalledSubsystem(t *testing.T) {
	link, open, closed := serveStallingSFTP(t)
	worker := NewWorker(open, nil)
	if !worker.List("/") {
		t.Fatal("list was not queued")
	}
	if result := waitResult(t, worker); result.Err != nil {
		t.Fatalf("list over the link: %v", result.Err)
	}

	link.stall()
	returned := make(chan struct{})
	go func() {
		worker.Close()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		link.end()
		t.Fatal("Close waited for a subsystem on a stalled link")
	}
	select {
	case <-closed:
		t.Fatal("the subsystem closed although its link was silent; the test no longer stalls it")
	default:
	}

	link.end()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the subsystem was never closed after its connection ended")
	}
}
