package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/appconfig"
	"motty/internal/backup"
	"motty/internal/buildinfo"
	"motty/internal/configstore"
	"motty/internal/sftpsync"
	"motty/internal/vault"
	"motty/internal/workbench"
)

const (
	relaySFTPServerHostKeySecret          = "sftpsync:hostkey"
	relaySFTPServerPasswordSecret         = "sftpsync:server_password"
	relaySFTPServerSnapshotPasswordSecret = "sftpsync:snapshot_password"
	relayBackupPasswordSecret             = "backup:password"
	relaySFTPServerStorageFile            = "sftp-sync-server.mottybak"
	relaySFTPServerPendingDir             = "sftp-sync-pending"
	relayKindDeviceSetting                = "device-setting"
	relaySyncRecordID                     = "sync"
	relaySyncExcludedRecordID             = "sync_excluded"
	relaySFTPServerRecordID               = "sftp_sync_server"
	relaySFTPPublishDelay                 = 2 * time.Second
	relayMergeRetryBaseDefault            = 2 * time.Second
	relayMergeRetryMax                    = 30 * time.Second
	relayMaxQueuedMerges                  = 32
	relayTombstoneKeep                    = 30 * 24 * time.Hour
)

var (
	errRelaySnapshotRecovery   = errors.New("cannot decrypt existing shared snapshot with current backup password; original file preserved to protect unsynced peer data — restore the previous backup password to unlock and re-seal it, or remove sftp-sync-server.mottybak after backing up")
	errRelaySnapshotUnreadable = errors.New("cannot read existing shared snapshot; original file preserved and sync paused — fix file permissions/size or back up and remove sftp-sync-server.mottybak to recover")
)

type relaySavedSFTPServer struct {
	Enabled        bool   `json:"enabled,omitempty"`
	ListenAddr     string `json:"listen_addr,omitempty"`
	User           string `json:"user,omitempty"`
	AuthorizedKeys string `json:"authorized_keys,omitempty"`
}

func (cfg relaySavedSFTPServer) normalized() relaySavedSFTPServer {
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	cfg.User = strings.TrimSpace(cfg.User)
	cfg.AuthorizedKeys = strings.TrimSpace(cfg.AuthorizedKeys)
	return cfg
}

func (cfg relaySavedSFTPServer) effectiveUser() string {
	if cfg.User != "" {
		return cfg.User
	}
	return sftpsync.DefaultUser
}

type relaySFTPServerStatus struct {
	Enabled           bool   `json:"enabled"`
	Running           bool   `json:"running"`
	ListenAddr        string `json:"listen_addr,omitempty"`
	DisplayAddr       string `json:"display_addr,omitempty"`
	CopyAddr          string `json:"copy_addr,omitempty"`
	DefaultListenAddr string `json:"default_listen_addr,omitempty"`
	User              string `json:"user,omitempty"`
	Fingerprint       string `json:"fingerprint,omitempty"`
	Err               string `json:"err,omitempty"`
	LastSync          string `json:"last_sync,omitempty"`
	Revision          uint64 `json:"revision"`
	ServerEpoch       string `json:"server_epoch,omitempty"`
}

type relaySFTPRuntimeKey struct {
	listenAddr         string
	user               string
	passwordHash       [32]byte
	hasPassword        bool
	authorizedKeys     string
	backupPasswordHash [32]byte
	hostKeyFingerprint string
}

// relaySFTPServer runs Motty's embedded single-file SFTP sync server directly
// inside motty-relay so desktop Motty clients can sync with the relay's
// /data/config.db, vault, and known_hosts even when no browser tab is open.
type relaySFTPServer struct {
	dataDir        string
	knownHostsPath string
	store          *configstore.Store
	vaultReader    *relayVault
	token          string
	serverEpoch    string
	spool          *sftpsync.PendingSpool

	// Optional test overrides; zero uses production defaults.
	maxQueuedMerges int
	mergeRetryBase  time.Duration
	mergeHook       func(data []byte) error

	// reconcileMu serializes Reconcile() calls so concurrent HTTP requests
	// never race to bind the same port or generate duplicate host keys.
	reconcileMu sync.Mutex
	// ioMu serializes store/vault/known_hosts merge and publish operations so an
	// old generation goroutine can never race a new generation's vault writes.
	ioMu    sync.Mutex
	workers sync.WaitGroup

	mu                   sync.Mutex
	server               *sftpsync.Server
	generation           uint64
	enabled              bool
	running              bool
	listenAddr           string
	displayAddr          string
	copyAddr             string
	user                 string
	fingerprint          string
	errMsg               string
	lastSync             time.Time
	revision             uint64
	runtimeKey           relaySFTPRuntimeKey
	lastSnapshotPassword string
	snapshotLocked       bool

	mergeQueue      []sftpsync.PendingUpload
	stagingCount    int
	merging         bool
	mergeRetryTimer *time.Timer
	mergeRetryDelay time.Duration
	pendingPublish  bool
	publishing      bool
	publishAgain    bool
	publishTimer    *time.Timer
	mergedHostIDs   map[string]string
}

func newRelaySFTPServer(dataDir, knownHostsPath string, store *configstore.Store, vaultReader *relayVault, token string) *relaySFTPServer {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return &relaySFTPServer{
		dataDir:        dataDir,
		knownHostsPath: knownHostsPath,
		store:          store,
		vaultReader:    vaultReader,
		token:          token,
		serverEpoch:    hex.EncodeToString(raw[:]),
		spool:          sftpsync.NewPendingSpool(filepath.Join(dataDir, relaySFTPServerPendingDir)),
	}
}

func (r *relaySFTPServer) maxQueued() int {
	if r.maxQueuedMerges > 0 {
		return r.maxQueuedMerges
	}
	return relayMaxQueuedMerges
}

func (r *relaySFTPServer) retryBaseDelay() time.Duration {
	if r.mergeRetryBase > 0 {
		return r.mergeRetryBase
	}
	return relayMergeRetryBaseDefault
}

func registerRelaySFTPServer(mux *http.ServeMux, srv *relaySFTPServer) {
	mux.HandleFunc("/sftp-server/status", srv.serveStatus)
	mux.HandleFunc("/sftp-server/reconcile", srv.serveReconcile)
	mux.HandleFunc("/mcp/agent-hosts", srv.serveAgentHosts)
}

func (r *relaySFTPServer) serveStatus(w http.ResponseWriter, req *http.Request) {
	if !authorize(w, req, r.token) {
		return
	}
	if req.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeStateJSON(w, r.Status())
}

