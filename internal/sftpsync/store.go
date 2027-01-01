package sftpsync

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"motty/internal/cloudsync"
)

const (
	// lockAcquireTimeout bounds how long Put waits for another client's short
	// compare-and-rename critical section before returning ErrLockBusy.
	lockAcquireTimeout = 10 * time.Second
	// lockStaleAge is how old a sibling lockfile must be (measured strictly on
	// the remote server's own clock against our freshly written temp file)
	// before a crashed writer's lock may be reclaimed. Set well above syncTimeout
	// so an active writer on a slow link is never preempted mid-commit.
	lockStaleAge = 5 * time.Minute
)

// DialFunc establishes a fresh authenticated SSH client for SFTP sync.
// The returned closer, if non-nil, closes the underlying transport (such as an
// sshconn.Conn); otherwise client.Close() is called.
type DialFunc func(ctx context.Context) (client *ssh.Client, closer io.Closer, err error)

// RemoteStatHolder is an optional interface implemented by SFTP stores so the
// sync engine can record the latest remote Stat after a sync round without
// changing syncDone's signature.
type RemoteStatHolder interface {
	LastRemoteStat() (RemoteStat, bool)
}

var (
	_ cloudsync.Store  = (*LiveStore)(nil)
	_ RemoteStatHolder = (*LiveStore)(nil)
)

// liveConn bundles one connection's handles behind a single pointer so
// identity checks never compare io.Closer interface values: a DialFunc may
// return a func-typed closer, and comparing those panics at runtime.
type liveConn struct {
	ssh       *ssh.Client
	closer    io.Closer
	mu        sync.Mutex
	sftp      *sftp.Client
	closeOnce sync.Once
}

func (c *liveConn) setSFTP(cli *sftp.Client) {
	c.mu.Lock()
	c.sftp = cli
	c.mu.Unlock()
}

func (c *liveConn) close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		// Always close the underlying SSH transport FIRST so any half-open TCP
		// socket immediately breaks and unblocks sftp.Client.Close()'s wg.Wait().
		if c.closer != nil {
			_ = c.closer.Close()
		} else if c.ssh != nil {
			_ = c.ssh.Close()
		}
		c.mu.Lock()
		sc := c.sftp
		c.sftp = nil
		c.mu.Unlock()
		if sc != nil {
			_ = sc.Close()
		}
	})
}

// LiveStore implements cloudsync.Store over a reusable SSH/SFTP connection.
// Operations are serialized on the store's mutex; a dropped transport is
// transparently re-established on the next operation. Close() is non-blocking
// and aborts any in-flight dial or I/O immediately without waiting on mu.
type LiveStore struct {
	dial       DialFunc
	remotePath string
	maxBytes   int64

	mu       sync.Mutex
	conn     *liveConn
	lastStat RemoteStat
	hasStat  bool

	// closeMu guards active handles and cancellation independently of mu so
	// Close() never blocks the caller (such as a UI thread during AppLock).
	closeMu      sync.Mutex
	closed       bool
	activeCancel context.CancelFunc
	active       *liveConn

	// beforeLockHook is an optional test hook invoked in Put after uploading
	// the temp file and before acquiring the remote lock, allowing deterministic
	// interleaved-commit concurrency tests.
	beforeLockHook func()
	// lockTimeout overrides lockAcquireTimeout in tests when > 0.
	lockTimeout time.Duration
}

// NewLiveStore constructs an SFTP sync store targeting remotePath via dial.
func NewLiveStore(remotePath string, dial DialFunc) (*LiveStore, error) {
	if dial == nil {
		return nil, errors.New("sftpsync: missing dial function")
	}
	cleaned, err := CleanRemotePath(remotePath)
	if err != nil {
		return nil, err
	}
	return &LiveStore{
		dial:       dial,
		remotePath: cleaned,
		maxBytes:   MaxBytes,
	}, nil
}

// LastRemoteStat returns the most recently observed remote file metadata from
// Get, Put, or Stat.
func (s *LiveStore) LastRemoteStat() (RemoteStat, bool) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.lastStat, s.hasStat
}

// Close permanently closes the store, aborts any in-flight dial or SFTP request,
// and closes the active transport immediately without waiting on mu.
func (s *LiveStore) Close() error {
	s.closeMu.Lock()
	s.closed = true
	cancel := s.activeCancel
	s.activeCancel = nil
	active := s.active
	s.active = nil
	s.closeMu.Unlock()

	if cancel != nil {
		cancel()
	}
	active.close()
	return nil
}

