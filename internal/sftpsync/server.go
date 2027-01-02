//go:build !js

package sftpsync

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	serverHandshakeTimeout    = 15 * time.Second
	serverKeepAliveIdle       = 30 * time.Second
	serverKeepAliveInterval   = 10 * time.Second
	serverKeepAliveCount      = 3
	serverMaxConns            = 16
	serverMaxConnsPerIP       = 4
	serverMaxChansPerConn     = 4
	serverMaxAuthTries        = 6
	serverMaxOpenReaders      = 16
	maxSessionOpenReaders     = 4
	serverMaxRetainedVersions = 2
	serverMaxRetainedBytes    = 2 * MaxBytes
	maxSessionOpenWriters     = 4
	maxSessionTempFiles       = 4
	maxSessionTempBytes       = MaxBytes
	serverMaxTempBytes        = 2 * MaxBytes
	authRateWindow            = time.Minute
	authSlowThreshold         = 4
	authLockoutThreshold      = 15
	authLockoutDuration       = 30 * time.Second
	authFailsPruneLimit       = 64
	virtualHandlePrefix       = "/.mottyhandle/"
)

// ServerConfig configures an embedded virtual single-file SFTP sync server.
type ServerConfig struct {
	ListenAddr     string
	HostKey        ssh.Signer
	User           string
	Password       string
	AuthorizedKeys []ssh.PublicKey
	// StoragePath is where the sealed backup file is persisted on disk (0600).
	StoragePath string
	// ValidateUpload, when set, validates an uploaded payload (e.g. envelope
	// header check) synchronously before committing and persisting it.
	ValidateUpload func(data []byte) error
	// StageRemoteWrite, when set, is called synchronously under the server's
	// commit lock BEFORE the uploaded payload replaces the published snapshot
	// or is acknowledged to the SFTP client. Returning a non-nil error applies
	// backpressure or reports a durability failure without mutating the
	// published snapshot. The returned rollback callback, if non-nil, is called
	// if persisting the published snapshot itself fails after staging.
	StageRemoteWrite func(data []byte, stat RemoteStat) (rollback func(), err error)
	// OnRemoteWrite is invoked non-blockingly for every completed remote upload
	// with the exact RemoteStat recorded at commit time.
	OnRemoteWrite func(data []byte, stat RemoteStat)
}

// snapshotVersion holds one immutable published snapshot so concurrent read
// handles share its backing slice without copying. When a newer version is
// published while readers remain pinned, the old version stays in Server's
// bounded retained queue until its readers close or it is evicted.
type snapshotVersion struct {
	seq     uint64
	data    []byte // immutable once created; cleared on eviction/release
	mtime   int64
	refs    int
	revoked bool
}

// Server is an embedded SSH/SFTP server that exposes only a single virtual
// encrypted backup file and rejects all non-SFTP channels and path traversal.
type Server struct {
	config   ServerConfig
	listener net.Listener
	sshCfg   *ssh.ServerConfig

	commitMu        sync.Mutex // serializes remote commits & publishes with StageRemoteWrite
	storageDirTrack dirSyncTracker
	syncDirFn       func(string) error // optional test hook; defaults to syncDir

	mu                  sync.Mutex
	closed              bool
	closedCh            chan struct{}
	current             *snapshotVersion
	storageDirDirty     bool
	retained            []*snapshotVersion // oldest first; all have refs > 0 and !revoked
	retainedBytes       int64
	snapshotSeq         uint64
	openReaders         int
	tempBytes           int64 // total in-flight + staged temp bytes across all sessions
	maxOpenReaders      int
	maxSessionReaders   int
	maxRetainedVersions int
	maxRetainedBytes    int64
	maxSessionTempBytes int64
	maxTempBytes        int64
	conns               map[net.Conn]string
	connsPerIP          map[string]int
	authFails           map[string]*authRateEntry
	lockHolder          *virtualFSHandler
	lockSeq             uint64
	lockBaseHasData     bool
	lockBaseMtime       int64
	lockData            []byte
	lockModTime         time.Time

	wg sync.WaitGroup
}

type authRateEntry struct {
	count       int
	windowStart time.Time
	lockedUntil time.Time
}

