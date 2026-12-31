//go:build !js

package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/backup"
	"motty/internal/configstore"
	"motty/internal/sftpsync"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

func (state *State) switchSync(next syncState) {
	state.replaceSyncTarget(next)
}

func pumpSyncUntil(t *testing.T, timeout time.Duration, states []*State, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, s := range states {
			s.Wake()
		}
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

func newIsolatedSyncState(t *testing.T, group *Group) *State {
	t.Helper()
	dir := t.TempDir()
	opts := testOptions(t)
	opts.Group = group
	opts.KnownHostsPath = filepath.Join(dir, "known_hosts")
	opts.StatePath = filepath.Join(dir, "config.db")
	s := newTestState(t, opts)
	s.syncDelay = 20 * time.Millisecond
	return s
}

func addTestSSHHost(t *testing.T, s *State, catalogID, label, addr string, port uint16, user, password string) Host {
	t.Helper()
	h := Host{
		ID:        s.nextHostID,
		CatalogID: catalogID,
		Label:     label,
		Address:   addr,
		Port:      port,
		User:      user,
		Protocol:  protocolSSH,
	}
	s.nextHostID++
	s.hosts = append(s.hosts, h)
	if password != "" {
		secretName := hostSecretName(catalogID, passwordPart(h, sshconn.Endpoint{Host: h.Address, Port: h.Port, User: s.login(h)}))
		if err := s.secrets.vault.Set(secretName, password); err != nil {
			t.Fatalf("vault.Set(%q): %v", secretName, err)
		}
	}
	s.hostDataChanged()
	return h
}

func addTestNote(t *testing.T, s *State, id, title, body string) {
	t.Helper()
	now := s.options.WallNow().UTC().Format(time.RFC3339)
	s.notes.list = append(s.notes.list, savedNote{
		ID:       id,
		Title:    title,
		Body:     body,
		Created:  now,
		Updated:  now,
		Revision: "rev-" + id,
	})
}

func hasHostID(s *State, catalogID string) bool {
	_, ok := s.hostByCatalogID(catalogID)
	return ok
}

func hasNoteTitle(s *State, title string) bool {
	for _, n := range s.notes.list {
		if n.Title == title {
			return true
		}
	}
	return false
}

func TestSFTPDirectSyncRealtimeBidirectionalAndMCPAuthorization(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "server-sync-pass-123"
		backupPass = "shared-backup-secret-123"
	)

	// Host A: Server host running Motty Desktop with MCP authorized for all hosts
	// and the embedded SFTP sync server enabled.
	groupA := NewGroup()
	hostA := newIsolatedSyncState(t, groupA)
	existingA := addTestSSHHost(t, hostA, "host-a-existing", "Server Existing", "10.0.0.10", 22, "ops", "")
	hostA.setAgentHostMode(agentHostModeAll)
	addTestNote(t, hostA, "note-a-1", "Server Initial Note", "hello from server")
	if err := hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(backupPasswordSecret, backupPass); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer = savedSFTPServer{
		Enabled:    true,
		ListenAddr: "127.0.0.1:0",
		User:       serverUser,
	}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	mgrA.mu.Lock()
	runningA, addrA, fpA := mgrA.running, mgrA.addr, mgrA.fingerprint
	mgrA.mu.Unlock()
	if !runningA || addrA == "" || fpA == "" {
		t.Fatalf("Host A embedded SFTP server failed to start: running=%v addr=%q fp=%q err=%q", runningA, addrA, fpA, mgrA.err)
	}
	_, portStr, err := net.SplitHostPort(addrA)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", addrA, err)
	}
	serverPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("Atoi(%q): %v", portStr, err)
	}

	// Wait for Host A's initial publish so Host B can pull Server Existing right away.
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		_, _, ok := mgrA.server.CurrentData()
		return ok
	})

	// Host B: Everyday desktop host selecting a saved SSH host pointing to Host A's
	// IP with port 22, using port override to reach Host A's embedded SFTP server.
	groupB := NewGroup()
	hostB := newIsolatedSyncState(t, groupB)
	hostB.acceptNewHostKeys = true
	peerEntry := addTestSSHHost(t, hostB, "host-b-peer-a", "My MCP Server", "127.0.0.1", 22, serverUser, serverPass)
	if err := hostB.secrets.vault.Set(backupPasswordSecret, backupPass); err != nil {
		t.Fatal(err)
	}
	hostB.switchSync(syncState{
		kind: syncSFTP,
		sftp: sftpSyncSettings{
			hostID:          peerEntry.CatalogID,
			port:            uint16(serverPort),
			pollIntervalSec: 2,
		},
	})
	hostB.save()

	// Initial sync: Host B pulls Host A's existing host and note.
	hostB.syncNow()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		return !hostB.sync.working && hasHostID(hostB, existingA.CatalogID) && hasNoteTitle(hostB, "Server Initial Note")
	})
	if hostB.sync.err != nil {
		t.Fatalf("Host B initial sync error: %v", hostB.sync.err)
	}

	// 1. Host B manually creates a new SSH host and a new note -> pushes to Host A
	// -> Host A immediately merges AND grants MCP agentHosts authorization because
	// Host A is in agentHostModeAll!
	prodDB := addTestSSHHost(t, hostB, "host-b-prod-db", "Prod DB", "10.0.0.50", 22, "dba", "db-secret")
	addTestNote(t, hostB, "note-b-runbook", "Prod Runbook", "restart carefully")
	hostB.save()
	hostB.syncNow()

	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		return hasHostID(hostA, prodDB.CatalogID) && hasNoteTitle(hostA, "Prod Runbook")
	})

	// Verify desktop MCP sees prodDB immediately.
	if !hostA.agentHosts[prodDB.CatalogID] {
		t.Fatalf("Host A (agentHostModeAll) did not auto-authorize newly synced host %q for MCP", prodDB.CatalogID)
	}
	if _, err := hostA.desktopMCPHost(prodDB.CatalogID); err != nil {
		t.Fatalf("desktopMCPHost(%q) failed after sync: %v", prodDB.CatalogID, err)
	}
	// Verify headless motty mcp-serve permission reader also sees prodDB immediately.
	permitted, err := readAgentPermissions(context.Background(), hostA.options.StatePath, localKey)
	if err != nil {
		t.Fatalf("readAgentPermissions: %v", err)
	}
	if !slices.Contains(permitted.SSH, prodDB.CatalogID) {
		t.Fatalf("headless MCP readAgentPermissions missing newly synced host %q: %+v", prodDB.CatalogID, permitted)
	}

	// 2. Host B deletes prodDB -> pushes to Host A -> Host A immediately removes
	// it and revokes MCP access.
	kept := hostB.hosts[:0]
	for _, h := range hostB.hosts {
		if h.CatalogID != prodDB.CatalogID {
			kept = append(kept, h)
		}
	}
	hostB.hosts = kept
	hostB.hostDataChanged()
	hostB.save()
	hostB.syncNow()

	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		return !hasHostID(hostA, prodDB.CatalogID)
	})
	if hostA.agentHosts[prodDB.CatalogID] {
		t.Fatalf("Host A kept deleted host %q in agentHosts", prodDB.CatalogID)
	}
	if _, err := hostA.desktopMCPHost(prodDB.CatalogID); err == nil {
		t.Fatalf("desktopMCPHost(%q) unexpectedly succeeded after host deletion", prodDB.CatalogID)
	}

	// 3. Host A adds a new host -> publishes to embedded SFTP server -> Host B
	// detects the remote Stat change via runSFTPPoll and pulls it automatically.
	internalAPI := addTestSSHHost(t, hostA, "host-a-internal-api", "Internal API", "10.0.0.99", 22, "api", "")
	hostA.save()
	hostA.publishSFTPServerSnapshot()

	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		if !hostB.sync.working && !hostB.sync.sftpPolling {
			hostB.runSFTPPoll()
		}
		return hasHostID(hostB, internalAPI.CatalogID)
	})
}

