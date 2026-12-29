package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

func TestRelaySFTPServerReconcilePasswordRotationResealsOwnSnapshotAndPreservesPendingPeer(t *testing.T) {
	const (
		loginPW    = "RelayPass123!"
		oldPass    = "relay-old-pass-111"
		newPass1   = "relay-new-pass-222"
		newPass2   = "relay-new-pass-333"
		wrongPass1 = "relay-wrong-pass-444"
		wrongPass2 = "relay-wrong-pass-555"
		peerPass   = "relay-peer-pass-666"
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
	setBackupPW := func(pw string) {
		t.Helper()
		opened, err := vault.Open(vaultReader.path, vaultReader.keys)
		if err != nil {
			t.Fatal(err)
		}
		if err := opened.Set(relayBackupPasswordSecret, pw); err != nil {
			t.Fatal(err)
		}
		vaultReader.invalidate()
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relaySFTPServerPasswordSecret, loginPW); err != nil {
		t.Fatal(err)
	}
	setBackupPW(oldPass)

	localHostRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_relay_local", "label": "Relay Local", "address": "10.30.0.1", "port": 22, "user": "ops"},
	})
	srvCfgRaw, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			{Kind: "host", ID: "host_relay_local", Payload: localHostRaw},
			{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: srvCfgRaw},
		},
	}); err != nil {
		t.Fatal(err)
	}

	waitSnapshotOpensWith := func(r *relaySFTPServer, pw, wantHostID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			st := r.Status()
			r.mu.Lock()
			s := r.server
			publishing := r.publishing
			merging := r.merging
			r.mu.Unlock()
			if s != nil && st.Running && st.Err == "" && !publishing && !merging {
				if raw, _, ok := s.CurrentData(); ok && len(raw) > 0 {
					if doc, err := backup.Open(raw, pw); err == nil {
						for _, rec := range doc.Records {
							if rec.Kind == "host" && !rec.Deleted && rec.ID == wantHostID {
								return
							}
						}
					}
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for relay snapshot sealed with requested password; status=%+v", r.Status())
	}

	// 1. Initial publish under oldPass, then rotate via Reconcile() to newPass1.
	srv1 := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	srv1.Reconcile()
	waitSnapshotOpensWith(srv1, oldPass, "host_relay_local")

	setBackupPW(newPass1)
	srv1.Reconcile()
	waitSnapshotOpensWith(srv1, newPass1, "host_relay_local")

	// 2. Cold restart after rotating password to newPass2 while stopped.
	srv1.Close()
	setBackupPW(newPass2)
	srv2 := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	defer srv2.Close()
	srv2.mergeRetryBase = 30 * time.Millisecond
	srv2.Reconcile()
	waitSnapshotOpensWith(srv2, newPass2, "host_relay_local")

	// 3. With a pending peer upload in sftp-sync-pending/, rotating via
	// Reconcile() to another wrong password MUST preserve the spooled upload,
	// and rotating to the peer's real password MUST recover and merge it.
	setBackupPW(wrongPass1)
	srv2.Reconcile()
	waitSnapshotOpensWith(srv2, wrongPass1, "host_relay_local")

	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(srv2.Status().ListenAddr, "motty-sync", loginPW))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap := sealedHostBackup(t, store, "host_peer_pending", "10.30.0.99", peerPass)
	if _, err := live.Put(ctx, snap, cloudsync.NoVersion); err != nil {
		t.Fatalf("Put peer upload: %v", err)
	}

	pendingDir := filepath.Join(dir, relaySFTPServerPendingDir)
	countPending := func() int {
		entries, err := os.ReadDir(pendingDir)
		if err != nil {
			return 0
		}
		return len(entries)
	}
	hasHost := func(id string) bool {
		entries, _, _ := store.Load()
		for _, e := range entries {
			if e.Kind == "host" && e.ID == id {
				return true
			}
		}
		return false
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && srv2.Status().Err == "" {
		time.Sleep(25 * time.Millisecond)
	}
	if srv2.Status().Err == "" || countPending() != 1 || hasHost("host_peer_pending") {
		t.Fatalf("expected wrongPass1 error with 1 pending upload; status=%+v pending=%d merged=%v", srv2.Status(), countPending(), hasHost("host_peer_pending"))
	}

	// Second wrong password via Reconcile must NOT discard the spooled upload.
	setBackupPW(wrongPass2)
	srv2.Reconcile()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && srv2.Status().Err == "" {
		time.Sleep(25 * time.Millisecond)
	}
	if srv2.Status().Err == "" || countPending() != 1 || hasHost("host_peer_pending") {
		t.Fatalf("Reconcile with wrongPass2 discarded pending peer upload; status=%+v pending=%d merged=%v", srv2.Status(), countPending(), hasHost("host_peer_pending"))
	}

	// Correct password via Reconcile recovers and merges the spooled upload.
	setBackupPW(peerPass)
	srv2.Reconcile()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hasHost("host_peer_pending") && countPending() == 0 && srv2.Status().Err == "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !hasHost("host_peer_pending") || countPending() != 0 || srv2.Status().Err != "" {
		t.Fatalf("expected peer upload to recover under peerPass; merged=%v pending=%d status=%+v", hasHost("host_peer_pending"), countPending(), srv2.Status())
	}
}

