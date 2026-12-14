package workbench

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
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
	closed bool
}

func (r *endpointProbeRemote) Getwd() (string, error)                { return r.cwd, r.getErr }
func (r *endpointProbeRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (r *endpointProbeRemote) Open(string) (io.ReadCloser, error)    { return nil, errors.New("unused") }
func (r *endpointProbeRemote) Close() error                          { r.closed = true; return nil }

// A dedicated file transport is only trusted when it reaches the same endpoint
// as the interactive shell. sameFileEndpoint compares the working directory the
// primary connection reports against the dedicated transport's: a gateway that
// binds each connection to a different asset answers on another directory
// (issues #2759, #2857), while a plain host answers on the same one.
func TestSameFileEndpointComparesWorkingDirectory(t *testing.T) {
	primary := &ssh.Client{}
	open := func(client *ssh.Client) (sftpclient.Remote, error) {
		if client != primary {
			t.Fatalf("open called for a connection that is not the primary")
		}
		return &endpointProbeRemote{cwd: "/home/user"}, nil
	}

	if same, err := sameFileEndpoint(context.Background(), open, primary, &endpointProbeRemote{cwd: "/home/user"}); !same || err != nil {
		t.Fatal("the same working directory should read as the same endpoint")
	}
	if same, err := sameFileEndpoint(context.Background(), open, primary, &endpointProbeRemote{cwd: "/var/bastion"}); same || err != nil {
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

	openErr := func(*ssh.Client) (sftpclient.Remote, error) { return nil, errors.New("primary refused") }
	if same, err := sameFileEndpoint(context.Background(), openErr, primary, dedicated); !same || err != nil {
		t.Fatal("an unopenable primary backend should keep the dedicated transport")
	}

	openNoDir := func(*ssh.Client) (sftpclient.Remote, error) {
		return &endpointProbeRemote{getErr: errors.New("no directory")}, nil
	}
	if same, err := sameFileEndpoint(context.Background(), openNoDir, primary, dedicated); !same || err != nil {
		t.Fatal("a primary backend without a working directory should keep the dedicated transport")
	}

	openOK := func(*ssh.Client) (sftpclient.Remote, error) {
		return &endpointProbeRemote{cwd: "/home/user"}, nil
	}
	if same, err := sameFileEndpoint(context.Background(), openOK, primary, &endpointProbeRemote{getErr: errors.New("no directory")}); !same || err != nil {
		t.Fatal("a dedicated backend without a working directory should be kept")
	}
}

// A gateway can leave REALPATH unanswered while the terminal stays live.
// Getwd must have returned before the comparison reports a timeout.
type silentEndpoint struct {
	endpointProbeRemote
	started, closedCh, returned chan struct{}
	once                        sync.Once
}

func (r *silentEndpoint) Getwd() (string, error) {
	close(r.started)
	<-r.closedCh
	close(r.returned)
	return "", io.EOF
}

func (r *silentEndpoint) Close() error {
	r.once.Do(func() { close(r.closedCh) })
	return nil
}

func TestSameFileEndpointCancelsTheBlockedRequest(t *testing.T) {
	for _, side := range []string{"primary", "dedicated"} {
		t.Run(side, func(t *testing.T) {
			silent := &silentEndpoint{started: make(chan struct{}), closedCh: make(chan struct{}), returned: make(chan struct{})}
			var probe, dedicated sftpclient.Remote = silent, &endpointProbeRemote{cwd: "/"}
			if side == "dedicated" {
				probe, dedicated = dedicated, probe
			}
			open := func(*ssh.Client) (sftpclient.Remote, error) { return probe, nil }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				same, err := sameFileEndpoint(ctx, open, &ssh.Client{}, dedicated)
				if same {
					err = errors.New("accepted an unverified endpoint")
				}
				done <- err
			}()
			select {
			case <-silent.started:
			case <-time.After(time.Second):
				t.Fatal("no directory comparison")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("endpoint comparison = %v", err)
				}
			case <-time.After(time.Second):
				_ = silent.Close()
				t.Fatal("stalled endpoint still running")
			}
			select {
			case <-silent.returned:
			default:
				t.Fatal("left a pending Getwd")
			}
		})
	}
}

func TestSameFileEndpointRejectsTimedOutProbe(t *testing.T) {
	for _, phase := range []string{"open", "primary", "dedicated"} {
		t.Run(phase, func(t *testing.T) {
			probe, dedicated := &endpointProbeRemote{}, &endpointProbeRemote{}
			if phase == "primary" {
				probe.getErr = context.DeadlineExceeded
			} else if phase == "dedicated" {
				dedicated.getErr = context.DeadlineExceeded
			}
			open := func(*ssh.Client) (sftpclient.Remote, error) {
				if phase == "open" {
					return nil, context.DeadlineExceeded
				}
				return probe, nil
			}
			same, err := sameFileEndpoint(context.Background(), open, &ssh.Client{}, dedicated)
			if same || !errors.Is(err, context.DeadlineExceeded) || !dedicated.closed || phase != "open" && !probe.closed {
				t.Fatalf("same=%v err=%v primary closed=%v dedicated closed=%v", same, err, probe.closed, dedicated.closed)
			}
		})
	}
}
