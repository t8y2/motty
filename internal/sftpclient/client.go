// Package sftpclient owns motty's remote-file transport and bounded worker.
package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// EndpointVerifier is optionally implemented by a Remote whose underlying
// endpoint may change behind the connection (for example, an SSH bastion shell
// selecting an asset after this subsystem opened).
type EndpointVerifier interface {
	NeedsReverify(atInitialHome bool) bool
	EndpointIdentity() string
}

// WithEndpoint attaches verifier to r when supported so callers can query
// per-subsystem staleness and endpoint identity while preserving all optional
// backend interfaces (such as transferRemote and Sharer).
func WithEndpoint(r Remote, verifier EndpointVerifier) Remote {
	if r == nil || verifier == nil {
		return r
	}
	switch target := r.(type) {
	case remote:
		if target.liveness != nil {
			target.liveness.endpoint.Store(&verifier)
		}
		return target
	case sudoRemote:
		if target.remote.liveness != nil {
			target.remote.liveness.endpoint.Store(&verifier)
		}
		return target
	case *scpRemote:
		target.endpoint.Store(&verifier)
		return target
	}
	return &endpointVerifiedRemote{Remote: r, verifier: verifier}
}

type endpointVerifiedRemote struct {
	Remote
	verifier EndpointVerifier
}

func (r *endpointVerifiedRemote) NeedsReverify(atInitialHome bool) bool {
	return r != nil && r.verifier != nil && r.verifier.NeedsReverify(atInitialHome)
}

func (r *endpointVerifiedRemote) EndpointIdentity() string {
	if r == nil || r.verifier == nil {
		return ""
	}
	return r.verifier.EndpointIdentity()
}

// TransportLiveness is optionally implemented by a Remote whose underlying
// transport can end independently of the caller's session (for example, an
// auxiliary SSH connection). Once Alive reports false, Worker and Shared
// discard the stale subsystem and open a fresh one on the next request.
type TransportLiveness interface {
	Alive() bool
}

// IsAlive reports whether r's underlying transport is still usable. Remotes
// that do not implement TransportLiveness are treated as alive.
func IsAlive(r Remote) bool {
	if r == nil {
		return false
	}
	if live, ok := r.(TransportLiveness); ok {
		return live.Alive()
	}
	return true
}

// WithLiveness attaches an external transport liveness check (such as
// (*sshconn.Conn).FileClientAlive) to r when supported, preserving all
// optional backend interfaces implemented by r.
func WithLiveness(r Remote, alive func() bool) Remote {
	if r == nil || alive == nil {
		return r
	}
	switch target := r.(type) {
	case remote:
		if target.liveness != nil {
			target.liveness.alive.Store(&alive)
		}
		return target
	case sudoRemote:
		if target.remote.liveness != nil {
			target.remote.liveness.alive.Store(&alive)
		}
		return target
	}
	return r
}

// Remote is the SFTP operations the transfer worker uses. It is intentionally
// defined at the point of use so tests can provide a deterministic server.
type Remote interface {
	Getwd() (string, error)
	ReadDir(path string) ([]os.FileInfo, error)
	Open(path string) (io.ReadCloser, error)
	Close() error
}

// TransferFile is the seekable remote handle needed for safe resume and
// same-directory staged replacement.
type TransferFile interface {
	io.Reader
	io.Writer
	io.Seeker
	io.Closer
	Stat() (os.FileInfo, error)
	Sync() error
	Truncate(size int64) error
}

type transferRemote interface {
	Remote
	Lstat(path string) (os.FileInfo, error)
	OpenTransferFile(path string, flags int) (TransferFile, error)
	Mkdir(path string) error
	Rename(oldPath, newPath string) error
	PosixRename(oldPath, newPath string) error
	Remove(path string) error
	Chmod(path string, mode os.FileMode) error
}

type remoteLiveness struct {
	dead     atomic.Bool
	alive    atomic.Pointer[func() bool]
	endpoint atomic.Pointer[EndpointVerifier]
}