func (s *LiveStore) closeLocked() {
	conn := s.conn
	s.conn = nil

	s.closeMu.Lock()
	if s.active == conn {
		s.active = nil
	}
	s.closeMu.Unlock()

	conn.close()
}

func (s *LiveStore) recordStat(st RemoteStat) {
	s.closeMu.Lock()
	s.lastStat = st
	s.hasStat = true
	s.closeMu.Unlock()
}

func (s *LiveStore) ensureClientLocked(ctx context.Context) (*liveConn, *sftp.Client, error) {
	s.closeMu.Lock()
	closed := s.closed
	s.closeMu.Unlock()
	if closed {
		return nil, nil, ErrStoreClosed
	}
	if s.conn != nil {
		s.conn.mu.Lock()
		cli := s.conn.sftp
		s.conn.mu.Unlock()
		if cli != nil {
			return s.conn, cli, nil
		}
		s.closeLocked()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	sshCli, closer, err := s.dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	if sshCli == nil {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, errors.New("sftpsync: dial returned nil SSH client")
	}
	conn := &liveConn{ssh: sshCli, closer: closer}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		conn.close()
		return nil, nil, ErrStoreClosed
	}
	s.active = conn
	s.closeMu.Unlock()

	var sftpCli *sftp.Client
	err = runWithContext(ctx, func() error {
		var openErr error
		sftpCli, openErr = sftp.NewClient(sshCli)
		return openErr
	}, func() {
		conn.close()
	})
	if err != nil {
		s.closeMu.Lock()
		if s.active == conn {
			s.active = nil
		}
		s.closeMu.Unlock()
		conn.close()
		return nil, nil, fmt.Errorf("sftpsync: open SFTP subsystem: %w", err)
	}
	s.closeMu.Lock()
	if s.closed {
		if s.active == conn {
			s.active = nil
		}
		s.closeMu.Unlock()
		conn.setSFTP(sftpCli)
		conn.close()
		return nil, nil, ErrStoreClosed
	}
	conn.setSFTP(sftpCli)
	s.closeMu.Unlock()
	s.conn = conn
	return conn, sftpCli, nil
}

// withClient runs fn with a live *sftp.Client, retrying once with a fresh
// connection if an existing cached connection fails due to transport loss.
func (s *LiveStore) withClient(ctx context.Context, fn func(context.Context, *sftp.Client) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	opCtx, opCancel := context.WithCancel(ctx)
	s.closeMu.Lock()
	s.activeCancel = opCancel
	s.closeMu.Unlock()
	defer func() {
		opCancel()
		s.closeMu.Lock()
		s.activeCancel = nil
		s.closeMu.Unlock()
	}()

	for attempt := range 2 {
		reused := s.conn != nil
		conn, cli, err := s.ensureClientLocked(opCtx)
		if err != nil {
			return err
		}
		err = runWithContext(opCtx, func() error { return fn(opCtx, cli) }, func() {
			// Abort stalled I/O on half-open TCP by closing the underlying SSH
			// transport first (liveConn.close).
			conn.close()
		})
		if err == nil {
			return nil
		}
		if opCtx.Err() != nil {
			s.closeLocked()
			return opCtx.Err()
		}
		if isTerminalSFTPError(err) {
			return err
		}
		s.closeLocked()
		if !reused || attempt == 1 {
			return err
		}
	}
	return errors.New("sftpsync: operation failed")
}