// StartServer starts the embedded SFTP sync server listening on config.ListenAddr.
func StartServer(config ServerConfig) (*Server, error) {
	if config.HostKey == nil {
		return nil, errors.New("sftpsync: server host key is required")
	}
	config.User = strings.TrimSpace(config.User)
	if config.User == "" {
		return nil, errors.New("sftpsync: server username is required")
	}
	if config.Password == "" && len(config.AuthorizedKeys) == 0 {
		return nil, errors.New("sftpsync: server requires a password or at least one authorized public key")
	}
	if strings.TrimSpace(config.ListenAddr) == "" {
		return nil, errors.New("sftpsync: server listen address is required")
	}

	s := &Server{
		config:              config,
		closedCh:            make(chan struct{}),
		maxOpenReaders:      serverMaxOpenReaders,
		maxSessionReaders:   maxSessionOpenReaders,
		maxRetainedVersions: serverMaxRetainedVersions,
		maxRetainedBytes:    serverMaxRetainedBytes,
		maxSessionTempBytes: maxSessionTempBytes,
		maxTempBytes:        serverMaxTempBytes,
		conns:               make(map[net.Conn]string),
		connsPerIP:          make(map[string]int),
		authFails:           make(map[string]*authRateEntry),
	}

	// Load existing persisted sealed backup if present. Only initialize empty
	// when the file is confirmed not to exist; any read error, non-regular
	// path, empty/corrupt file, or oversized file must fail closed so a
	// subsequent publish or peer upload cannot overwrite the original file.
	if config.StoragePath != "" {
		f, openErr := os.Open(config.StoragePath)
		switch {
		case openErr == nil:
			info, statErr := f.Stat()
			if statErr != nil {
				_ = f.Close()
				return nil, fmt.Errorf("%w: stat %s: %v", ErrSnapshotUnreadable, filepath.Base(config.StoragePath), statErr)
			}
			if !info.Mode().IsRegular() {
				_ = f.Close()
				return nil, fmt.Errorf("%w: %s is not a regular file", ErrSnapshotUnreadable, filepath.Base(config.StoragePath))
			}
			if info.Size() > MaxBytes {
				_ = f.Close()
				return nil, fmt.Errorf("%w: %s exceeds maximum size (%d > %d bytes)", ErrSnapshotUnreadable, filepath.Base(config.StoragePath), info.Size(), MaxBytes)
			}
			raw, readErr := io.ReadAll(io.LimitReader(f, MaxBytes+1))
			_ = f.Close()
			if readErr != nil {
				return nil, fmt.Errorf("%w: read %s: %v", ErrSnapshotUnreadable, filepath.Base(config.StoragePath), readErr)
			}
			if int64(len(raw)) > MaxBytes {
				return nil, fmt.Errorf("%w: %s exceeds maximum size (> %d bytes)", ErrSnapshotUnreadable, filepath.Base(config.StoragePath), MaxBytes)
			}
			if len(raw) == 0 {
				return nil, fmt.Errorf("%w: %s is empty", ErrSnapshotUnreadable, filepath.Base(config.StoragePath))
			}
			s.snapshotSeq = 1
			s.current = &snapshotVersion{
				seq:   1,
				data:  raw,
				mtime: info.ModTime().Unix(),
			}
		case errors.Is(openErr, os.ErrNotExist):
			// Confirmed missing: initialize an empty snapshot.
		default:
			return nil, fmt.Errorf("%w: open %s: %v", ErrSnapshotUnreadable, filepath.Base(config.StoragePath), openErr)
		}
	}

	sshCfg := &ssh.ServerConfig{
		MaxAuthTries:  serverMaxAuthTries,
		ServerVersion: "SSH-2.0-MottySync",
	}
	if config.Password != "" {
		sshCfg.PasswordCallback = s.checkPassword
	}
	if len(config.AuthorizedKeys) > 0 {
		sshCfg.PublicKeyCallback = s.checkPublicKey
	}
	sshCfg.AddHostKey(config.HostKey)
	s.sshCfg = sshCfg

	listener, err := net.Listen("tcp", config.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("sftpsync: listen %s: %w", config.ListenAddr, err)
	}
	s.listener = listener

	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the listener's bound network address.
func (s *Server) Addr() string {
	if s == nil || s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Fingerprint returns the server host key's SHA256 fingerprint.
func (s *Server) Fingerprint() string {
	if s == nil || s.config.HostKey == nil {
		return ""
	}
	return ssh.FingerprintSHA256(s.config.HostKey.PublicKey())
}

// StatInfo returns the current snapshot's metadata without copying its bytes.
func (s *Server) StatInfo() (RemoteStat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return RemoteStat{}, false
	}
	return RemoteStat{Size: int64(len(s.current.data)), ModTime: s.current.mtime}, true
}

// CurrentData returns a copy of the currently published sealed backup and its stat.
func (s *Server) CurrentData() ([]byte, RemoteStat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return nil, RemoteStat{}, false
	}
	cp := append([]byte(nil), s.current.data...)
	return cp, RemoteStat{Size: int64(len(cp)), ModTime: s.current.mtime}, true
}

// Publish updates the server's exposed encrypted snapshot from the local Motty
// instance. It persists atomically to StoragePath and bumps monotonic mtime
// without firing OnRemoteWrite.
func (s *Server) Publish(data []byte) error {
	if int64(len(data)) > MaxBytes {
		return ErrTooLarge
	}
	cp := append([]byte(nil), data...)
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrServerClosed
	}
	if err := s.clearStorageDirDirtyLocked(); err != nil {
		return err
	}
	if s.current != nil && bytes.Equal(s.current.data, cp) {
		return nil
	}
	nextMtime := s.nextMtimeLocked()
	renamed, err := s.persistLocked(cp)
	if err != nil {
		if renamed {
			// The canonical file on disk now holds cp; advance in-memory state
			// to match disk and require directory sync recovery before any
			// subsequent commit/CAS can proceed.
			s.replaceSnapshotLocked(cp, nextMtime)
			s.storageDirDirty = true
		}
		return err
	}
	s.replaceSnapshotLocked(cp, nextMtime)
	return nil
}

// PublishIfMatch atomically publishes data only if the server's current
// snapshot still has (expectHasData, expectedMtime) and no peer currently
// holds an active commit lock against that version. It returns applied=false
// without overwriting if a remote upload is in progress or arrived meanwhile.
func (s *Server) PublishIfMatch(expectHasData bool, expectedMtime int64, data []byte) (applied bool, err error) {
	if int64(len(data)) > MaxBytes {
		return false, ErrTooLarge
	}
	cp := append([]byte(nil), data...)
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrServerClosed
	}
	if err := s.clearStorageDirDirtyLocked(); err != nil {
		return false, err
	}
	if s.lockHolder != nil && time.Since(s.lockModTime) < lockStaleAge {
		return false, nil
	}
	hasData := s.current != nil
	if hasData != expectHasData || (expectHasData && s.current.mtime != expectedMtime) {
		return false, nil
	}
	if hasData && bytes.Equal(s.current.data, cp) {
		return true, nil
	}
	nextMtime := s.nextMtimeLocked()
	renamed, err := s.persistLocked(cp)
	if err != nil {
		if renamed {
			s.replaceSnapshotLocked(cp, nextMtime)
			s.storageDirDirty = true
		}
		return false, err
	}
	s.replaceSnapshotLocked(cp, nextMtime)
	return true, nil
}

