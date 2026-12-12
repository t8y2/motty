// Package sftpclient owns motty's remote-file transport and bounded worker.
package sftpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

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
	if rem, ok := r.(remote); ok && rem.liveness != nil {
		rem.liveness.alive.Store(&alive)
		return rem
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
	activity chan struct{}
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
	return OpenContext(context.Background(), client)
}

// OpenContext stops waiting for an unresponsive subsystem when the caller
// leaves. The returned remote is independent of ctx after startup.
func OpenContext(ctx context.Context, client *ssh.Client) (Remote, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return openWithContext(ctx, client)
}

// Only the new file channel belongs to this handshake. A gateway can leave
// the channel request or SFTP version exchange unanswered while the same SSH
// connection still carries a working terminal.
func openWithContext(ctx context.Context, client *ssh.Client) (Remote, error) {
	if client == nil {
		return nil, fmt.Errorf("sftp: SSH client is not connected")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	liveness := &remoteLiveness{activity: make(chan struct{}, 1)}
	type result struct {
		client *sftp.Client
		err    error
	}
	ready := make(chan result)
	go func() {
		session, err := client.NewSession()
		var opened *sftp.Client
		if err == nil {
			if ctx.Err() != nil {
				// The server accepted the channel after the caller left.
				_ = session.Close()
				return
			}
			stop := context.AfterFunc(ctx, func() { _ = session.Close() })
			opened, err = startSubsystem(session, liveness.activity)
			if !stop() {
				// The deadline is already closing this channel. Do not let
				// the resulting EOF look like a refusal and trigger SCP.
				if opened != nil {
					_ = opened.Close()
				}
				return
			}
			if err != nil {
				_ = session.Close()
			}
		}
		select {
		case ready <- result{opened, err}:
		case <-ctx.Done():
			if opened != nil {
				_ = session.Close()
				_ = opened.Close()
			}
		}
	}()
	var opened *sftp.Client
	var err error
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("sftp: start subsystem: %w", ctx.Err())
	case r := <-ready:
		opened, err = r.client, r.err
	}
	if err != nil {
		// Any text ahead of the version packet reads as a length far past the
		// limit, and the library reports only that: it keeps no unexported type
		// to match, so the message is the one signal there is.
		if strings.Contains(err.Error(), "packet too long") {
			return nil, fmt.Errorf("sftp: start subsystem: %w: %w", ErrChannelNoise, err)
		}
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	go func() {
		_ = opened.Wait()
		liveness.dead.Store(true)
	}()
	return remote{Client: opened, liveness: liveness}, nil
}

// Mark received bytes so a large directory that is still streaming never
// trips the idle deadline. Coalesce progress between observations.
type subsystemReader struct {
	io.Reader
	activity chan<- struct{}
}

func (r subsystemReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		select {
		case r.activity <- struct{}{}:
		default:
		}
	}
	return n, err
}

func startSubsystem(session *ssh.Session, activity chan<- struct{}) (*sftp.Client, error) {
	in, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return nil, err
	}
	go io.Copy(io.Discard, stderr)
	if err := session.RequestSubsystem("sftp"); err != nil {
		return nil, err
	}
	// StdinPipe.Close only sends EOF. pkg/sftp then waits for the server
	// to close its end, potentially forever behind a stalled request. Close
	// this subsystem's entire SSH channel to unblock both directions.
	return sftp.NewClientPipe(subsystemReader{out, activity}, struct {
		io.Writer
		io.Closer
	}{in, session})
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
