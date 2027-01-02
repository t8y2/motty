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

func endpointIdentity(r Remote) string {
	if v, ok := r.(interface{ EndpointIdentity() string }); ok {
		return v.EndpointIdentity()
	}
	return ""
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
	abort    func()
}

// WithNumericOwners keeps an SFTP listing from reading account databases
// outside the requested folder. Shared leases inherit this policy.
func WithNumericOwners(r Remote) Remote {
	if client, ok := r.(remote); ok {
		client.numericOwners = true
		return client
	}
	return r
}

func (client remote) NumericOwnersOnly() bool { return client.numericOwners }

func numericOwnersOnly(client Remote) bool {
	policy, ok := client.(interface{ NumericOwnersOnly() bool })
	return ok && policy.NumericOwnersOnly()
}

type remote struct {
	*sftp.Client
	numericOwners bool
	// liveness tracks whether this SFTP subsystem and its underlying transport
	// are still open. Kept as a pointer so remote remains comparable.
	liveness *remoteLiveness
	// stream is the channel the subsystem runs on, given up when the subsystem is
	// closed. It is nil for a subsystem that does not own such a channel.
	stream *sftpChannelStream
	// shared is the pool this value is a lease on, nil when the value owns the
	// subsystem it opened. See Shared.
	shared     *Shared
	generation *leaseGeneration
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

// A dead subsystem can still have a live SSH transport. Only its owner can
// confirm that; a missing liveness check is not permission to reconnect.
func (client remote) transportAlive() bool {
	if client.liveness == nil {
		return false
	}
	alive := client.liveness.alive.Load()
	return alive != nil && (*alive)()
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
	return client.lease(pool)
}

func (client remote) lease(pool *Shared) remote {
	client.shared = pool
	client.generation = pool.generation
	return client
}

func (client remote) interruptLease() {
	if client.generation != nil {
		client.generation.interrupted.Store(true)
	}
}

// Close ends this value's lease on a shared subsystem, or closes the subsystem
// it opened for itself.
func (client remote) Close() error {
	if client.shared != nil {
		return client.shared.releaseGeneration(client.generation)
	}
	if client.stream != nil {
		// pkg/sftp's Close waits for the lock a blocked write holds, so on a
		// stalled connection it would never get to end the reads.
		client.stream.Abort()
	} else if client.liveness != nil && client.liveness.abort != nil {
		client.liveness.abort()
	}
	err := client.Client.Close()
	if errors.Is(err, io.EOF) {
		// Closing the subsystem's input sends the channel's EOF; when the
		// connection or the channel already ended (a server or gateway closing
		// right after the last answer), that send reports io.EOF. The session
		// is already closed cleanly, not failed.
		err = nil
	}
	return err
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
	return OpenWithin(context.Background(), client)
}

// OpenPipe starts an SFTP client over an already-opened subsystem stream (such
// as a tsshd sftp subsystem session). When abort is non-nil it is called on
// context cancellation during startup and before closing the SFTP client so a
// stalled transport cannot block Close.
func OpenPipe(ctx context.Context, r io.Reader, w io.WriteCloser, abort func()) (Remote, error) {
	if r == nil || w == nil {
		return nil, errors.New("sftp: missing subsystem pipe")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if abort != nil {
			abort()
		}
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	stop := context.AfterFunc(ctx, func() {
		if abort != nil {
			abort()
		}
	})
	opened, err := sftp.NewClientPipe(r, w)
	stopped := stop()
	if err != nil {
		if abort != nil {
			abort()
		}
		return openedRemote(ctx, nil, nil, err)
	}
	if !stopped {
		if abort != nil {
			abort()
		}
		_ = opened.Close()
		canceled := ctx.Err()
		if canceled == nil {
			canceled = context.Canceled
		}
		return openedRemote(ctx, nil, nil, canceled)
	}
	liveness := &remoteLiveness{abort: abort}
	go func() {
		_ = opened.Wait()
		liveness.dead.Store(true)
	}()
	return remote{Client: opened, liveness: liveness}, nil
}

// subsystemStallTimeout bounds how long one step of starting a subsystem waits
// for the server: the session channel open, the subsystem request reply and the
// SFTP version packet. Each answered step gives the next its own bound, so a
// slow link is not cut off by the sum of its round trips while a server that
// accepts a session and then never answers is still given up on.
const subsystemStallTimeout = 3 * time.Second

// OpenWithin starts one SFTP subsystem over an authenticated SSH connection,
// bounded by ctx. Each step of the open is also bounded by silence: a server
// that accepts the session channel and then never answers is given up on
// (subsystemStallTimeout) instead of keeping the caller forever, while a slow
// link that keeps answering gets a fresh bound at every step. When ctx ends
// before the subsystem is ready, the session is closed and the open fails, so a
// caller that only compares endpoints can give up instead of blocking. The
// context stops applying once the subsystem is up: the session then belongs to
// the remote until it is closed.
func OpenWithin(ctx context.Context, client *ssh.Client) (Remote, error) {
	if client == nil {
		return nil, fmt.Errorf("sftp: SSH client is not connected")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	return openChannel(ctx, client, false)
}

// OpenContext starts an independent SFTP channel on an existing SSH
// connection. Canceling ctx ends only that channel, not the SSH transport.
func OpenContext(ctx context.Context, client *ssh.Client) (Remote, error) {
	if client == nil {
		return nil, fmt.Errorf("sftp: SSH client is not connected")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The shared transport can itself be blocked writing or rekeying. Do not
	// keep the caller's transfer slot waiting for that write to return. The
	// SSH mux bounds outstanding contextual channels, even after cancellation.
	type result struct {
		remote Remote
		err    error
	}
	ready := make(chan result)
	go func() {
		remote, err := openContext(ctx, client)
		select {
		case ready <- result{remote, err}:
		case <-ctx.Done():
			if remote != nil {
				_ = remote.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ready:
		if err := ctx.Err(); err != nil {
			if r.remote != nil {
				_ = r.remote.Close()
			}
			return nil, err
		}
		return r.remote, r.err
	}
}

func openContext(ctx context.Context, client *ssh.Client) (Remote, error) {
	return openChannel(ctx, client, true)
}

func openChannel(ctx context.Context, client *ssh.Client, bindLifetime bool) (Remote, error) {
	return openChannelStalled(ctx, client, bindLifetime, subsystemStallTimeout)
}

func openChannelStalled(ctx context.Context, client *ssh.Client, bindLifetime bool, stall time.Duration) (Remote, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stall <= 0 {
		stall = subsystemStallTimeout
	}
	openCtx, openCancel := context.WithTimeout(ctx, stall)
	channel, requests, err := openSessionChannel(openCtx, client)
	openErr := openCtx.Err()
	openCancel()
	if err == nil && openErr != nil {
		// The confirmation arrived at the stall edge; release the channel
		// rather than continue on one the caller was told timed out.
		channel.Abort()
		if parentErr := ctx.Err(); parentErr != nil {
			openErr = parentErr
		}
		return openedRemote(ctx, nil, nil, openErr)
	}
	if err != nil {
		if parentErr := ctx.Err(); parentErr != nil {
			err = parentErr
		} else if openErr != nil {
			err = openErr
		}
		return openedRemote(ctx, nil, nil, err)
	}
	stop := context.AfterFunc(ctx, channel.Abort)
	stream := &sftpChannelStream{
		AbortableChannel: channel,
	}
	if bindLifetime {
		stream.stop = stop
	} else {
		defer stop()
	}
	go func() {
		for {
			select {
			case <-channel.Aborted():
				return
			case request, ok := <-requests:
				if !ok {
					return
				}
				_ = request.Reply(false, nil)
			}
		}
	}()
	go io.Copy(io.Discard, channel.Stderr())

	if canceled := ctx.Err(); canceled != nil {
		_ = stream.Close()
		return openedRemote(ctx, nil, nil, canceled)
	}
	reqCtx, reqCancel := context.WithTimeout(ctx, stall)
	stopReq := context.AfterFunc(reqCtx, channel.Abort)
	accepted, err := stream.await(func() (int, error) {
		ok, err := channel.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
		if ok {
			return 1, err
		}
		return 0, err
	})
	reqStopped := stopReq()
	reqErr := reqCtx.Err()
	reqCancel()
	if phaseErr := phaseError(ctx, reqErr); phaseErr != nil {
		err = phaseErr
	} else if !reqStopped && err == nil {
		err = context.DeadlineExceeded
	}
	if err == nil && accepted == 0 {
		err = errors.New("SSH server refused SFTP")
	}
	var opened *sftp.Client
	if err == nil {
		verCtx, verCancel := context.WithTimeout(ctx, stall)
		stopVer := context.AfterFunc(verCtx, channel.Abort)
		opened, err = sftp.NewClientPipe(stream, stream)
		verStopped := stopVer()
		verErr := verCtx.Err()
		verCancel()
		if phaseErr := phaseError(ctx, verErr); phaseErr != nil {
			err = phaseErr
		} else if !verStopped && err == nil {
			err = context.DeadlineExceeded
		}
	}
	if err != nil {
		_ = stream.Close()
		if opened != nil {
			_ = opened.Close()
		}
		return openedRemote(ctx, nil, nil, err)
	}
	if !bindLifetime && !stop() {
		// The caller's context ended between the last check and disarming
		// AfterFunc, so channel.Abort has started or completed. Report the
		// context result instead of returning a dead channel.
		_ = stream.Close()
		if opened != nil {
			_ = opened.Close()
		}
		canceled := ctx.Err()
		if canceled == nil {
			canceled = context.Canceled
		}
		return openedRemote(ctx, nil, nil, canceled)
	}
	return openedRemote(ctx, opened, stream, nil)
}

// openSessionChannel opens a session channel and stops waiting for it when ctx
// ends. That includes the write of the request itself, which waits behind
// whatever a stalled transfer has already handed to the same connection. A
// channel the server confirms later is closed.
func openSessionChannel(ctx context.Context, client *ssh.Client) (ssh.AbortableChannel, <-chan *ssh.Request, error) {
	type result struct {
		channel  ssh.AbortableChannel
		requests <-chan *ssh.Request
		err      error
	}
	ready := make(chan result)
	go func() {
		channel, requests, err := client.OpenChannelContext(ctx, "session", nil)
		select {
		case ready <- result{channel, requests, err}:
		case <-ctx.Done():
			if err == nil {
				channel.Abort()
			}
		}
	}()
	select {
	case r := <-ready:
		return r.channel, r.requests, r.err
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// phaseError reports why a wait ended, preferring the caller's context so a
// canceled open reports cancellation rather than an inner stall deadline.
func phaseError(parent context.Context, phaseErr error) error {
	if err := parent.Err(); err != nil {
		return err
	}
	return phaseErr
}

func openedRemote(ctx context.Context, opened *sftp.Client, stream *sftpChannelStream, err error) (Remote, error) {
	if err != nil {
		// Any text ahead of the version packet reads as a length far past the
		// limit, and the library reports only that: it keeps no unexported type
		// to match, so the message is the one signal there is.
		if strings.Contains(err.Error(), "packet too long") {
			return nil, fmt.Errorf("sftp: start subsystem: %w: %w", ErrChannelNoise, err)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("sftp: start subsystem: %w", ctx.Err())
		}
		return nil, fmt.Errorf("sftp: start subsystem: %w", err)
	}
	liveness := &remoteLiveness{}
	go func() {
		_ = opened.Wait()
		liveness.dead.Store(true)
	}()
	return remote{Client: opened, stream: stream, liveness: liveness}, nil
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