func TestSFTPDirectSyncDoesNotAutoGrantMCPWhenFollowMode(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "follow-pass-123"
		backupPass = "follow-backup-secret-123"
	)

	hostA := newIsolatedSyncState(t, NewGroup())
	addTestSSHHost(t, hostA, "host-a-one", "Host A One", "10.0.0.1", 22, "root", "")
	hostA.setAgentHostMode(agentHostModeFollow)
	_ = hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass)
	_ = hostA.secrets.vault.Set(backupPasswordSecret, backupPass)
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peer := addTestSSHHost(t, hostB, "peer-a", "Peer A", "127.0.0.1", uint16(port), serverUser, serverPass)
	added := addTestSSHHost(t, hostB, "host-b-untrusted", "Untrusted Box", "10.0.0.77", 22, "root", "")
	_ = hostB.secrets.vault.Set(backupPasswordSecret, backupPass)
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peer.CatalogID, pollIntervalSec: -1}})
	hostB.save()
	hostB.syncNow()

	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		return hasHostID(hostA, added.CatalogID)
	})
	if hostA.agentHosts[added.CatalogID] {
		t.Fatalf("Host A in Follow mode must NOT auto-grant MCP access to synced host %q", added.CatalogID)
	}
}

func TestSFTPServerQueuesWritesDuringAppLockAndMergesOnUnlock(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "lock-pass-123"
		backupPass = "lock-backup-secret-123"
	)

	hostA := newIsolatedSyncState(t, NewGroup())
	_ = hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass)
	_ = hostA.secrets.vault.Set(backupPasswordSecret, backupPass)
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	// Simulate Host A entering AppLock.
	hostA.appProtection.locked.Store(true)

	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peer := addTestSSHHost(t, hostB, "peer-a", "Peer A", "127.0.0.1", uint16(port), serverUser, serverPass)
	lockedHost := addTestSSHHost(t, hostB, "host-while-locked", "Arrived While Locked", "10.0.0.88", 22, "ops", "")
	_ = hostB.secrets.vault.Set(backupPasswordSecret, backupPass)
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peer.CatalogID, pollIntervalSec: -1}})
	hostB.save()
	hostB.syncNow()

	pumpSyncUntil(t, 5*time.Second, []*State{hostB}, func() bool {
		return !hostB.sync.working && !hostB.sync.last.IsZero()
	})
	if hostB.sync.err != nil {
		t.Fatalf("Host B upload while Host A locked failed: %v", hostB.sync.err)
	}

	// Host A must NOT merge while locked, and must have marked pendingMerge.
	pumpSyncUntil(t, 3*time.Second, []*State{hostA}, func() bool {
		mgrA.mu.Lock()
		pending := mgrA.pendingMerge
		mgrA.mu.Unlock()
		return pending
	})
	if hasHostID(hostA, lockedHost.CatalogID) {
		t.Fatal("Host A merged remote data while AppLock was active")
	}

	// Unlock Host A: pending encrypted writes are merged automatically.
	hostA.appProtection.locked.Store(false)
	hostA.reconcileSFTPServer()

	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		return hasHostID(hostA, lockedHost.CatalogID)
	})
}