// Close stops listening, closes active client connections, and waits for
// background goroutines to exit.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.closedCh)
	conns := make([]net.Conn, 0, len(s.conns))
	for conn := range s.conns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()

	err := s.listener.Close()
	for _, conn := range conns {
		_ = conn.Close()
	}
	s.wg.Wait()
	return err
}

func (s *Server) nextMtimeLocked() int64 {
	now := time.Now().Unix()
	if s.current != nil && now <= s.current.mtime {
		return s.current.mtime + 1
	}
	return now
}

func (s *Server) replaceSnapshotLocked(data []byte, mtime int64) {
	if old := s.current; old != nil && old.refs > 0 {
		s.retained = append(s.retained, old)
		s.retainedBytes += int64(len(old.data))
	}
	s.snapshotSeq++
	s.current = &snapshotVersion{
		seq:   s.snapshotSeq,
		data:  data,
		mtime: mtime,
	}
	s.evictRetainedLocked()
}

func (s *Server) evictRetainedLocked() {
	for len(s.retained) > 0 && (len(s.retained) > s.maxRetainedVersions || s.retainedBytes > s.maxRetainedBytes) {
		victim := s.retained[0]
		s.retained[0] = nil
		s.retained = s.retained[1:]
		s.retainedBytes -= int64(len(victim.data))
		victim.revoked = true
		victim.data = nil
	}
}

func (s *Server) removeRetainedVersionLocked(v *snapshotVersion) {
	for i, entry := range s.retained {
		if entry == v {
			s.retainedBytes -= int64(len(v.data))
			copy(s.retained[i:], s.retained[i+1:])
			s.retained[len(s.retained)-1] = nil
			s.retained = s.retained[:len(s.retained)-1]
			v.data = nil
			return
		}
	}
}

func (s *Server) syncStorageDir(dir string) error {
	if s.syncDirFn != nil {
		return s.syncDirFn(dir)
	}
	return syncDir(dir)
}

func (s *Server) clearStorageDirDirtyLocked() error {
	if !s.storageDirDirty || s.config.StoragePath == "" {
		return nil
	}
	if err := s.syncStorageDir(filepath.Dir(s.config.StoragePath)); err != nil {
		return err
	}
	s.storageDirDirty = false
	return nil
}

func (s *Server) persistLocked(data []byte) (renamed bool, err error) {
	if s.config.StoragePath == "" {
		return false, nil
	}
	dir := filepath.Dir(s.config.StoragePath)
	if err := s.storageDirTrack.ensure(dir, s.syncStorageDir); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(dir, ".sftp-sync-*.tmp")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmpPath, s.config.StoragePath); err != nil {
		return false, err
	}
	cleanup = false
	if err := s.syncStorageDir(dir); err != nil {
		return true, err
	}
	return true, nil
}