func (r *relaySFTPServer) serveReconcile(w http.ResponseWriter, req *http.Request) {
	if !authorize(w, req, r.token) {
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Reconcile()
	w.Header().Set("Cache-Control", "no-store")
	writeStateJSON(w, r.Status())
}

func (r *relaySFTPServer) Status() relaySFTPServerStatus {
	r.mu.Lock()
	st := relaySFTPServerStatus{
		Enabled:           r.enabled,
		Running:           r.running,
		ListenAddr:        r.listenAddr,
		DisplayAddr:       r.displayAddr,
		CopyAddr:          r.copyAddr,
		DefaultListenAddr: relayDefaultSFTPListenAddr(),
		User:              r.user,
		Fingerprint:       r.fingerprint,
		Err:               r.errMsg,
		Revision:          r.revision,
		ServerEpoch:       r.serverEpoch,
	}
	if !r.lastSync.IsZero() {
		st.LastSync = r.lastSync.UTC().Format(time.RFC3339)
	}
	r.mu.Unlock()
	return st
}

func (r *relaySFTPServer) Close() {
	r.reconcileMu.Lock()
	r.stop()
	r.reconcileMu.Unlock()
	r.workers.Wait()
}

func (r *relaySFTPServer) stop() {
	r.mu.Lock()
	srv := r.server
	r.server = nil
	r.generation++
	r.running = false
	r.listenAddr = ""
	r.displayAddr = ""
	r.copyAddr = ""
	r.runtimeKey = relaySFTPRuntimeKey{}
	r.snapshotLocked = false
	r.mergeQueue = nil
	r.stagingCount = 0
	r.merging = false
	r.mergeRetryDelay = 0
	if r.mergeRetryTimer != nil {
		r.mergeRetryTimer.Stop()
		r.mergeRetryTimer = nil
	}
	r.pendingPublish = false
	r.publishing = false
	r.publishAgain = false
	if r.publishTimer != nil {
		r.publishTimer.Stop()
		r.publishTimer = nil
	}
	r.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (r *relaySFTPServer) loadSavedConfig() (relaySavedSFTPServer, error) {
	entries, _, err := r.store.Load()
	if err != nil {
		return relaySavedSFTPServer{}, err
	}
	for _, entry := range entries {
		if entry.Kind != relayKindDeviceSetting || entry.ID != relaySFTPServerRecordID {
			continue
		}
		var envelope struct {
			Data json.RawMessage `json:"d"`
		}
		if err := json.Unmarshal(entry.Payload, &envelope); err != nil {
			return relaySavedSFTPServer{}, err
		}
		if len(envelope.Data) == 0 {
			return relaySavedSFTPServer{}, nil
		}
		var cfg relaySavedSFTPServer
		if err := json.Unmarshal(envelope.Data, &cfg); err != nil {
			return relaySavedSFTPServer{}, err
		}
		return cfg.normalized(), nil
	}
	return relaySavedSFTPServer{}, nil
}

func (r *relaySFTPServer) openVault() (*vault.Vault, error) {
	path := filepath.Join(r.dataDir, "vault.json")
	keys := vault.FileKeystore{Path: filepath.Join(r.dataDir, "vault.key")}
	opened, err := vault.Open(path, keys)
	if err != nil {
		return nil, err
	}
	opened.SetStamper(func() (string, error) {
		stamp, err := r.store.NextStamp()
		return string(stamp), err
	})
	return opened, nil
}

// Reconcile starts, updates, or stops the embedded SFTP sync server to match
// the persisted configuration and vault secrets in dataDir.
func (r *relaySFTPServer) Reconcile() {
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()

	cfg, err := r.loadSavedConfig()
	if err != nil {
		r.stop()
		r.mu.Lock()
		r.errMsg = err.Error()
		r.mu.Unlock()
		return
	}
	r.mu.Lock()
	r.enabled = cfg.Enabled
	r.user = cfg.effectiveUser()
	r.mu.Unlock()
	if !cfg.Enabled {
		r.mu.Lock()
		r.errMsg = ""
		r.mu.Unlock()
		r.stop()
		_ = r.reconcileRelayAgentHosts()
		return
	}

	fail := func(msg string) {
		r.stop()
		r.mu.Lock()
		r.enabled = true
		r.errMsg = msg
		r.mu.Unlock()
	}

	opened, err := r.openVault()
	if err != nil {
		fail(err.Error())
		return
	}
	if opened.NeedsConversion() {
		fail("vault requires conversion before SFTP sync can start")
		return
	}
	if err := opened.Prepare(); err != nil {
		fail(err.Error())
		return
	}

	backupPW, hasBackupPW, err := opened.Get(relayBackupPasswordSecret)
	if err != nil {
		fail(err.Error())
		return
	}
	if !hasBackupPW || backupPW == "" {
		fail("backup password is required")
		return
	}

	loginPW, hasLoginPW, err := opened.Get(relaySFTPServerPasswordSecret)
	if err != nil {
		fail(err.Error())
		return
	}
	var authKeys []ssh.PublicKey
	if cfg.AuthorizedKeys != "" {
		authKeys, err = sftpsync.ParseAuthorizedKeys(cfg.AuthorizedKeys)
		if err != nil {
			fail(err.Error())
			return
		}
	}
	if (!hasLoginPW || loginPW == "") && len(authKeys) == 0 {
		fail("configure a login password or authorized SSH public key")
		return
	}

	hostKeyPEM, hasHostKey, err := opened.Get(relaySFTPServerHostKeySecret)
	if err != nil {
		fail(err.Error())
		return
	}
	var hostKey ssh.Signer
	if hasHostKey && hostKeyPEM != "" {
		hostKey, err = sftpsync.ParseHostKey(hostKeyPEM)
		if err != nil {
			fail(err.Error())
			return
		}
	} else {
		hostKeyPEM, hostKey, err = sftpsync.GenerateHostKey()
		if err != nil {
			fail(err.Error())
			return
		}
		if err := opened.Set(relaySFTPServerHostKeySecret, hostKeyPEM); err != nil {
			fail(err.Error())
			return
		}
		if r.vaultReader != nil {
			r.vaultReader.invalidate()
		}
	}

	listenAddr := cfg.ListenAddr
	if listenAddr == "" {
		listenAddr = relayDefaultSFTPListenAddr()
	}
	user := cfg.effectiveUser()
	fp := ssh.FingerprintSHA256(hostKey.PublicKey())
	key := relaySFTPRuntimeKey{
		listenAddr:         listenAddr,
		user:               user,
		hasPassword:        hasLoginPW && loginPW != "",
		authorizedKeys:     cfg.AuthorizedKeys,
		backupPasswordHash: sha256.Sum256([]byte(backupPW)),
		hostKeyFingerprint: fp,
	}
	if key.hasPassword {
		key.passwordHash = sha256.Sum256([]byte(loginPW))
	}

	r.mu.Lock()
	alreadySame := r.running && r.server != nil && r.runtimeKey == key
	sameGen := r.generation
	hasPending := len(r.mergeQueue) > 0
	r.mu.Unlock()
	if alreadySame {
		if hasPending {
			r.kickMergeWorker(sameGen)
		}
		return
	}

	r.stop()

	pending, err := r.spool.Load()
	if err != nil {
		fail(err.Error())
		return
	}

	r.mu.Lock()
	r.generation++
	gen := r.generation
	r.mergeQueue = pending
	r.mu.Unlock()

	storagePath := filepath.Join(r.dataDir, relaySFTPServerStorageFile)
	srv, err := sftpsync.StartServer(sftpsync.ServerConfig{
		ListenAddr:     listenAddr,
		User:           user,
		Password:       loginPW,
		AuthorizedKeys: authKeys,
		HostKey:        hostKey,
		StoragePath:    storagePath,
		ValidateUpload: relayValidateBackupHeader,
		StageRemoteWrite: func(data []byte, stat sftpsync.RemoteStat) (func(), error) {
			return r.stageRemoteMerge(gen, data, stat)
		},
		OnRemoteWrite: func(_ []byte, _ sftpsync.RemoteStat) {
			r.kickMergeWorker(gen)
		},
	})
	if err != nil {
		if errors.Is(err, sftpsync.ErrSnapshotUnreadable) {
			fail(errRelaySnapshotUnreadable.Error() + ": " + err.Error())
		} else {
			fail(err.Error())
		}
		return
	}

	actualAddr := srv.Addr()
	displayAddr, copyAddr := relayFormatDisplayAddrs(listenAddr, actualAddr)
	r.mu.Lock()
	if gen != r.generation {
		r.mu.Unlock()
		_ = srv.Close()
		return
	}
	r.server = srv
	r.enabled = true
	r.running = true
	r.listenAddr = actualAddr
	r.displayAddr = displayAddr
	r.copyAddr = copyAddr
	r.user = user
	r.fingerprint = fp
	r.errMsg = ""
	r.runtimeKey = key
	needDrain := len(r.mergeQueue) > 0
	if needDrain {
		r.pendingPublish = true
		r.snapshotLocked = false
	} else if existing, _, ok := srv.CurrentData(); ok && len(existing) > 0 {
		// Hold off remote uploads until publishSnapshot verifies/migrates the
		// existing snapshot so an unreadable snapshot cannot be overwritten by
		// a peer upload before password recovery.
		r.snapshotLocked = true
	} else {
		r.snapshotLocked = false
	}
	r.mu.Unlock()

	log.Printf("sftp sync server listening on %s (user=%s, %s)", actualAddr, user, fp)
	if err := r.reconcileRelayAgentHosts(); err != nil {
		log.Printf("sftp sync server: update agent_hosts: %v", err)
	}
	if needDrain {
		r.kickMergeWorker(gen)
		return
	}
	r.workers.Add(1)
	go func() {
		defer r.workers.Done()
		r.publishNow(gen)
	}()
}

// stageRemoteMerge durably persists an incoming upload to the pending spool
// BEFORE the SFTP server acknowledges it, applying backpressure when the queue
// is full so previously acknowledged snapshots are never dropped.
func (r *relaySFTPServer) stageRemoteMerge(gen uint64, data []byte, stat sftpsync.RemoteStat) (func(), error) {
	r.mu.Lock()
	if gen != r.generation {
		r.mu.Unlock()
		return nil, sftpsync.ErrServerClosed
	}
	if r.snapshotLocked {
		r.mu.Unlock()
		return nil, sftpsync.ErrSnapshotRecovery
	}
	if len(r.mergeQueue)+r.stagingCount >= r.maxQueued() {
		r.mu.Unlock()
		return nil, sftpsync.ErrMergeQueueFull
	}
	r.stagingCount++
	r.mu.Unlock()

	item, removeFile, err := r.spool.Stage(data, stat)

	r.mu.Lock()
	r.stagingCount--
	if err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if gen != r.generation || r.snapshotLocked {
		locked := gen == r.generation && r.snapshotLocked
		r.mu.Unlock()
		if removeFile != nil {
			removeFile()
		}
		if locked {
			return nil, sftpsync.ErrSnapshotRecovery
		}
		return nil, sftpsync.ErrServerClosed
	}
	r.mergeQueue = append(r.mergeQueue, item)
	r.mu.Unlock()

	rollback := func() {
		r.mu.Lock()
		if gen == r.generation {
			for i := len(r.mergeQueue) - 1; i >= 0; i-- {
				if r.mergeQueue[i].Path == item.Path {
					r.mergeQueue = append(r.mergeQueue[:i], r.mergeQueue[i+1:]...)
					break
				}
			}
		}
		r.mu.Unlock()
		if removeFile != nil {
			removeFile()
		}
	}
	return rollback, nil
}

func (r *relaySFTPServer) kickMergeWorker(gen uint64) {
	r.mu.Lock()
	if gen != r.generation || !r.running || r.server == nil || len(r.mergeQueue) == 0 {
		r.mu.Unlock()
		return
	}
	if r.mergeRetryTimer != nil {
		r.mergeRetryTimer.Stop()
		r.mergeRetryTimer = nil
	}
	if r.merging || r.publishing {
		r.mu.Unlock()
		return
	}
	r.merging = true
	r.workers.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.workers.Done()
		r.drainMerges(gen)
	}()
}

func (r *relaySFTPServer) scheduleMergeRetryLocked(gen uint64) {
	if r.mergeRetryTimer != nil || !r.running || r.server == nil || len(r.mergeQueue) == 0 {
		return
	}
	delay := r.mergeRetryDelay
	if delay <= 0 {
		delay = r.retryBaseDelay()
	} else {
		delay *= 2
		if delay > relayMergeRetryMax {
			delay = relayMergeRetryMax
		}
	}
	r.mergeRetryDelay = delay
	r.mergeRetryTimer = time.AfterFunc(delay, func() {
		r.mu.Lock()
		r.mergeRetryTimer = nil
		if gen != r.generation || !r.running || r.server == nil || len(r.mergeQueue) == 0 || r.merging || r.publishing {
			r.mu.Unlock()
			return
		}
		r.merging = true
		r.workers.Add(1)
		r.mu.Unlock()
		defer r.workers.Done()
		r.drainMerges(gen)
	})
}

func (r *relaySFTPServer) drainMerges(gen uint64) {
	for {
		r.mu.Lock()
		if gen != r.generation {
			// A newer generation owns merging/publishing flags now; never touch them.
			r.mu.Unlock()
			return
		}
		if !r.running || r.server == nil {
			r.merging = false
			r.mu.Unlock()
			return
		}
		if len(r.mergeQueue) == 0 {
			r.merging = false
			r.mergeRetryDelay = 0
			needPub := r.pendingPublish || r.publishAgain
			r.pendingPublish = false
			r.publishAgain = false
			if needPub && !r.publishing {
				r.publishing = true
				r.mu.Unlock()
				r.runPublishLocked(gen)
				return
			}
			r.mu.Unlock()
			return
		}
		// Peek the head item without dequeuing until merge succeeds so failed
		// merges stay queued and recoverable across retries and restarts.
		item := r.mergeQueue[0]
		srv := r.server
		r.mu.Unlock()

		payload, readErr := r.spool.Read(item)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				r.mu.Lock()
				if gen == r.generation && len(r.mergeQueue) > 0 && r.mergeQueue[0].Path == item.Path {
					r.mergeQueue = r.mergeQueue[1:]
				}
				r.mu.Unlock()
				continue
			}
			log.Printf("sftp sync server: read pending upload failed: %v", readErr)
			r.mu.Lock()
			if gen == r.generation {
				r.merging = false
				r.errMsg = readErr.Error()
				r.scheduleMergeRetryLocked(gen)
			}
			r.mu.Unlock()
			return
		}

		if err := r.mergeAndRepublish(gen, srv, payload, true, item.Stat.ModTime); err != nil {
			if errors.Is(err, sftpsync.ErrServerClosed) {
				// Generation changed or server stopped mid-merge; keep the
				// spool file intact so the new generation recovers it.
				r.mu.Lock()
				if gen == r.generation {
					r.merging = false
				}
				r.mu.Unlock()
				return
			}
			if errors.Is(err, backup.ErrNotBackup) || errors.Is(err, backup.ErrTooLarge) {
				// Permanently malformed payload that can never decrypt under
				// any password: record the error and remove it so it cannot
				// wedge subsequent valid uploads.
				log.Printf("sftp sync server: discarding corrupt upload: %v", err)
				r.mu.Lock()
				owned := gen == r.generation
				if owned {
					r.errMsg = err.Error()
					if len(r.mergeQueue) > 0 && r.mergeQueue[0].Path == item.Path {
						r.mergeQueue = r.mergeQueue[1:]
					}
				}
				r.mu.Unlock()
				if owned {
					_ = r.spool.Remove(item)
				}
				continue
			}
			log.Printf("sftp sync server: merge failed (will retry): %v", err)
			r.mu.Lock()
			if gen == r.generation {
				r.merging = false
				r.errMsg = err.Error()
				r.scheduleMergeRetryLocked(gen)
			}
			r.mu.Unlock()
			return
		}

		r.mu.Lock()
		owned := gen == r.generation
		if owned {
			if len(r.mergeQueue) > 0 && r.mergeQueue[0].Path == item.Path {
				r.mergeQueue = r.mergeQueue[1:]
			}
			r.mergeRetryDelay = 0
		}
		r.mu.Unlock()
		if owned {
			_ = r.spool.Remove(item)
		}
	}
}