func TestRelaySFTPServerHonorsSyncScopeBothDirections(t *testing.T) {
	const (
		loginPW        = "RelayPass123!"
		backupPW       = "ScopeSecret123!"
		relayKnownHost = "relay.local ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIRelayScopeTestKey"
		peerKnownHost  = "peer.local ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPeerScopeTestKey"
	)
	dir := t.TempDir()
	knownHostsPath := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(knownHostsPath, []byte(relayKnownHost+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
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
	for k, v := range map[string]string{
		relaySFTPServerPasswordSecret: loginPW,
		relayBackupPasswordSecret:     backupPW,
		"host:host_relay:password":    "relay-host-pw",
		"sshkey:relay_key":            "RELAY-PRIVATE-KEY",
		"passphrase:relay_key":        "relay-key-pp",
	} {
		if err := opened.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}

	hostRelayRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_relay", "label": "Relay Host", "address": "10.40.0.1", "port": 22, "user": "ops"},
	})
	noteRelayRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "note_relay", "title": "Private Relay Note", "body": "do not sync"},
	})
	excludedRaw, _ := json.Marshal(map[string]any{
		"d": []string{"notes", "keys", "known-hosts"},
	})
	srvCfgRaw, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			{Kind: "host", ID: "host_relay", Payload: hostRelayRaw},
			{Kind: "note", ID: "note_relay", Payload: noteRelayRaw},
			{Kind: relayKindDeviceSetting, ID: relaySyncExcludedRecordID, Payload: excludedRaw},
			{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: srvCfgRaw},
		},
	}); err != nil {
		t.Fatal(err)
	}

	srv := newRelaySFTPServer(dir, knownHostsPath, store, vaultReader, "secret-token")
	defer srv.Close()
	srv.Reconcile()

	// 1. Wait for initial outbound snapshot and verify closed categories are NOT leaked.
	readPublished := func() backup.Document {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			srv.mu.Lock()
			s := srv.server
			publishing := srv.publishing
			merging := srv.merging
			srv.mu.Unlock()
			if s != nil && !publishing && !merging {
				if raw, _, ok := s.CurrentData(); ok && len(raw) > 0 {
					if doc, err := backup.Open(raw, backupPW); err == nil {
						return doc
					}
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for published snapshot; status=%+v", srv.Status())
		return backup.Document{}
	}
	hasRec := func(recs []configstore.Record, kind, id string) bool {
		for _, r := range recs {
			if r.Kind == kind && r.ID == id && !r.Deleted {
				return true
			}
		}
		return false
	}
	secretValue := func(secs []vault.Secret, name string) (string, bool) {
		for _, s := range secs {
			if s.Name == name && !s.Deleted {
				return s.Value, true
			}
		}
		return "", false
	}

	initial := readPublished()
	if !hasRec(initial.Records, "host", "host_relay") {
		t.Fatalf("initial snapshot missing allowed host_relay: %+v", initial.Records)
	}
	if v, ok := secretValue(initial.Secrets, "host:host_relay:password"); !ok || v != "relay-host-pw" {
		t.Fatalf("initial snapshot missing allowed host secret: %v %q", ok, v)
	}
	if hasRec(initial.Records, "note", "note_relay") {
		t.Fatalf("initial snapshot leaked excluded note_relay")
	}
	if _, ok := secretValue(initial.Secrets, "sshkey:relay_key"); ok {
		t.Fatalf("initial snapshot leaked excluded sshkey:relay_key")
	}
	if _, ok := secretValue(initial.Secrets, "passphrase:relay_key"); ok {
		t.Fatalf("initial snapshot leaked excluded passphrase:relay_key")
	}
	if strings.Contains(initial.KnownHosts, relayKnownHost) {
		t.Fatalf("initial snapshot leaked excluded known_hosts: %q", initial.KnownHosts)
	}

	// 2. Peer pushes allowed host + excluded additions + excluded deletion tombstones.
	st := srv.Status()
	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(st.ListenAddr, "motty-sync", loginPW))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	nextPeerStamp := func() configstore.Stamp {
		t.Helper()
		stamp, err := store.NextStamp()
		if err != nil {
			t.Fatal(err)
		}
		return stamp
	}
	hostPeerRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_peer", "label": "Peer Host", "address": "10.40.0.2", "port": 22, "user": "ops"},
	})
	notePeerRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "note_peer", "title": "Peer Note", "body": "peer body"},
	})
	peerDoc := backup.Document{
		Created:    time.Now().UTC(),
		Device:     "peer-device",
		Format:     appconfig.ConfigFormat,
		Writer:     "motty-test",
		KnownHosts: peerKnownHost + "\n",
		Records: []configstore.Record{
			{Kind: "host", ID: "host_peer", Stamp: nextPeerStamp(), Payload: hostPeerRaw},
			{Kind: "note", ID: "note_peer", Stamp: nextPeerStamp(), Payload: notePeerRaw},
			{Kind: "note", ID: "note_relay", Stamp: nextPeerStamp(), Deleted: true},
		},
		Secrets: []vault.Secret{
			{Name: "host:host_peer:password", Value: "peer-host-pw", Stamp: string(nextPeerStamp())},
			{Name: "sshkey:peer_key", Value: "PEER-PRIVATE-KEY", Stamp: string(nextPeerStamp())},
			{Name: "passphrase:peer_key", Value: "peer-key-pp", Stamp: string(nextPeerStamp())},
			{Name: "sshkey:relay_key", Deleted: true, Stamp: string(nextPeerStamp())},
		},
	}
	sealedPeer, err := backup.Seal(peerDoc, backupPW)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := live.Put(ctx, sealedPeer, cloudsync.NoVersion); err != nil {
		t.Fatalf("Put peerDoc: %v", err)
	}

	// Wait for relay to merge host_peer and finish republishing the union.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries, _, _ := store.Load()
		var hasPeerHost bool
		for _, e := range entries {
			if e.Kind == "host" && e.ID == "host_peer" {
				hasPeerHost = true
				break
			}
		}
		if hasPeerHost && srv.Status().Revision > st.Revision {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 3. Verify inbound filtering on relay's store, vault, and known_hosts.
	entries, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var gotHostPeer, gotNoteRelay, gotNotePeer bool
	for _, e := range entries {
		switch {
		case e.Kind == "host" && e.ID == "host_peer":
			gotHostPeer = true
		case e.Kind == "note" && e.ID == "note_relay":
			gotNoteRelay = true
		case e.Kind == "note" && e.ID == "note_peer":
			gotNotePeer = true
		}
	}
	if !gotHostPeer {
		t.Fatal("relay did not merge allowed host_peer")
	}
	if !gotNoteRelay {
		t.Fatal("excluded deletion tombstone deleted local note_relay on relay")
	}
	if gotNotePeer {
		t.Fatal("relay merged excluded note_peer")
	}

	vaultAfter, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := vaultAfter.Get("host:host_peer:password"); !ok || v != "peer-host-pw" {
		t.Fatalf("relay vault missing allowed host_peer password: ok=%v v=%q", ok, v)
	}
	if v, ok, _ := vaultAfter.Get("sshkey:relay_key"); !ok || v != "RELAY-PRIVATE-KEY" {
		t.Fatalf("excluded deletion tombstone clobbered local sshkey:relay_key: ok=%v v=%q", ok, v)
	}
	if _, ok, _ := vaultAfter.Get("sshkey:peer_key"); ok {
		t.Fatal("relay vault merged excluded sshkey:peer_key")
	}
	if _, ok, _ := vaultAfter.Get("passphrase:peer_key"); ok {
		t.Fatal("relay vault merged excluded passphrase:peer_key")
	}
	khBytes, err := os.ReadFile(knownHostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(khBytes), relayKnownHost) || strings.Contains(string(khBytes), peerKnownHost) {
		t.Fatalf("relay known_hosts modified despite exclusion: %q", string(khBytes))
	}

	// 4. Verify outbound re-published snapshot merges allowed items, passes
	// through peer's closed-category items untouched, and still hides relay's.
	var republished backup.Document
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		doc := readPublished()
		if hasRec(doc.Records, "host", "host_relay") && hasRec(doc.Records, "host", "host_peer") {
			republished = doc
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !hasRec(republished.Records, "host", "host_relay") || !hasRec(republished.Records, "host", "host_peer") {
		t.Fatalf("republished snapshot missing union of allowed hosts: %+v", republished.Records)
	}
	if !hasRec(republished.Records, "note", "note_peer") {
		t.Fatalf("republished snapshot wiped peer's closed-category note_peer")
	}
	if hasRec(republished.Records, "note", "note_relay") {
		t.Fatalf("republished snapshot leaked relay's excluded note_relay")
	}
	if v, ok := secretValue(republished.Secrets, "sshkey:peer_key"); !ok || v != "PEER-PRIVATE-KEY" {
		t.Fatalf("republished snapshot wiped peer's closed-category sshkey:peer_key")
	}
	if _, ok := secretValue(republished.Secrets, "sshkey:relay_key"); ok {
		t.Fatalf("republished snapshot leaked relay's excluded sshkey:relay_key")
	}
	if !strings.Contains(republished.KnownHosts, peerKnownHost) || strings.Contains(republished.KnownHosts, relayKnownHost) {
		t.Fatalf("republished known_hosts = %q, want peer passthrough only", republished.KnownHosts)
	}
}

func TestRelaySFTPServerPasswordRotationPreservesPassthroughAndProtectsUnreadableSnapshot(t *testing.T) {
	const (
		loginPW     = "RelayPass123!"
		oldPass     = "relay-pt-old-111"
		newPass1    = "relay-pt-new-222"
		newPass2    = "relay-pt-new-333"
		unknownPass = "relay-pt-unknown-444"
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
	setBackupPW := func(pw string) {
		t.Helper()
		opened, err := vault.Open(vaultReader.path, vaultReader.keys)
		if err != nil {
			t.Fatal(err)
		}
		if err := opened.Set(relayBackupPasswordSecret, pw); err != nil {
			t.Fatal(err)
		}
		vaultReader.invalidate()
	}
	opened, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Set(relaySFTPServerPasswordSecret, loginPW); err != nil {
		t.Fatal(err)
	}
	setBackupPW(oldPass)

	hostRelayRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_relay_pt", "label": "Relay Host", "address": "10.50.0.1", "port": 22, "user": "ops"},
	})
	noteRelayRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "note_relay_private", "title": "Relay Private", "body": "do not sync"},
	})
	excludedRaw, _ := json.Marshal(map[string]any{"d": []string{"notes"}})
	srvCfgRaw, _ := json.Marshal(map[string]any{
		"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{
			{Kind: "host", ID: "host_relay_pt", Payload: hostRelayRaw},
			{Kind: "note", ID: "note_relay_private", Payload: noteRelayRaw},
			{Kind: relayKindDeviceSetting, ID: relaySyncExcludedRecordID, Payload: excludedRaw},
			{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: srvCfgRaw},
		},
	}); err != nil {
		t.Fatal(err)
	}

	hasRec := func(recs []configstore.Record, kind, id string) bool {
		for _, r := range recs {
			if r.Kind == kind && r.ID == id && !r.Deleted {
				return true
			}
		}
		return false
	}
	hasSecret := func(secs []vault.Secret, name string) bool {
		for _, s := range secs {
			if s.Name == name && !s.Deleted {
				return true
			}
		}
		return false
	}
	waitOpenWith := func(r *relaySFTPServer, pw string, check func(backup.Document) bool) backup.Document {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			st := r.Status()
			r.mu.Lock()
			s := r.server
			publishing := r.publishing
			merging := r.merging
			r.mu.Unlock()
			if s != nil && st.Running && st.Err == "" && !publishing && !merging {
				if raw, _, ok := s.CurrentData(); ok && len(raw) > 0 {
					if doc, err := backup.Open(raw, pw); err == nil {
						if check == nil || check(doc) {
							return doc
						}
					}
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for relay snapshot sealed with requested password; status=%+v", r.Status())
		return backup.Document{}
	}

	// 1. Start relay with notes excluded and publish initial snapshot under oldPass.
	srv1 := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	srv1.Reconcile()
	waitOpenWith(srv1, oldPass, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host_relay_pt")
	})

	// 2. Peer pushes host_peer_pt + note_peer_passthrough sealed with oldPass.
	live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(srv1.Status().ListenAddr, "motty-sync", loginPW))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	nextStamp := func() configstore.Stamp {
		t.Helper()
		st, err := store.NextStamp()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	hostPeerRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_peer_pt", "label": "Peer Host", "address": "10.50.0.2", "port": 22, "user": "ops"},
	})
	notePeerRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "note_peer_passthrough", "title": "Peer Note", "body": "must survive rotation"},
	})
	peerDoc := backup.Document{
		Created: time.Now().UTC(),
		Device:  "peer-device",
		Format:  appconfig.ConfigFormat,
		Writer:  "motty-test",
		Records: []configstore.Record{
			{Kind: "host", ID: "host_peer_pt", Stamp: nextStamp(), Payload: hostPeerRaw},
			{Kind: "note", ID: "note_peer_passthrough", Stamp: nextStamp(), Payload: notePeerRaw},
		},
	}
	sealedPeer, err := backup.Seal(peerDoc, oldPass)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := live.Put(ctx, sealedPeer, cloudsync.NoVersion); err != nil {
		t.Fatalf("Put peerDoc: %v", err)
	}

	pendingDir := filepath.Join(dir, relaySFTPServerPendingDir)
	pendingEmpty := func() bool {
		entries, err := os.ReadDir(pendingDir)
		return err != nil || len(entries) == 0
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries, _, _ := store.Load()
		var gotPeerHost bool
		for _, e := range entries {
			if e.Kind == "host" && e.ID == "host_peer_pt" {
				gotPeerHost = true
				break
			}
		}
		if gotPeerHost && pendingEmpty() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	// Verify note_peer_passthrough was NOT stored in relay config.db.
	entries, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Kind == "note" && e.ID == "note_peer_passthrough" {
			t.Fatal("excluded note_peer_passthrough should not be stored in relay config.db")
		}
	}

	// 3. Rotate backup password via Reconcile (oldPass -> newPass1) and verify
	// note_peer_passthrough is preserved while private note & snapshot password
	// are never leaked.
	setBackupPW(newPass1)
	srv1.Reconcile()
	afterReconcile := waitOpenWith(srv1, newPass1, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host_relay_pt") && hasRec(doc.Records, "host", "host_peer_pt")
	})
	if !hasRec(afterReconcile.Records, "note", "note_peer_passthrough") {
		t.Fatal("Reconcile password rotation wiped pass-through note_peer_passthrough")
	}
	if hasRec(afterReconcile.Records, "note", "note_relay_private") {
		t.Fatal("Reconcile password rotation leaked excluded note_relay_private")
	}
	if hasSecret(afterReconcile.Secrets, relaySFTPServerSnapshotPasswordSecret) {
		t.Fatal("relay snapshot leaked device-local sftpsync:snapshot_password")
	}

	// 4. Cold restart password rotation (newPass1 -> newPass2) also preserves
	// note_peer_passthrough via the persisted vault snapshot password.
	srv1.Close()
	setBackupPW(newPass2)
	srv2 := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	srv2.Reconcile()
	afterRestart := waitOpenWith(srv2, newPass2, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host_relay_pt") && hasRec(doc.Records, "host", "host_peer_pt")
	})
	if !hasRec(afterRestart.Records, "note", "note_peer_passthrough") {
		t.Fatal("relay restart password rotation wiped pass-through note_peer_passthrough")
	}
	if hasRec(afterRestart.Records, "note", "note_relay_private") {
		t.Fatal("relay restart password rotation leaked excluded note_relay_private")
	}

	// 5. If the old snapshot cannot be decrypted (e.g. previous snapshot
	// password removed), relay MUST preserve sftp-sync-server.mottybak
	// byte-for-byte and report a recovery error.
	srv2.Close()
	openedVault, err := vault.Open(vaultReader.path, vaultReader.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := openedVault.Delete(relaySFTPServerSnapshotPasswordSecret); err != nil {
		t.Fatal(err)
	}
	vaultReader.invalidate()
	setBackupPW(unknownPass)

	storagePath := filepath.Join(dir, relaySFTPServerStorageFile)
	origBytes, err := os.ReadFile(storagePath)
	if err != nil {
		t.Fatalf("read original relay snapshot: %v", err)
	}

	srv3 := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
	defer srv3.Close()
	srv3.Reconcile()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(srv3.Status().Err, "restore the previous backup password") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !strings.Contains(srv3.Status().Err, "restore the previous backup password") {
		t.Fatalf("expected recovery error for unreadable snapshot; status=%+v", srv3.Status())
	}

	// Neither a local edit nor a peer upload sealed with unknownPass may
	// overwrite the unreadable snapshot before recovery.
	hostAfterRaw, _ := json.Marshal(map[string]any{
		"d": map[string]any{"id": "host_relay_after_locked", "label": "Relay After Locked", "address": "10.50.0.3", "port": 22, "user": "ops"},
	})
	if _, err := store.Commit(configstore.Change{
		Put: []configstore.Entry{{Kind: "host", ID: "host_relay_after_locked", Payload: hostAfterRaw}},
	}); err != nil {
		t.Fatal(err)
	}
	srv3.Reconcile()
	liveBlocked, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(srv3.Status().ListenAddr, "motty-sync", loginPW))
	if err != nil {
		t.Fatal(err)
	}
	defer liveBlocked.Close()
	blockedSnap := sealedHostBackup(t, store, "host_peer_blocked", "10.50.0.4", unknownPass)
	if _, putErr := liveBlocked.Put(ctx, blockedSnap, cloudsync.NoVersion); putErr == nil {
		t.Fatal("expected peer upload to be rejected while unreadable relay snapshot awaits recovery")
	}
	time.Sleep(150 * time.Millisecond)
	afterLockedBytes, err := os.ReadFile(storagePath)
	if err != nil {
		t.Fatalf("read preserved relay snapshot: %v", err)
	}
	if string(afterLockedBytes) != string(origBytes) {
		t.Fatal("unreadable relay snapshot was overwritten instead of preserved")
	}

	// 6. Restoring the real previous password unlocks the snapshot, preserves
	// note_peer_passthrough, and publishes the pending local edit cleanly.
	setBackupPW(newPass2)
	srv3.Reconcile()
	recovered := waitOpenWith(srv3, newPass2, func(doc backup.Document) bool {
		return hasRec(doc.Records, "host", "host_relay_after_locked")
	})
	if !hasRec(recovered.Records, "note", "note_peer_passthrough") {
		t.Fatal("recovered relay snapshot lost pass-through note_peer_passthrough")
	}
}

