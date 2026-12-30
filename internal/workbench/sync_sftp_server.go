package workbench

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/backup"
	"motty/internal/i18n"
	"motty/internal/sftpsync"
	"motty/internal/vault"
)

const (
	sftpServerHostKeySecret          = "sftpsync:hostkey"
	sftpServerPasswordSecret         = "sftpsync:server_password"
	sftpServerSnapshotPasswordSecret = "sftpsync:snapshot_password"
	sftpServerStorageFile            = "sftp-sync-server.mottybak"
	sftpServerPendingDir             = "sftp-sync-pending"
	maxQueuedServerMerges            = 32
)

// savedSFTPServer is the device-local configuration of Motty's embedded
// single-file SFTP sync server. It is kept in kindDeviceSetting and never synced.
type savedSFTPServer struct {
	Enabled        bool   `json:"enabled,omitempty"`
	ListenAddr     string `json:"listen_addr,omitempty"`
	User           string `json:"user,omitempty"`
	AuthorizedKeys string `json:"authorized_keys,omitempty"`
}

func (cfg savedSFTPServer) normalized() savedSFTPServer {
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	cfg.User = strings.TrimSpace(cfg.User)
	cfg.AuthorizedKeys = strings.TrimSpace(cfg.AuthorizedKeys)
	return cfg
}

func (cfg savedSFTPServer) effectiveUser() string {
	if cfg.User != "" {
		return cfg.User
	}
	return sftpsync.DefaultUser
}

func preferredPrivateLANIPv4(ips []net.IP) string {
	for _, ip := range ips {
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsUnspecified() || ip4.IsLinkLocalUnicast() {
			continue
		}
		if ip4.IsPrivate() {
			return ip4.String()
		}
	}
	return ""
}

func defaultSFTPServerListenAddr() string {
	if ip := preferredPrivateLANIPv4(localInterfaceIPs()); ip != "" {
		return net.JoinHostPort(ip, strconv.Itoa(sftpsync.DefaultListenPort))
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(sftpsync.DefaultListenPort))
}

func (cfg savedSFTPServer) effectiveListenAddr() string {
	if cfg.ListenAddr != "" {
		return cfg.ListenAddr
	}
	return defaultSFTPServerListenAddr()
}

// validateBackupEnvelopeHeader performs a fast structural check on an uploaded
// encrypted backup envelope before committing it to the embedded SFTP server.
func validateBackupEnvelopeHeader(data []byte) error {
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Format != "motty-backup" || header.Version < 1 {
		return backup.ErrNotBackup
	}
	return nil
}

// isLocalMachineAddress reports whether rawAddr resolves to this machine
// (loopback, localhost, explicit listen host, or any local interface address).
func isLocalMachineAddress(rawAddr, listenHost string) bool {
	return sftpsync.IsLocalMachineAddress(rawAddr, listenHost, nil)
}

func (state *State) agentHostCandidates() []sftpsync.AgentHostCandidate {
	out := make([]sftpsync.AgentHostCandidate, 0, len(state.hosts))
	for _, h := range state.hosts {
		proto := "ssh"
		if !h.isSSH() {
			proto = "other"
		}
		out = append(out, sftpsync.AgentHostCandidate{
			ID:       h.CatalogID,
			Protocol: proto,
			Address:  h.Address,
			Port:     h.Port,
			User:     state.login(h),
			RawUser:  h.User,
			Label:    h.Label,
			Group:    h.Group,
			ViaSSH:   h.ViaSSH,
		})
	}
	return out
}

func (state *State) agentHostCandidateOf(host Host) sftpsync.AgentHostCandidate {
	proto := "ssh"
	if !host.isSSH() {
		proto = "other"
	}
	return sftpsync.AgentHostCandidate{
		ID:       host.CatalogID,
		Protocol: proto,
		Address:  host.Address,
		Port:     host.Port,
		User:     state.login(host),
		RawUser:  host.User,
		Label:    host.Label,
		Group:    host.Group,
		ViaSSH:   host.ViaSSH,
	}
}