// OnGrantsChange mirrors explicit browser MCP grant edits (committed to
// web.mcp.grants via /state/commit) through the shared exclusion policy into
// both web.mcp.grants and local["state"] so Web MCP and standalone mcp-serve
// always observe the exact same authorized host set.
func (r *relaySFTPServer) OnGrantsChange() {
	if err := r.reconcileWebGrants(true); err != nil {
		log.Printf("sftp sync server: sync web grants: %v", err)
	}
}

// OnStateChange is called after browser mutations commit to the relay's SQLite
// store: it keeps local MCP agent_hosts aligned with updated hosts or sync
// settings and debounces publishing the updated snapshot.
func (r *relaySFTPServer) OnStateChange() {
	if err := r.reconcileRelayAgentHosts(); err != nil {
		log.Printf("sftp sync server: reconcile agent_hosts on state change: %v", err)
	}
	r.SchedulePublish()
}

// SchedulePublish debounces local relay mutations (from the browser UI) and
// publishes the updated encrypted snapshot to the embedded SFTP server.
func (r *relaySFTPServer) SchedulePublish() {
	r.mu.Lock()
	if !r.running || r.server == nil {
		r.mu.Unlock()
		return
	}
	if r.merging || len(r.mergeQueue) > 0 {
		r.pendingPublish = true
		gen := r.generation
		shouldKick := !r.merging && !r.publishing && len(r.mergeQueue) > 0
		r.mu.Unlock()
		if shouldKick {
			r.kickMergeWorker(gen)
		}
		return
	}
	if r.publishing {
		r.publishAgain = true
		r.mu.Unlock()
		return
	}
	if r.publishTimer != nil {
		r.mu.Unlock()
		return
	}
	gen := r.generation
	r.publishTimer = time.AfterFunc(relaySFTPPublishDelay, func() {
		r.mu.Lock()
		r.publishTimer = nil
		if gen != r.generation {
			r.mu.Unlock()
			return
		}
		r.workers.Add(1)
		r.mu.Unlock()
		defer r.workers.Done()
		r.publishNow(gen)
	})
	r.mu.Unlock()
}