func TestRelaySFTPServerPreservesUnreadableOversizedAndNewerFormatSnapshots(t *testing.T) {
	const (
		loginPW = "RelayPass123!"
		oldPass = "relay-fmt-old-111"
		newPass = "relay-fmt-new-222"
	)

	setupRelay := func(t *testing.T, dir string, backupPW string, extraEntries ...configstore.Entry) (*configstore.Store, *relayVault, *relaySFTPServer) {
		t.Helper()
		store, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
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
		srvCfgRaw, _ := json.Marshal(map[string]any{
			"d": relaySavedSFTPServer{Enabled: true, ListenAddr: "127.0.0.1:0", User: "motty-sync"},
		})
		puts := append([]configstore.Entry{
			{Kind: relayKindDeviceSetting, ID: relaySFTPServerRecordID, Payload: srvCfgRaw},
		}, extraEntries...)
		if _, err := store.Commit(configstore.Change{Put: puts}); err != nil {
			t.Fatal(err)
		}
		srv := newRelaySFTPServer(dir, filepath.Join(dir, "known_hosts"), store, vaultReader, "secret-token")
		t.Cleanup(func() { srv.Close() })
		return store, vaultReader, srv
	}

	// 1. Oversized existing snapshot (> MaxBytes): fail closed, keep file unchanged.
	t.Run("oversized", func(t *testing.T) {
		dir := t.TempDir()
		storagePath := filepath.Join(dir, relaySFTPServerStorageFile)
		oversized := bytes.Repeat([]byte("R"), sftpsync.MaxBytes+1)
		if err := os.WriteFile(storagePath, oversized, 0o600); err != nil {
			t.Fatal(err)
		}
		store, _, srv := setupRelay(t, dir, oldPass)
		srv.Reconcile()
		st := srv.Status()
		if st.Running || !strings.Contains(st.Err, "cannot read existing shared snapshot") {
			t.Fatalf("oversized relay start status = %+v, want not running with unreadable error", st)
		}
		hostRaw, _ := json.Marshal(map[string]any{
			"d": map[string]any{"id": "host_over", "label": "Over", "address": "10.60.0.1", "port": 22, "user": "ops"},
		})
		_, _ = store.Commit(configstore.Change{Put: []configstore.Entry{{Kind: "host", ID: "host_over", Payload: hostRaw}}})
		srv.OnStateChange()
		got, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, oversized) {
			t.Fatal("oversized relay snapshot was overwritten")
		}
	})

	// 2. Unreadable existing snapshot (0000) in a writable parent directory:
	// fail closed, keep file unchanged, and recover after restoring permissions.
	t.Run("unreadable_permission", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("permission mode 0000 test requires non-root Unix")
		}
		dir := t.TempDir()
		storagePath := filepath.Join(dir, relaySFTPServerStorageFile)
		origDoc := backup.Document{
			Created: time.Now().UTC(),
			Device:  "peer-device",
			Format:  appconfig.ConfigFormat,
			Writer:  "motty-test",
		}
		origBytes, err := backup.Seal(origDoc, oldPass)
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

		store, _, srv := setupRelay(t, dir, oldPass)
		srv.Reconcile()
		st := srv.Status()
		if st.Running || !strings.Contains(st.Err, "cannot read existing shared snapshot") {
			t.Fatalf("unreadable relay start status = %+v, want not running with unreadable error", st)
		}
		hostRaw, _ := json.Marshal(map[string]any{
			"d": map[string]any{"id": "host_chmod", "label": "Chmod", "address": "10.60.0.2", "port": 22, "user": "ops"},
		})
		_, _ = store.Commit(configstore.Change{Put: []configstore.Entry{{Kind: "host", ID: "host_chmod", Payload: hostRaw}}})
		srv.OnStateChange()

		if err := os.Chmod(storagePath, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, origBytes) {
			t.Fatal("unreadable relay snapshot was overwritten despite 0000 permissions")
		}
	})

	// 3. Newer-format snapshot (ConfigFormat+1) with all sync categories closed
	// and backup password rotated: must NOT re-seal or overwrite, and must
	// reject peer uploads until upgraded.
	t.Run("newer_format_empty_scope_rotation", func(t *testing.T) {
		dir := t.TempDir()
		storagePath := filepath.Join(dir, relaySFTPServerStorageFile)
		newerDoc := backup.Document{
			Created: time.Now().UTC(),
			Device:  "future-motty",
			Format:  appconfig.ConfigFormat + 1,
			Writer:  "motty-future",
		}
		origBytes, err := backup.Seal(newerDoc, oldPass)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(storagePath, origBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		allExcluded, _ := json.Marshal(map[string]any{
			"d": []string{"hosts", "settings", "notes", "snippets", "routes", "forwards", "workspaces", "credentials", "keys", "ai", "rules", "known-hosts"},
		})
		store, vaultReader, srv := setupRelay(t, dir, newPass, configstore.Entry{
			Kind: relayKindDeviceSetting, ID: relaySyncExcludedRecordID, Payload: allExcluded,
		})
		opened, err := vault.Open(vaultReader.path, vaultReader.keys)
		if err != nil {
			t.Fatal(err)
		}
		if err := opened.Set(relaySFTPServerSnapshotPasswordSecret, oldPass); err != nil {
			t.Fatal(err)
		}
		vaultReader.invalidate()

		srv.Reconcile()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && srv.Status().Err == "" {
			time.Sleep(25 * time.Millisecond)
		}
		if !strings.Contains(srv.Status().Err, backup.ErrTooNew.Error()) {
			t.Fatalf("expected ErrTooNew status, got %+v", srv.Status())
		}

		live, err := sftpsync.NewLiveStore(sftpsync.DefaultPath, dialRelayTestSFTP(srv.Status().ListenAddr, "motty-sync", loginPW))
		if err != nil {
			t.Fatal(err)
		}
		defer live.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		snap := sealedHostBackup(t, store, "host_peer_fmt", "10.60.0.9", newPass)
		if _, putErr := live.Put(ctx, snap, cloudsync.NoVersion); putErr == nil {
			t.Fatal("expected peer Put to be rejected while newer-format relay snapshot is preserved")
		}
		afterBytes, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(afterBytes, origBytes) {
			t.Fatal("newer-format relay snapshot was overwritten")
		}
	})
}