func (state *State) agentHostExclusionPolicy() sftpsync.AgentHostExclusionPolicy {
	policy := sftpsync.AgentHostExclusionPolicy{
		MergedIDs: state.hostCatalog.merged,
	}
	if state.sync.kind == syncSFTP && state.sync.sftp.hostID != "" {
		policy.OutboundHostID = state.sync.sftp.hostID
		policy.OutboundPort = state.sync.sftp.port
	}
	if state.sftpServer.Enabled {
		mgr := state.sftpServerManager()
		mgr.mu.Lock()
		running, boundAddr, copyAddr := mgr.running, mgr.addr, mgr.copyAddr
		mgr.mu.Unlock()
		addr := boundAddr
		if !running || addr == "" {
			addr = state.sftpServer.normalized().effectiveListenAddr()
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
		policy.LocalServerUser = state.sftpServer.normalized().effectiveUser()
	}
	return policy
}

// isLocalSFTPServerHost reports whether host points at this machine's own
// embedded SFTP sync server (matching local address, port, and user), so
// agentHostModeAll never auto-exposes a loopback/peer sync target entry to MCP.
func (state *State) isLocalSFTPServerHost(host Host) bool {
	policy := state.agentHostExclusionPolicy()
	policy.OutboundHostID = ""
	policy.OutboundPort = 0
	return sftpsync.IsSyncInternalAgentHost(state.agentHostCandidateOf(host), nil, policy)
}

// isSyncInternalAgentHost reports whether host is an internal SFTP sync target
// (either this machine's outbound SFTP sync target or its own embedded SFTP
// sync server). Such hosts are excluded from agentHostModeAll auto-grant and
// effectiveAgentHostMode checks so syncing a peer entry never exposes the sync
// endpoint to MCP or downgrades agentHostModeAll to Follow.
func (state *State) isSyncInternalAgentHost(host Host) bool {
	return sftpsync.IsSyncInternalAgentHost(state.agentHostCandidateOf(host), state.agentHostCandidates(), state.agentHostExclusionPolicy())
}

func (state *State) effectiveAgentHostMode() agentHostMode {
	switch state.agentHostMode {
	case agentHostModeAll:
		for _, host := range state.hosts {
			if host.isSSH() && !state.isSyncInternalAgentHost(host) && !state.agentHosts[host.CatalogID] {
				return agentHostModeFollow
			}
		}
		return agentHostModeAll
	case agentHostModeNone:
		for _, host := range state.hosts {
			if host.supportsAgent() && !state.isSyncInternalAgentHost(host) && state.agentHosts[host.CatalogID] {
				return agentHostModeFollow
			}
		}
		return agentHostModeNone
	}
	return agentHostModeFollow
}

func (state *State) setAgentHostMode(mode agentHostMode) {
	switch mode {
	case agentHostModeNone:
		state.agentHosts = nil
	case agentHostModeAll:
		eligible := sftpsync.EligibleAgentHostIDs(state.agentHostCandidates(), state.agentHostExclusionPolicy())
		next := make(map[string]bool, len(eligible))
		// Preserve individual non-SSH (e.g. FTP) agent grants, matching hostCatalog.setAgentHostMode.
		for _, host := range state.hosts {
			if host.supportsAgent() && !host.isSSH() && state.agentHosts[host.CatalogID] {
				next[host.CatalogID] = true
			}
		}
		for _, id := range eligible {
			next[id] = true
		}
		state.agentHosts = next
	case agentHostModeFollow:
	default:
		return
	}
	state.agentHostMode = mode
}

type sftpServerRuntimeKey struct {
	listenAddr         string
	user               string
	password           string
	authorizedKeys     string
	hostKeyPEM         string
	storagePath        string
	backupPasswordHash [32]byte
}

type queuedServerWrite struct {
	data []byte
	path string
	stat sftpsync.RemoteStat
}

// sftpSyncServerManager owns the process-wide embedded SFTP sync server.
// It is attached to Group (or falls back to State when Group is nil) so
// multi-window leader handoff never drops active connections or pending merges.
type sftpSyncServerManager struct {
	mu                   sync.Mutex
	group                *Group
	solo                 *State
	server               *sftpsync.Server
	spool                *sftpsync.PendingSpool
	generation           uint64
	runtimeKey           sftpServerRuntimeKey
	lastSnapshotPassword string
	snapshotLocked       bool
	running              bool
	addr                 string
	displayAddr          string
	copyAddr             string
	fingerprint          string
	err                  string
	lastSync             time.Time
	pendingMerge         bool
	pendingPublish       bool
	merging              bool
	mergeOpID            uint64
	mergeOwner           *State
	inFlightMerge        *queuedServerWrite
	mergeQueue           []queuedServerWrite
	stagingCount         int
	mergeRetryTimer      *time.Timer
	publishTimer         *time.Timer
	publishing           bool
	publishOpID          uint64
	publishOwner         *State
	publishAgain         bool
	afterSealHook        func() // optional test hook run during async seal
	webDefaultListenAddr string
	webEpoch             string
	webRevision          uint64
	webRevisionSeen      bool
	webVaultFingerprint  string
	webPollTimer         *time.Timer
	webPollSeq           uint64
	webPolling           bool
}

func newSFTPSyncServerManager(group *Group, solo *State) *sftpSyncServerManager {
	return &sftpSyncServerManager{group: group, solo: solo}
}

func (state *State) sftpServerManager() *sftpSyncServerManager {
	if group := state.options.Group; group != nil {
		group.mu.Lock()
		if group.sftpSyncServer == nil {
			group.sftpSyncServer = newSFTPSyncServerManager(group, nil)
		}
		mgr := group.sftpSyncServer
		group.mu.Unlock()
		return mgr
	}
	if state.localSFTPServer == nil {
		state.localSFTPServer = newSFTPSyncServerManager(nil, state)
	}
	return state.localSFTPServer
}

func (mgr *sftpSyncServerManager) ownerWindow() *State {
	if mgr.group != nil {
		return mgr.group.first()
	}
	if mgr.solo != nil && !mgr.solo.callbacksClosed.Load() {
		return mgr.solo
	}
	return nil
}

func (mgr *sftpSyncServerManager) notifyAllWindows() {
	if mgr.group != nil {
		for _, w := range mgr.group.windows() {
			if !w.callbacksClosed.Load() && w.options.Invalidate != nil {
				w.options.Invalidate()
			}
		}
		return
	}
	if mgr.solo != nil && !mgr.solo.callbacksClosed.Load() && mgr.solo.options.Invalidate != nil {
		mgr.solo.options.Invalidate()
	}
}

func (mgr *sftpSyncServerManager) postToOwner(fn func(*State)) bool {
	owner := mgr.ownerWindow()
	if owner == nil {
		return false
	}
	return owner.aiPost(fn)
}

// onWindowLeaving cleans up any in-flight work bound to a closing window so
// the remaining leader window can seamlessly resume merges and publishes
// without racing against callbacks from the closing window's goroutines.
func (mgr *sftpSyncServerManager) onWindowLeaving(leaving *State) (needResumeMerge, needResumePublish bool) {
	mgr.mu.Lock()
	if mgr.mergeOwner == leaving {
		mgr.mergeOpID++
		mgr.merging = false
		mgr.mergeOwner = nil
		if mgr.inFlightMerge != nil {
			item := *mgr.inFlightMerge
			mgr.inFlightMerge = nil
			mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
		}
		mgr.pendingMerge = true
		needResumeMerge = true
	} else if mgr.pendingMerge || len(mgr.mergeQueue) > 0 {
		needResumeMerge = true
	}
	if mgr.publishOwner == leaving {
		mgr.publishOpID++
		mgr.publishing = false
		mgr.publishOwner = nil
		mgr.pendingPublish = true
		needResumePublish = true
	} else if mgr.pendingPublish || mgr.publishAgain {
		needResumePublish = true
	}
	mgr.mu.Unlock()
	return needResumeMerge, needResumePublish
}

func (mgr *sftpSyncServerManager) stop() {
	mgr.mu.Lock()
	srv := mgr.server
	mgr.server = nil
	mgr.generation++
	mgr.mergeOpID++
	mgr.publishOpID++
	mgr.running = false
	mgr.addr = ""
	mgr.displayAddr = ""
	mgr.copyAddr = ""
	mgr.runtimeKey = sftpServerRuntimeKey{}
	mgr.pendingMerge = false
	mgr.pendingPublish = false
	mgr.snapshotLocked = false
	mgr.merging = false
	mgr.mergeOwner = nil
	mgr.inFlightMerge = nil
	mgr.mergeQueue = nil
	mgr.stagingCount = 0
	if mgr.mergeRetryTimer != nil {
		mgr.mergeRetryTimer.Stop()
		mgr.mergeRetryTimer = nil
	}
	if mgr.publishTimer != nil {
		mgr.publishTimer.Stop()
		mgr.publishTimer = nil
	}
	if mgr.webPollTimer != nil {
		mgr.webPollTimer.Stop()
		mgr.webPollTimer = nil
	}
	mgr.webPollSeq++
	mgr.webPolling = false
	mgr.webEpoch = ""
	mgr.webRevision = 0
	mgr.webRevisionSeen = false
	mgr.webVaultFingerprint = ""
	mgr.publishing = false
	mgr.publishOwner = nil
	mgr.publishAgain = false
	mgr.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (state *State) sftpServerStoragePath() string {
	if state.options.StatePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(state.options.StatePath), sftpServerStorageFile)
}

func (state *State) sftpPublishDelay() time.Duration {
	if state.syncDelay > 0 && state.syncDelay < sftpSyncDelayDefault {
		return state.syncDelay
	}
	return sftpSyncDelayDefault
}

// reconcileSFTPServer starts, updates, or stops the Group-level embedded SFTP
// sync server to match state.sftpServer. When locked (cold start or AppLock),
// it never starts a new listener; an already-running listener stays up in
// encrypted-disk-only mode and merges pending writes once unlocked.
func (state *State) reconcileSFTPServer() {
	if state.elevated || state.closed {
		return
	}
	if browserPlatform() {
		state.reconcileWebSFTPServer()
		return
	}
	mgr := state.sftpServerManager()
	cfg := state.sftpServer.normalized()
	if !cfg.Enabled {
		mgr.mu.Lock()
		mgr.err = ""
		mgr.mu.Unlock()
		mgr.stop()
		return
	}
	if state.appAccessBlocked() {
		return
	}
	m := state.messages.Tools
	fail := func(msg string) {
		mgr.stop()
		mgr.setError(msg)
	}
	opened := state.secrets.vault
	if opened == nil {
		fail(m.SyncErrNeedsVault)
		return
	}
	if opened.NeedsConversion() {
		fail(m.BackupErrVault)
		return
	}
	if err := state.tryLoadVaultIdentities(); err != nil && !errors.Is(err, vault.ErrUnavailable) {
		if errors.Is(err, vault.ErrKeystoreLocked) {
			mgr.setError("")
			return
		}
		fail(state.vaultErrorText(err))
		return
	}
	if !opened.KeyLoaded() {
		fail(m.SyncErrNeedsVault)
		return
	}
	backupPassword, hasBackupPW, err := opened.Get(backupPasswordSecret)
	if err != nil {
		fail(state.vaultErrorText(err))
		return
	}
	if !hasBackupPW {
		fail(m.SFTPServerErrBackupPassword)
		return
	}

	hostKeyPEM, hasHostKey, err := opened.Get(sftpServerHostKeySecret)
	if err != nil {
		fail(state.vaultErrorText(err))
		return
	}
	var hostKey ssh.Signer
	if hasHostKey && hostKeyPEM != "" {
		hostKey, err = sftpsync.ParseHostKey(hostKeyPEM)
		if err != nil {
			// Never silently rotate a corrupt stored host key (which would
			// break every peer's known_hosts trust).
			fail(err.Error())
			return
		}
	} else {
		hostKeyPEM, hostKey, err = sftpsync.GenerateHostKey()
		if err != nil {
			fail(err.Error())
			return
		}
		if err := opened.Set(sftpServerHostKeySecret, hostKeyPEM); err != nil {
			fail(state.vaultErrorText(err))
			return
		}
	}

	serverPassword, _, err := opened.Get(sftpServerPasswordSecret)
	if err != nil {
		fail(state.vaultErrorText(err))
		return
	}
	var authKeys []ssh.PublicKey
	if cfg.AuthorizedKeys != "" {
		authKeys, err = sftpsync.ParseAuthorizedKeys(cfg.AuthorizedKeys)
		if err != nil {
			fail(m.SFTPServerErrAuthorizedKeys)
			return
		}
	}
	if serverPassword == "" && len(authKeys) == 0 {
		fail(m.SFTPServerErrNoAuth)
		return
	}

	listenAddr := cfg.effectiveListenAddr()
	user := cfg.effectiveUser()
	storagePath := state.sftpServerStoragePath()
	key := sftpServerRuntimeKey{
		listenAddr:         listenAddr,
		user:               user,
		password:           serverPassword,
		authorizedKeys:     cfg.AuthorizedKeys,
		hostKeyPEM:         hostKeyPEM,
		storagePath:        storagePath,
		backupPasswordHash: sha256.Sum256([]byte(backupPassword)),
	}

	mgr.mu.Lock()
	alreadyRunning := mgr.running && mgr.server != nil && mgr.runtimeKey == key
	sameTransport := mgr.running && mgr.server != nil &&
		mgr.runtimeKey.listenAddr == key.listenAddr &&
		mgr.runtimeKey.user == key.user &&
		mgr.runtimeKey.password == key.password &&
		mgr.runtimeKey.authorizedKeys == key.authorizedKeys &&
		mgr.runtimeKey.hostKeyPEM == key.hostKeyPEM &&
		mgr.runtimeKey.storagePath == key.storagePath
	needMerge := mgr.pendingMerge || len(mgr.mergeQueue) > 0
	needPublish := mgr.pendingPublish
	mgr.mu.Unlock()
	if alreadyRunning {
		if needMerge {
			state.resumeSFTPServerPendingMerges()
		} else if needPublish {
			state.scheduleSFTPServerPublishNow()
		}
		return
	}
	if sameTransport {
		// Only the backup encryption password changed:
		// - If any unmerged peer upload is queued or in flight, never treat
		//   the change as a local password rotation: retry decrypting the
		//   spooled peer upload under the new password and keep it durable on
		//   disk if the new password is also wrong.
		// - When no unmerged peer upload is pending, run publish so the
		//   existing shared snapshot is decrypted with the previous password
		//   (preserving any pass-through records for closed sync categories)
		//   and re-sealed under the new password—or preserved untouched with a
		//   recovery prompt if it cannot be decrypted.
		mgr.mu.Lock()
		mgr.runtimeKey = key
		srv := mgr.server
		hasPendingPeer := mgr.merging || len(mgr.mergeQueue) > 0
		if !hasPendingPeer && srv != nil {
			if existing, _, ok := srv.CurrentData(); ok && len(existing) > 0 {
				mgr.snapshotLocked = true
			}
		}
		if mgr.mergeRetryTimer != nil {
			mgr.mergeRetryTimer.Stop()
			mgr.mergeRetryTimer = nil
		}
		mgr.mu.Unlock()
		if hasPendingPeer {
			state.resumeSFTPServerPendingMerges()
			return
		}
		state.scheduleSFTPServerPublishNow()
		return
	}

	// Stop any previous listener before binding the new configuration.
	mgr.stop()

	var spool *sftpsync.PendingSpool
	var recovered []queuedServerWrite
	if storagePath != "" {
		spool = sftpsync.NewPendingSpool(filepath.Join(filepath.Dir(storagePath), sftpServerPendingDir))
		if pending, loadErr := spool.Load(); loadErr == nil {
			for _, p := range pending {
				recovered = append(recovered, queuedServerWrite{path: p.Path, stat: p.Stat})
			}
		}
	}

	mgr.mu.Lock()
	gen := mgr.generation + 1
	mgr.generation = gen
	mgr.spool = spool
	mgr.mergeQueue = recovered
	mgr.mu.Unlock()

	srv, err := sftpsync.StartServer(sftpsync.ServerConfig{
		ListenAddr:     listenAddr,
		HostKey:        hostKey,
		User:           user,
		Password:       serverPassword,
		AuthorizedKeys: authKeys,
		StoragePath:    storagePath,
		ValidateUpload: validateBackupEnvelopeHeader,
		StageRemoteWrite: func(data []byte, stat sftpsync.RemoteStat) (func(), error) {
			return mgr.stageRemoteWrite(gen, data, stat)
		},
		OnRemoteWrite: func(_ []byte, _ sftpsync.RemoteStat) {
			mgr.wakeMergeDrain(gen)
		},
	})
	if err != nil {
		if errors.Is(err, sftpsync.ErrSnapshotUnreadable) {
			mgr.setError(m.SFTPServerErrSnapshotUnreadable)
		} else {
			mgr.setError(err.Error())
		}
		return
	}

	boundAddr := srv.Addr()
	displayAddr, copyAddr := boundAddr, boundAddr
	if host, port, splitErr := net.SplitHostPort(boundAddr); splitErr == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		if ip := preferredLANIPv4(localInterfaceIPs()); ip != "" {
			copyAddr = net.JoinHostPort(ip, port)
			displayAddr = copyAddr + " (" + boundAddr + ")"
		}
	}

	mgr.mu.Lock()
	mgr.server = srv
	mgr.runtimeKey = key
	mgr.running = true
	mgr.addr = boundAddr
	mgr.displayAddr = displayAddr
	mgr.copyAddr = copyAddr
	mgr.fingerprint = srv.Fingerprint()
	mgr.err = ""
	hasRecovered := len(mgr.mergeQueue) > 0
	if hasRecovered {
		mgr.pendingPublish = true
		mgr.snapshotLocked = false
	} else if existing, _, ok := srv.CurrentData(); ok && len(existing) > 0 {
		// Hold off remote uploads until the initial publish verifies/migrates
		// the existing snapshot so an unreadable snapshot cannot be overwritten
		// by a peer upload before password recovery.
		mgr.snapshotLocked = true
	} else {
		mgr.snapshotLocked = false
	}
	mgr.mu.Unlock()

	if hasRecovered {
		mgr.wakeMergeDrain(gen)
	} else {
		// Pending spool is empty, so every previously acknowledged peer upload
		// has already been merged. Run publish immediately: it reads any
		// existing shared snapshot on disk, merges or migrates it using the
		// recorded previous snapshot password on rotation (preserving closed-
		// category pass-through data), or preserves it untouched with a
		// recovery error if it cannot be decrypted.
		state.scheduleSFTPServerPublishNow()
	}
	mgr.notifyAllWindows()
}