func (s *Server) commitRemoteUpload(h *virtualFSHandler, data []byte) error {
	if len(data) == 0 || int64(len(data)) > MaxBytes {
		return sftp.ErrSSHFxFailure
	}
	var heldSeq uint64
	if h != nil {
		s.mu.Lock()
		heldSeq = h.heldLockSeq
		s.mu.Unlock()
	}
	if s.config.ValidateUpload != nil {
		if err := s.config.ValidateUpload(data); err != nil {
			return sftp.ErrSSHFxFailure
		}
	}
	cp := append([]byte(nil), data...)

	s.commitMu.Lock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.commitMu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	if err := s.clearStorageDirDirtyLocked(); err != nil {
		s.mu.Unlock()
		s.commitMu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	if !s.canCommitUploadLocked(h, heldSeq) {
		s.mu.Unlock()
		s.commitMu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	nextMtime := s.nextMtimeLocked()
	stagedStat := RemoteStat{Size: int64(len(cp)), ModTime: nextMtime}
	s.mu.Unlock()

	var rollback func()
	if s.config.StageRemoteWrite != nil {
		var err error
		rollback, err = s.config.StageRemoteWrite(cp, stagedStat)
		if err != nil {
			s.commitMu.Unlock()
			return sftp.ErrSSHFxFailure
		}
	}

	s.mu.Lock()
	if s.closed || !s.canCommitUploadLocked(h, heldSeq) {
		s.mu.Unlock()
		if rollback != nil {
			rollback()
		}
		s.commitMu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	renamed, err := s.persistLocked(cp)
	if err != nil {
		if renamed {
			// StoragePath on disk already holds cp, and StageRemoteWrite has
			// already persisted the durable spool entry: keep the spool entry
			// intact for recovery, advance in-memory state to match disk so
			// subsequent CAS cannot use a stale snapshot, and mark the storage
			// directory dirty until fsync succeeds.
			s.replaceSnapshotLocked(cp, nextMtime)
			s.storageDirDirty = true
			s.mu.Unlock()
			s.commitMu.Unlock()
			return sftp.ErrSSHFxFailure
		}
		s.mu.Unlock()
		if rollback != nil {
			rollback()
		}
		s.commitMu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	s.replaceSnapshotLocked(cp, nextMtime)
	committedStat := RemoteStat{Size: int64(len(cp)), ModTime: nextMtime}
	s.mu.Unlock()
	s.commitMu.Unlock()

	if s.config.OnRemoteWrite != nil {
		s.config.OnRemoteWrite(append([]byte(nil), cp...), committedStat)
	}
	return nil
}

// canCommitUploadLocked verifies that no other active lock holder blocks this
// commit and that if h acquired a commit lock, it still owns that exact lock
// generation and the server's snapshot version has not drifted since locking.
func (s *Server) canCommitUploadLocked(h *virtualFSHandler, heldSeq uint64) bool {
	if s.lockHolder != nil && s.lockHolder != h && time.Since(s.lockModTime) < lockStaleAge {
		return false
	}
	if heldSeq != 0 {
		if s.lockHolder != h || s.lockSeq != heldSeq {
			return false
		}
		hasData := s.current != nil
		var curMtime int64
		if hasData {
			curMtime = s.current.mtime
		}
		if hasData != s.lockBaseHasData || (hasData && curMtime != s.lockBaseMtime) {
			return false
		}
	}
	return true
}

func (s *Server) tryAcquireLock(h *virtualFSHandler) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if err := s.clearStorageDirDirtyLocked(); err != nil {
		return false
	}
	if s.lockHolder != nil && time.Since(s.lockModTime) < lockStaleAge {
		return false
	}
	s.lockSeq++
	seq := s.lockSeq
	s.lockHolder = h
	s.lockBaseHasData = s.current != nil
	if s.current != nil {
		s.lockBaseMtime = s.current.mtime
	} else {
		s.lockBaseMtime = 0
	}
	s.lockData = nil
	s.lockModTime = time.Now()
	h.heldLockSeq = seq
	return true
}

func (s *Server) setLockData(h *virtualFSHandler, data []byte) {
	s.mu.Lock()
	if s.lockHolder == h {
		s.lockData = append([]byte(nil), data...)
	}
	s.mu.Unlock()
}

func (s *Server) releaseLockLocked(h *virtualFSHandler) {
	if s.lockHolder == h {
		s.lockHolder = nil
		s.lockBaseHasData = false
		s.lockBaseMtime = 0
		s.lockData = nil
		s.lockModTime = time.Time{}
	}
	if h != nil {
		h.heldLockSeq = 0
	}
}

func (s *Server) releaseLock(h *virtualFSHandler) {
	s.mu.Lock()
	s.releaseLockLocked(h)
	s.mu.Unlock()
}

func (s *Server) readLock() ([]byte, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockHolder == nil {
		return nil, time.Time{}, false
	}
	return append([]byte(nil), s.lockData...), s.lockModTime, true
}

func (s *Server) sleepOrClosed(d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-s.closedCh:
	}
}

func connIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}

func (s *Server) remoteIP(meta ssh.ConnMetadata) string {
	if meta == nil || meta.RemoteAddr() == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(meta.RemoteAddr().String())
	if err != nil {
		return meta.RemoteAddr().String()
	}
	return host
}

func (s *Server) checkPassword(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
	ip := s.remoteIP(meta)
	now := time.Now()
	s.mu.Lock()
	entry := s.authFails[ip]
	if entry != nil && now.Before(entry.lockedUntil) {
		s.mu.Unlock()
		s.sleepOrClosed(500 * time.Millisecond)
		return nil, errors.New("authentication temporarily locked")
	}
	s.mu.Unlock()

	userOK := subtle.ConstantTimeCompare([]byte(meta.User()), []byte(s.config.User)) == 1
	passOK := subtle.ConstantTimeCompare(password, []byte(s.config.Password)) == 1
	if userOK && passOK {
		s.mu.Lock()
		delete(s.authFails, ip)
		s.mu.Unlock()
		return &ssh.Permissions{}, nil
	}

	var delay time.Duration
	s.mu.Lock()
	if len(s.authFails) > authFailsPruneLimit {
		for k, v := range s.authFails {
			if now.Sub(v.windowStart) > authRateWindow && now.After(v.lockedUntil) {
				delete(s.authFails, k)
			}
		}
	}
	if entry == nil || now.Sub(entry.windowStart) > authRateWindow {
		entry = &authRateEntry{windowStart: now}
		s.authFails[ip] = entry
	}
	entry.count++
	if entry.count >= authLockoutThreshold {
		entry.lockedUntil = now.Add(authLockoutDuration)
		delay = 500 * time.Millisecond
	} else if entry.count >= authSlowThreshold {
		delay = 300 * time.Millisecond
	}
	s.mu.Unlock()
	s.sleepOrClosed(delay)
	return nil, errors.New("invalid credentials")
}

func (s *Server) checkPublicKey(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
	ip := s.remoteIP(meta)
	now := time.Now()
	s.mu.Lock()
	locked := s.authFails[ip] != nil && now.Before(s.authFails[ip].lockedUntil)
	s.mu.Unlock()
	if locked {
		s.sleepOrClosed(500 * time.Millisecond)
		return nil, errors.New("authentication temporarily locked")
	}
	if subtle.ConstantTimeCompare([]byte(meta.User()), []byte(s.config.User)) != 1 {
		return nil, errors.New("invalid user")
	}
	offered := key.Marshal()
	for _, allowed := range s.config.AuthorizedKeys {
		if subtle.ConstantTimeCompare(offered, allowed.Marshal()) == 1 {
			return &ssh.Permissions{}, nil
		}
	}
	return nil, errors.New("unauthorized key")
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		rawConn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		ip := connIP(rawConn.RemoteAddr())
		s.mu.Lock()
		if s.closed || len(s.conns) >= serverMaxConns || s.connsPerIP[ip] >= serverMaxConnsPerIP {
			s.mu.Unlock()
			_ = rawConn.Close()
			continue
		}
		s.conns[rawConn] = ip
		s.connsPerIP[ip]++
		s.mu.Unlock()

		s.wg.Add(1)
		go s.handleConn(rawConn)
	}
}