func TestSFTPSyncRestoreProtectsTargetHostAndJumpChain(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	jump := addTestSSHHost(t, state, "jump-bastion", "Bastion", "10.0.0.1", 22, "ops", "")
	target := addTestSSHHost(t, state, "sftp-target", "Sync Target", "10.0.0.2", 22222, "motty-sync", "")
	unrelated := addTestSSHHost(t, state, "unrelated-box", "Unrelated", "10.0.0.3", 22, "ops", "")
	state.proxies = append(state.proxies, proxyRecord{
		ID:       1,
		TargetID: target.ID,
		JumpID:   jump.ID,
	})
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: target.CatalogID, pollIntervalSec: -1}})
	state.save()

	// Build a remote backup document that only contains one remote host (none of
	// jump, target, or unrelated).
	remoteHostPayload, err := json.Marshal(recordPayload{
		Ord:  1,
		Data: json.RawMessage(`{"id":"remote-only","label":"Remote Only","address":"10.9.9.9","port":22,"user":"ops"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := backup.Document{
		Format: configFormat,
		Records: []configstore.Record{
			{Kind: "host", ID: "remote-only", Stamp: "000000000001.0000.aaaaaaaa", Payload: remoteHostPayload},
		},
	}

	if _, err := state.applyBackupScope(doc, syncScope{}); err != nil {
		t.Fatalf("applyBackupScope: %v", err)
	}
	if !hasHostID(state, "remote-only") {
		t.Fatal("restore did not add remote-only host")
	}
	if hasHostID(state, unrelated.CatalogID) {
		t.Fatal("restore should have removed unrelated host")
	}
	if !hasHostID(state, target.CatalogID) {
		t.Fatal("restore deleted the SFTP sync target host")
	}
	if !hasHostID(state, jump.CatalogID) {
		t.Fatal("restore deleted the SFTP sync target's jump host")
	}
}

func TestSFTPServerSettingsStoredAsDeviceSettingAndSecretsExcluded(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	state.sftpServer = savedSFTPServer{
		Enabled:    false,
		ListenAddr: "127.0.0.1:22222",
		User:       "motty-sync",
	}
	state.save()

	records, err := state.store().Records()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rec := range records {
		if rec.Kind == kindDeviceSetting && rec.ID == "sftp_sync_server" && !rec.Deleted {
			found = true
		}
		if rec.Kind == kindSetting && rec.ID == "sftp_sync_server" {
			t.Fatal("sftp_sync_server must not be stored as a synced setting")
		}
	}
	if !found {
		t.Fatal("sftp_sync_server device setting record not found")
	}
	if !excludedFromBackup(sftpServerHostKeySecret) || !excludedFromBackup(sftpServerPasswordSecret) {
		t.Fatal("embedded SFTP server secrets must be excluded from backups")
	}
	if _, err := sftpsync.CleanRemotePath("motty/backup.mottybak"); err != nil {
		t.Fatal(err)
	}
}

func TestSFTPDirectSyncAgentHostModeAllSurvivesPeerEntryAndAuthorizesSamePortRemote(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "c1-server-pass-123"
		backupPass = "c1-backup-secret-123"
	)

	hostA := newIsolatedSyncState(t, NewGroup())
	addTestSSHHost(t, hostA, "host-a-init", "Init", "10.0.0.10", 22, "ops", "")
	hostA.setAgentHostMode(agentHostModeAll)
	_ = hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass)
	_ = hostA.secrets.vault.Set(backupPasswordSecret, backupPass)
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	serverPort, _ := strconv.Atoi(portStr)
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		_, _, ok := mgrA.server.CurrentData()
		return ok
	})

	// Host B points directly to 127.0.0.1:<serverPort> with serverUser (no port override),
	// matching isLocalSFTPServerHost on Host A.
	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a-direct", "Peer A Direct", "127.0.0.1", uint16(serverPort), serverUser, serverPass)
	_ = hostB.secrets.vault.Set(backupPasswordSecret, backupPass)
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	hostB.save()

	// Sync 1: peerA arrives on Host A. Host A must NOT authorize peerA, yet MUST
	// keep effectiveAgentHostMode() == agentHostModeAll.
	hostB.syncNow()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		return !hostB.sync.working && hasHostID(hostA, peerA.CatalogID)
	})
	if hostA.agentHosts[peerA.CatalogID] {
		t.Fatalf("Host A must not expose its own SFTP sync entry %q to MCP", peerA.CatalogID)
	}
	if mode := hostA.effectiveAgentHostMode(); mode != agentHostModeAll {
		t.Fatalf("Host A effectiveAgentHostMode downgraded to %v after first sync, want agentHostModeAll", mode)
	}

	// Sync 2: Host B adds both a normal host AND a remote non-local host that
	// happens to share the same port and user as Host A's SFTP server.
	prodDB := addTestSSHHost(t, hostB, "prod-db-after-peer", "Prod DB", "10.0.0.55", 22, "dba", "")
	remoteSamePort := addTestSSHHost(t, hostB, "remote-same-port", "Remote Same Port", "10.99.99.99", uint16(serverPort), serverUser, "")
	hostB.save()
	hostB.syncNow()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA, hostB}, func() bool {
		return hasHostID(hostA, prodDB.CatalogID) && hasHostID(hostA, remoteSamePort.CatalogID)
	})
	if !hostA.agentHosts[prodDB.CatalogID] {
		t.Fatalf("Host A failed to auto-authorize %q on second sync", prodDB.CatalogID)
	}
	if !hostA.agentHosts[remoteSamePort.CatalogID] {
		t.Fatalf("Host A falsely treated remote host %q as local SFTP server", remoteSamePort.CatalogID)
	}
}

func TestSFTPServerPasswordFixMergesExistingPeerUploadInsteadOfWiping(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "c3-server-pass-123"
		wrongPass  = "wrong-backup-pass-111"
		rightPass  = "right-backup-pass-222"
	)

	hostA := newIsolatedSyncState(t, NewGroup())
	_ = hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass)
	_ = hostA.secrets.vault.Set(backupPasswordSecret, wrongPass)
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	serverPort, _ := strconv.Atoi(portStr)
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		_, _, ok := mgrA.server.CurrentData()
		return ok
	})

	// Peer B uploads a valid backup sealed with rightPass directly to Host A's server.
	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a", "Peer A", "127.0.0.1", uint16(serverPort), serverUser, serverPass)
	fromB := addTestSSHHost(t, hostB, "from-b-important", "From B Important", "10.0.0.77", 22, "ops", "secret-from-b")
	hostB.save()
	docB, err := hostB.backupDocument()
	if err != nil {
		t.Fatalf("backupDocument: %v", err)
	}
	sealedB, err := backup.Seal(docB, rightPass)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	storeB, err := hostB.sftpLiveStore()
	if err != nil {
		t.Fatalf("sftpLiveStore: %v", err)
	}
	if _, err := storeB.Put(context.Background(), sealedB, ""); err != nil {
		// Server already has initial snapshot under wrongPass, so replace via NoVersion.
		if _, err = storeB.Put(context.Background(), sealedB, "*"); err != nil {
			t.Fatalf("Put sealedB: %v", err)
		}
	}
	// Host A tries to decrypt with wrongPass and records an error without merging.
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		mgrA.mu.Lock()
		errMsg := mgrA.err
		mgrA.mu.Unlock()
		return errMsg != ""
	})
	if hasHostID(hostA, fromB.CatalogID) {
		t.Fatal("Host A should not have merged before password was fixed")
	}

	// Now user fixes Host A's backup password to rightPass and reconciles.
	if err := hostA.secrets.vault.Set(backupPasswordSecret, rightPass); err != nil {
		t.Fatal(err)
	}
	hostA.reconcileSFTPServer()

	// Host A must merge fromB from the ciphertext sitting on disk instead of wiping it!
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		return hasHostID(hostA, fromB.CatalogID)
	})
}

func TestSFTPPollStaleFinishDoesNotClearActivePollState(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	state.sync.kind = syncSFTP
	state.syncEpoch = 2
	state.sync.sftpPolling = true
	state.sync.sftpPollSeq = 5
	canceled := false
	state.sync.sftpPollCancel = func() { canceled = true }

	// Stale epoch and stale seq callbacks must not clear the active poll.
	state.finishSFTPPoll(1, 5, sftpsync.RemoteStat{}, nil)
	state.finishSFTPPoll(2, 4, sftpsync.RemoteStat{}, nil)
	if !state.sync.sftpPolling || state.sync.sftpPollCancel == nil || canceled {
		t.Fatal("stale finishSFTPPoll cleared active poll state")
	}
}

func TestSFTPSyncMergeProtectsTargetCredentialsFromPeerTombstones(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	jump := addTestSSHHost(t, state, "jump-bastion", "Bastion", "10.0.0.1", 22, "ops", "jump-pass")
	target := addTestSSHHost(t, state, "sftp-target", "Sync Target", "10.0.0.2", 22222, "motty-sync", "target-pass")
	state.proxies = append(state.proxies, proxyRecord{ID: 1, TargetID: target.ID, JumpID: jump.ID})
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: target.CatalogID, pollIntervalSec: -1}})
	state.save()

	targetSecret := hostSecretName(target.CatalogID, passwordPart(target, sshconn.Endpoint{Host: target.Address, Port: target.Port, User: state.login(target)}))
	jumpSecret := hostSecretName(jump.CatalogID, passwordPart(jump, sshconn.Endpoint{Host: jump.Address, Port: jump.Port, User: state.login(jump)}))
	future := configstore.CutoffStamp(state.options.WallNow().Add(time.Hour))

	// A peer deletes the sync target, its jump host and both passwords.
	doc := backup.Document{
		Format: configFormat,
		Records: []configstore.Record{
			{Kind: "host", ID: target.CatalogID, Stamp: future, Deleted: true},
			{Kind: "host", ID: jump.CatalogID, Stamp: future, Deleted: true},
		},
		Secrets: []vault.Secret{
			{Name: targetSecret, Stamp: string(future), Deleted: true},
			{Name: jumpSecret, Stamp: string(future), Deleted: true},
		},
	}
	if _, err := state.mergeRemote(doc, false); err != nil {
		t.Fatalf("mergeRemote: %v", err)
	}
	if !hasHostID(state, target.CatalogID) || !hasHostID(state, jump.CatalogID) {
		t.Fatal("peer tombstones deleted the SFTP sync target or its jump host")
	}
	for name, want := range map[string]string{targetSecret: "target-pass", jumpSecret: "jump-pass"} {
		got, found, err := state.secrets.vault.Get(name)
		if err != nil || !found || got != want {
			t.Fatalf("vault secret %q = (%q, %v, %v), want %q kept", name, got, found, err, want)
		}
	}
}

func TestSFTPSyncRestoreKeepsCurrentTargetConfigAndCredentials(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	target := addTestSSHHost(t, state, "sftp-target", "Sync Target", "10.0.0.2", 22222, "motty-sync", "target-pass")
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: target.CatalogID, pollIntervalSec: -1}})
	state.save()

	targetSecret := hostSecretName(target.CatalogID, passwordPart(target, sshconn.Endpoint{Host: target.Address, Port: target.Port, User: state.login(target)}))
	future := configstore.CutoffStamp(state.options.WallNow().Add(time.Hour))
	oldPayload, err := json.Marshal(recordPayload{
		Ord:  1,
		Data: json.RawMessage(`{"id":"sftp-target","label":"Sync Target","address":"10.0.0.99","port":22,"user":"motty-sync"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := backup.Document{
		Format: configFormat,
		Records: []configstore.Record{
			{Kind: "host", ID: target.CatalogID, Stamp: future, Payload: oldPayload},
		},
		Secrets: []vault.Secret{{Name: targetSecret, Value: "old-pass", Stamp: string(future)}},
	}
	if _, err := state.applyBackupScope(doc, syncScope{}); err != nil {
		t.Fatalf("applyBackupScope: %v", err)
	}
	host, ok := state.hostByCatalogID(target.CatalogID)
	if !ok || host.Address != "10.0.0.2" || host.Port != 22222 {
		t.Fatalf("restore overwrote the sync target host: %+v", host)
	}
	got, found, err := state.secrets.vault.Get(targetSecret)
	if err != nil || !found || got != "target-pass" {
		t.Fatalf("restore overwrote the sync target password: (%q, %v, %v)", got, found, err)
	}
}

func TestSFTPInternalAgentHostFollowsMergedID(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	target := addTestSSHHost(t, state, "sftp-target-new", "Sync Target", "10.0.0.2", 22222, "motty-sync", "")
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: "sftp-target-old", pollIntervalSec: -1}})
	if state.hostCatalog.merged == nil {
		state.hostCatalog.merged = make(map[string]string)
	}
	state.hostCatalog.merged["sftp-target-old"] = target.CatalogID
	if !state.isSyncInternalAgentHost(target) {
		t.Fatal("merged sync target not recognized as internal")
	}
	state.agentHostMode = agentHostModeAll
	if mode := state.effectiveAgentHostMode(); mode != agentHostModeAll {
		t.Fatalf("effectiveAgentHostMode = %v, want All (internal sync host must not downgrade)", mode)
	}
}