func (mgr *sftpSyncServerManager) setError(msg string) {
	mgr.mu.Lock()
	mgr.err = msg
	mgr.mu.Unlock()
	mgr.notifyAllWindows()
}

func (mgr *sftpSyncServerManager) stageRemoteWrite(gen uint64, data []byte, stat sftpsync.RemoteStat) (func(), error) {
	mgr.mu.Lock()
	if gen != mgr.generation {
		mgr.mu.Unlock()
		return nil, sftpsync.ErrServerClosed
	}
	if mgr.snapshotLocked {
		mgr.mu.Unlock()
		return nil, sftpsync.ErrSnapshotRecovery
	}
	if len(mgr.mergeQueue)+mgr.stagingCount >= maxQueuedServerMerges {
		mgr.mu.Unlock()
		return nil, sftpsync.ErrMergeQueueFull
	}
	spool := mgr.spool
	mgr.stagingCount++
	mgr.mu.Unlock()

	var item queuedServerWrite
	var removeFile func()
	if spool != nil {
		staged, rm, err := spool.Stage(data, stat)
		if err != nil {
			mgr.mu.Lock()
			mgr.stagingCount--
			mgr.mu.Unlock()
			return nil, err
		}
		item = queuedServerWrite{path: staged.Path, stat: staged.Stat}
		removeFile = rm
	} else {
		item = queuedServerWrite{data: append([]byte(nil), data...), stat: stat}
	}

	mgr.mu.Lock()
	mgr.stagingCount--
	if gen != mgr.generation || mgr.snapshotLocked {
		locked := gen == mgr.generation && mgr.snapshotLocked
		mgr.mu.Unlock()
		if removeFile != nil {
			removeFile()
		}
		if locked {
			return nil, sftpsync.ErrSnapshotRecovery
		}
		return nil, sftpsync.ErrServerClosed
	}
	mgr.mergeQueue = append(mgr.mergeQueue, item)
	mgr.mu.Unlock()

	rollback := func() {
		mgr.mu.Lock()
		if gen == mgr.generation {
			for i := len(mgr.mergeQueue) - 1; i >= 0; i-- {
				if (item.path != "" && mgr.mergeQueue[i].path == item.path) || (item.path == "" && mgr.mergeQueue[i].stat == item.stat) {
					mgr.mergeQueue = append(mgr.mergeQueue[:i], mgr.mergeQueue[i+1:]...)
					break
				}
			}
		}
		mgr.mu.Unlock()
		if removeFile != nil {
			removeFile()
		}
	}
	return rollback, nil
}