func (s *Server) handleConn(rawConn net.Conn) {
	defer s.wg.Done()
	// Let the kernel probe idle peers so a dead client (slept laptop, dropped
	// NAT mapping) cannot hold one of the limited connection slots forever.
	// TCP keepalive needs no process timer, keeping the idle process asleep.
	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetKeepAliveConfig(net.KeepAliveConfig{
			Enable:   true,
			Idle:     serverKeepAliveIdle,
			Interval: serverKeepAliveInterval,
			Count:    serverKeepAliveCount,
		})
	}
	defer func() {
		s.mu.Lock()
		if ip, ok := s.conns[rawConn]; ok {
			delete(s.conns, rawConn)
			if s.connsPerIP[ip] <= 1 {
				delete(s.connsPerIP, ip)
			} else {
				s.connsPerIP[ip]--
			}
		}
		s.mu.Unlock()
		_ = rawConn.Close()
	}()

	_ = rawConn.SetDeadline(time.Now().Add(serverHandshakeTimeout))
	serverConn, chans, reqs, err := ssh.NewServerConn(rawConn, s.sshCfg)
	if err != nil {
		return
	}
	_ = rawConn.SetDeadline(time.Time{})
	defer serverConn.Close()

	// Reject all global requests (including tcpip-forward).
	go ssh.DiscardRequests(reqs)

	chanSem := make(chan struct{}, serverMaxChansPerConn)
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.Prohibited, "only SFTP sessions are allowed")
			continue
		}
		select {
		case chanSem <- struct{}{}:
		default:
			_ = newChannel.Reject(ssh.ResourceShortage, "too many concurrent SFTP sessions")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			<-chanSem
			continue
		}
		s.wg.Add(1)
		go func() {
			defer func() { <-chanSem }()
			s.handleSession(channel, requests)
		}()
	}
}

func (s *Server) handleSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer s.wg.Done()
	defer channel.Close()

	sftpStarted := false
	for req := range requests {
		if req.Type == "subsystem" && !sftpStarted && isSFTPSubsystemPayload(req.Payload) {
			sftpStarted = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			// Drain any subsequent channel requests (keepalive/env/etc.) while
			// SFTP serves so the SSH channel mux buffer can never fill and deadlock.
			go ssh.DiscardRequests(requests)
			handler := newVirtualFSHandler(s)
			defer handler.close()
			reqServer := sftp.NewRequestServer(channel, sftp.Handlers{
				FileGet:  handler,
				FilePut:  handler,
				FileCmd:  handler,
				FileList: handler,
			})
			_ = reqServer.Serve()
			_ = reqServer.Close()
			return
		}
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
	}
}

func isSFTPSubsystemPayload(payload []byte) bool {
	if len(payload) < 4 {
		return false
	}
	n := binary.BigEndian.Uint32(payload[:4])
	return int(n) == len(payload)-4 && string(payload[4:]) == "sftp"
}

// --- Virtual Single-File SFTP Handler ------------------------------------

type virtualFSHandler struct {
	server *Server

	// All mutable fields below are guarded by server.mu so per-session and
	// server-wide reader, retained-version, and temp-buffer quotas are updated
	// atomically without cross-lock ordering hazards.
	temps         map[string][]byte // per-session in-memory temp buffers
	tempsBytes    int64
	openWriters   int
	inFlightBytes int64
	openReaders   int
	readers       map[io.Closer]struct{}
	readerHandles map[string]io.Closer
	heldLockSeq   uint64
}

var (
	_ sftp.FileReader           = (*virtualFSHandler)(nil)
	_ sftp.FileWriter           = (*virtualFSHandler)(nil)
	_ sftp.PosixRenameFileCmder = (*virtualFSHandler)(nil)
	_ sftp.FileLister           = (*virtualFSHandler)(nil)
)

func newVirtualFSHandler(server *Server) *virtualFSHandler {
	return &virtualFSHandler{
		server:        server,
		temps:         make(map[string][]byte),
		readers:       make(map[io.Closer]struct{}),
		readerHandles: make(map[string]io.Closer),
	}
}

func newVirtualHandlePath() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return virtualHandlePrefix + hex.EncodeToString(raw[:])
}

func (h *virtualFSHandler) close() {
	s := h.server
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseLockLocked(h)
	for r := range h.readers {
		switch reader := r.(type) {
		case *virtualSnapshotReader:
			s.releaseSnapshotReaderLocked(reader)
		case *virtualBufferReader:
			s.releaseBufferReaderLocked(reader)
		}
	}
	if h.tempsBytes > 0 {
		s.tempBytes -= h.tempsBytes
		h.tempsBytes = 0
	}
	clear(h.temps)
}

type virtualPathKind uint8

const (
	vpathInvalid virtualPathKind = iota
	vpathRootDir
	vpathMottyDir
	vpathCanonical
	vpathTemp
	vpathLock
)

func classifyVirtualPath(raw string) (string, virtualPathKind) {
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n\\") {
		return "", vpathInvalid
	}
	// Reject explicit traversal segments before path.Clean collapses them.
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", vpathInvalid
		}
	}
	cleaned := path.Clean("/" + strings.TrimPrefix(raw, "/"))
	switch cleaned {
	case "/":
		return "/", vpathRootDir
	case "/motty":
		return "/motty", vpathMottyDir
	case "/motty/backup.mottybak", "/backup.mottybak":
		return cleaned, vpathCanonical
	}
	dir := path.Dir(cleaned)
	base := path.Base(cleaned)
	if (dir == "/motty" || dir == "/") && strings.HasPrefix(base, ".") {
		if strings.Contains(base, ".mottytmp.") {
			return cleaned, vpathTemp
		}
		if strings.HasSuffix(base, ".mottylock") {
			return cleaned, vpathLock
		}
	}
	return "", vpathInvalid
}