type remote struct {
	*sftp.Client
	// liveness tracks whether this SFTP subsystem and its underlying transport
	// are still open. Kept as a pointer so remote remains comparable.
	liveness *remoteLiveness
	// shared is the pool this value is a lease on, nil when the value owns the
	// subsystem it opened. See Shared.
	shared     *Shared
	generation uint64
}

// Alive reports whether this SFTP subsystem and its underlying transport are
// still open.
func (client remote) Alive() bool {
	if client.liveness == nil {
		return true
	}
	if client.liveness.dead.Load() {
		return false
	}
	if fn := client.liveness.alive.Load(); fn != nil && *fn != nil && !(*fn)() {
		return false
	}
	return true
}

// NeedsReverify reports whether the attached per-subsystem EndpointVerifier asks
// for this subsystem to be reopened before the next browse/refresh.
func (client remote) NeedsReverify(atInitialHome bool) bool {
	if client.liveness == nil {
		return false
	}
	if ep := client.liveness.endpoint.Load(); ep != nil && *ep != nil {
		return (*ep).NeedsReverify(atInitialHome)
	}
	return false
}

// EndpointIdentity returns the verified host identity fingerprint attached to
// this SFTP subsystem, or empty when unavailable.
func (client remote) EndpointIdentity() string {
	if client.liveness == nil {
		return ""
	}
	if ep := client.liveness.endpoint.Load(); ep != nil && *ep != nil {
		return (*ep).EndpointIdentity()
	}
	return ""
}

// Share returns a copy of this remote that releases pool instead of closing the
// subsystem when it is closed.
func (client remote) Share(pool *Shared) Remote {
	client.shared = pool
	client.generation = pool.generation
	return client
}

// Close ends this value's lease on a shared subsystem, or closes the subsystem
// it opened for itself.
func (client remote) Close() error {
	if client.shared != nil {
		return client.shared.releaseGeneration(client.generation)
	}
	return client.Client.Close()
}

// ErrChannelNoise marks a file channel that opened but carried text before the
// protocol began: a login banner or an error line the server's session setup
// writes to every new session once the connection has a shell. Neither SFTP nor
// SCP can be spoken over such a channel, though the same account usually can on
// a connection with no shell.
var ErrChannelNoise = errors.New("the server wrote text on the file channel before the protocol began")

// IsChannelNoise reports that err comes from a file channel carrying text ahead
// of the protocol, found while the backend was starting.
func IsChannelNoise(err error) bool {
	return errors.Is(err, ErrChannelNoise)
}

// Open starts one SFTP subsystem over an authenticated SSH connection.
func Open(client *ssh.Client) (Remote, error) {
	if client == nil {
		return nil, fmt.Errorf("sftp: SSH client is not connected")
	}
	opened, err := sftp.NewClient(client)
	if err != nil {
		// Any text ahead of the version packet reads as a length far past the
		// limit, and the library reports only that: it keeps no unexported type
		// to match, so the message is the one signal there is.
		if strings.Contains(err.Error(), "packet too long") {
			return nil, fmt.Errorf("sftp: start subsystem: %w: %w", ErrChannelNoise, err)
		}
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	liveness := &remoteLiveness{}
	go func() {
		_ = opened.Wait()
		liveness.dead.Store(true)
	}()
	return remote{Client: opened, liveness: liveness}, nil
}

func (client remote) Open(path string) (io.ReadCloser, error) {
	return client.Client.Open(path)
}

func (client remote) OpenTransferFile(path string, flags int) (TransferFile, error) {
	return client.Client.OpenFile(path, flags)
}

func (client remote) Create(path string) (io.WriteCloser, error) {
	return client.Client.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
}

// CreateFile creates an empty file and fails if the path already exists: the
// server enforces O_EXCL, so a file created between a caller's check and this
// call is never truncated.
func (client remote) CreateFile(path string) error {
	file, err := client.Client.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	return file.Close()
}

// Chown changes a path's numeric owner and group. Servers enforce root for
// this; the elevated subsystem is what makes it usable on a normal account.
func (client remote) Chown(path string, uid, gid uint32) error {
	return client.Client.Chown(path, int(uid), int(gid))
}