func (r *relaySFTPServer) publishNow(gen uint64) {
	r.mu.Lock()
	if gen != r.generation || !r.running || r.server == nil {
		r.mu.Unlock()
		return
	}
	if r.merging || len(r.mergeQueue) > 0 {
		r.pendingPublish = true
		r.mu.Unlock()
		return
	}
	if r.publishing {
		r.publishAgain = true
		r.mu.Unlock()
		return
	}
	r.publishing = true
	r.publishAgain = false
	r.pendingPublish = false
	r.mu.Unlock()
	r.runPublishLocked(gen)
}

func (r *relaySFTPServer) runPublishLocked(gen uint64) {
	for {
		r.mu.Lock()
		if gen != r.generation {
			// A newer generation owns merging/publishing flags now; never touch them.
			r.mu.Unlock()
			return
		}
		if !r.running || r.server == nil {
			r.publishing = false
			r.mu.Unlock()
			return
		}
		srv := r.server
		r.mu.Unlock()

		existingBytes, existingStat, hasExisting := srv.CurrentData()
		deferred, err := r.publishSnapshot(gen, srv, existingBytes, hasExisting, existingStat.ModTime)
		if err != nil {
			log.Printf("sftp sync server: publish failed: %v", err)
			r.mu.Lock()
			if gen == r.generation {
				r.errMsg = err.Error()
			}
			r.mu.Unlock()
		}

		r.mu.Lock()
		if gen != r.generation {
			r.mu.Unlock()
			return
		}
		if len(r.mergeQueue) > 0 {
			r.publishing = false
			r.merging = true
			r.mu.Unlock()
			r.drainMerges(gen)
			return
		}
		if deferred {
			// PublishIfMatch backed off because a peer currently holds the
			// commit lock or bumped the snapshot; avoid spinning Argon2id in a
			// tight loop and retry shortly if no OnRemoteWrite arrives first.
			r.publishing = false
			r.pendingPublish = false
			r.publishAgain = false
			if r.publishTimer == nil {
				r.publishTimer = time.AfterFunc(250*time.Millisecond, func() {
					r.mu.Lock()
					r.publishTimer = nil
					if gen != r.generation {
						r.mu.Unlock()
						return
					}
					r.workers.Add(1)
					r.mu.Unlock()
					defer r.workers.Done()
					r.publishNow(gen)
				})
			}
			r.mu.Unlock()
			return
		}
		if r.publishAgain || r.pendingPublish {
			r.publishAgain = false
			r.pendingPublish = false
			r.mu.Unlock()
			continue
		}
		r.publishing = false
		r.mu.Unlock()
		return
	}
}