func (h *virtualFSHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	cleaned, kind := classifyVirtualPath(r.Filepath)
	s := h.server
	switch kind {
	case vpathCanonical:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.current == nil {
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		if h.openReaders >= s.maxSessionReaders || s.openReaders >= s.maxOpenReaders {
			return nil, sftp.ErrSSHFxFailure
		}
		handlePath := newVirtualHandlePath()
		reader := &virtualSnapshotReader{
			server:     s,
			handler:    h,
			version:    s.current,
			handlePath: handlePath,
			name:       path.Base(cleaned),
		}
		s.current.refs++
		h.openReaders++
		s.openReaders++
		h.readers[reader] = struct{}{}
		h.readerHandles[handlePath] = reader
		// Rebind the open request's path to this handle token so subsequent
		// SSH_FXP_FSTAT requests (which pkg/sftp routes through Filelist using
		// request.Filepath) return the pinned snapshot's size and mtime.
		r.Filepath = handlePath
		return reader, nil
	case vpathLock:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.lockHolder == nil {
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		if h.openReaders >= s.maxSessionReaders || s.openReaders >= s.maxOpenReaders {
			return nil, sftp.ErrSSHFxFailure
		}
		handlePath := newVirtualHandlePath()
		reader := &virtualBufferReader{
			server:     s,
			handler:    h,
			data:       append([]byte(nil), s.lockData...),
			handlePath: handlePath,
			name:       path.Base(cleaned),
			modTime:    s.lockModTime,
		}
		h.openReaders++
		s.openReaders++
		h.readers[reader] = struct{}{}
		h.readerHandles[handlePath] = reader
		r.Filepath = handlePath
		return reader, nil
	default:
		return nil, sftp.ErrSSHFxNoSuchFile
	}
}

type virtualSnapshotReader struct {
	server     *Server
	handler    *virtualFSHandler
	version    *snapshotVersion
	handlePath string
	name       string
	closed     bool
}

func (r *virtualSnapshotReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, sftp.ErrSSHFxFailure
	}
	r.server.mu.Lock()
	if r.closed || r.version == nil || r.version.revoked {
		r.server.mu.Unlock()
		return 0, sftp.ErrSSHFxFailure
	}
	data := r.version.data
	r.server.mu.Unlock()
	if off >= int64(len(data)) {
		return 0, io.EOF
	}
	n := copy(p, data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *virtualSnapshotReader) Close() error {
	r.server.mu.Lock()
	r.server.releaseSnapshotReaderLocked(r)
	r.server.mu.Unlock()
	return nil
}

func (s *Server) releaseSnapshotReaderLocked(r *virtualSnapshotReader) {
	if r.closed {
		return
	}
	r.closed = true
	if r.handler != nil {
		delete(r.handler.readers, r)
		if r.handlePath != "" {
			delete(r.handler.readerHandles, r.handlePath)
		}
		if r.handler.openReaders > 0 {
			r.handler.openReaders--
		}
	}
	if s.openReaders > 0 {
		s.openReaders--
	}
	v := r.version
	r.version = nil
	if v != nil && v.refs > 0 {
		v.refs--
		if v.refs == 0 && v != s.current && !v.revoked {
			s.removeRetainedVersionLocked(v)
		}
	}
}

type virtualBufferReader struct {
	server     *Server
	handler    *virtualFSHandler
	data       []byte
	handlePath string
	name       string
	modTime    time.Time
	closed     bool
}

func (r *virtualBufferReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, sftp.ErrSSHFxFailure
	}
	r.server.mu.Lock()
	if r.closed {
		r.server.mu.Unlock()
		return 0, sftp.ErrSSHFxFailure
	}
	data := r.data
	r.server.mu.Unlock()
	if off >= int64(len(data)) {
		return 0, io.EOF
	}
	n := copy(p, data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *virtualBufferReader) Close() error {
	r.server.mu.Lock()
	r.server.releaseBufferReaderLocked(r)
	r.server.mu.Unlock()
	return nil
}

func (s *Server) releaseBufferReaderLocked(r *virtualBufferReader) {
	if r.closed {
		return
	}
	r.closed = true
	r.data = nil
	if r.handler != nil {
		delete(r.handler.readers, r)
		if r.handlePath != "" {
			delete(r.handler.readerHandles, r.handlePath)
		}
		if r.handler.openReaders > 0 {
			r.handler.openReaders--
		}
	}
	if s.openReaders > 0 {
		s.openReaders--
	}
}

func (h *virtualFSHandler) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	cleaned, kind := classifyVirtualPath(r.Filepath)
	if kind == vpathLock {
		flags := r.Pflags()
		if !flags.Creat || !flags.Excl {
			return nil, sftp.ErrSSHFxPermissionDenied
		}
		if !h.server.tryAcquireLock(h) {
			return nil, sftp.ErrSSHFxFailure
		}
		return &virtualLockWriter{handler: h, limit: 256}, nil
	}
	// Only permit writing to temp sibling files, committed atomically via
	// PosixRename/Rename, so mid-upload disconnects can never truncate the
	// canonical backup file.
	if kind != vpathTemp {
		return nil, sftp.ErrSSHFxPermissionDenied
	}
	h.server.mu.Lock()
	if h.openWriters >= maxSessionOpenWriters {
		h.server.mu.Unlock()
		return nil, sftp.ErrSSHFxFailure
	}
	h.openWriters++
	h.server.mu.Unlock()
	return &virtualWriter{
		handler: h,
		path:    cleaned,
		limit:   MaxBytes,
	}, nil
}

func (h *virtualFSHandler) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Setstat":
		if strings.HasPrefix(r.Filepath, virtualHandlePrefix) {
			h.server.mu.Lock()
			_, ok := h.readerHandles[r.Filepath]
			h.server.mu.Unlock()
			if !ok {
				return sftp.ErrSSHFxPermissionDenied
			}
			return nil
		}
		// Accept Chmod/Setstat on valid virtual paths as a no-op.
		_, kind := classifyVirtualPath(r.Filepath)
		if kind == vpathInvalid {
			return sftp.ErrSSHFxPermissionDenied
		}
		return nil
	case "Mkdir":
		// Idempotently accept creating the virtual /motty or / directory.
		_, kind := classifyVirtualPath(r.Filepath)
		if kind == vpathRootDir || kind == vpathMottyDir {
			return nil
		}
		return sftp.ErrSSHFxPermissionDenied
	case "Remove":
		cleaned, kind := classifyVirtualPath(r.Filepath)
		if kind == vpathLock {
			h.server.releaseLock(h)
			return nil
		}
		if kind != vpathTemp {
			// Refuse deleting the canonical backup file or directories.
			return sftp.ErrSSHFxPermissionDenied
		}
		h.server.mu.Lock()
		if old, ok := h.temps[cleaned]; ok {
			h.tempsBytes -= int64(len(old))
			h.server.tempBytes -= int64(len(old))
			delete(h.temps, cleaned)
		}
		h.server.mu.Unlock()
		return nil
	case "Rename":
		return h.rename(r, false)
	case "Rmdir", "Symlink", "Link":
		return sftp.ErrSSHFxPermissionDenied
	default:
		return sftp.ErrSSHFxOpUnsupported
	}
}

