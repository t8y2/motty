package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/appconfig"
	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
	"motty/internal/sftpsync"
	"motty/internal/vault"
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