func (mgr *sftpSyncServerManager) wakeMergeDrain(gen uint64) {
	mgr.mu.Lock()
	if gen != mgr.generation {
		mgr.mu.Unlock()
		return
	}
	owner := mgr.ownerWindow()
	if owner == nil || owner.appAccessBlocked() {
		mgr.pendingMerge = true
		mgr.mu.Unlock()
		return
	}
	mgr.mu.Unlock()

	if !owner.aiPost(func(s *State) {
		s.drainSFTPServerMerges()
	}) {
		// The owner closed between picking it and posting: keep the queued
		// snapshot for the next leader / reconcile instead of stranding it.
		mgr.mu.Lock()
		mgr.pendingMerge = true
		mgr.mu.Unlock()
	}
}

// scheduleMergeRetry re-attempts a queued merge after a transient local failure
// (such as an IME composition blocking the note flush). Called under mgr.mu.
func (mgr *sftpSyncServerManager) scheduleMergeRetry(gen uint64) {
	if mgr.mergeRetryTimer != nil {
		return
	}
	mgr.mergeRetryTimer = time.AfterFunc(2*time.Second, func() {
		mgr.mu.Lock()
		mgr.mergeRetryTimer = nil
		stale := gen != mgr.generation
		mgr.mu.Unlock()
		if stale {
			return
		}
		mgr.postToOwner(func(s *State) {
			s.resumeSFTPServerPendingMerges()
		})
	})
}

func (state *State) resumeSFTPServerPendingMerges() {
	if state.closed || state.appAccessBlocked() {
		return
	}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	if !mgr.pendingMerge && len(mgr.mergeQueue) == 0 {
		mgr.mu.Unlock()
		return
	}
	if len(mgr.mergeQueue) == 0 && mgr.server != nil {
		if current, st, ok := mgr.server.CurrentData(); ok && len(current) > 0 {
			mgr.mergeQueue = append(mgr.mergeQueue, queuedServerWrite{data: current, stat: st})
		}
	}
	mgr.pendingMerge = false
	mgr.mu.Unlock()
	state.drainSFTPServerMerges()
}

func (state *State) drainSFTPServerMerges() {
	if state.closed || state.appAccessBlocked() {
		return
	}
	leader := state.syncLeader()
	if leader != state {
		leader.drainSFTPServerMerges()
		return
	}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	if mgr.merging || len(mgr.mergeQueue) == 0 {
		mgr.mu.Unlock()
		return
	}
	item := mgr.mergeQueue[0]
	mgr.mergeQueue = mgr.mergeQueue[1:]
	srv := mgr.server
	gen := mgr.generation
	mgr.mergeOpID++
	opID := mgr.mergeOpID
	mgr.merging = true
	mgr.mergeOwner = state
	itemCopy := item
	mgr.inFlightMerge = &itemCopy
	mgr.mu.Unlock()

	opened := state.secrets.vault
	if opened == nil || !opened.KeyLoaded() {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.mergeOpID {
			mgr.merging = false
			mgr.mergeOwner = nil
			mgr.inFlightMerge = nil
			mgr.pendingMerge = true
			mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
		}
		mgr.mu.Unlock()
		return
	}
	backupPassword, found, err := opened.Get(backupPasswordSecret)
	if err != nil || !found {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.mergeOpID {
			mgr.merging = false
			mgr.mergeOwner = nil
			mgr.inFlightMerge = nil
			mgr.pendingMerge = true
			mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
			mgr.err = state.messages.Tools.SFTPServerErrBackupPassword
			mgr.scheduleMergeRetry(gen)
		}
		mgr.mu.Unlock()
		mgr.notifyAllWindows()
		return
	}

	// Decrypt off the window thread so Argon2id never stalls UI painting.
	spool := mgr.spool
	go func() {
		payload := item.data
		var openErr error
		if len(payload) == 0 && item.path != "" && spool != nil {
			payload, openErr = spool.Read(sftpsync.PendingUpload{Path: item.path, Stat: item.stat})
		}
		var remote backup.Document
		if openErr == nil {
			remote, openErr = backup.Open(payload, backupPassword)
		}
		if !mgr.postToOwner(func(s *State) {
			s.applySFTPServerMerge(mgr, gen, opID, srv, backupPassword, item, remote, openErr)
		}) {
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.mergeOpID {
				mgr.merging = false
				mgr.mergeOwner = nil
				mgr.inFlightMerge = nil
				mgr.pendingMerge = true
				mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
			}
			mgr.mu.Unlock()
		}
	}()
}