// runWithContext executes fn while watching ctx. If ctx is canceled before fn
// returns, onCancel is called to unblock the I/O. Uses context.AfterFunc to
// avoid leaking watcher goroutines.
func runWithContext(ctx context.Context, fn func() error, onCancel func()) error {
	if ctx.Done() == nil {
		return fn()
	}
	stop := context.AfterFunc(ctx, onCancel)
	err := fn()
	stop()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func isTerminalSFTPError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, cloudsync.ErrNotFound) ||
		errors.Is(err, cloudsync.ErrUnauthorized) ||
		errors.Is(err, cloudsync.ErrTooLarge) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, sftp.ErrSSHFxNoSuchFile) ||
		errors.Is(err, sftp.ErrSSHFxPermissionDenied) ||
		errors.Is(err, sftp.ErrSSHFxFailure) ||
		errors.Is(err, sftp.ErrSSHFxBadMessage) ||
		errors.Is(err, sftp.ErrSSHFxOpUnsupported) {
		return true
	}
	var se *sftp.StatusError
	if errors.As(err, &se) {
		code := se.FxCode()
		if code != sftp.ErrSSHFxNoConnection && code != sftp.ErrSSHFxConnectionLost {
			return true
		}
	}
	var hostKeyErr *HostKeyError
	if errors.As(err, &hostKeyErr) {
		return true
	}
	if errors.Is(err, ErrInteractiveOnly) || errors.Is(err, ErrNoCredentials) || errors.Is(err, ErrUnsupportedAuth) || errors.Is(err, ErrHostMissing) || errors.Is(err, ErrStoreClosed) || errors.Is(err, ErrLockBusy) || errors.Is(err, ErrLockUnsupported) || errors.Is(err, ErrAtomicReplaceUnsupported) || errors.Is(err, cloudsync.ErrChanged) {
		return true
	}
	return false
}

func mapSFTPError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, sftp.ErrSSHFxNoSuchFile) {
		return cloudsync.ErrNotFound
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, sftp.ErrSSHFxPermissionDenied) {
		return fmt.Errorf("%w (%v)", cloudsync.ErrUnauthorized, err)
	}
	return err
}

// Test verifies SSH login and SFTP subsystem responsiveness. A missing remote
// backup file is allowed (first upload creates it).
func (s *LiveStore) Test(ctx context.Context) error {
	return s.withClient(ctx, func(_ context.Context, cli *sftp.Client) error {
		info, err := cli.Stat(s.remotePath)
		if err == nil {
			if info.IsDir() {
				return fmt.Errorf("sftpsync: remote path %s is a directory, not a backup file", s.remotePath)
			}
			s.recordStat(RemoteStat{Size: info.Size(), ModTime: info.ModTime().Unix()})
			return nil
		}
		if isSFTPNotExist(err) {
			// Verify the SFTP session itself is healthy by querying working directory.
			if _, wdErr := cli.Getwd(); wdErr != nil {
				return mapSFTPError(wdErr)
			}
			return nil
		}
		return mapSFTPError(err)
	})
}

// Stat performs a lightweight SSH_FXP_STAT on the remote backup file.
func (s *LiveStore) Stat(ctx context.Context) (RemoteStat, error) {
	var out RemoteStat
	err := s.withClient(ctx, func(_ context.Context, cli *sftp.Client) error {
		info, err := cli.Stat(s.remotePath)
		if err != nil {
			return mapSFTPError(err)
		}
		if info.IsDir() {
			return fmt.Errorf("sftpsync: remote path %s is a directory, not a backup file", s.remotePath)
		}
		out = RemoteStat{Size: info.Size(), ModTime: info.ModTime().Unix()}
		s.recordStat(out)
		return nil
	})
	return out, err
}

func formatContentTag(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func isSFTPNotExist(err error) bool {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, sftp.ErrSSHFxNoSuchFile) {
		return true
	}
	var se *sftp.StatusError
	return errors.As(err, &se) && se.Code == uint32(sftp.ErrSSHFxNoSuchFile)
}

func isSFTPPermissionDenied(err error) bool {
	if errors.Is(err, os.ErrPermission) || errors.Is(err, sftp.ErrSSHFxPermissionDenied) {
		return true
	}
	var se *sftp.StatusError
	return errors.As(err, &se) && se.Code == uint32(sftp.ErrSSHFxPermissionDenied)
}

func isSFTPOpUnsupported(err error) bool {
	if errors.Is(err, sftp.ErrSSHFxOpUnsupported) {
		return true
	}
	var se *sftp.StatusError
	return errors.As(err, &se) && se.Code == uint32(sftp.ErrSSHFxOpUnsupported)
}

func readRemoteBytes(cli *sftp.Client, remotePath string, maxBytes int64) ([]byte, error) {
	file, err := cli.Open(remotePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, cloudsync.ErrTooLarge
	}
	return raw, nil
}

