package workbench

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/sftpclient"
)

// endpointProbeRemote is a file backend whose working directory stands in for
// the endpoint that answered on a connection.
type endpointProbeRemote struct {
	cwd    string
	getErr error
	closed atomic.Bool
}

func (r *endpointProbeRemote) Getwd() (string, error)                { return r.cwd, r.getErr }
func (r *endpointProbeRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (r *endpointProbeRemote) Open(string) (io.ReadCloser, error)    { return nil, errors.New("unused") }
func (r *endpointProbeRemote) Close() error                          { r.closed.Store(true); return nil }

// openOnPrimary offers one backend on the primary connection, made fresh for
// every call: the endpoint check closes what it opened on its own goroutine.
func openOnPrimary(primary *ssh.Client, cwd string) fileOpener {
	return func(_ context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		if client != primary {
			return nil, errors.New("open called for a connection that is not the primary")
		}
		return &endpointProbeRemote{cwd: cwd}, nil
	}
}

// A dedicated file transport is only trusted when it reaches the same endpoint
// as the interactive shell. sameFileEndpoint compares the working directory the
// primary connection reports against the dedicated transport's: a gateway that
// binds each connection to a different asset answers on another directory
// (issues #2759, #2857), while a plain host answers on the same one.
func TestSameFileEndpointComparesWorkingDirectory(t *testing.T) {
	primary := &ssh.Client{}
	open := openOnPrimary(primary, "/home/user")

	if !sameFileEndpoint(context.Background(), open, primary, &endpointProbeRemote{cwd: "/home/user"}) {
		t.Fatal("the same working directory should read as the same endpoint")
	}
	if sameFileEndpoint(context.Background(), open, primary, &endpointProbeRemote{cwd: "/var/bastion"}) {
		t.Fatal("a different working directory should read as a different endpoint")
	}
}

// When the primary backend cannot be opened or reports no working directory, the
// dedicated transport is kept: it is the only one the server exposed for files
// (for example a server that permits one session per connection). A dedicated
// backend that reports no directory is also kept.
func TestSameFileEndpointKeepsDedicatedWhenPrimaryUnavailable(t *testing.T) {
	primary := &ssh.Client{}
	dedicated := &endpointProbeRemote{cwd: "/home/user"}

	openErr := func(context.Context, *ssh.Client) (sftpclient.Remote, error) {
		return nil, errors.New("primary refused")
	}
	if !sameFileEndpoint(context.Background(), openErr, primary, dedicated) {
		t.Fatal("an unopenable primary backend should keep the dedicated transport")
	}

	openNoDir := func(context.Context, *ssh.Client) (sftpclient.Remote, error) {
		return &endpointProbeRemote{getErr: errors.New("no directory")}, nil
	}
	if !sameFileEndpoint(context.Background(), openNoDir, primary, dedicated) {
		t.Fatal("a primary backend without a working directory should keep the dedicated transport")
	}

	openOK := func(context.Context, *ssh.Client) (sftpclient.Remote, error) {
		return &endpointProbeRemote{cwd: "/home/user"}, nil
	}
	if !sameFileEndpoint(context.Background(), openOK, primary, &endpointProbeRemote{getErr: errors.New("no directory")}) {
		t.Fatal("a dedicated backend without a working directory should be kept")
	}
}

// silentProbeRemote is a primary backend that answers no directory request until
// it is closed, as a server that accepts the extra file session and then says
// nothing.
type silentProbeRemote struct {
	closed chan struct{}
	once   sync.Once
}

func newSilentProbeRemote() *silentProbeRemote {
	return &silentProbeRemote{closed: make(chan struct{})}
}

func (r *silentProbeRemote) Getwd() (string, error) {
	<-r.closed
	return "", errors.New("closed")
}
func (r *silentProbeRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (r *silentProbeRemote) Open(string) (io.ReadCloser, error)    { return nil, errors.New("unused") }
func (r *silentProbeRemote) Close() error {
	r.once.Do(func() { close(r.closed) })
	return nil
}

// A primary connection that accepts the file session and then never answers must
// not hold the file panel at "Loading remote files" (issue #3092): the endpoint
// check gives up at its deadline, keeps the dedicated transport, and closes the
// probe it opened instead of leaving a stalled session on the primary connection.
func TestSameFileEndpointGivesUpOnASilentPrimary(t *testing.T) {
	primary := &ssh.Client{}
	probe := newSilentProbeRemote()
	dedicated := &endpointProbeRemote{cwd: "/home/user"}

	open := func(context.Context, *ssh.Client) (sftpclient.Remote, error) {
		return probe, nil
	}
	started := time.Now()
	if !sameFileEndpoint(context.Background(), open, primary, dedicated) {
		t.Fatal("a silent primary backend should keep the dedicated transport")
	}
	if elapsed := time.Since(started); elapsed < fileEndpointProbeTimeout {
		t.Fatalf("the endpoint check gave up after %v, before its %v deadline", elapsed, fileEndpointProbeTimeout)
	}
	if dedicated.closed.Load() {
		t.Fatal("giving up closed the dedicated transport")
	}
	waitForClosed(t, probe.closed)
}

// waitForClosed waits for the probe's own close, which the deadline schedules
// just before the endpoint check returns.
func waitForClosed(t *testing.T, closed <-chan struct{}) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for {
		select {
		case <-closed:
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the probe was left open on the primary connection")
		}
		time.Sleep(time.Millisecond)
	}
}