func (state *State) applySFTPServerMerge(mgr *sftpSyncServerManager, gen, opID uint64, srv *sftpsync.Server, backupPassword string, item queuedServerWrite, remote backup.Document, openErr error) {
	// finish always runs on the window that is alive right now (s), never on a
	// captured one that may have closed while the decrypt/seal was in flight.
	finish := func(s *State, errMsg string, removeSpool bool) {
		mgr.mu.Lock()
		if gen != mgr.generation || opID != mgr.mergeOpID {
			mgr.mu.Unlock()
			return
		}
		spool := mgr.spool
		mgr.merging = false
		mgr.mergeOwner = nil
		mgr.inFlightMerge = nil
		if errMsg != "" {
			mgr.err = errMsg
		} else {
			mgr.err = ""
			mgr.lastSync = s.options.WallNow()
		}
		more := len(mgr.mergeQueue) > 0
		needPublish := mgr.pendingPublish
		if more && (s.closed || s.appAccessBlocked()) {
			mgr.pendingMerge = true
		}
		mgr.mu.Unlock()
		if removeSpool && item.path != "" && spool != nil {
			_ = spool.Remove(sftpsync.PendingUpload{Path: item.path})
		}
		mgr.notifyAllWindows()
		if s.closed || s.appAccessBlocked() {
			return
		}
		if more {
			s.drainSFTPServerMerges()
			return
		}
		if needPublish {
			s.scheduleSFTPServerPublishNow()
		}
	}
	mgr.mu.Lock()
	stale := gen != mgr.generation || opID != mgr.mergeOpID
	mgr.mu.Unlock()
	if stale {
		return
	}
	if state.closed || state.appAccessBlocked() {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.mergeOpID {
			mgr.merging = false
			mgr.mergeOwner = nil
			mgr.inFlightMerge = nil
			mgr.pendingMerge = true
			mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
		}
		mgr.mu.Unlock()
		return
	}
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			// Already removed spool file; advance to the next item.
			finish(state, "", false)
			return
		}
		if errors.Is(openErr, backup.ErrNotBackup) || errors.Is(openErr, backup.ErrTooLarge) {
			// Permanently malformed payload that can never decrypt under any
			// password: surface the error and remove it so subsequent valid
			// uploads are not blocked forever.
			finish(state, state.backupErrorText(openErr), true)
			return
		}
		// Keep retryable failures (wrong password before correction, transient
		// I/O errors) in the pending queue instead of silently losing them.
		var retryImmediately bool
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.mergeOpID {
			mgr.merging = false
			mgr.mergeOwner = nil
			mgr.inFlightMerge = nil
			mgr.pendingMerge = true
			mgr.err = state.backupErrorText(openErr)
			mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
			if mgr.runtimeKey.backupPasswordHash != sha256.Sum256([]byte(backupPassword)) {
				retryImmediately = true
			} else {
				mgr.scheduleMergeRetry(gen)
			}
		}
		mgr.mu.Unlock()
		mgr.notifyAllWindows()
		if retryImmediately {
			state.drainSFTPServerMerges()
		}
		return
	}
	mgr.mu.Lock()
	if gen == mgr.generation && opID == mgr.mergeOpID {
		if mgr.runtimeKey.backupPasswordHash != sha256.Sum256([]byte(backupPassword)) {
			// Backup password rotated while this upload was being decrypted
			// with the old password: trigger a follow-up publish to re-seal
			// under the new password while preserving pass-through data.
			mgr.pendingPublish = true
		}
	}
	mgr.mu.Unlock()
	if state.syncScope.empty() {
		state.recordSFTPServerSnapshotPassword(mgr, backupPassword)
		finish(state, "", true)
		return
	}

	state.sync.holdBack = true
	upload, err := state.mergeRemote(remote, false)
	if !state.aiPost(func(s *State) { s.sync.holdBack = false }) {
		state.sync.holdBack = false
	}
	if err != nil {
		// A transient local failure (an IME composition blocking the note flush,
		// a busy store) must not drop the peer's upload: put it back and retry
		// shortly instead of draining the rest of the queue into the same error.
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.mergeOpID {
			mgr.merging = false
			mgr.mergeOwner = nil
			mgr.inFlightMerge = nil
			mgr.pendingMerge = true
			mgr.err = state.backupErrorText(err)
			mgr.mergeQueue = append([]queuedServerWrite{item}, mgr.mergeQueue...)
			mgr.scheduleMergeRetry(gen)
		}
		mgr.mu.Unlock()
		mgr.notifyAllWindows()
		return
	}
	if upload == nil || srv == nil {
		state.recordSFTPServerSnapshotPassword(mgr, backupPassword)
		finish(state, "", true)
		return
	}

	// Host A had newer records not present in the peer's upload: seal the union
	// off the window thread and publish via CAS against the upload's original
	// commit mtime so a concurrent peer upload that arrived during decrypt/merge
	// is never overwritten.
	expectMtime := item.stat.ModTime
	doc := *upload
	usedPWHash := sha256.Sum256([]byte(backupPassword))
	mgr.mu.Lock()
	sealHook := mgr.afterSealHook
	mgr.mu.Unlock()
	go func() {
		sealed, sealErr := backup.Seal(doc, backupPassword)
		if sealHook != nil {
			sealHook()
		}
		var pubErr error
		var applied bool
		if sealErr == nil {
			applied, pubErr = srv.PublishIfMatch(true, expectMtime, sealed)
		}
		if !mgr.postToOwner(func(s *State) {
			if sealErr != nil {
				mgr.mu.Lock()
				if gen == mgr.generation && opID == mgr.mergeOpID {
					mgr.pendingPublish = true
				}
				mgr.mu.Unlock()
				finish(s, s.backupErrorText(sealErr), true)
				return
			}
			if pubErr != nil && !errors.Is(pubErr, sftpsync.ErrServerClosed) {
				mgr.mu.Lock()
				if gen == mgr.generation && opID == mgr.mergeOpID {
					mgr.pendingPublish = true
				}
				mgr.mu.Unlock()
				finish(s, pubErr.Error(), true)
				return
			}
			if applied && pubErr == nil {
				s.recordSFTPServerSnapshotPassword(mgr, backupPassword)
			}
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.mergeOpID {
				if !applied && pubErr == nil {
					// Another upload arrived while merging/sealing; let it merge and republish.
					mgr.pendingPublish = true
				}
				if mgr.runtimeKey.backupPasswordHash != usedPWHash {
					// Backup password rotated while asynchronous sealing/publishing
					// was in flight with the old password: follow up with a publish
					// that decrypts via the recorded old password and re-seals under
					// the new password without losing pass-through records.
					mgr.pendingPublish = true
				}
			}
			mgr.mu.Unlock()
			finish(s, "", true)
		}) {
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.mergeOpID {
				mgr.merging = false
				mgr.mergeOwner = nil
				mgr.inFlightMerge = nil
				if applied && pubErr == nil {
					mgr.lastSnapshotPassword = backupPassword
				}
				if !applied || pubErr != nil || sealErr != nil {
					mgr.pendingPublish = true
				}
				if mgr.runtimeKey.backupPasswordHash != usedPWHash {
					mgr.pendingPublish = true
				}
			}
			mgr.mu.Unlock()
		}
	}()
}

