package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	aistore "motty/internal/ai/store"
	"motty/internal/appconfig"
	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
	"motty/internal/sftpsync"
	"motty/internal/vault"
	"motty/internal/workbench"
)

func TestRelaySFTPServerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	knownHostsPath := filepath.Join(dir, "known_hosts")
	vaultReader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relaySFTPServerPasswordSecret, "RelayPass123!"); err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relayBackupPasswordSecret, "BackupSecret123!"); err != nil {
		t.Fatal(err)
	}

	// Persist enabled device-setting for SFTP server on ephemeral loopback port.
	payload, err := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{
			Enabled:    true,
			ListenAddr: "127.0.0.1:0",
			User:       "motty-sync",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: payload}},
	}); err != nil {
		t.Fatal(err)
	}

	srv := newRelaySFTPServer(dir, knownHostsPath, store, vaultReader, "secret-token")
	defer srv.Close()

	mux := http.NewServeMux()
	registerRelaySFTPServer(mux, srv)

	// Reconcile via HTTP endpoint.
	req := httptest.NewRequest(http.MethodPost, "/sftp-server/reconcile?token=secret-token", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconcile status=%d body=%s", rec.Code, rec.Body.String())
	}
	var st relaySFTPServerStatus
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if !st.Running || st.ListenAddr == "" || !strings.HasPrefix(st.Fingerprint, "SHA256:") {
		t.Fatalf("unexpected status after reconcile: %+v", st)
	}

	// Enable MCP "all" mode via /mcp/agent-hosts before peer sync so we verify
	// newly synced SSH hosts are auto-authorized in config.db local["state"].
	ahReq := httptest.NewRequest(http.MethodPost, "/mcp/agent-hosts?token=secret-token", strings.NewReader(`{"agent_host_mode":"all"}`))
	ahRec := httptest.NewRecorder()
	mux.ServeHTTP(ahRec, ahReq)
	if ahRec.Code != http.StatusNoContent {
		t.Fatalf("agent-hosts status=%d body=%s", ahRec.Code, ahRec.Body.String())
	}

	// Connect as an external desktop Motty SFTP client and push a sealed backup.
	dial := func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		var d net.Dialer
		raw, err := d.DialContext(ctx, "tcp", st.ListenAddr)
		if err != nil {
			return nil, nil, err
		}
		cc := &ssh.ClientConfig{
			User:            "motty-sync",
			Auth:            []ssh.AuthMethod{ssh.Password("RelayPass123!")},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout:         5 * time.Second,
		}
		c, chans, reqs, err := ssh.NewClientConn(raw, st.ListenAddr, cc)
		if err != nil {
			_ = raw.Close()
			return nil, nil, err
		}
		client := ssh.NewClient(c, chans, reqs)
		return client, client, nil
	}
	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dial)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := live.Test(ctx); err != nil {
		t.Fatalf("LiveStore.Test: %v", err)
	}

	stamp, err := store.NextStamp()
	if err != nil {
		t.Fatal(err)
	}
	hostPayload, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_peer1", "label": "peer-app-01", "address": "10.0.0.9", "user": "ops"},
	})
	peerDoc := backup.Document{
		Created:    time.Now().UTC(),
		Device:     "peer-device",
		Format:     appconfig.ConfigFormat,
		Writer:     "motty-test",
		Records:    []configstore.Record{{Kind: "host", ID: "host_peer1", Stamp: stamp, Payload: hostPayload}},
		KnownHosts: "10.0.0.9 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyLine\n",
		Secrets:    []vault.Secret{{Name: "host:host_peer1:password", Value: "TopSecretPW", Stamp: string(stamp)}},
	}
	sealed, err := backup.Seal(peerDoc, "BackupSecret123!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Put(ctx, sealed, cloudsync.NoVersion); err != nil {
		t.Fatalf("LiveStore.Put: %v", err)
	}

	// Wait for relaySFTPServer to merge peer upload and advance revision.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.Status().Revision > st.Revision {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if srv.Status().Revision <= st.Revision {
		t.Fatalf("expected revision to advance after remote Put; status=%+v", srv.Status())
	}

	// Verify host record merged into relay config.db and auto-authorized for MCP.
	entries, localMap, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	foundHost := false
	for _, e := range entries {
		if e.Kind == "host" && e.ID == "host_peer1" {
			foundHost = true
			break
		}
	}
	if !foundHost {
		t.Fatalf("expected host_peer1 in relay config.db, got %+v", entries)
	}
	var localState struct {
		AgentHostMode string   `json:"agent_host_mode"`
		AgentHosts    []string `json:"agent_hosts"`
	}
	if err := json.Unmarshal(localMap[relayLocalStateKey], &localState); err != nil {
		t.Fatalf("parse local state: %v (raw=%q)", err, string(localMap[relayLocalStateKey]))
	}
	if localState.AgentHostMode != "all" || len(localState.AgentHosts) != 1 || localState.AgentHosts[0] != "host_peer1" {
		t.Fatalf("expected host_peer1 auto-authorized in local state, got %+v", localState)
	}
	grants, err := store.WebGrants(ctx)
	if err != nil {
		t.Fatalf("store.WebGrants: %v", err)
	}
	if grants.Mode != "all" || !slices.Equal(grants.Hosts, []string{"host_peer1"}) {
		t.Fatalf("expected host_peer1 auto-authorized in web.mcp.grants, got %+v", grants)
	}

	// Verify secret merged into relay vault.
	gotPW, ok, err := vaultReader.Get("host:host_peer1:password")
	if err != nil || !ok || gotPW != "TopSecretPW" {
		t.Fatalf("vault secret = (%q, %v, %v), want TopSecretPW", gotPW, ok, err)
	}

	// Verify known_hosts merged.
	khBytes, err := os.ReadFile(knownHostsPath)
	if err != nil || !strings.Contains(string(khBytes), "10.0.0.9 ssh-ed25519") {
		t.Fatalf("known_hosts = %q (err=%v)", string(khBytes), err)
	}

	// Verify relay-side change publishes back to the SFTP client.
	localHostPayload, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_relay1", "label": "relay-node", "address": "10.0.0.20", "user": "root"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: "host", ID: "host_relay1", Payload: localHostPayload}},
	}); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	gen := srv.generation
	srv.mu.Unlock()
	srv.publishNow(gen)

	var foundRelayHost bool
	pubDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(pubDeadline) {
		gotData, _, err := live.Get(ctx)
		if err != nil {
			t.Fatalf("LiveStore.Get: %v", err)
		}
		gotDoc, err := backup.Open(gotData, "BackupSecret123!")
		if err != nil {
			t.Fatalf("backup.Open: %v", err)
		}
		for _, rec := range gotDoc.Records {
			if rec.Kind == "host" && rec.ID == "host_relay1" && !rec.Deleted {
				foundRelayHost = true
				break
			}
		}
		if foundRelayHost {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !foundRelayHost {
		t.Fatal("expected host_relay1 in published backup before deadline")
	}

	// Verify dynamic backup password rotation without Reconcile: update
	// backup:password in vault and publish; snapshot must re-seal under the new password.
	if err := opened.Set(relayBackupPasswordSecret, "RotatedBackupPW99!"); err != nil {
		t.Fatal(err)
	}
	vaultReader.invalidate()
	srv.mu.Lock()
	gen = srv.generation
	srv.mu.Unlock()
	srv.publishNow(gen)

	rotatedOK := false
	rotDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(rotDeadline) {
		gotData, _, err := live.Get(ctx)
		if err != nil {
			t.Fatalf("LiveStore.Get after rotation: %v", err)
		}
		if _, err := backup.Open(gotData, "RotatedBackupPW99!"); err == nil {
			rotatedOK = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !rotatedOK {
		t.Fatal("expected published snapshot to re-seal under rotated backup:password")
	}
}

func TestRelaySFTPServerConcurrentReconcile(t *testing.T) {
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Reserve a free loopback port so concurrent Reconcile calls contend on the same fixed port.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fixedAddr := probe.Addr().String()
	_ = probe.Close()

	vaultReader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relaySFTPServerPasswordSecret, "RelayPass123!"); err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relayBackupPasswordSecret, "BackupSecret123!"); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: fixedAddr, User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: payload}},
	}); err != nil {
		t.Fatal(err)
	}

	srv := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	defer srv.Close()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.Reconcile()
		}()
	}
	wg.Wait()

	st := srv.Status()
	if !st.Running || st.Err != "" || st.ListenAddr != fixedAddr || st.ServerEpoch == "" || !strings.HasPrefix(st.Fingerprint, "SHA256:") {
		t.Fatalf("unexpected status after concurrent Reconcile: %+v", st)
	}
}

