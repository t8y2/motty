package workbench

import (
	"errors"
	"io"
	"os"
	"testing"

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

	if !sameFileEndpoint(open, primary, &endpointProbeRemote{cwd: "/home/user"}) {
		t.Fatal("the same working directory should read as the same endpoint")
	}
	if sameFileEndpoint(open, primary, &endpointProbeRemote{cwd: "/var/bastion"}) {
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
	if !sameFileEndpoint(openErr, primary, dedicated) {
		t.Fatal("an unopenable primary backend should keep the dedicated transport")
	}

	openNoDir := func(*ssh.Client) (sftpclient.Remote, error) {
		return &endpointProbeRemote{getErr: errors.New("no directory")}, nil
	}
	if !sameFileEndpoint(openNoDir, primary, dedicated) {
		t.Fatal("a primary backend without a working directory should keep the dedicated transport")
	}

	openOK := func(*ssh.Client) (sftpclient.Remote, error) {
		return &endpointProbeRemote{cwd: "/home/user"}, nil
	}
	if !sameFileEndpoint(openOK, primary, &endpointProbeRemote{getErr: errors.New("no directory")}) {
		t.Fatal("a dedicated backend without a working directory should be kept")
	}
}