// scheduleSFTPServerPublish schedules a debounced local snapshot publication
// to the embedded SFTP server when local shared data or vault secrets change.
func (state *State) scheduleSFTPServerPublish() {
	if browserPlatform() || state.closed || state.appAccessBlocked() || state.sync.holdBack || !state.sftpServer.Enabled {
		return
	}
	if state.syncScope.empty() {
		return
	}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	if !mgr.running || mgr.server == nil {
		mgr.mu.Unlock()
		return
	}
	if mgr.merging || len(mgr.mergeQueue) > 0 {
		mgr.pendingPublish = true
		mgr.mu.Unlock()
		return
	}
	if mgr.publishing {
		mgr.publishAgain = true
		mgr.mu.Unlock()
		return
	}
	if mgr.publishTimer != nil {
		mgr.mu.Unlock()
		return
	}
	delay := state.sftpPublishDelay()
	gen := mgr.generation
	mgr.publishTimer = time.AfterFunc(delay, func() {
		mgr.mu.Lock()
		mgr.publishTimer = nil
		if gen != mgr.generation {
			mgr.mu.Unlock()
			return
		}
		mgr.mu.Unlock()
		if !mgr.postToOwner(func(s *State) {
			s.publishSFTPServerSnapshot()
		}) {
			mgr.mu.Lock()
			if gen == mgr.generation {
				mgr.pendingPublish = true
			}
			mgr.mu.Unlock()
		}
	})
	mgr.mu.Unlock()
}

func (state *State) scheduleSFTPServerPublishNow() {
	if browserPlatform() || state.closed || state.appAccessBlocked() || !state.sftpServer.Enabled {
		return
	}
	state.publishSFTPServerSnapshot()
}

func (state *State) snapshotFallbackPasswords(mgr *sftpSyncServerManager, currentPW string) []string {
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
	mgr.mu.Lock()
	memPW := mgr.lastSnapshotPassword
	mgr.mu.Unlock()
	add(memPW)
	if opened := state.secrets.vault; opened != nil && opened.KeyLoaded() {
		if stored, found, err := opened.Get(sftpServerSnapshotPasswordSecret); err == nil && found {
			add(stored)
		}
	}
	return out
}

func (state *State) recordSFTPServerSnapshotPassword(mgr *sftpSyncServerManager, pw string) {
	if pw == "" {
		return
	}
	mgr.mu.Lock()
	mgr.lastSnapshotPassword = pw
	mgr.mu.Unlock()
	if opened := state.secrets.vault; opened != nil && opened.KeyLoaded() {
		if existing, found, err := opened.Get(sftpServerSnapshotPasswordSecret); err == nil && (!found || existing != pw) {
			_ = opened.Set(sftpServerSnapshotPasswordSecret, pw)
		}
	}
}

func (state *State) publishSFTPServerSnapshot() {
	if state.closed || state.appAccessBlocked() || !state.sftpServer.Enabled {
		return
	}
	leader := state.syncLeader()
	if leader != state {
		leader.publishSFTPServerSnapshot()
		return
	}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	if !mgr.running || mgr.server == nil {
		mgr.mu.Unlock()
		return
	}
	// Serialize publish behind any active/queued remote merge so unmerged peer
	// records can never be overwritten by a local publish.
	if mgr.merging || len(mgr.mergeQueue) > 0 {
		mgr.pendingPublish = true
		mgr.mu.Unlock()
		return
	}
	if mgr.publishing {
		mgr.publishAgain = true
		mgr.mu.Unlock()
		return
	}
	srv := mgr.server
	gen := mgr.generation
	mgr.publishOpID++
	opID := mgr.publishOpID
	mgr.publishing = true
	mgr.publishOwner = state
	mgr.publishAgain = false
	mgr.pendingPublish = false
	mgr.mu.Unlock()

	opened := state.secrets.vault
	if opened == nil || !opened.KeyLoaded() {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.publishOpID {
			mgr.publishing = false
			mgr.publishOwner = nil
			mgr.pendingPublish = true
		}
		mgr.mu.Unlock()
		return
	}
	backupPassword, found, err := opened.Get(backupPasswordSecret)
	if err != nil || !found {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.publishOpID {
			mgr.publishing = false
			mgr.publishOwner = nil
		}
		mgr.mu.Unlock()
		return
	}
	prevPasswords := state.snapshotFallbackPasswords(mgr, backupPassword)

	existingBytes, existingStat, hasExisting := srv.CurrentData()
	go func() {
		var existingDoc backup.Document
		var openErr error
		var rotatedFromPrev bool
		missing := !hasExisting || len(existingBytes) == 0
		if !missing {
			existingDoc, openErr = backup.Open(existingBytes, backupPassword)
			if errors.Is(openErr, backup.ErrWrongPassword) {
				for _, prevPW := range prevPasswords {
					if doc, err := backup.Open(existingBytes, prevPW); err == nil {
						existingDoc, openErr, rotatedFromPrev = doc, nil, true
						break
					}
				}
			}
		}
		if !mgr.postToOwner(func(s *State) {
			s.finishSFTPServerPublish(mgr, gen, opID, srv, backupPassword, existingDoc, openErr, hasExisting, existingStat.ModTime, missing, rotatedFromPrev)
		}) {
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.publishOpID {
				mgr.publishing = false
				mgr.publishOwner = nil
				mgr.pendingPublish = true
			}
			mgr.mu.Unlock()
		}
	}()
}