func (h *virtualFSHandler) PosixRename(r *sftp.Request) error {
	return h.rename(r, true)
}

func (h *virtualFSHandler) rename(r *sftp.Request, overwrite bool) error {
	srcPath, srcKind := classifyVirtualPath(r.Filepath)
	_, dstKind := classifyVirtualPath(r.Target)
	if srcKind != vpathTemp || dstKind != vpathCanonical {
		return sftp.ErrSSHFxPermissionDenied
	}
	if !overwrite {
		if _, exists := h.server.StatInfo(); exists {
			return sftp.ErrSSHFxFailure
		}
	}
	h.server.mu.Lock()
	buf, ok := h.temps[srcPath]
	if ok {
		h.tempsBytes -= int64(len(buf))
		h.server.tempBytes -= int64(len(buf))
		delete(h.temps, srcPath)
	}
	h.server.mu.Unlock()
	if !ok {
		return sftp.ErrSSHFxNoSuchFile
	}
	return h.server.commitRemoteUpload(h, buf)
}

func (h *virtualFSHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if (r.Method == "Stat" || r.Method == "Lstat") && strings.HasPrefix(r.Filepath, virtualHandlePrefix) {
		h.server.mu.Lock()
		reader, ok := h.readerHandles[r.Filepath]
		if !ok {
			h.server.mu.Unlock()
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		switch sr := reader.(type) {
		case *virtualSnapshotReader:
			if sr.closed || sr.version == nil || sr.version.revoked {
				h.server.mu.Unlock()
				return nil, sftp.ErrSSHFxFailure
			}
			info := virtualFileInfo{
				name:    sr.name,
				size:    int64(len(sr.version.data)),
				mode:    0o600,
				modTime: time.Unix(sr.version.mtime, 0),
			}
			h.server.mu.Unlock()
			return virtualLister{info}, nil
		case *virtualBufferReader:
			if sr.closed {
				h.server.mu.Unlock()
				return nil, sftp.ErrSSHFxFailure
			}
			info := virtualFileInfo{
				name:    sr.name,
				size:    int64(len(sr.data)),
				mode:    0o600,
				modTime: sr.modTime,
			}
			h.server.mu.Unlock()
			return virtualLister{info}, nil
		default:
			h.server.mu.Unlock()
			return nil, sftp.ErrSSHFxNoSuchFile
		}
	}
	cleaned, kind := classifyVirtualPath(r.Filepath)
	switch r.Method {
	case "Stat", "Lstat":
		switch kind {
		case vpathRootDir:
			return virtualLister{virtualFileInfo{name: "/", mode: os.ModeDir | 0o700, modTime: time.Now()}}, nil
		case vpathMottyDir:
			return virtualLister{virtualFileInfo{name: "motty", mode: os.ModeDir | 0o700, modTime: time.Now()}}, nil
		case vpathCanonical:
			st, ok := h.server.StatInfo()
			if !ok {
				return nil, sftp.ErrSSHFxNoSuchFile
			}
			return virtualLister{virtualFileInfo{
				name:    path.Base(cleaned),
				size:    st.Size,
				mode:    0o600,
				modTime: time.Unix(st.ModTime, 0),
			}}, nil
		case vpathTemp:
			h.server.mu.Lock()
			buf, ok := h.temps[cleaned]
			h.server.mu.Unlock()
			if !ok {
				return nil, sftp.ErrSSHFxNoSuchFile
			}
			return virtualLister{virtualFileInfo{
				name:    path.Base(cleaned),
				size:    int64(len(buf)),
				mode:    0o600,
				modTime: time.Now(),
			}}, nil
		case vpathLock:
			data, modTime, ok := h.server.readLock()
			if !ok {
				return nil, sftp.ErrSSHFxNoSuchFile
			}
			return virtualLister{virtualFileInfo{
				name:    path.Base(cleaned),
				size:    int64(len(data)),
				mode:    0o600,
				modTime: modTime,
			}}, nil
		default:
			return nil, sftp.ErrSSHFxNoSuchFile
		}
	case "List":
		switch kind {
		case vpathRootDir:
			entries := virtualLister{virtualFileInfo{name: "motty", mode: os.ModeDir | 0o700, modTime: time.Now()}}
			return entries, nil
		case vpathMottyDir:
			var entries virtualLister
			if st, ok := h.server.StatInfo(); ok {
				entries = append(entries, virtualFileInfo{
					name:    "backup.mottybak",
					size:    st.Size,
					mode:    0o600,
					modTime: time.Unix(st.ModTime, 0),
				})
			}
			return entries, nil
		default:
			return nil, sftp.ErrSSHFxPermissionDenied
		}
	default:
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

type virtualLockWriter struct {
	handler *virtualFSHandler
	limit   int64
	mu      sync.Mutex
	buf     []byte
}

func (w *virtualLockWriter) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off > w.limit || int64(len(p)) > w.limit-off {
		return 0, sftp.ErrSSHFxFailure
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	end := int(off) + len(p)
	if end > len(w.buf) {
		grown := make([]byte, end)
		copy(grown, w.buf)
		w.buf = grown
	}
	copy(w.buf[off:], p)
	return len(p), nil
}

func (w *virtualLockWriter) Close() error {
	w.mu.Lock()
	data := append([]byte(nil), w.buf...)
	w.mu.Unlock()
	w.handler.server.setLockData(w.handler, data)
	return nil
}

type virtualWriter struct {
	handler *virtualFSHandler
	path    string
	limit   int64

	mu          sync.Mutex
	buf         []byte
	reserved    int64
	closed      bool
	overflow    bool
	transferErr error
}

var _ sftp.TransferError = (*virtualWriter)(nil)

func (w *virtualWriter) TransferError(err error) {
	w.mu.Lock()
	w.transferErr = err
	w.mu.Unlock()
}

func (w *virtualWriter) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off > w.limit || int64(len(p)) > w.limit-off {
		w.mu.Lock()
		w.overflow = true
		w.mu.Unlock()
		return 0, sftp.ErrSSHFxFailure
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.overflow || w.closed {
		return 0, sftp.ErrSSHFxFailure
	}
	end := int(off) + len(p)
	if end > len(w.buf) {
		if end > cap(w.buf) {
			newCap := cap(w.buf) * 2
			if newCap < 32<<10 {
				newCap = 32 << 10
			}
			if newCap < end {
				newCap = end
			}
			if int64(newCap) > w.limit {
				newCap = int(w.limit)
			}
			delta := int64(newCap) - w.reserved
			if delta > 0 {
				s := w.handler.server
				s.mu.Lock()
				if w.handler.inFlightBytes+w.handler.tempsBytes+delta > s.maxSessionTempBytes || s.tempBytes+delta > s.maxTempBytes {
					s.mu.Unlock()
					w.overflow = true
					return 0, sftp.ErrSSHFxFailure
				}
				w.handler.inFlightBytes += delta
				s.tempBytes += delta
				s.mu.Unlock()
				w.reserved += delta
			}
			grown := make([]byte, end, newCap)
			copy(grown, w.buf)
			w.buf = grown
		} else {
			w.buf = w.buf[:end]
		}
	}
	copy(w.buf[off:], p)
	return len(p), nil
}

func (w *virtualWriter) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	overflow := w.overflow
	transferErr := w.transferErr
	reserved := w.reserved
	w.reserved = 0
	buf := w.buf
	w.buf = nil
	w.mu.Unlock()

	var data []byte
	if !overflow && transferErr == nil && len(buf) > 0 {
		if cap(buf)-len(buf) > 64<<10 {
			data = append([]byte(nil), buf...)
		} else {
			data = buf[:len(buf):len(buf)]
		}
	}

	s := w.handler.server
	s.mu.Lock()
	if w.handler.openWriters > 0 {
		w.handler.openWriters--
	}
	w.handler.inFlightBytes -= reserved
	s.tempBytes -= reserved
	if overflow || transferErr != nil || len(data) == 0 {
		s.mu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	old, replacing := w.handler.temps[w.path]
	if !replacing && len(w.handler.temps) >= maxSessionTempFiles {
		s.mu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	newSessionTempsBytes := w.handler.tempsBytes - int64(len(old)) + int64(len(data))
	newServerTempBytes := s.tempBytes - int64(len(old)) + int64(len(data))
	if w.handler.inFlightBytes+newSessionTempsBytes > s.maxSessionTempBytes || newServerTempBytes > s.maxTempBytes {
		s.mu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	w.handler.temps[w.path] = data
	w.handler.tempsBytes = newSessionTempsBytes
	s.tempBytes = newServerTempBytes
	s.mu.Unlock()
	return nil
}

type virtualLister []os.FileInfo

func (l virtualLister) ListAt(dst []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[offset:])
	if offset+int64(n) >= int64(len(l)) {
		return n, io.EOF
	}
	return n, nil
}

type virtualFileInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
}

func (f virtualFileInfo) Name() string       { return f.name }
func (f virtualFileInfo) Size() int64        { return f.size }
func (f virtualFileInfo) Mode() os.FileMode  { return f.mode }
func (f virtualFileInfo) ModTime() time.Time { return f.modTime }
func (f virtualFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f virtualFileInfo) Sys() any           { return nil }