func dialRelayTestSFTP(addr, user, password string) sftpsync.DialFunc {
	return func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		var d net.Dialer
		raw, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, nil, err
		}
		cc := &ssh.ClientConfig{
			User:            user,
			Auth:            []ssh.AuthMethod{ssh.Password(password)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout:         5 * time.Second,
		}
		c, chans, reqs, err := ssh.NewClientConn(raw, addr, cc)
		if err != nil {
			_ = raw.Close()
			return nil, nil, err
		}
		cli := ssh.NewClient(c, chans, reqs)
		return cli, cli, nil
	}
}

func sealedHostBackup(t *testing.T, store *configstore.Store, hostID, addr, backupPW string) []byte {
	t.Helper()
	stamp, err := store.NextStamp()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"d": map[string]any{"id": hostID, "label": hostID, "address": addr, "port": 22, "user": "ops"},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := backup.Document{
		Created: time.Now().UTC(),
		Device:  "peer-device",
		Format:  appconfig.ConfigFormat,
		Writer:  "motty-test",
		Records: []configstore.Record{{Kind: "host", ID: hostID, Stamp: stamp, Payload: payload}},
	}
	sealed, err := backup.Seal(doc, backupPW)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestRelaySFTPServerDurableSpoolRetryBackpressureAndRecovery(t *testing.T) {
	const (
		loginPW  = "RelayPass123!"
		backupPW = "BackupSecret123!"
	)
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	knownHostsPath := filepath.Join(dir, "known_hosts")
	vaultReader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relaySFTPServerPasswordSecret, loginPW); err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relayBackupPasswordSecret, backupPW); err != nil {
		t.Fatal(err)
	}
	cfgPayload, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: cfgPayload}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Start srv1 with a tiny queue cap (2) and an injected transient merge
	// failure so acknowledged uploads stay spooled and queued.
	srv1 := newRelaySFTPServer(dir, knownHostsPath, store, vaultReader, "secret-token")
	srv1.maxQueuedMerges = 2
	srv1.mergeRetryBase = 5 * time.Second
	var failMerges atomic.Bool
	failMerges.Store(true)
	srv1.mergeHook = func(_ []byte) error {
		if failMerges.Load() {
			return errors.New("simulated transient merge failure")
		}
		return nil
	}
	srv1.Reconcile()
	st1 := srv1.Status()
	if !st1.Running {
		t.Fatalf("srv1 not running: %+v", st1)
	}

	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(st1.ListenAddr, "motty-sync", loginPW))
	if err != nil {
		srv1.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Wait for initial publish so Put uses a valid conditional tag.
	pubDeadline := time.Now().Add(5 * time.Second)
	var tag string
	for time.Now().Before(pubDeadline) {
		_, gotTag, getErr := live.Get(ctx)
		if getErr == nil {
			tag = gotTag
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if tag == "" {
		live.Close()
		srv1.Close()
		t.Fatal("initial snapshot never published")
	}

	// Upload #1 (host_queued_1): accepted and spooled, then merge fails and
	// MUST stay in the queue (not dropped!).
	snap1 := sealedHostBackup(t, store, "host_queued_1", "10.10.0.1", backupPW)
	tag, err = live.Put(ctx, snap1, tag)
	if err != nil {
		live.Close()
		srv1.Close()
		t.Fatalf("Put snap1: %v", err)
	}
	// Wait until the failed merge records its error and settles.
	errDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(errDeadline) {
		if srv1.Status().Err != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(srv1.Status().Err, "simulated transient merge failure") {
		live.Close()
		srv1.Close()
		t.Fatalf("expected transient merge error, got %+v", srv1.Status())
	}

	// Upload #2 (host_queued_2): overwrites sftp-sync-server.mottybak on disk
	// while Upload #1 is still unmerged. Queue is now full (2/2).
	snap2 := sealedHostBackup(t, store, "host_queued_2", "10.10.0.2", backupPW)
	tag, err = live.Put(ctx, snap2, tag)
	if err != nil {
		live.Close()
		srv1.Close()
		t.Fatalf("Put snap2: %v", err)
	}

	// Upload #3 (host_rejected_3): queue is full (2/2) -> MUST be rejected with
	// backpressure instead of dropping Upload #1!
	snap3 := sealedHostBackup(t, store, "host_rejected_3", "10.10.0.3", backupPW)
	if _, err := live.Put(ctx, snap3, tag); err == nil {
		live.Close()
		srv1.Close()
		t.Fatal("expected Upload #3 to fail with backpressure when merge queue is full")
	}
	live.Close()

	// 2. Simulate process restart before transient failures cleared: close srv1
	// and start a fresh srv2 against the same dataDir (now healthy).
	srv1.Close()

	srv2 := newRelaySFTPServer(dir, knownHostsPath, store, vaultReader, "secret-token")
	defer srv2.Close()
	srv2.Reconcile()

	// Wait until BOTH spooled uploads have been recovered and merged into config.db.
	hasHost := func(id string) bool {
		entries, _, err := store.Load()
		if err != nil {
			return false
		}
		for _, e := range entries {
			if e.Kind == "host" && e.ID == id {
				return true
			}
		}
		return false
	}
	pendingDir := filepath.Join(dir, relaySFTPServerPendingDir)
	pendingCount := func() int {
		files, err := os.ReadDir(pendingDir)
		if err != nil {
			return -1
		}
		return len(files)
	}
	recDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(recDeadline) {
		if hasHost("host_queued_1") && hasHost("host_queued_2") && pendingCount() == 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !hasHost("host_queued_1") {
		t.Fatal("Upload #1 was lost after Upload #2 and restart; durable spool failed to recover it")
	}
	if !hasHost("host_queued_2") {
		t.Fatal("Upload #2 was not recovered after restart")
	}
	if hasHost("host_rejected_3") {
		t.Fatal("backpressured Upload #3 must not appear in config.db")
	}
	if n := pendingCount(); n != 0 {
		t.Fatalf("expected pending spool to be empty after recovery, found %d files", n)
	}
}

func TestRelaySFTPServerRetryRecoversTransientFailureInProcess(t *testing.T) {
	const (
		loginPW  = "RelayPass123!"
		backupPW = "BackupSecret123!"
	)
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vaultReader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	_ = opened.Set(relaySFTPServerPasswordSecret, loginPW)
	_ = opened.Set(relayBackupPasswordSecret, backupPW)
	cfgPayload, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: cfgPayload}},
	}); err != nil {
		t.Fatal(err)
	}

	srv := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	defer srv.Close()
	srv.mergeRetryBase = 30 * time.Millisecond
	var attempts atomic.Int32
	srv.mergeHook = func(_ []byte) error {
		if attempts.Add(1) <= 2 {
			return errors.New("busy database")
		}
		return nil
	}
	srv.Reconcile()
	st := srv.Status()

	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(st.ListenAddr, "motty-sync", loginPW))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap := sealedHostBackup(t, store, "host_retry_ok", "10.20.0.5", backupPW)
	if _, err := live.Put(ctx, snap, cloudsync.NoVersion); err != nil {
		t.Fatalf("Put: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var merged bool
	for time.Now().Before(deadline) {
		entries, _, _ := store.Load()
		for _, e := range entries {
			if e.Kind == "host" && e.ID == "host_retry_ok" {
				merged = true
				break
			}
		}
		if merged && srv.Status().Err == "" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !merged || srv.Status().Err != "" || attempts.Load() < 3 {
		t.Fatalf("expected automatic retry to merge host_retry_ok and clear err; merged=%v attempts=%d status=%+v", merged, attempts.Load(), srv.Status())
	}
}

func TestRelayAgentHostsExclusionMatchesBrowserForPortOverrideAndMergedID(t *testing.T) {
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vaultReader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	_ = opened.Set(relaySFTPServerPasswordSecret, "RelayPass123!")
	_ = opened.Set(relayBackupPasswordSecret, "BackupSecret123!")

	srvCfg, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: srvCfg}},
	}); err != nil {
		t.Fatal(err)
	}

	srv := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	defer srv.Close()
	srv.Reconcile()
	st := srv.Status()
	if !st.Running {
		t.Fatalf("relay SFTP server not running: %+v", st)
	}
	_, portStr, err := net.SplitHostPort(st.ListenAddr)
	if err != nil {
		t.Fatal(err)
	}
	listenPort, _ := strconv.Atoi(portStr)

	// 1. Outbound sync target with a PORT OVERRIDE (host record is port 22,
	// sync.sftp.port overrides to 22222) plus a local embedded SFTP server
	// entry and a same-port different-user host.
	hostEntry := func(id, label, addr string, port uint16, user string) configstore.Entry {
		raw, _ := json.Marshal(map[string]any{
			"d": map[string]any{"id": id, "label": label, "address": addr, "port": port, "user": user},
		})
		return configstore.Entry{Kind: "host", ID: id, Payload: raw}
	}
	syncWithPortOverride, _ := json.Marshal(map[string]any{
		"d": map[string]any{
			"kind": "sftp",
			"sftp": map[string]any{"host_id": "host_sync_override", "port": 22222},
		},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			hostEntry("host_normal", "App", "10.0.0.10", 22, "ops"),
			hostEntry("host_sync_override", "Peer NAS", "10.0.0.20", 22, "ops"),
			hostEntry("host_local_srv", "Self Sync", "127.0.0.1", uint16(listenPort), "motty-sync"),
			hostEntry("host_local_other_user", "Self SSH", "127.0.0.1", uint16(listenPort), "ops"),
			{Kind: relayKindDeviceSetting, ID: relaySyncRecordID, Payload: syncWithPortOverride},
		},
	}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	registerRelaySFTPServer(mux, srv)

	postAgentHosts := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp/agent-hosts?token=secret-token", strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("POST /mcp/agent-hosts status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	readAuthorized := func() []string {
		t.Helper()
		_, localMap, err := store.Load()
		if err != nil {
			t.Fatal(err)
		}
		var ls struct {
			AgentHostMode string   `json:"agent_host_mode"`
			AgentHosts    []string `json:"agent_hosts"`
		}
		if err := json.Unmarshal(localMap[relayLocalStateKey], &ls); err != nil {
			t.Fatalf("unmarshal local state: %v", err)
		}
		return ls.AgentHosts
	}

	postAgentHosts(`{"agent_host_mode":"all"}`)
	got := readAuthorized()
	want := []string{"host_local_other_user", "host_normal"}
	if !slices.Equal(got, want) {
		t.Fatalf("port-override agent_hosts = %v, want %v (outbound sync target with port override & local sync server must be excluded)", got, want)
	}

	// 2. Merged host ID (duplicate host records in config.db): sync.sftp.host_id
	// names the dropped duplicate "host_dup_z" (with port override 22222) while
	// "host_dup_a" is the lexicographically smaller surviving duplicate.
	syncPointingAtDropped, _ := json.Marshal(map[string]any{
		"d": map[string]any{
			"kind": "sftp",
			"sftp": map[string]any{"host_id": "host_dup_z", "port": 22222},
		},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			hostEntry("host_dup_a", "Shared Peer", "10.0.0.30", 22, "ops"),
			hostEntry("host_dup_z", "Shared Peer", "10.0.0.30", 22, "ops"),
			{Kind: relayKindDeviceSetting, ID: relaySyncRecordID, Payload: syncPointingAtDropped},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.reconcileRelayAgentHosts(); err != nil {
		t.Fatalf("reconcileRelayAgentHosts: %v", err)
	}
	got = readAuthorized()
	if slices.Contains(got, "host_dup_a") || slices.Contains(got, "host_dup_z") {
		t.Fatalf("duplicate/merged outbound sync target leaked into agent_hosts: %v", got)
	}

	// 3. Explicit merged_host_ids forwarded from browser after deduplication
	// deleted the old host record: sync.sftp.host_id still names "host_old_gone"
	// with port override 22222, while only "host_kept_new" remains in config.db.
	syncPointingAtGone, _ := json.Marshal(map[string]any{
		"d": map[string]any{
			"kind": "sftp",
			"sftp": map[string]any{"host_id": "host_old_gone", "port": 22222},
		},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			hostEntry("host_kept_new", "Deduped Target", "10.0.0.40", 22, "ops"),
			{Kind: relayKindDeviceSetting, ID: relaySyncRecordID, Payload: syncPointingAtGone},
		},
	}); err != nil {
		t.Fatal(err)
	}
	postAgentHosts(`{"agent_host_mode":"all","merged_host_ids":{"host_old_gone":"host_kept_new"}}`)
	got = readAuthorized()
	if slices.Contains(got, "host_kept_new") {
		t.Fatalf("explicitly merged outbound sync target host_kept_new leaked into agent_hosts: %v", got)
	}
	// Subsequent headless reconcileRelayAgentHosts must preserve the same exclusion.
	if err := srv.reconcileRelayAgentHosts(); err != nil {
		t.Fatalf("reconcileRelayAgentHosts after merged_host_ids: %v", err)
	}
	got = readAuthorized()
	if slices.Contains(got, "host_kept_new") {
		t.Fatalf("reconcileRelayAgentHosts re-added merged outbound sync target host_kept_new: %v", got)
	}
	grants, err := store.WebGrants(context.Background())
	if err != nil {
		t.Fatalf("WebGrants: %v", err)
	}
	if !slices.Equal(grants.Hosts, got) {
		t.Fatalf("web.mcp.grants (%v) diverged from local state agent_hosts (%v)", grants.Hosts, got)
	}
}