func (r *relaySFTPServer) openPreparedVault() (*vault.Vault, error) {
	opened, err := r.openVault()
	if err != nil {
		return nil, err
	}
	if opened.NeedsConversion() {
		return nil, vault.ErrNeedsConversion
	}
	if err := opened.Prepare(); err != nil {
		return nil, err
	}
	return opened, nil
}

func (r *relaySFTPServer) currentBackupPassword() (string, *vault.Vault, error) {
	opened, err := r.openPreparedVault()
	if err != nil {
		return "", nil, err
	}
	pw, found, err := opened.Get(relayBackupPasswordSecret)
	if err != nil {
		return "", nil, err
	}
	if !found || pw == "" {
		return "", nil, errors.New("backup password is required")
	}
	return pw, opened, nil
}

func (r *relaySFTPServer) snapshotFallbackPasswords(opened *vault.Vault, currentPW string) []string {
	var out []string
	add := func(pw string) {
		if pw == "" || pw == currentPW {
			return
		}
		for _, existing := range out {
			if existing == pw {
				return
			}
		}
		out = append(out, pw)
	}
	r.mu.Lock()
	memPW := r.lastSnapshotPassword
	r.mu.Unlock()
	add(memPW)
	if opened != nil {
		if stored, found, err := opened.Get(relaySFTPServerSnapshotPasswordSecret); err == nil && found {
			add(stored)
		}
	}
	return out
}

func (r *relaySFTPServer) recordSnapshotPassword(opened *vault.Vault, pw string) {
	if pw == "" {
		return
	}
	r.mu.Lock()
	r.lastSnapshotPassword = pw
	r.mu.Unlock()
	if opened == nil {
		var err error
		opened, err = r.openPreparedVault()
		if err != nil {
			return
		}
	}
	if existing, found, err := opened.Get(relaySFTPServerSnapshotPasswordSecret); err == nil && (!found || existing != pw) {
		if err := opened.Set(relaySFTPServerSnapshotPasswordSecret, pw); err == nil && r.vaultReader != nil {
			r.vaultReader.invalidate()
		}
	}
}

func (r *relaySFTPServer) mergeAndRepublish(gen uint64, srv *sftpsync.Server, payload []byte, expectHas bool, expectMtime int64) error {
	r.ioMu.Lock()
	defer r.ioMu.Unlock()

	r.mu.Lock()
	stale := gen != r.generation
	r.mu.Unlock()
	if stale {
		return sftpsync.ErrServerClosed
	}

	if r.mergeHook != nil {
		if err := r.mergeHook(payload); err != nil {
			return err
		}
	}
	backupPW, _, err := r.currentBackupPassword()
	if err != nil {
		return err
	}
	remote, err := backup.Open(payload, backupPW)
	if err != nil {
		return err
	}
	upload, changed, err := r.mergeDocument(remote, false, false)
	if err != nil {
		return err
	}
	if upload != nil {
		sealed, err := backup.Seal(*upload, backupPW)
		if err != nil {
			return err
		}
		applied, err := srv.PublishIfMatch(expectHas, expectMtime, sealed)
		if err != nil && !errors.Is(err, sftpsync.ErrServerClosed) {
			return err
		}
		if applied && err == nil {
			r.recordSnapshotPassword(nil, backupPW)
		} else if !applied && err == nil {
			r.mu.Lock()
			if gen == r.generation {
				r.pendingPublish = true
			}
			r.mu.Unlock()
		}
	} else {
		r.recordSnapshotPassword(nil, backupPW)
	}
	r.mu.Lock()
	if gen == r.generation {
		r.errMsg = ""
		r.lastSync = time.Now().UTC()
		if changed {
			r.revision++
		}
	}
	r.mu.Unlock()
	return nil
}

func (r *relaySFTPServer) publishSnapshot(gen uint64, srv *sftpsync.Server, existingBytes []byte, hasExisting bool, expectMtime int64) (deferred bool, err error) {
	r.ioMu.Lock()
	defer r.ioMu.Unlock()

	r.mu.Lock()
	stale := gen != r.generation
	r.mu.Unlock()
	if stale {
		return false, nil
	}

	backupPW, opened, err := r.currentBackupPassword()
	if err != nil {
		return false, err
	}
	pwHash := sha256.Sum256([]byte(backupPW))
	prevPasswords := r.snapshotFallbackPasswords(opened, backupPW)

	var existing backup.Document
	var rotatedFromPrev bool
	missing := !hasExisting || len(existingBytes) == 0
	if !missing {
		existing, err = backup.Open(existingBytes, backupPW)
		if err != nil {
			if errors.Is(err, backup.ErrWrongPassword) {
				for _, prevPW := range prevPasswords {
					if doc, prevErr := backup.Open(existingBytes, prevPW); prevErr == nil {
						existing, err, rotatedFromPrev = doc, nil, true
						break
					}
				}
				if err != nil {
					// Cannot decrypt the existing shared snapshot under either
					// the current backup password or the previously recorded
					// snapshot password. Keep remote uploads locked out and
					// preserve the original file untouched so unsynced peer
					// data (closed categories / newer format) is never
					// overwritten.
					r.mu.Lock()
					if gen == r.generation {
						r.snapshotLocked = true
					}
					r.mu.Unlock()
					return false, errRelaySnapshotRecovery
				}
			} else {
				return false, err
			}
		} else if existing.Format <= appconfig.ConfigFormat {
			r.recordSnapshotPassword(opened, backupPW)
		}
	}
	if !missing && existing.Format > appconfig.ConfigFormat {
		// Never re-seal or overwrite a snapshot written by a newer Motty format
		// (even when every sync category is turned off and the backup password
		// changed): keep uploads locked out and preserve the file intact.
		r.mu.Lock()
		if gen == r.generation {
			r.snapshotLocked = true
		}
		r.mu.Unlock()
		return false, backup.ErrTooNew
	}
	if !rotatedFromPrev {
		r.mu.Lock()
		if gen == r.generation {
			r.snapshotLocked = false
		}
		r.mu.Unlock()
	}
	upload, changed, err := r.mergeDocument(existing, missing, rotatedFromPrev)
	if err != nil {
		return false, err
	}
	if upload != nil {
		sealed, err := backup.Seal(*upload, backupPW)
		if err != nil {
			return false, err
		}
		applied, err := srv.PublishIfMatch(hasExisting, expectMtime, sealed)
		if err != nil && !errors.Is(err, sftpsync.ErrServerClosed) {
			return false, err
		}
		if applied && err == nil {
			r.recordSnapshotPassword(nil, backupPW)
			r.mu.Lock()
			if gen == r.generation {
				r.snapshotLocked = false
			}
			r.mu.Unlock()
		} else if !applied && err == nil {
			deferred = true
		}
	}
	r.mu.Lock()
	if gen == r.generation {
		r.errMsg = ""
		r.lastSync = time.Now().UTC()
		r.runtimeKey.backupPasswordHash = pwHash
		if changed {
			r.revision++
		}
	}
	r.mu.Unlock()
	return deferred, nil
}