func (state *State) finishSFTPServerPublish(mgr *sftpSyncServerManager, gen, opID uint64, srv *sftpsync.Server, backupPassword string, existing backup.Document, openErr error, expectHas bool, expectMtime int64, missing bool, rotatedFromPrev bool) {
	// done always runs on the window that is alive right now (s), never on a
	// captured one that may have closed while the decrypt/seal was in flight.
	done := func(s *State, errMsg string) {
		mgr.mu.Lock()
		if gen != mgr.generation || opID != mgr.publishOpID {
			mgr.mu.Unlock()
			return
		}
		mgr.publishing = false
		mgr.publishOwner = nil
		if errMsg != "" {
			mgr.err = errMsg
		} else {
			mgr.err = ""
			mgr.lastSync = s.options.WallNow()
		}
		again := mgr.publishAgain || mgr.pendingPublish
		mgr.publishAgain = false
		if again && (s.closed || s.appAccessBlocked()) {
			mgr.pendingPublish = true
		}
		mgr.mu.Unlock()
		mgr.notifyAllWindows()
		if again && !s.closed && !s.appAccessBlocked() {
			s.scheduleSFTPServerPublish()
		}
	}
	mgr.mu.Lock()
	stale := gen != mgr.generation || opID != mgr.publishOpID
	mgr.mu.Unlock()
	if stale {
		return
	}
	if state.closed || state.appAccessBlocked() {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.publishOpID {
			mgr.publishing = false
			mgr.publishOwner = nil
			mgr.pendingPublish = true
		}
		mgr.mu.Unlock()
		return
	}
	if openErr != nil {
		if errors.Is(openErr, backup.ErrWrongPassword) {
			// Never overwrite an unreadable shared snapshot: it may contain
			// pass-through peer records for sync categories disabled here.
			// Keep remote uploads locked out, preserve the file untouched, and
			// prompt recovery.
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.publishOpID {
				mgr.snapshotLocked = true
			}
			mgr.mu.Unlock()
			done(state, state.messages.Tools.SFTPServerErrSnapshotRecovery)
			return
		}
		done(state, state.backupErrorText(openErr))
		return
	}
	if !missing && existing.Format > configFormat {
		// Never re-seal or overwrite a snapshot written by a newer Motty format
		// (even when every sync category is turned off and the backup password
		// changed): unmarshaling into an older Document drops newer fields.
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.publishOpID {
			mgr.snapshotLocked = true
		}
		mgr.mu.Unlock()
		done(state, state.backupErrorText(backup.ErrTooNew))
		return
	}
	if !rotatedFromPrev {
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.publishOpID {
			mgr.snapshotLocked = false
		}
		mgr.mu.Unlock()
	}
	if !missing && !rotatedFromPrev {
		state.recordSFTPServerSnapshotPassword(mgr, backupPassword)
	}
	// Always merge any unmerged records/secrets from existing before composing
	// the outbound snapshot so publishing can never discard unread or
	// pass-through peer updates.
	var upload *backup.Document
	var err error
	if state.syncScope.empty() {
		if rotatedFromPrev {
			copyDoc := existing
			upload = &copyDoc
		}
	} else {
		state.sync.holdBack = true
		upload, err = state.mergeRemote(existing, missing || rotatedFromPrev)
		if !state.aiPost(func(s *State) { s.sync.holdBack = false }) {
			state.sync.holdBack = false
		}
		if err != nil {
			done(state, state.backupErrorText(err))
			return
		}
	}
	usedPWHash := sha256.Sum256([]byte(backupPassword))
	if upload == nil {
		var pwChanged bool
		if opened := state.secrets.vault; opened != nil && opened.KeyLoaded() {
			if curPW, found, getErr := opened.Get(backupPasswordSecret); getErr == nil && found && curPW != "" && curPW != backupPassword {
				pwChanged = true
			}
		}
		mgr.mu.Lock()
		if gen == mgr.generation && opID == mgr.publishOpID {
			if pwChanged {
				mgr.pendingPublish = true
			} else {
				mgr.runtimeKey.backupPasswordHash = usedPWHash
			}
			mgr.publishing = false
			mgr.publishOwner = nil
			mgr.err = ""
			again := mgr.publishAgain || mgr.pendingPublish
			mgr.publishAgain = false
			mgr.mu.Unlock()
			mgr.notifyAllWindows()
			if again {
				state.scheduleSFTPServerPublish()
			}
			return
		}
		mgr.mu.Unlock()
		return
	}
	doc := *upload
	go func() {
		sealed, sealErr := backup.Seal(doc, backupPassword)
		var pubErr error
		var applied bool
		if sealErr == nil {
			applied, pubErr = srv.PublishIfMatch(expectHas, expectMtime, sealed)
		}
		if !mgr.postToOwner(func(s *State) {
			if sealErr != nil {
				done(s, s.backupErrorText(sealErr))
				return
			}
			if pubErr != nil && !errors.Is(pubErr, sftpsync.ErrServerClosed) {
				done(s, pubErr.Error())
				return
			}
			if applied && pubErr == nil {
				s.recordSFTPServerSnapshotPassword(mgr, backupPassword)
			}
			var pwChanged bool
			if opened := s.secrets.vault; opened != nil && opened.KeyLoaded() {
				if curPW, found, getErr := opened.Get(backupPasswordSecret); getErr == nil && found && curPW != "" && curPW != backupPassword {
					pwChanged = true
				}
			}
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.publishOpID {
				if !applied && pubErr == nil {
					// A peer uploaded while we were sealing; re-publish after its merge.
					mgr.pendingPublish = true
				}
				if applied && pubErr == nil {
					mgr.snapshotLocked = false
				}
				if pwChanged {
					// Backup password rotated again during asynchronous sealing:
					// re-seal under the newer password on the follow-up publish.
					mgr.pendingPublish = true
				} else if applied && pubErr == nil {
					mgr.runtimeKey.backupPasswordHash = usedPWHash
				}
			}
			mgr.mu.Unlock()
			done(s, "")
		}) {
			mgr.mu.Lock()
			if gen == mgr.generation && opID == mgr.publishOpID {
				mgr.publishing = false
				mgr.publishOwner = nil
				if applied && pubErr == nil {
					mgr.lastSnapshotPassword = backupPassword
				}
				mgr.pendingPublish = true
			}
			mgr.mu.Unlock()
		}
	}()
}

// --- Settings UI & Actions for Embedded SFTP Server ----------------------

func (state *State) sftpServerStatusText() (rowText, detailText string) {
	m := state.messages.Tools
	cfg := state.sftpServer.normalized()
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	running, displayAddr, fp, errMsg, lastSync := mgr.running, mgr.displayAddr, mgr.fingerprint, mgr.err, mgr.lastSync
	mgr.mu.Unlock()

	if !cfg.Enabled {
		return m.SFTPServerRowOff, m.SFTPServerHint
	}
	if errMsg != "" {
		return fmt.Sprintf(m.SFTPServerRowFailedFmt, errMsg), m.SFTPServerHint
	}
	if !running {
		return m.SFTPServerRowStarting, m.SFTPServerHint
	}
	rowText = fmt.Sprintf(m.SFTPServerRowRunningFmt, cfg.effectiveUser(), displayAddr)
	parts := make([]string, 0, 3)
	if fp != "" {
		parts = append(parts, fmt.Sprintf(m.SFTPServerFingerprintFmt, fp))
	}
	if !lastSync.IsZero() {
		parts = append(parts, fmt.Sprintf(m.SyncRunLastFmt, lastSync.Local().Format("2006-01-02 15:04")))
	}
	parts = append(parts, m.SFTPServerFirewallHint)
	return rowText, strings.Join(parts, " · ")
}