func TestRelayWebMCPAllModeSyncsNewHostIntoWebGrantsAndState(t *testing.T) {
	const (
		loginPW  = "RelayPass123!"
		backupPW = "BackupSecret123!"
		token    = "secret-token"
	)
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	aiDB, err := aistore.Open(filepath.Join(dir, "ai.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer aiDB.Close()
	mcpToken := mcp.GenerateToken()
	if err := aiDB.SetSetting("ai.mcp.web.token", mcpToken); err != nil {
		t.Fatal(err)
	}

	vaultReader := &relayVault{
		path: filepath.Join(dir, "vault.json"),
		keys: vault.FileKeystore{Path: filepath.Join(dir, "vault.key")},
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relaySFTPServerPasswordSecret, loginPW); err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relayBackupPasswordSecret, backupPW); err != nil {
		t.Fatal(err)
	}

	// Start relay with an initial SSH host and enabled embedded SFTP server.
	initHostRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_initial", "label": "Initial Box", "address": "10.0.0.10", "port": 22, "user": "ops"},
	})
	srvCfgRaw, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			{Kind: "host", ID: "host_initial", Payload: initHostRaw},
			{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: srvCfgRaw},
		},
	}); err != nil {
		t.Fatal(err)
	}

	srv := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, token)
	defer srv.Close()

	mux := http.NewServeMux()
	registerRelaySFTPServer(mux, srv)
	stateSvc := registerState(mux, store, token)
	stateSvc.onChange = srv.OnStateChange
	stateSvc.onGrantsChange = srv.OnGrantsChange

	srv.Reconcile()
	st := srv.Status()
	if !st.Running {
		t.Fatalf("relay SFTP server not running: %+v", st)
	}
	_, portStr, err := net.SplitHostPort(st.ListenAddr)
	if err != nil {
		t.Fatal(err)
	}
	listenPort, _ := strconv.Atoi(portStr)

	// 1. Browser selects "All hosts" via /state/commit (writing web.mcp.grants).
	commitDoc := configstore.ChangeDocument{
		Grants: &configstore.WebGrantsChange{
			After: configstore.WebGrants{Mode: "all", Hosts: []string{"host_initial"}},
		},
	}
	commitBody, err := json.Marshal(commitDoc)
	if err != nil {
		t.Fatal(err)
	}
	commitReq := httptest.NewRequest(http.MethodPost, "/state/commit?token="+token, strings.NewReader(string(commitBody)))
	commitRec := httptest.NewRecorder()
	mux.ServeHTTP(commitRec, commitReq)
	if commitRec.Code != http.StatusOK {
		t.Fatalf("POST /state/commit status=%d body=%s", commitRec.Code, commitRec.Body.String())
	}

	// Start real Web MCP handler against the same relay data directory.
	webMCP := workbench.NewWebMCP(dir, aiDB, func(context.Context, gate.Request) (bool, string, error) {
		return false, "", nil
	})
	defer webMCP.Close()

	callListHosts := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "https://relay.example/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+mcpToken)
		rec := httptest.NewRecorder()
		webMCP.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Web MCP list_hosts status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	if got := callListHosts(); !strings.Contains(got, "host_initial") {
		t.Fatalf("Web MCP did not see host_initial before sync: %s", got)
	}

	// 2. Peer pushes a backup containing BOTH a brand-new normal SSH host AND
	// an internal sync entry pointing at relay's own embedded SFTP server.
	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(st.ListenAddr, "motty-sync", loginPW))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stamp1, err := store.NextStamp()
	if err != nil {
		t.Fatal(err)
	}
	stamp2, err := store.NextStamp()
	if err != nil {
		t.Fatal(err)
	}
	syncedHostRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_synced_app", "label": "Synced App", "address": "10.0.0.99", "port": 22, "user": "ops"},
	})
	selfSyncRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_self_sync", "label": "Relay Sync", "address": "127.0.0.1", "port": listenPort, "user": "motty-sync"},
	})
	peerDoc := backup.Document{
		Created: time.Now().UTC(),
		Device:  "peer-device",
		Format:  appconfig.ConfigFormat,
		Writer:  "motty-test",
		Records: []configstore.Record{
			{Kind: "host", ID: "host_synced_app", Stamp: stamp1, Payload: syncedHostRaw},
			{Kind: "host", ID: "host_self_sync", Stamp: stamp2, Payload: selfSyncRaw},
		},
	}
	sealed, err := backup.Seal(peerDoc, backupPW)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Put(ctx, sealed, cloudsync.NoVersion); err != nil {
		t.Fatalf("LiveStore.Put: %v", err)
	}

	// Wait for relay to merge the peer upload and advance revision.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.Status().Revision > st.Revision {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if srv.Status().Revision <= st.Revision {
		t.Fatalf("expected revision to advance after peer sync; status=%+v", srv.Status())
	}

	wantHosts := []string{"host_initial", "host_synced_app"}

	// 3a. Verify web.mcp.grants (used by Web MCP and GET /state).
	grants, err := store.WebGrants(ctx)
	if err != nil {
		t.Fatalf("store.WebGrants: %v", err)
	}
	if grants.Mode != "all" || !slices.Equal(grants.Hosts, wantHosts) {
		t.Fatalf("web.mcp.grants = %+v, want mode=all hosts=%v", grants, wantHosts)
	}

	// 3b. Verify local["state"] (used by standalone motty mcp-serve).
	_, localMap, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var localState struct {
		AgentHostMode string   `json:"agent_host_mode"`
		AgentHosts    []string `json:"agent_hosts"`
	}
	if err := json.Unmarshal(localMap[relayLocalStateKey], &localState); err != nil {
		t.Fatalf("unmarshal local state: %v", err)
	}
	if localState.AgentHostMode != "all" || !slices.Equal(localState.AgentHosts, wantHosts) {
		t.Fatalf("local[state] = %+v, want mode=all hosts=%v", localState, wantHosts)
	}

	// 3c. Verify GET /state returns the exact same grants for browser reload.
	stateReq := httptest.NewRequest(http.MethodGet, "/state?token="+token, nil)
	stateRec := httptest.NewRecorder()
	mux.ServeHTTP(stateRec, stateReq)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("GET /state status=%d body=%s", stateRec.Code, stateRec.Body.String())
	}
	var doc stateDocument
	if err := json.NewDecoder(stateRec.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.Grants.Mode != "all" || !slices.Equal(doc.Grants.Hosts, wantHosts) {
		t.Fatalf("GET /state grants = %+v, want mode=all hosts=%v", doc.Grants, wantHosts)
	}

	// 3d. Verify real Web MCP list_hosts immediately sees host_synced_app and
	// excludes host_self_sync!
	mcpResp := callListHosts()
	if !strings.Contains(mcpResp, "host_initial") || !strings.Contains(mcpResp, "host_synced_app") {
		t.Fatalf("Web MCP list_hosts missing synced host: %s", mcpResp)
	}
	if strings.Contains(mcpResp, "host_self_sync") {
		t.Fatalf("Web MCP list_hosts exposed internal sync host: %s", mcpResp)
	}
}