func (r *relaySFTPServer) loadSyncScope() (workbench.SyncScope, error) {
	entries, _, err := r.store.Load()
	if err != nil {
		return workbench.SyncScope{}, err
	}
	for _, entry := range entries {
		if entry.Kind != relayKindDeviceSetting || entry.ID != relaySyncExcludedRecordID {
			continue
		}
		var envelope struct {
			Data []string `json:"d"`
		}
		if err := json.Unmarshal(entry.Payload, &envelope); err != nil {
			return workbench.SyncScope{}, err
		}
		return workbench.NewSyncScope(envelope.Data), nil
	}
	return workbench.SyncScope{}, nil
}

func (r *relaySFTPServer) mergeDocument(remote backup.Document, missing, rotatedFromPrev bool) (*backup.Document, bool, error) {
	if remote.Format > appconfig.ConfigFormat {
		return nil, false, backup.ErrTooNew
	}
	scope, err := r.loadSyncScope()
	if err != nil {
		return nil, false, err
	}
	if scope.Empty() {
		if rotatedFromPrev {
			copyDoc := remote
			return &copyDoc, false, nil
		}
		return nil, false, nil
	}
	opened, err := r.openVault()
	if err != nil {
		return nil, false, err
	}
	if opened.NeedsConversion() {
		return nil, false, vault.ErrNeedsConversion
	}
	if err := opened.Prepare(); err != nil {
		return nil, false, err
	}
	if _, err := opened.Export(); err != nil {
		return nil, false, err
	}

	var receivedSecrets []vault.Secret
	var stamps []configstore.Stamp
	for _, secret := range remote.Secrets {
		if workbench.ExcludedFromBackup(secret.Name) {
			continue
		}
		// Always observe stamps (including closed categories) so future local
		// edits outrank anything seen from peers.
		stamps = append(stamps, configstore.Stamp(secret.Stamp))
		if !scope.AllowsSecret(secret.Name) || !r.store.Acceptable(configstore.Stamp(secret.Stamp)) {
			continue
		}
		receivedSecrets = append(receivedSecrets, secret)
	}
	for _, rec := range remote.Records {
		if rec.Kind == relayKindDeviceSetting {
			continue
		}
		if !scope.AllowsRecord(rec.Kind) {
			stamps = append(stamps, rec.Stamp)
		}
	}
	changed := false
	if len(receivedSecrets) > 0 {
		applied, err := opened.Merge(receivedSecrets)
		if err != nil {
			return nil, false, err
		}
		if len(applied) > 0 {
			changed = true
			if r.vaultReader != nil {
				r.vaultReader.invalidate()
			}
		}
	}
	if len(stamps) > 0 {
		if err := r.store.Observe(stamps...); err != nil {
			return nil, false, err
		}
	}

	holdable := scope.FilterRecords(remote.Records)
	res, err := r.store.Merge(holdable)
	if err != nil {
		return nil, false, err
	}
	if len(res.Applied) > 0 {
		changed = true
	}
	if err := r.reconcileRelayAgentHosts(); err != nil {
		log.Printf("sftp sync server: update agent_hosts: %v", err)
	}

	// Merge known_hosts lines only when known-hosts is in sync scope.
	outKnownHosts := remote.KnownHosts
	if scope.AllowsKnownHosts() {
		localHosts := ""
		if data, err := os.ReadFile(r.knownHostsPath); err == nil {
			localHosts = string(data)
		}
		mergedHosts := relayUnionLines(remote.KnownHosts, localHosts)
		if mergedHosts != localHosts && mergedHosts != "" {
			if err := writeFileAtomic(r.knownHostsPath, []byte(mergedHosts)); err != nil {
				return nil, false, err
			}
			changed = true
		}
		outKnownHosts = mergedHosts
	}

	// Prune old tombstones
	_, _ = r.store.Prune(relayTombstoneKeep)
	cutoff := string(configstore.CutoffStamp(time.Now().UTC().Add(-relayTombstoneKeep)))
	if pruned, err := opened.Prune(cutoff); err == nil && pruned > 0 && r.vaultReader != nil {
		r.vaultReader.invalidate()
	}

	// Compose outbound union document: include only allowed local records and
	// pass through remote's closed-category records untouched so turning a
	// category off here neither leaks local data nor wipes peers' copies.
	allRecords, err := r.store.Records()
	if err != nil {
		return nil, changed, err
	}
	shared := scope.FilterRecords(allRecords)
	shared = append(shared, relayPassedOnRecords(shared, remote.Records, holdable)...)

	exported, err := opened.Export()
	if err != nil {
		return nil, changed, err
	}
	var localAllowedSecrets []vault.Secret
	for _, sec := range exported {
		if !workbench.ExcludedFromBackup(sec.Name) && scope.AllowsSecret(sec.Name) {
			localAllowedSecrets = append(localAllowedSecrets, sec)
		}
	}
	outSecrets := relayUnionSecrets(localAllowedSecrets, receivedSecrets)
	for _, sec := range remote.Secrets {
		if workbench.ExcludedFromBackup(sec.Name) || scope.AllowsSecret(sec.Name) {
			continue
		}
		outSecrets = append(outSecrets, sec)
	}
	sort.Slice(outSecrets, func(i, j int) bool { return outSecrets[i].Name < outSecrets[j].Name })

	newer, err := r.store.Newer(remote.Records)
	if err != nil {
		return nil, changed, err
	}
	newerShared := scope.FilterRecords(newer)
	secretsChanged := relaySecretsNewer(scope.FilterSecrets(outSecrets), scope.FilterSecrets(remote.Secrets))
	hostsChanged := scope.AllowsKnownHosts() && relayHasNewLines(outKnownHosts, remote.KnownHosts)
	if !missing && !rotatedFromPrev && len(newerShared) == 0 && !secretsChanged && !hostsChanged {
		return nil, changed, nil
	}

	doc := &backup.Document{
		Created:    time.Now().UTC(),
		Device:     r.store.Device(),
		Format:     appconfig.ConfigFormat,
		Writer:     "motty-relay " + buildinfo.Version,
		Records:    shared,
		KnownHosts: outKnownHosts,
		Secrets:    outSecrets,
	}
	return doc, changed, nil
}