func (state *State) copySFTPServerConnectionInfo() {
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	running, copyAddr, fp := mgr.running, mgr.copyAddr, mgr.fingerprint
	mgr.mu.Unlock()
	if !running || copyAddr == "" {
		return
	}
	cfg := state.sftpServer.normalized()
	info := fmt.Sprintf("%s@%s", cfg.effectiveUser(), copyAddr)
	if fp != "" {
		info += "\n" + fp
	}
	if state.options.SetClipboardText != nil {
		_ = state.options.SetClipboardText(info)
	}
	state.status = state.messages.Tools.SFTPServerCopied
}

func (state *State) defaultSFTPServerListenAddrForUI() string {
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	webDefault := mgr.webDefaultListenAddr
	mgr.mu.Unlock()
	if webDefault != "" {
		return webDefault
	}
	return defaultSFTPServerListenAddr()
}

func (state *State) toggleSFTPServer() {
	wasAll := state.effectiveAgentHostMode() == agentHostModeAll
	if !state.sftpServer.Enabled {
		// If credentials or backup password are not set yet, open config dialog.
		hasPW := state.hasSyncSecret(sftpServerPasswordSecret)
		hasKeys := strings.TrimSpace(state.sftpServer.AuthorizedKeys) != ""
		hasBackup := state.hasSyncSecret(backupPasswordSecret)
		if (!hasPW && !hasKeys) || !hasBackup {
			state.openSFTPServerConfigure(true)
			return
		}
		state.sftpServer.Enabled = true
	} else {
		state.sftpServer.Enabled = false
	}
	state.save()
	state.reconcileSFTPServer()
	if wasAll {
		state.setAgentHostMode(agentHostModeAll)
		state.save()
		state.syncWebAgentHosts()
	}
}

func (state *State) openSFTPServerConfigure(enableOnSave bool) {
	m := state.messages.Tools
	cfg := state.sftpServer.normalized()
	defaultAddr := state.defaultSFTPServerListenAddrForUI()
	dlg := formDialog{
		title:       m.SFTPServerDialogTitle,
		description: m.SFTPServerDialogDescription,
		submit:      m.SyncSave,
		run: func(state *State, form *formDialog) string {
			return state.runSFTPServerConfigure(form, enableOnSave)
		},
	}
	if state.hasSyncSecret(sftpServerPasswordSecret) {
		dlg.checkLabel = m.SFTPServerClearPassword
		dlg.checkDescription = m.SFTPServerClearPasswordDescription
	}
	form := state.openForm(dlg,
		formField{label: m.SFTPServerListenAddr, placeholder: defaultAddr},
		formField{label: m.SFTPServerUser, placeholder: sftpsync.DefaultUser},
		formField{label: m.SFTPServerPassword, placeholder: m.SFTPServerPasswordPlaceholder, secure: true},
		formField{label: m.SFTPServerAuthorizedKeys, placeholder: "ssh-ed25519 AAAA...", multiline: true},
		formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true},
	)
	if cfg.ListenAddr != "" {
		form.set(0, cfg.ListenAddr)
	} else {
		form.set(0, defaultAddr)
	}
	if cfg.User != "" {
		form.set(1, cfg.User)
	}
	if cfg.AuthorizedKeys != "" {
		form.set(3, cfg.AuthorizedKeys)
	}
}

func (state *State) runSFTPServerConfigure(form *formDialog, enableOnSave bool) string {
	m := state.messages.Tools
	listenAddr := strings.TrimSpace(form.value(0))
	if listenAddr == "" {
		listenAddr = state.defaultSFTPServerListenAddrForUI()
	}
	_, portStr, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return m.SFTPServerErrListenAddr
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return m.SFTPServerErrListenAddr
	}
	user := strings.TrimSpace(form.value(1))
	if user == "" {
		user = sftpsync.DefaultUser
	}
	password := form.value(2)
	clearPassword := form.checked && password == ""
	if password != "" && len(password) < backup.MinPasswordLength {
		return m.BackupErrPasswordShort
	}
	authKeysText := strings.TrimSpace(form.value(3))
	if authKeysText != "" {
		if _, err := sftpsync.ParseAuthorizedKeys(authKeysText); err != nil {
			return m.SFTPServerErrAuthorizedKeys
		}
	}
	backupPassword := form.value(4)
	havePassword := state.hasSyncSecret(sftpServerPasswordSecret) && !clearPassword
	haveBackup := state.hasSyncSecret(backupPasswordSecret)
	if password == "" && !havePassword && authKeysText == "" {
		return m.SFTPServerErrNoAuth
	}
	if backupPassword == "" && !haveBackup {
		return m.SFTPServerErrBackupPassword
	}
	if backupPassword != "" && len(backupPassword) < backup.MinPasswordLength {
		return m.BackupErrPasswordShort
	}
	if message := state.saveSFTPServerSecrets(password, backupPassword); message != "" {
		return message
	}
	if clearPassword {
		if opened := state.secrets.vault; opened != nil {
			if err := opened.Delete(sftpServerPasswordSecret); err != nil {
				return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
			}
		}
	}
	wasAll := state.effectiveAgentHostMode() == agentHostModeAll
	enabled := state.sftpServer.Enabled || enableOnSave
	state.sftpServer = savedSFTPServer{
		Enabled:        enabled,
		ListenAddr:     listenAddr,
		User:           user,
		AuthorizedKeys: authKeysText,
	}
	state.save()
	state.reconcileSFTPServer()
	if wasAll {
		state.setAgentHostMode(agentHostModeAll)
		state.save()
		state.syncWebAgentHosts()
	}
	return ""
}

func (state *State) saveSFTPServerSecrets(password, backupPassword string) string {
	m := state.messages.Tools
	opened := state.secrets.vault
	if opened == nil {
		return m.SyncErrNeedsVault
	}
	for _, entry := range [...]struct{ name, value string }{
		{sftpServerPasswordSecret, password},
		{backupPasswordSecret, backupPassword},
	} {
		if entry.value == "" {
			continue
		}
		if err := opened.Set(entry.name, entry.value); err != nil {
			if errors.Is(err, vault.ErrNeedsConversion) {
				return m.BackupErrVault
			}
			return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
		}
	}
	return ""
}

// sftpServerErrorText helper used by backupErrorText when needed.
func sftpErrorText(m i18n.ToolsMessages, err error) (string, bool) {
	var hostKeyErr *sftpsync.HostKeyError
	if errors.As(err, &hostKeyErr) {
		if hostKeyErr.Info.Changed {
			return fmt.Sprintf(m.SFTPSyncErrHostKeyChangedFmt, hostKeyErr.Info.Address, hostKeyErr.Info.Fingerprint), true
		}
		return fmt.Sprintf(m.SFTPSyncErrHostKeyUnknownFmt, hostKeyErr.Info.Address, hostKeyErr.Info.Fingerprint), true
	}
	switch {
	case errors.Is(err, sftpsync.ErrHostMissing):
		return m.SFTPSyncErrHostMissing, true
	case errors.Is(err, sftpsync.ErrInteractiveOnly):
		return m.SFTPSyncErrInteractiveOnly, true
	case errors.Is(err, sftpsync.ErrNoCredentials):
		return m.SFTPSyncErrNoCredentials, true
	case errors.Is(err, sftpsync.ErrUnsupportedAuth):
		return m.SFTPSyncErrUnsupportedAuth, true
	}
	return "", false
}
