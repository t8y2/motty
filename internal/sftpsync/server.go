//go:build !js

package sftpsync

import (
	"bytes"
	"crypto/subtle"
	"encoding/binary"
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
	serverHandshakeTimeout  = 15 * time.Second
	serverKeepAliveIdle     = 30 * time.Second
	serverKeepAliveInterval = 10 * time.Second
	serverKeepAliveCount    = 3
	serverMaxConns          = 16
	serverMaxConnsPerIP     = 4
	serverMaxChansPerConn   = 4
	serverMaxAuthTries      = 6
	maxSessionOpenWriters   = 4
	maxSessionTempFiles     = 4
	maxSessionTempBytes     = MaxBytes
	authRateWindow          = time.Minute
	authSlowThreshold       = 4
	authLockoutThreshold    = 15
	authLockoutDuration     = 30 * time.Second
	authFailsPruneLimit     = 64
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

// Server is an embedded SSH/SFTP server that exposes only a single virtual
// encrypted backup file and rejects all non-SFTP channels and path traversal.
type Server struct {
	config   ServerConfig
	listener net.Listener
	sshCfg   *ssh.ServerConfig

	commitMu sync.Mutex // serializes remote commits & publishes with StageRemoteWrite

	mu              sync.Mutex
	closed          bool
	closedCh        chan struct{}
	data            []byte
	hasData         bool
	mtime           int64 // monotonic Unix seconds
	conns           map[net.Conn]string
	connsPerIP      map[string]int
	authFails       map[string]*authRateEntry
	lockHolder      *virtualFSHandler
	lockSeq         uint64
	lockBaseHasData bool
	lockBaseMtime   int64
	lockData        []byte
	lockModTime     time.Time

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
		config:     config,
		closedCh:   make(chan struct{}),
		conns:      make(map[net.Conn]string),
		connsPerIP: make(map[string]int),
		authFails:  make(map[string]*authRateEntry),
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
			s.data = raw
			s.hasData = true
			s.mtime = info.ModTime().Unix()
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
	if !s.hasData {
		return RemoteStat{}, false
	}
	return RemoteStat{Size: int64(len(s.data)), ModTime: s.mtime}, true
}

// CurrentData returns a copy of the currently published sealed backup and its stat.
func (s *Server) CurrentData() ([]byte, RemoteStat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasData {
		return nil, RemoteStat{}, false
	}
	cp := append([]byte(nil), s.data...)
	return cp, RemoteStat{Size: int64(len(cp)), ModTime: s.mtime}, true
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
	if s.hasData && bytes.Equal(s.data, cp) {
		return nil
	}
	if err := s.persistLocked(cp); err != nil {
		return err
	}
	s.data = cp
	s.hasData = true
	s.bumpMtimeLocked()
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
	if s.lockHolder != nil && time.Since(s.lockModTime) < lockStaleAge {
		return false, nil
	}
	if s.hasData != expectHasData || (expectHasData && s.mtime != expectedMtime) {
		return false, nil
	}
	if s.hasData && bytes.Equal(s.data, cp) {
		return true, nil
	}
	if err := s.persistLocked(cp); err != nil {
		return false, err
	}
	s.data = cp
	s.hasData = true
	s.bumpMtimeLocked()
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
	if now <= s.mtime {
		return s.mtime + 1
	}
	return now
}

func (s *Server) bumpMtimeLocked() {
	s.mtime = s.nextMtimeLocked()
}

func (s *Server) persistLocked(data []byte) error {
	if s.config.StoragePath == "" {
		return nil
	}
	dir := filepath.Dir(s.config.StoragePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sftp-sync-*.tmp")
	if err != nil {
		return err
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
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.config.StoragePath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Server) commitRemoteUpload(h *virtualFSHandler, data []byte) error {
	if len(data) == 0 || int64(len(data)) > MaxBytes {
		return sftp.ErrSSHFxFailure
	}
	var heldSeq uint64
	if h != nil {
		h.mu.Lock()
		heldSeq = h.heldLockSeq
		h.mu.Unlock()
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
	if err := s.persistLocked(cp); err != nil {
		s.mu.Unlock()
		if rollback != nil {
			rollback()
		}
		s.commitMu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	s.data = cp
	s.hasData = true
	s.mtime = nextMtime
	committedStat := RemoteStat{Size: int64(len(cp)), ModTime: s.mtime}
	s.mu.Unlock()
	s.commitMu.Unlock()

	if s.config.OnRemoteWrite != nil {
		s.config.OnRemoteWrite(cp, committedStat)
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
		if s.hasData != s.lockBaseHasData || (s.hasData && s.mtime != s.lockBaseMtime) {
			return false
		}
	}
	return true
}

func (s *Server) tryAcquireLock(h *virtualFSHandler) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if s.lockHolder != nil && time.Since(s.lockModTime) < lockStaleAge {
		s.mu.Unlock()
		return false
	}
	s.lockSeq++
	seq := s.lockSeq
	s.lockHolder = h
	s.lockBaseHasData = s.hasData
	s.lockBaseMtime = s.mtime
	s.lockData = nil
	s.lockModTime = time.Now()
	s.mu.Unlock()

	h.mu.Lock()
	h.heldLockSeq = seq
	h.mu.Unlock()
	return true
}

func (s *Server) setLockData(h *virtualFSHandler, data []byte) {
	s.mu.Lock()
	if s.lockHolder == h {
		s.lockData = append([]byte(nil), data...)
	}
	s.mu.Unlock()
}

func (s *Server) releaseLock(h *virtualFSHandler) {
	s.mu.Lock()
	if s.lockHolder == h {
		s.lockHolder = nil
		s.lockBaseHasData = false
		s.lockBaseMtime = 0
		s.lockData = nil
		s.lockModTime = time.Time{}
	}
	s.mu.Unlock()
	if h != nil {
		h.mu.Lock()
		h.heldLockSeq = 0
		h.mu.Unlock()
	}
}

func (s *Server) releaseSessionLocks(h *virtualFSHandler) {
	s.releaseLock(h)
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
			defer s.releaseSessionLocks(handler)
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

	mu            sync.Mutex
	temps         map[string][]byte // per-session in-memory temp buffers
	tempsBytes    int64
	openWriters   int
	inFlightBytes int64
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
		server: server,
		temps:  make(map[string][]byte),
	}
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
	_, kind := classifyVirtualPath(r.Filepath)
	switch kind {
	case vpathCanonical:
		data, _, ok := h.server.CurrentData()
		if !ok {
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		return bytes.NewReader(data), nil
	case vpathLock:
		data, _, ok := h.server.readLock()
		if !ok {
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		return bytes.NewReader(data), nil
	default:
		return nil, sftp.ErrSSHFxNoSuchFile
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
	h.mu.Lock()
	if h.openWriters >= maxSessionOpenWriters {
		h.mu.Unlock()
		return nil, sftp.ErrSSHFxFailure
	}
	h.openWriters++
	h.mu.Unlock()
	return &virtualWriter{
		handler: h,
		path:    cleaned,
		limit:   MaxBytes,
	}, nil
}

func (h *virtualFSHandler) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Setstat":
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
		h.mu.Lock()
		if old, ok := h.temps[cleaned]; ok {
			h.tempsBytes -= int64(len(old))
			delete(h.temps, cleaned)
		}
		h.mu.Unlock()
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
	h.mu.Lock()
	buf, ok := h.temps[srcPath]
	if ok {
		h.tempsBytes -= int64(len(buf))
		delete(h.temps, srcPath)
	}
	h.mu.Unlock()
	if !ok {
		return sftp.ErrSSHFxNoSuchFile
	}
	return h.server.commitRemoteUpload(h, buf)
}

func (h *virtualFSHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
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
			h.mu.Lock()
			buf, ok := h.temps[cleaned]
			h.mu.Unlock()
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
				w.handler.mu.Lock()
				if w.handler.inFlightBytes+w.handler.tempsBytes+delta > maxSessionTempBytes {
					w.handler.mu.Unlock()
					w.overflow = true
					return 0, sftp.ErrSSHFxFailure
				}
				w.handler.inFlightBytes += delta
				w.handler.mu.Unlock()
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
	data := append([]byte(nil), w.buf...)
	w.buf = nil
	w.mu.Unlock()

	w.handler.mu.Lock()
	if w.handler.openWriters > 0 {
		w.handler.openWriters--
	}
	w.handler.inFlightBytes -= reserved
	if overflow || transferErr != nil || len(data) == 0 {
		w.handler.mu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	old, replacing := w.handler.temps[w.path]
	if !replacing && len(w.handler.temps) >= maxSessionTempFiles {
		w.handler.mu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	newTempsBytes := w.handler.tempsBytes - int64(len(old)) + int64(len(data))
	if w.handler.inFlightBytes+newTempsBytes > maxSessionTempBytes {
		w.handler.mu.Unlock()
		return sftp.ErrSSHFxFailure
	}
	w.handler.temps[w.path] = data
	w.handler.tempsBytes = newTempsBytes
	w.handler.mu.Unlock()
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