func relayPassedOnRecords(local, remote, holdable []configstore.Record) []configstore.Record {
	held := make(map[configstore.Key]bool, len(holdable))
	for _, rec := range holdable {
		held[configstore.Key{Kind: rec.Kind, ID: rec.ID}] = true
	}
	have := make(map[configstore.Key]bool, len(local))
	for _, rec := range local {
		have[configstore.Key{Kind: rec.Kind, ID: rec.ID}] = true
	}
	var passed []configstore.Record
	for _, rec := range remote {
		if rec.Kind == relayKindDeviceSetting {
			continue
		}
		key := configstore.Key{Kind: rec.Kind, ID: rec.ID}
		if !held[key] && !have[key] {
			passed = append(passed, rec)
		}
	}
	return passed
}

func relayUnionSecrets(local, received []vault.Secret) []vault.Secret {
	byName := make(map[string]vault.Secret, len(local)+len(received))
	for _, s := range local {
		byName[s.Name] = s
	}
	for _, s := range received {
		cur, ok := byName[s.Name]
		if !ok || s.Stamp > cur.Stamp {
			byName[s.Name] = s
		}
	}
	out := make([]vault.Secret, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	return out
}

func relayValidateBackupHeader(data []byte) error {
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Format != "motty-backup" || header.Version < 1 {
		return backup.ErrNotBackup
	}
	return nil
}

func relayUnionLines(remote, local string) string {
	have := map[string]bool{}
	var lines []string
	for _, text := range []string{remote, local} {
		for _, line := range strings.Split(text, "\n") {
			if line = strings.TrimSpace(line); line != "" && !have[line] {
				have[line] = true
				lines = append(lines, line)
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func relayHasNewLines(merged, remote string) bool {
	have := map[string]bool{}
	for _, line := range strings.Split(remote, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			have[line] = true
		}
	}
	for _, line := range strings.Split(merged, "\n") {
		if line = strings.TrimSpace(line); line != "" && !have[line] {
			return true
		}
	}
	return false
}

func relaySecretsNewer(local, remote []vault.Secret) bool {
	remoteMap := make(map[string]vault.Secret, len(remote))
	for _, s := range remote {
		remoteMap[s.Name] = s
	}
	for _, s := range local {
		r, ok := remoteMap[s.Name]
		if !ok {
			if !s.Deleted {
				return true
			}
			continue
		}
		if s.Stamp > r.Stamp {
			return true
		}
	}
	return false
}

func relayDefaultSFTPListenAddr() string {
	if ip := relayPreferredLANIPv4(); ip != "" {
		return net.JoinHostPort(ip, strconv.Itoa(sftpsync.DefaultListenPort))
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(sftpsync.DefaultListenPort))
}

func relayPreferredLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") ||
			strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "virbr") ||
			strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tun") ||
			strings.HasPrefix(name, "wg") || strings.HasPrefix(name, "tailscale") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 != nil && !ip4.IsLoopback() && !ip4.IsUnspecified() && !ip4.IsLinkLocalUnicast() && ip4.IsPrivate() {
				return ip4.String()
			}
		}
	}
	return ""
}

func relayFormatDisplayAddrs(configured, actual string) (displayAddr, copyAddr string) {
	host, port, err := net.SplitHostPort(actual)
	if err != nil {
		return actual, actual
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsUnspecified() {
		if lan := relayPreferredLANIPv4(); lan != "" {
			copyAddr = net.JoinHostPort(lan, port)
			return copyAddr, copyAddr
		}
	}
	return actual, actual
}

const relayLocalStateKey = "state"

type relayAgentHostsRequest struct {
	AgentHostMode string            `json:"agent_host_mode,omitempty"`
	AgentHosts    []string          `json:"agent_hosts,omitempty"`
	MergedHostIDs map[string]string `json:"merged_host_ids,omitempty"`
}

// serveAgentHosts mirrors the browser's MCP agent_host_mode and agent_hosts
// choices into the relay's SQLite local table so standalone `motty mcp-serve`
// running against the relay's data directory honors the same host permissions.
func (r *relaySFTPServer) serveAgentHosts(w http.ResponseWriter, req *http.Request) {
	if !authorize(w, req, r.token) {
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body relayAgentHostsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "bad agent hosts payload", http.StatusBadRequest)
		return
	}
	switch body.AgentHostMode {
	case "", "none", "follow", "all":
	default:
		http.Error(w, "invalid agent_host_mode", http.StatusBadRequest)
		return
	}
	if len(body.MergedHostIDs) > 0 {
		r.mu.Lock()
		if r.mergedHostIDs == nil {
			r.mergedHostIDs = make(map[string]string, len(body.MergedHostIDs))
		}
		for k, v := range body.MergedHostIDs {
			if k != "" && v != "" && k != v {
				r.mergedHostIDs[k] = v
			}
		}
		r.mu.Unlock()
	}
	if err := r.saveRelayAgentHosts(body.AgentHostMode, body.AgentHosts); err != nil {
		log.Printf("mcp agent hosts: save: %v", err)
		http.Error(w, "cannot save agent hosts", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *relaySFTPServer) saveRelayAgentHosts(mode string, hosts []string) error {
	for range 4 {
		entries, localMap, err := r.store.Load()
		if err != nil {
			return err
		}
		if err := r.commitRelayAgentHosts(entries, localMap, mode, hosts); err != nil {
			if errors.Is(err, configstore.ErrConflict) {
				continue
			}
			return err
		}
		return nil
	}
	return configstore.ErrConflict
}

func (r *relaySFTPServer) commitRelayAgentHosts(entries []configstore.Entry, localMap map[string][]byte, mode string, hosts []string) error {
	beforeGrants := localMap[configstore.WebGrantsKey]
	stateObj := map[string]json.RawMessage{}
	if raw := localMap[relayLocalStateKey]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &stateObj)
	}
	candidates, policy := r.relayAgentHostPolicy(entries)
	hosts = sftpsync.NormalizeAgentHosts(mode, hosts, candidates, policy)
	if mode == "" {
		delete(stateObj, "agent_host_mode")
	} else {
		rawMode, _ := json.Marshal(mode)
		stateObj["agent_host_mode"] = rawMode
	}
	if len(hosts) == 0 {
		delete(stateObj, "agent_hosts")
	} else {
		rawHosts, _ := json.Marshal(hosts)
		stateObj["agent_hosts"] = rawHosts
	}
	encodedState, err := json.Marshal(stateObj)
	if err != nil {
		return err
	}
	grants := configstore.WebGrants{Mode: mode, Hosts: hosts}
	var encodedGrants []byte
	if grants.Mode != "" || len(grants.Hosts) > 0 {
		encodedGrants, err = json.Marshal(grants)
		if err != nil {
			return err
		}
	}
	_, err = r.store.Commit(configstore.Change{
		Local: map[string][]byte{
			relayLocalStateKey:       encodedState,
			configstore.WebGrantsKey: encodedGrants,
		},
		ExpectedLocal: map[string][]byte{
			configstore.WebGrantsKey: beforeGrants,
		},
	})
	return err
}