// Get downloads the remote backup file and returns its content-based SHA-256
// version tag so conditional Put detects even same-second, equal-length edits.
func (s *LiveStore) Get(ctx context.Context) ([]byte, string, error) {
	var data []byte
	tag := cloudsync.NoVersion
	err := s.withClient(ctx, func(_ context.Context, cli *sftp.Client) error {
		// Stat BEFORE Open so we never record a newer post-Open Fstat for old
		// bytes (which would cause polling to permanently miss the newer version).
		preInfo, preErr := cli.Stat(s.remotePath)
		if preErr == nil {
			if preInfo.IsDir() {
				return fmt.Errorf("sftpsync: remote path %s is a directory, not a backup file", s.remotePath)
			}
			if preInfo.Size() > s.maxBytes {
				return cloudsync.ErrTooLarge
			}
		} else if isSFTPNotExist(preErr) {
			return cloudsync.ErrNotFound
		}

		raw, err := readRemoteBytes(cli, s.remotePath, s.maxBytes)
		if err != nil {
			return mapSFTPError(err)
		}
		if preErr == nil && int64(len(raw)) == preInfo.Size() {
			s.recordStat(RemoteStat{Size: preInfo.Size(), ModTime: preInfo.ModTime().Unix()})
		}
		tag = formatContentTag(raw)
		data = raw
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return data, tag, nil
}

// Put uploads data to a temporary sibling file, acquires an exclusive sibling
// lock (O_CREATE|O_EXCL), verifies the remote content matches previous under
// the lock, and atomically replaces the target before releasing the lock.
//
// Holding the exclusive lock across both the version check and replacement
// prevents two clients that observed the same version from interleaving and
// overwriting each other on generic SFTP servers as well as Motty's embedded
// server. If the remote server refuses exclusive lock creation, Put fails
// rather than falling back to an unsafe unconditional overwrite.
func (s *LiveStore) Put(ctx context.Context, data []byte, previous string) (string, error) {
	if int64(len(data)) > s.maxBytes {
		return "", cloudsync.ErrTooLarge
	}
	newTag := cloudsync.NoVersion
	err := s.withClient(ctx, func(opCtx context.Context, cli *sftp.Client) error {
		dir := path.Dir(s.remotePath)
		if dir != "" && dir != "." && dir != "/" {
			if err := cli.MkdirAll(dir); err != nil {
				// Ignore errors if directory already exists on strict servers.
				if _, stErr := cli.Stat(dir); stErr != nil {
					return mapSFTPError(err)
				}
			}
		}
		tmpName := tempSiblingPath(s.remotePath)
		file, err := cli.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			return mapSFTPError(err)
		}
		cleanup := true
		defer func() {
			if cleanup {
				_ = cli.Remove(tmpName)
			}
		}()
		_ = cli.Chmod(tmpName, 0o600)
		if _, err := file.Write(data); err != nil {
			_ = file.Close()
			return mapSFTPError(err)
		}
		if err := file.Close(); err != nil {
			return mapSFTPError(err)
		}
		if s.beforeLockHook != nil {
			s.beforeLockHook()
		}

		lockPath := lockSiblingPath(s.remotePath)
		timeout := s.lockTimeout
		if timeout <= 0 {
			timeout = lockAcquireTimeout
		}
		releaseLock, err := acquireRemoteLock(opCtx, cli, lockPath, timeout)
		if err != nil {
			return err
		}
		defer releaseLock()

		// Perform the version check INSIDE the exclusive lock so no concurrent
		// writer can slip between checking and replacing the target file.
		switch previous {
		case "":
			_, curErr := cli.Stat(s.remotePath)
			if curErr == nil {
				return cloudsync.ErrChanged
			}
			if !isSFTPNotExist(curErr) {
				return mapSFTPError(curErr)
			}
		case cloudsync.NoVersion:
			// Explicit unconditional replace, still serialized under the lock.
		default:
			curData, curErr := readRemoteBytes(cli, s.remotePath, s.maxBytes)
			if isSFTPNotExist(curErr) {
				return cloudsync.ErrChanged
			}
			if curErr != nil {
				return mapSFTPError(curErr)
			}
			if formatContentTag(curData) != previous {
				return cloudsync.ErrChanged
			}
		}

		if err := replaceRemoteFile(cli, tmpName, s.remotePath); err != nil {
			return mapSFTPError(err)
		}
		cleanup = false
		newTag = formatContentTag(data)
		if st, err := cli.Stat(s.remotePath); err == nil && st.Size() == int64(len(data)) {
			s.recordStat(RemoteStat{Size: st.Size(), ModTime: st.ModTime().Unix()})
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return newTag, nil
}

func acquireRemoteLock(ctx context.Context, cli *sftp.Client, lockPath string, timeout time.Duration) (func(), error) {
	var tokenRaw [16]byte
	_, _ = rand.Read(tokenRaw[:])
	token := []byte(hex.EncodeToString(tokenRaw[:]))

	deadline := time.Now().Add(timeout)
	backoff := 25 * time.Millisecond
	missingLockRetries := 0

	for {
		lockFile, err := cli.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err == nil {
			_ = cli.Chmod(lockPath, 0o600)
			_, writeErr := lockFile.Write(token)
			closeErr := lockFile.Close()
			if writeErr != nil || closeErr != nil {
				_ = cli.Remove(lockPath)
				if writeErr != nil {
					return nil, mapSFTPError(writeErr)
				}
				return nil, mapSFTPError(closeErr)
			}
			return func() {
				// Only remove the lock if our owner token is still inside it.
				if cur, readErr := readRemoteBytes(cli, lockPath, 256); readErr == nil && !bytes.Equal(cur, token) {
					return
				}
				_ = cli.Remove(lockPath)
			}, nil
		}

		if isSFTPOpUnsupported(err) || isSFTPPermissionDenied(err) {
			return nil, fmt.Errorf("%w: %v", ErrLockUnsupported, err)
		}

		_, statErr := cli.Stat(lockPath)
		if statErr != nil {
			if isSFTPNotExist(statErr) {
				// A previous holder may have just released the lock between
				// OpenFile and Stat. Allow a couple of bounded retries, then
				// fail fast as ErrLockUnsupported if O_EXCL keeps failing while
				// no lockfile exists.
				missingLockRetries++
				if missingLockRetries > 2 {
					return nil, fmt.Errorf("%w: %v", ErrLockUnsupported, err)
				}
				if time.Now().After(deadline) {
					return nil, ErrLockBusy
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			return nil, mapSFTPError(statErr)
		}
		missingLockRetries = 0

		// SFTP v3 has no atomic compare-and-remove/rename by lock identity:
		// never automatically steal a stale lockfile on a generic server,
		// because two clients acting on stale Stat results could move away each
		// other's newly created lock and both pass the version check. (Motty's
		// embedded SFTP server atomically reclaims expired locks inside
		// O_CREATE|O_EXCL itself under its mutex.)
		if time.Now().After(deadline) {
			return nil, ErrLockBusy
		}
		t := time.NewTimer(backoff)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
		if backoff < 250*time.Millisecond {
			backoff *= 2
			if backoff > 250*time.Millisecond {
				backoff = 250 * time.Millisecond
			}
		}
	}
}

func lockSiblingPath(target string) string {
	dir := path.Dir(target)
	base := path.Base(target)
	name := fmt.Sprintf(".%s.mottylock", base)
	if dir == "." || dir == "" {
		return name
	}
	return path.Join(dir, name)
}

func replaceRemoteFile(cli *sftp.Client, tmpName, target string) error {
	if _, hasPosix := cli.HasExtension("posix-rename@openssh.com"); hasPosix {
		err := cli.PosixRename(tmpName, target)
		if err == nil {
			return nil
		}
		// Never fall back to non-atomic replacement on generic SSH_FX_FAILURE
		// when posix-rename is advertised (quota/disk/read-only error).
		if !isSFTPOpUnsupported(err) {
			return err
		}
	} else {
		if err := cli.PosixRename(tmpName, target); err == nil {
			return nil
		} else if !isSFTPOpUnsupported(err) && !errors.Is(err, sftp.ErrSSHFxFailure) {
			return err
		}
	}
	// Fallback when server does not support posix-rename@openssh.com:
	// try a single Rename (which creates the file when target does not yet
	// exist on SFTP v3, or replaces it atomically on servers whose Rename
	// overwrites). Never move or delete an existing canonical snapshot to work
	// around missing atomic replacement: a disconnect between moving the old
	// file aside and placing the new one would leave no valid snapshot behind.
	err := cli.Rename(tmpName, target)
	if err == nil {
		return nil
	}
	if _, statErr := cli.Stat(target); statErr == nil {
		return fmt.Errorf("%w: %v", ErrAtomicReplaceUnsupported, err)
	}
	return err
}

func tempSiblingPath(target string) string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	dir := path.Dir(target)
	base := path.Base(target)
	name := fmt.Sprintf(".%s.mottytmp.%s", base, hex.EncodeToString(raw[:]))
	if dir == "." || dir == "" {
		return name
	}
	return path.Join(dir, name)
}