func TestSFTPProtectedKeysCoverRawPortZeroRoute(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	target := addTestSSHHost(t, state, "legacy-target", "Legacy", "10.0.0.2", 0, "ops", "")
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: target.CatalogID, pollIntervalSec: -1}})
	protected := state.sftpSyncProtectedKeys()
	for _, port := range []string{"0", "22"} {
		key := configstore.Key{Kind: "proxy", ID: joinKey(target.User, target.Address, port)}
		if !protected[key] {
			t.Fatalf("protected keys missing route key for port %q", port)
		}
	}
}

func TestSFTPSyncVersionRestoreKeepsTargetRecordAndCredentials(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	target := addTestSSHHost(t, state, "sftp-target", "Sync Target", "10.0.0.2", 22222, "motty-sync", "target-pass")
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: target.CatalogID, pollIntervalSec: -1}})
	state.save()

	targetSecret := hostSecretName(target.CatalogID, passwordPart(target, sshconn.Endpoint{Host: target.Address, Port: target.Port, User: state.login(target)}))
	// An old snapshot predating the sync target: one unrelated host, no secrets.
	payload, err := json.Marshal(recordPayload{
		Ord:  1,
		Data: json.RawMessage(`{"id":"old-box","label":"Old","address":"10.0.0.7","port":22,"user":"ops"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := backup.Document{
		Format: configFormat,
		Records: []configstore.Record{
			{Kind: "host", ID: "old-box", Stamp: "000000000001.0000.aaaaaaaa", Payload: payload},
		},
	}
	if _, err := state.applyBackupScopeRestamp(doc, syncScope{}, true); err != nil {
		t.Fatalf("applyBackupScopeRestamp: %v", err)
	}
	if !hasHostID(state, target.CatalogID) {
		t.Fatal("restamp restore deleted the SFTP sync target host record")
	}
	got, found, err := state.secrets.vault.Get(targetSecret)
	if err != nil || !found || got != "target-pass" {
		t.Fatalf("restamp restore cleared the sync target password: (%q, %v, %v)", got, found, err)
	}
}

func TestSFTPSyncHostEditWithPasswordDoesNotDeadlock(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	target := addTestSSHHost(t, state, "sftp-target", "Sync Target", "10.0.0.2", 22222, "motty-sync", "target-pass")
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: target.CatalogID, pollIntervalSec: -1}})
	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, func(context.Context) (*ssh.Client, io.Closer, error) {
		return nil, nil, errors.New("unused")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	state.sync.sftpLive = live
	state.sync.sftpLiveKey = state.sftpSyncLiveKey(target, state.sync.sftp)

	// Simulate submitHostDialog: vault.ApplyWithCommit holds vault.mu while its
	// commit callback calls hostDataChanged -> onSFTPSyncHostCatalogChanged ->
	// sftpSyncLiveKey. Before switching to atomic vault.ChangeVersion, this
	// deadlocked immediately on vault.Len().
	done := make(chan error, 1)
	go func() {
		done <- state.secrets.vault.ApplyWithCommit([]vault.Change{
			{Name: "host:other-box:password", Value: "new-pass"},
		}, func() error {
			state.hostDataChanged()
			return nil
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ApplyWithCommit failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: hostDataChanged re-entered vault mutex during ApplyWithCommit")
	}
	if state.sync.sftpLive != nil {
		t.Fatal("expected cached sftpLive store to reset after vault version changed")
	}
}

func TestSFTPInternalAgentHostPortOverrideAndFoldMergedHostID(t *testing.T) {
	state := newIsolatedSyncState(t, nil)
	normal := addTestSSHHost(t, state, "host-normal", "Normal", "10.0.0.10", 22, "ops", "")
	// Outbound sync target uses port 22 on the host record with a 22222 port override.
	target := addTestSSHHost(t, state, "host-sync-target", "NAS", "10.0.0.20", 22, "ops", "")

	state.setAgentHostMode(agentHostModeAll)
	if !state.agentHosts[target.CatalogID] {
		t.Fatal("target should initially be authorized before SFTP sync is configured")
	}

	// Configuring outbound SFTP sync with a port override must immediately
	// exclude target in "all" mode and agree with sftpsync.EligibleAgentHostIDs.
	state.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{
		hostID:          target.CatalogID,
		port:            22222,
		pollIntervalSec: -1,
	}})
	if !state.isSyncInternalAgentHost(target) {
		t.Fatal("outbound sync target with port override not recognized as internal")
	}
	if state.agentHosts[target.CatalogID] {
		t.Fatal("switchSync left outbound sync target with port override authorized under agentHostModeAll")
	}
	if !state.agentHosts[normal.CatalogID] {
		t.Fatal("normal host should remain authorized")
	}
	if mode := state.effectiveAgentHostMode(); mode != agentHostModeAll {
		t.Fatalf("effectiveAgentHostMode = %v, want All", mode)
	}
	shared := sftpsync.EligibleAgentHostIDs(state.agentHostCandidates(), state.agentHostExclusionPolicy())
	if !slices.Equal(shared, []string{normal.CatalogID}) {
		t.Fatalf("shared EligibleAgentHostIDs = %v, want [%s]", shared, normal.CatalogID)
	}

	// Simulate host deduplication folding "host-sync-target-z" into "host-sync-target-a"
	// while saved.Sync.SFTP still references the dropped ID with port override 22222.
	kept := addTestSSHHost(t, state, "host-sync-target-a", "DupPeer", "10.0.0.30", 22, "ops", "")
	dropped := addTestSSHHost(t, state, "host-sync-target-z", "DupPeer", "10.0.0.30", 22, "ops", "")
	state.hosts = slices.DeleteFunc(state.hosts, func(h Host) bool { return h.CatalogID == dropped.CatalogID })
	state.hostCatalog.indexHosts()
	state.sync = syncState{kind: syncSFTP, sftp: sftpSyncSettings{
		hostID:          dropped.CatalogID,
		port:            22222,
		pollIntervalSec: -1,
	}}
	saved := savedState{
		Sync: &savedSync{
			Kind: "sftp",
			SFTP: &savedSFTPSync{HostID: dropped.CatalogID, Port: 22222},
		},
	}
	folded, err := state.foldMergedHosts(saved, []hostMerge{{dropped: dropped, kept: kept}})
	if err != nil {
		t.Fatalf("foldMergedHosts: %v", err)
	}
	if folded.Sync == nil || folded.Sync.SFTP == nil || folded.Sync.SFTP.HostID != kept.CatalogID {
		t.Fatalf("foldMergedHosts did not rewrite saved.Sync.SFTP.HostID to %q: %+v", kept.CatalogID, folded.Sync)
	}
	if state.sync.sftp.hostID != kept.CatalogID {
		t.Fatalf("state.sync.sftp.hostID = %q, want %q", state.sync.sftp.hostID, kept.CatalogID)
	}
	if !state.isSyncInternalAgentHost(kept) {
		t.Fatal("surviving merged sync target not recognized as internal")
	}

	// Verify local embedded SFTP server alias host (copyAddr LAN IP when bound
	// to 0.0.0.0, as in Web/WASM) is also excluded via the shared policy.
	lanEntry := addTestSSHHost(t, state, "host-lan-self", "LAN Self", "192.0.2.55", 22222, "motty-sync", "")
	state.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "0.0.0.0:22222", User: "motty-sync"}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	mgr.running = true
	mgr.addr = "0.0.0.0:22222"
	mgr.copyAddr = "192.0.2.55:22222"
	mgr.mu.Unlock()
	if !state.isSyncInternalAgentHost(lanEntry) {
		t.Fatal("local embedded SFTP server alias host from copyAddr not excluded")
	}
}

func TestSFTPServerWrongPasswordTwiceRestartThenRecoverPeerUpload(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "pw-recovery-server-123"
		wrongPass1 = "wrong-backup-pass-111"
		wrongPass2 = "wrong-backup-pass-222"
		rightPass  = "right-backup-pass-333"
	)

	// Use an explicit shared directory and keystore so we can simulate a full
	// process restart against the same config.db, vault, and sftp-sync-pending spool.
	dirA := t.TempDir()
	baseOpts := testOptions(t)
	baseOpts.StatePath = filepath.Join(dirA, "config.db")
	baseOpts.KnownHostsPath = filepath.Join(dirA, "known_hosts")
	openHostA := func() *State {
		t.Helper()
		opts := baseOpts
		opts.Group = NewGroup()
		s := newTestState(t, opts)
		s.syncDelay = 20 * time.Millisecond
		return s
	}

	hostA := openHostA()
	if err := hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(backupPasswordSecret, wrongPass1); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	serverPort, _ := strconv.Atoi(portStr)
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		_, _, ok := mgrA.server.CurrentData()
		return ok
	})

	// Peer B uploads a valid backup sealed with rightPass directly to Host A.
	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a", "Peer A", "127.0.0.1", uint16(serverPort), serverUser, serverPass)
	fromB := addTestSSHHost(t, hostB, "from-b-unmerged", "From B Unmerged", "10.0.0.88", 22, "ops", "secret-from-b")
	hostB.save()
	docB, err := hostB.backupDocument()
	if err != nil {
		t.Fatalf("backupDocument: %v", err)
	}
	sealedB, err := backup.Seal(docB, rightPass)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	storeB, err := hostB.sftpLiveStore()
	if err != nil {
		t.Fatalf("sftpLiveStore: %v", err)
	}
	if _, err := storeB.Put(context.Background(), sealedB, "*"); err != nil {
		t.Fatalf("Put sealedB: %v", err)
	}

	pendingDir := filepath.Join(dirA, sftpServerPendingDir)
	countPending := func() int {
		entries, err := os.ReadDir(pendingDir)
		if err != nil {
			return 0
		}
		return len(entries)
	}

	// 1. First wrong password fails and keeps the peer upload spooled on disk.
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		mgrA.mu.Lock()
		errMsg := mgrA.err
		merging := mgrA.merging
		mgrA.mu.Unlock()
		return errMsg != "" && !merging
	})
	if hasHostID(hostA, fromB.CatalogID) {
		t.Fatal("Host A should not have merged under wrongPass1")
	}
	if countPending() != 1 {
		t.Fatalf("pending spool count after wrongPass1 = %d, want 1", countPending())
	}

	// 2. User enters a SECOND wrong password (wrongPass2) and reconciles:
	// MUST NOT take the local password rotation fallback or discard the spooled peer upload!
	if err := hostA.secrets.vault.Set(backupPasswordSecret, wrongPass2); err != nil {
		t.Fatal(err)
	}
	mgrA.mu.Lock()
	mgrA.err = ""
	mgrA.mu.Unlock()
	hostA.reconcileSFTPServer()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		mgrA.mu.Lock()
		errMsg := mgrA.err
		merging := mgrA.merging
		mgrA.mu.Unlock()
		return errMsg != "" && !merging
	})
	if hasHostID(hostA, fromB.CatalogID) {
		t.Fatal("Host A should not have merged under wrongPass2")
	}
	if countPending() != 1 {
		t.Fatalf("second wrong password discarded unmerged peer upload; pending count = %d, want 1", countPending())
	}

	// 3. Simulate full process restart while wrongPass2 is still stored.
	hostA.Close()
	hostA2 := openHostA()
	defer hostA2.Close()
	hostA2.reconcileSFTPServer()
	mgrA2 := hostA2.sftpServerManager()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA2}, func() bool {
		mgrA2.mu.Lock()
		errMsg := mgrA2.err
		merging := mgrA2.merging
		mgrA2.mu.Unlock()
		return errMsg != "" && !merging
	})
	if countPending() != 1 {
		t.Fatalf("restart with wrongPass2 lost pending peer upload; pending count = %d, want 1", countPending())
	}

	// 4. User finally enters the correct backup password and reconciles:
	// Host A2 MUST recover and merge the peer's upload from the durable spool!
	if err := hostA2.secrets.vault.Set(backupPasswordSecret, rightPass); err != nil {
		t.Fatal(err)
	}
	hostA2.reconcileSFTPServer()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA2}, func() bool {
		return hasHostID(hostA2, fromB.CatalogID) && countPending() == 0
	})
	if !hasHostID(hostA2, fromB.CatalogID) {
		t.Fatal("Host A2 failed to recover peer upload after wrongPass1 -> wrongPass2 -> restart -> rightPass")
	}
}

func TestSFTPServerPasswordRotationDuringAsyncSealResealsSnapshot(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "seal-rot-server-123"
		oldPass    = "old-backup-pass-111"
		newPass    = "new-backup-pass-222"
	)

	hostA := newIsolatedSyncState(t, NewGroup())
	addTestSSHHost(t, hostA, "host-a-only", "Host A Only", "10.0.0.10", 22, "ops", "")
	if err := hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(backupPasswordSecret, oldPass); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	serverPort, _ := strconv.Atoi(portStr)
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		_, _, ok := mgrA.server.CurrentData()
		return ok
	})

	// Pause right after asynchronous backup.Seal(doc, oldPass) inside
	// applySFTPServerMerge so we can deterministically rotate backupPassword to
	// newPass before PublishIfMatch + postToOwner finishes.
	inSeal := make(chan struct{})
	allowSealDone := make(chan struct{})
	mgrA.mu.Lock()
	mgrA.afterSealHook = func() {
		close(inSeal)
		<-allowSealDone
	}
	mgrA.mu.Unlock()

	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a", "Peer A", "127.0.0.1", uint16(serverPort), serverUser, serverPass)
	fromB := addTestSSHHost(t, hostB, "from-b-seal-rot", "From B", "10.0.0.99", 22, "ops", "")
	hostB.save()
	docB, err := hostB.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	sealedB, err := backup.Seal(docB, oldPass)
	if err != nil {
		t.Fatal(err)
	}
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	storeB, err := hostB.sftpLiveStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.Put(context.Background(), sealedB, "*"); err != nil {
		t.Fatalf("Put sealedB: %v", err)
	}

	// Wait until Host A has merged fromB and entered async sealing under oldPass.
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		select {
		case <-inSeal:
			return true
		default:
			return false
		}
	})

	// Rotate Host A's backup password to newPass while async sealing is in flight!
	mgrA.mu.Lock()
	mgrA.afterSealHook = nil
	mgrA.mu.Unlock()
	if err := hostA.secrets.vault.Set(backupPasswordSecret, newPass); err != nil {
		t.Fatal(err)
	}
	hostA.reconcileSFTPServer()
	close(allowSealDone)

	// Host A must detect the password rotation after async sealing finishes and
	// re-seal the published snapshot under newPass containing BOTH hosts.
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		raw, _, ok := mgrA.server.CurrentData()
		if !ok || len(raw) == 0 {
			return false
		}
		doc, err := backup.Open(raw, newPass)
		if err != nil {
			return false
		}
		var sawA, sawB bool
		for _, rec := range doc.Records {
			if rec.Kind == "host" && !rec.Deleted {
				if rec.ID == "host-a-only" {
					sawA = true
				}
				if rec.ID == fromB.CatalogID {
					sawB = true
				}
			}
		}
		return sawA && sawB
	})
}

func TestSFTPServerPasswordRotationColdStartResealsOwnSnapshot(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "cold-rot-server-123"
		pass1      = "cold-backup-pass-111"
		pass2      = "cold-backup-pass-222"
		pass3      = "cold-backup-pass-333"
		pass4      = "cold-backup-pass-444"
	)

	dirA := t.TempDir()
	baseOpts := testOptions(t)
	baseOpts.StatePath = filepath.Join(dirA, "config.db")
	baseOpts.KnownHostsPath = filepath.Join(dirA, "known_hosts")
	openHostA := func() *State {
		t.Helper()
		opts := baseOpts
		opts.Group = NewGroup()
		s := newTestState(t, opts)
		s.syncDelay = 20 * time.Millisecond
		return s
	}

	waitSealedWith := func(s *State, password, wantHostID string) {
		t.Helper()
		mgr := s.sftpServerManager()
		pumpSyncUntil(t, 5*time.Second, []*State{s}, func() bool {
			mgr.mu.Lock()
			srv := mgr.server
			errMsg := mgr.err
			merging := mgr.merging
			publishing := mgr.publishing
			mgr.mu.Unlock()
			if srv == nil || errMsg != "" || merging || publishing {
				return false
			}
			raw, _, ok := srv.CurrentData()
			if !ok || len(raw) == 0 {
				return false
			}
			doc, err := backup.Open(raw, password)
			if err != nil {
				return false
			}
			for _, rec := range doc.Records {
				if rec.Kind == "host" && !rec.Deleted && rec.ID == wantHostID {
					return true
				}
			}
			return false
		})
	}

	hostA := openHostA()
	addTestSSHHost(t, hostA, "host-a-cold", "Host A Cold", "10.0.5.10", 22, "ops", "pw-a")
	if err := hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(backupPasswordSecret, pass1); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()
	waitSealedWith(hostA, pass1, "host-a-cold")

	// 1. Disable -> rotate backup password -> re-enable (cold start with empty spool).
	hostA.sftpServer.Enabled = false
	hostA.save()
	hostA.reconcileSFTPServer()
	if err := hostA.secrets.vault.Set(backupPasswordSecret, pass2); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer.Enabled = true
	hostA.save()
	hostA.reconcileSFTPServer()
	waitSealedWith(hostA, pass2, "host-a-cold")

	// 2. Simultaneous listen_addr + backup password change (forces listener restart).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nextAddr := ln.Addr().String()
	_ = ln.Close()
	if err := hostA.secrets.vault.Set(backupPasswordSecret, pass3); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer.ListenAddr = nextAddr
	hostA.save()
	hostA.reconcileSFTPServer()
	waitSealedWith(hostA, pass3, "host-a-cold")

	// 3. Password changed in vault without reconciling SFTP server, followed by
	// a full restart against the same config.db + vault + storage snapshot.
	if err := hostA.secrets.vault.Set(backupPasswordSecret, pass4); err != nil {
		t.Fatal(err)
	}
	hostA.Close()

	hostA2 := openHostA()
	defer hostA2.Close()
	hostA2.reconcileSFTPServer()
	waitSealedWith(hostA2, pass4, "host-a-cold")

	// Verify a peer using the rotated password pass4 can immediately push a new
	// host and Host A2 merges it cleanly without being wedged.
	mgrA2 := hostA2.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA2.addr)
	if err != nil {
		t.Fatal(err)
	}
	serverPort, _ := strconv.Atoi(portStr)
	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a-cold", "Peer A", "127.0.0.1", uint16(serverPort), serverUser, serverPass)
	fromB := addTestSSHHost(t, hostB, "from-b-after-cold-rot", "From B", "10.0.5.99", 22, "ops", "")
	hostB.save()
	docB, err := hostB.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	sealedB, err := backup.Seal(docB, pass4)
	if err != nil {
		t.Fatal(err)
	}
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	storeB, err := hostB.sftpLiveStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.Put(context.Background(), sealedB, "*"); err != nil {
		t.Fatalf("Put sealedB after cold rotation: %v", err)
	}
	pumpSyncUntil(t, 5*time.Second, []*State{hostA2}, func() bool {
		return hasHostID(hostA2, fromB.CatalogID)
	})
}

func TestSFTPServerPasswordRotationPreservesPassthroughAndProtectsUnreadableSnapshot(t *testing.T) {
	const (
		serverUser  = "motty-sync"
		serverPass  = "pt-rot-server-123"
		oldPass     = "pt-backup-old-111"
		newPass1    = "pt-backup-new-222"
		newPass2    = "pt-backup-new-333"
		unknownPass = "pt-backup-unknown-444"
	)

	dirA := t.TempDir()
	baseOpts := testOptions(t)
	baseOpts.StatePath = filepath.Join(dirA, "config.db")
	baseOpts.KnownHostsPath = filepath.Join(dirA, "known_hosts")
	openHostA := func() *State {
		t.Helper()
		opts := baseOpts
		opts.Group = NewGroup()
		s := newTestState(t, opts)
		s.syncDelay = 20 * time.Millisecond
		return s
	}

	hasRec := func(recs []configstore.Record, kind, id string) bool {
		for _, rec := range recs {
			if rec.Kind == kind && rec.ID == id && !rec.Deleted {
				return true
			}
		}
		return false
	}
	hasSecret := func(secs []vault.Secret, name string) bool {
		for _, sec := range secs {
			if sec.Name == name && !sec.Deleted {
				return true
			}
		}
		return false
	}
	waitOpenWith := func(s *State, password string, check func(backup.Document) bool) backup.Document {
		t.Helper()
		mgr := s.sftpServerManager()
		var opened backup.Document
		pumpSyncUntil(t, 5*time.Second, []*State{s}, func() bool {
			mgr.mu.Lock()
			srv := mgr.server
			errMsg := mgr.err
			merging := mgr.merging
			publishing := mgr.publishing
			mgr.mu.Unlock()
			if srv == nil || errMsg != "" || merging || publishing {
				return false
			}
			raw, _, ok := srv.CurrentData()
			if !ok || len(raw) == 0 {
				return false
			}
			doc, err := backup.Open(raw, password)
			if err != nil {
				return false
			}
			if check != nil && !check(doc) {
				return false
			}
			opened = doc
			return true
		})
		return opened
	}

	// 1. Start Host A with notes sync disabled, local host + private note.
	hostA := openHostA()
	hostA.syncScope = newSyncScope([]syncCategory{syncCategoryNotes})
	addTestSSHHost(t, hostA, "host-a-pt", "Host A", "10.0.6.10", 22, "ops", "pw-a")
	noteAPayload, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "note-a-private", "title": "Private A", "body": "local only"},
	})
	if _, err := hostA.store().Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: "note", ID: "note-a-private", Payload: noteAPayload}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(backupPasswordSecret, oldPass); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()
	waitOpenWith(hostA, oldPass, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host-a-pt")
	})

	// 2. Peer B uploads a shared host + a peer note (sealed under oldPass).
	mgrA := hostA.sftpServerManager()
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatal(err)
	}
	serverPort, _ := strconv.Atoi(portStr)
	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a-pt", "Peer A", "127.0.0.1", uint16(serverPort), serverUser, serverPass)
	fromB := addTestSSHHost(t, hostB, "host-b-pt", "Host B", "10.0.6.20", 22, "ops", "")
	noteBPayload, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "note-b-passthrough", "title": "Peer Note", "body": "must survive rotation"},
	})
	if _, err := hostB.store().Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: "note", ID: "note-b-passthrough", Payload: noteBPayload}},
	}); err != nil {
		t.Fatal(err)
	}
	hostB.save()
	docB, err := hostB.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	sealedB, err := backup.Seal(docB, oldPass)
	if err != nil {
		t.Fatal(err)
	}
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	storeB, err := hostB.sftpLiveStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.Put(context.Background(), sealedB, "*"); err != nil {
		t.Fatalf("Put sealedB: %v", err)
	}

	pendingDir := filepath.Join(dirA, sftpServerPendingDir)
	pendingEmpty := func() bool {
		entries, err := os.ReadDir(pendingDir)
		return err != nil || len(entries) == 0
	}
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		return hasHostID(hostA, fromB.CatalogID) && pendingEmpty()
	})
	// Confirm note-b-passthrough was NOT merged into Host A's config.db, and
	// exists ONLY inside the shared snapshot.
	entriesA, _, err := hostA.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entriesA {
		if e.Kind == "note" && e.ID == "note-b-passthrough" {
			t.Fatal("excluded note-b-passthrough should not have been merged into Host A config.db")
		}
	}
	beforeRot := waitOpenWith(hostA, oldPass, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host-a-pt") && hasRec(doc.Records, "host", fromB.CatalogID)
	})
	if !hasRec(beforeRot.Records, "note", "note-b-passthrough") {
		t.Fatal("shared snapshot missing note-b-passthrough before rotation")
	}

	// 3. Live password rotation (oldPass -> newPass1) MUST preserve note-b-passthrough
	// and never leak note-a-private or sftpsync:snapshot_password.
	if err := hostA.secrets.vault.Set(backupPasswordSecret, newPass1); err != nil {
		t.Fatal(err)
	}
	hostA.reconcileSFTPServer()
	afterLive := waitOpenWith(hostA, newPass1, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host-a-pt") && hasRec(doc.Records, "host", fromB.CatalogID)
	})
	if !hasRec(afterLive.Records, "note", "note-b-passthrough") {
		t.Fatal("live password rotation wiped pass-through note-b-passthrough")
	}
	if hasRec(afterLive.Records, "note", "note-a-private") {
		t.Fatal("live password rotation leaked excluded local note-a-private")
	}
	if hasSecret(afterLive.Secrets, sftpServerSnapshotPasswordSecret) {
		t.Fatal("shared snapshot leaked device-local sftpsync:snapshot_password")
	}

	// 4. Cold-start password rotation across restart (newPass1 -> newPass2)
	// MUST also preserve note-b-passthrough via the stored snapshot password.
	if err := hostA.secrets.vault.Set(backupPasswordSecret, newPass2); err != nil {
		t.Fatal(err)
	}
	hostA.Close()

	hostA2 := openHostA()
	hostA2.reconcileSFTPServer()
	afterRestart := waitOpenWith(hostA2, newPass2, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host-a-pt") && hasRec(doc.Records, "host", fromB.CatalogID)
	})
	if !hasRec(afterRestart.Records, "note", "note-b-passthrough") {
		t.Fatal("cold-start password rotation wiped pass-through note-b-passthrough")
	}
	if hasRec(afterRestart.Records, "note", "note-a-private") {
		t.Fatal("cold-start password rotation leaked excluded local note-a-private")
	}

	// 5. If the old snapshot cannot be decrypted (e.g. previous snapshot
	// password unavailable), Host A MUST preserve sftp-sync-server.mottybak
	// byte-for-byte and report a recovery error instead of overwriting it.
	if err := hostA2.secrets.vault.Delete(sftpServerSnapshotPasswordSecret); err != nil {
		t.Fatal(err)
	}
	if err := hostA2.secrets.vault.Set(backupPasswordSecret, unknownPass); err != nil {
		t.Fatal(err)
	}
	hostA2.Close()

	storagePath := filepath.Join(dirA, sftpServerStorageFile)
	origBytes, err := os.ReadFile(storagePath)
	if err != nil {
		t.Fatalf("read original snapshot: %v", err)
	}

	hostA3 := openHostA()
	defer hostA3.Close()
	hostA3.reconcileSFTPServer()
	mgrA3 := hostA3.sftpServerManager()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA3}, func() bool {
		mgrA3.mu.Lock()
		errMsg := mgrA3.err
		publishing := mgrA3.publishing
		mgrA3.mu.Unlock()
		return errMsg == hostA3.messages.Tools.SFTPServerErrSnapshotRecovery && !publishing
	})
	// Even a subsequent local edit OR a peer upload sealed with unknownPass
	// must NOT overwrite the unreadable snapshot!
	addTestSSHHost(t, hostA3, "host-a-after-locked", "Host A After Locked", "10.0.6.30", 22, "ops", "")
	hostA3.save()
	hostA3.scheduleSFTPServerPublishNow()
	pumpSyncUntil(t, 5*time.Second, []*State{hostA3}, func() bool {
		mgrA3.mu.Lock()
		errMsg := mgrA3.err
		publishing := mgrA3.publishing
		mgrA3.mu.Unlock()
		return errMsg == hostA3.messages.Tools.SFTPServerErrSnapshotRecovery && !publishing
	})
	_, portStr3, err := net.SplitHostPort(mgrA3.addr)
	if err != nil {
		t.Fatal(err)
	}
	port3, _ := strconv.Atoi(portStr3)
	hostC := newIsolatedSyncState(t, NewGroup())
	hostC.acceptNewHostKeys = true
	peerA3 := addTestSSHHost(t, hostC, "peer-a3", "Peer A3", "127.0.0.1", uint16(port3), serverUser, serverPass)
	addTestSSHHost(t, hostC, "host-c-blocked", "Host C Blocked", "10.0.6.40", 22, "ops", "")
	hostC.save()
	docC, err := hostC.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	sealedC, err := backup.Seal(docC, unknownPass)
	if err != nil {
		t.Fatal(err)
	}
	hostC.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA3.CatalogID, pollIntervalSec: -1}})
	storeC, err := hostC.sftpLiveStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, putErr := storeC.Put(context.Background(), sealedC, "*"); putErr == nil {
		t.Fatal("expected peer upload to be rejected while unreadable snapshot awaits recovery")
	}
	afterLockedBytes, err := os.ReadFile(storagePath)
	if err != nil {
		t.Fatalf("read preserved snapshot: %v", err)
	}
	if string(afterLockedBytes) != string(origBytes) {
		t.Fatal("unreadable shared snapshot was overwritten instead of preserved")
	}

	// 6. Restoring the real previous password unlocks the snapshot, preserves
	// note-b-passthrough, and publishes the pending local edit cleanly.
	if err := hostA3.secrets.vault.Set(backupPasswordSecret, newPass2); err != nil {
		t.Fatal(err)
	}
	hostA3.reconcileSFTPServer()
	recovered := waitOpenWith(hostA3, newPass2, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host-a-after-locked")
	})
	if !hasRec(recovered.Records, "note", "note-b-passthrough") {
		t.Fatal("recovered snapshot lost pass-through note-b-passthrough")
	}
}

func TestSFTPServerPreservesUnreadableOrOversizedSnapshotOnStart(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "unread-server-123"
		backupPass = "unread-backup-123"
	)

	makeState := func(dir string) *State {
		t.Helper()
		opts := testOptions(t)
		opts.StatePath = filepath.Join(dir, "config.db")
		opts.KnownHostsPath = filepath.Join(dir, "known_hosts")
		opts.Group = NewGroup()
		s := newTestState(t, opts)
		s.syncDelay = 20 * time.Millisecond
		if err := s.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
			t.Fatal(err)
		}
		if err := s.secrets.vault.Set(backupPasswordSecret, backupPass); err != nil {
			t.Fatal(err)
		}
		s.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
		s.save()
		return s
	}

	// 1. Oversized existing snapshot (> MaxBytes): startup fails closed, blocks
	// publish/uploads, prompts recovery, and keeps the original file unchanged.
	t.Run("oversized", func(t *testing.T) {
		dir := t.TempDir()
		storagePath := filepath.Join(dir, sftpServerStorageFile)
		oversized := bytes.Repeat([]byte("X"), sftpsync.MaxBytes+1)
		if err := os.WriteFile(storagePath, oversized, 0o600); err != nil {
			t.Fatal(err)
		}

		s := makeState(dir)
		defer s.Close()
		s.reconcileSFTPServer()
		mgr := s.sftpServerManager()
		mgr.mu.Lock()
		running, srv, errMsg := mgr.running, mgr.server, mgr.err
		mgr.mu.Unlock()
		if running || srv != nil || errMsg != s.messages.Tools.SFTPServerErrSnapshotUnreadable {
			t.Fatalf("oversized snapshot start: running=%v srv=%v err=%q, want err=%q", running, srv, errMsg, s.messages.Tools.SFTPServerErrSnapshotUnreadable)
		}
		// Local edit + publish must not overwrite the oversized file.
		addTestSSHHost(t, s, "host-over", "Host Over", "10.0.7.1", 22, "ops", "")
		s.save()
		s.scheduleSFTPServerPublishNow()
		got, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, oversized) {
			t.Fatal("oversized desktop snapshot was overwritten")
		}
	})

	// 2. Valid existing snapshot with unreadable mode 0000 in a writable parent
	// dir: startup fails closed, local publish does not overwrite it, and
	// restoring permissions recovers cleanly.
	t.Run("unreadable_permission", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("permission mode 0000 test requires non-root Unix")
		}
		dir := t.TempDir()
		storagePath := filepath.Join(dir, sftpServerStorageFile)
		origDoc := backup.Document{
			Created: time.Now().UTC(),
			Device:  "peer-device",
			Format:  configFormat,
			Writer:  "motty-test",
			Records: []configstore.Record{{Kind: "note", ID: "note-keep", Stamp: "2026-01-01T00:00:00.000Z-0001-peer", Payload: []byte(`{"d":{"id":"note-keep","title":"Keep"}}`)}},
		}
		origBytes, err := backup.Seal(origDoc, backupPass)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(storagePath, origBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(storagePath, 0o000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(storagePath, 0o600)

		s := makeState(dir)
		defer s.Close()
		s.reconcileSFTPServer()
		mgr := s.sftpServerManager()
		mgr.mu.Lock()
		running, srv, errMsg := mgr.running, mgr.server, mgr.err
		mgr.mu.Unlock()
		if running || srv != nil || errMsg != s.messages.Tools.SFTPServerErrSnapshotUnreadable {
			t.Fatalf("unreadable snapshot start: running=%v srv=%v err=%q, want err=%q", running, srv, errMsg, s.messages.Tools.SFTPServerErrSnapshotUnreadable)
		}
		addTestSSHHost(t, s, "host-after-chmod", "Host After Chmod", "10.0.7.2", 22, "ops", "")
		s.save()
		s.scheduleSFTPServerPublishNow()

		if err := os.Chmod(storagePath, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, origBytes) {
			t.Fatal("unreadable desktop snapshot was overwritten despite 0000 permissions")
		}
	})
}

func TestSFTPServerEmptySyncScopePasswordRotationPreservesNewerFormatSnapshot(t *testing.T) {
	const (
		serverUser = "motty-sync"
		serverPass = "fmt-server-123"
		oldPass    = "fmt-backup-old-111"
		newPass    = "fmt-backup-new-222"
	)

	dir := t.TempDir()
	storagePath := filepath.Join(dir, sftpServerStorageFile)
	// Seal a snapshot written by a newer Motty format (configFormat+1).
	newerDoc := backup.Document{
		Created: time.Now().UTC(),
		Device:  "future-motty",
		Format:  configFormat + 1,
		Writer:  "motty-future",
	}
	origBytes, err := backup.Seal(newerDoc, oldPass)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storagePath, origBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	opts := testOptions(t)
	opts.StatePath = filepath.Join(dir, "config.db")
	opts.KnownHostsPath = filepath.Join(dir, "known_hosts")
	opts.Group = NewGroup()
	hostA := newTestState(t, opts)
	defer hostA.Close()
	hostA.syncDelay = 20 * time.Millisecond
	// Turn off EVERY sync category so state.syncScope.empty() is true.
	hostA.syncScope = newSyncScope(syncCategories[:])
	if !hostA.syncScope.empty() {
		t.Fatal("expected syncScope to be empty")
	}
	if err := hostA.secrets.vault.Set(sftpServerPasswordSecret, serverPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(sftpServerSnapshotPasswordSecret, oldPass); err != nil {
		t.Fatal(err)
	}
	if err := hostA.secrets.vault.Set(backupPasswordSecret, newPass); err != nil {
		t.Fatal(err)
	}
	hostA.sftpServer = savedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: serverUser}
	hostA.save()
	hostA.reconcileSFTPServer()

	mgrA := hostA.sftpServerManager()
	wantErr := hostA.backupErrorText(backup.ErrTooNew)
	pumpSyncUntil(t, 5*time.Second, []*State{hostA}, func() bool {
		mgrA.mu.Lock()
		errMsg := mgrA.err
		publishing := mgrA.publishing
		mgrA.mu.Unlock()
		return errMsg == wantErr && !publishing
	})

	// A peer upload must also be rejected while the newer-format snapshot is protected.
	_, portStr, err := net.SplitHostPort(mgrA.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	hostB := newIsolatedSyncState(t, NewGroup())
	hostB.acceptNewHostKeys = true
	peerA := addTestSSHHost(t, hostB, "peer-a-fmt", "Peer A", "127.0.0.1", uint16(port), serverUser, serverPass)
	addTestSSHHost(t, hostB, "host-b-fmt", "Host B", "10.0.7.9", 22, "ops", "")
	hostB.save()
	docB, err := hostB.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	sealedB, err := backup.Seal(docB, newPass)
	if err != nil {
		t.Fatal(err)
	}
	hostB.switchSync(syncState{kind: syncSFTP, sftp: sftpSyncSettings{hostID: peerA.CatalogID, pollIntervalSec: -1}})
	storeB, err := hostB.sftpLiveStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, putErr := storeB.Put(context.Background(), sealedB, "*"); putErr == nil {
		t.Fatal("expected peer Put to be rejected while newer-format snapshot is preserved")
	}

	afterBytes, err := os.ReadFile(storagePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterBytes, origBytes) {
		t.Fatal("newer-format snapshot was re-sealed or overwritten when all sync categories were disabled")
	}
}