// reconcileRelayAgentHosts keeps both web.mcp.grants (used by Web MCP and
// browser reloads) and local["state"] (used by standalone `motty mcp-serve`)
// aligned with merged SSH hosts whenever Web MCP grants are configured.
func (r *relaySFTPServer) reconcileRelayAgentHosts() error {
	return r.reconcileWebGrants(false)
}

// reconcileWebGrants reads web.mcp.grants and commits the normalized host set
// using ExpectedLocal CAS on web.mcp.grants so a background merge worker can
// never overwrite a concurrent grant revocation or edit from /state/commit.
func (r *relaySFTPServer) reconcileWebGrants(syncWhenEmpty bool) error {
	for range 4 {
		entries, localMap, err := r.store.Load()
		if err != nil {
			return err
		}
		var grants configstore.WebGrants
		if raw := localMap[configstore.WebGrantsKey]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &grants); err != nil {
				return err
			}
		}
		// Never inherit a desktop profile's local["state"] grants into Web MCP
		// when no Web grants have been configured on this deployment.
		if !syncWhenEmpty && grants.Mode == "" && len(grants.Hosts) == 0 {
			return nil
		}
		if err := r.commitRelayAgentHosts(entries, localMap, grants.Mode, grants.Hosts); err != nil {
			if errors.Is(err, configstore.ErrConflict) {
				continue
			}
			return err
		}
		return nil
	}
	return configstore.ErrConflict
}

func relaySystemUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return ""
}

func (r *relaySFTPServer) relayAgentHostPolicy(entries []configstore.Entry) ([]sftpsync.AgentHostCandidate, sftpsync.AgentHostExclusionPolicy) {
	credUsers := make(map[string]string)
	var outboundHostID string
	var outboundPort uint16
	var savedSrv relaySavedSFTPServer

	for _, entry := range entries {
		switch entry.Kind {
		case "credential":
			var env struct {
				Data struct {
					ID   string `json:"id"`
					User string `json:"user"`
				} `json:"d"`
			}
			if err := json.Unmarshal(entry.Payload, &env); err == nil {
				id := env.Data.ID
				if id == "" {
					id = entry.ID
				}
				if id != "" && strings.TrimSpace(env.Data.User) != "" {
					credUsers[id] = strings.TrimSpace(env.Data.User)
				}
			}
		case relayKindDeviceSetting:
			switch entry.ID {
			case relaySyncRecordID:
				var env struct {
					Data struct {
						Kind string `json:"kind"`
						SFTP *struct {
							HostID string `json:"host_id"`
							Port   uint16 `json:"port"`
						} `json:"sftp"`
					} `json:"d"`
				}
				if err := json.Unmarshal(entry.Payload, &env); err == nil && env.Data.Kind == "sftp" && env.Data.SFTP != nil {
					outboundHostID = strings.TrimSpace(env.Data.SFTP.HostID)
					outboundPort = env.Data.SFTP.Port
				}
			case relaySFTPServerRecordID:
				var env struct {
					Data relaySavedSFTPServer `json:"d"`
				}
				if err := json.Unmarshal(entry.Payload, &env); err == nil {
					savedSrv = env.Data.normalized()
				}
			}
		}
	}

	sysUser := relaySystemUser()
	candidates := make([]sftpsync.AgentHostCandidate, 0, len(entries))
	for _, entry := range entries {
		if entry.Kind != "host" {
			continue
		}
		var env struct {
			Data struct {
				ID         string `json:"id"`
				Protocol   string `json:"protocol"`
				Address    string `json:"address"`
				Port       uint16 `json:"port"`
				User       string `json:"user"`
				Credential string `json:"credential"`
				Label      string `json:"label"`
				Group      string `json:"group"`
				ViaSSH     bool   `json:"via_ssh"`
			} `json:"d"`
		}
		if err := json.Unmarshal(entry.Payload, &env); err != nil {
			continue
		}
		id := env.Data.ID
		if id == "" {
			id = entry.ID
		}
		if id == "" {
			continue
		}
		effectiveUser := strings.TrimSpace(env.Data.User)
		if effectiveUser == "" && env.Data.Credential != "" {
			effectiveUser = credUsers[env.Data.Credential]
		}
		if effectiveUser == "" {
			effectiveUser = sysUser
		}
		candidates = append(candidates, sftpsync.AgentHostCandidate{
			ID:       id,
			Protocol: env.Data.Protocol,
			Address:  env.Data.Address,
			Port:     env.Data.Port,
			User:     effectiveUser,
			RawUser:  env.Data.User,
			Label:    env.Data.Label,
			Group:    env.Data.Group,
			ViaSSH:   env.Data.ViaSSH,
		})
	}

	r.mu.Lock()
	running := r.running
	listenAddr := r.listenAddr
	copyAddr := r.copyAddr
	runningUser := r.user
	var mergedCopy map[string]string
	if len(r.mergedHostIDs) > 0 {
		mergedCopy = make(map[string]string, len(r.mergedHostIDs))
		for k, v := range r.mergedHostIDs {
			mergedCopy[k] = v
		}
	}
	r.mu.Unlock()

	policy := sftpsync.AgentHostExclusionPolicy{
		OutboundHostID: outboundHostID,
		OutboundPort:   outboundPort,
		MergedIDs:      mergedCopy,
	}
	if savedSrv.Enabled || running {
		addr := listenAddr
		if !running || addr == "" {
			addr = savedSrv.ListenAddr
			if addr == "" {
				addr = relayDefaultSFTPListenAddr()
			}
		}
		srvUser := runningUser
		if srvUser == "" {
			srvUser = savedSrv.effectiveUser()
		}
		var aliases []string
		if copyAddr != "" {
			if h, _, err := net.SplitHostPort(copyAddr); err == nil && h != "" {
				aliases = append(aliases, h)
			}
		}
		policy.LocalServerEnabled = true
		policy.LocalServerAddr = addr
		policy.LocalServerAliasHosts = aliases
		policy.LocalServerUser = srvUser
	}
	return candidates, policy
}
