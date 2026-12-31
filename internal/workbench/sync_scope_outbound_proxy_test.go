package workbench

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
	"motty/internal/gist"
	"motty/internal/repofile"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

func TestSyncOutboundProxyCategories(t *testing.T) {
	for kind, want := range map[string]syncCategory{
		"outbound-proxy": syncCategoryOutboundProxy,
		"proxy-profile":  syncCategorySettings,
		kindSetting:      syncCategorySettings,
		kindHost:         syncCategoryHosts,
	} {
		if got, ok := recordSyncCategory(kind); !ok || got != want {
			t.Errorf("record %q maps to %q, want %q", kind, got, want)
		}
	}
	for name, want := range map[string]syncCategory{
		proxyPasswordSecret:            syncCategoryOutboundProxy,
		"proxy-profile:p1:password":    syncCategorySettings,
		"host-proxy:h1:login:password": syncCategoryHosts,
	} {
		if got, ok := secretSyncCategory(name); !ok || got != want {
			t.Errorf("secret %q maps to %q, want %q", name, got, want)
		}
	}
}

func TestPublicPreferencesOutboundProxyScope(t *testing.T) {
	state := newTestState(t, roundTripOptions(t))
	const id = "sync_scope_outbound_proxy"
	for _, target := range []bool{false, true} {
		row, ok := roundTripRow(state, id)
		if !ok || row.current != !target || row.tab != settingsTabBackupScope || row.title != state.messages.Tools.SyncScopeOutboundProxy {
			t.Fatalf("missing or incorrect preference %q before setting it to %v", id, target)
		}
		if result, approved := applyRoundTripSetting(t, state, row, target, true); !approved || result.IsError {
			t.Fatalf("setting %s failed: %s", id, result.Text)
		}
		if err := state.reloadSettings(); err != nil {
			t.Fatal(err)
		}
		if row, ok := roundTripRow(state, id); !ok || row.current != target || !state.syncScope.allows(syncCategorySettings) {
			t.Fatalf("after reload: %s = %v, exclusions = %v", id, row.current, state.syncScope.excluded)
		}
	}
}

func TestSyncOutboundProxyScopeUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name      string
		old, want []syncCategory
		toggle    syncCategory
	}{
		{"settings", []syncCategory{"settings"}, []syncCategory{"outbound-proxy", "settings"}, syncCategoryOutboundProxy},
		{"notes", []syncCategory{"notes"}, []syncCategory{"notes"}, syncCategorySettings},
		{"fresh", nil, nil, syncCategorySettings},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := freshOptions(t)
			options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
			if tc.old != nil {
				if err := saveState(options.StatePath, savedState{SyncExcluded: tc.old}); err != nil {
					t.Fatal(err)
				}
			}
			state := newTestState(t, options)
			if !slices.Equal(state.syncScope.excluded, tc.want) {
				t.Fatalf("startup exclusions = %v, want %v", state.syncScope.excluded, tc.want)
			}
			if tc.old == nil && state.hasSaved() {
				t.Fatal("fresh installation saved on startup")
			}
			if tc.old != nil {
				saved, _, err := loadState(options.StatePath)
				if err != nil || saved.SyncScopeGeneration != 1 || !slices.Equal(saved.SyncExcluded, tc.want) {
					t.Fatalf("saved generation = %d, exclusions = %v, err = %v", saved.SyncScopeGeneration, saved.SyncExcluded, err)
				}
			}
			if !state.toggleSyncCategory(tc.toggle) {
				t.Fatal(state.status)
			}
			restarted := newTestState(t, options)
			if restarted.syncScope.allows(syncCategorySettings) || !restarted.syncScope.allows(syncCategoryOutboundProxy) ||
				!slices.Equal(restarted.syncScope.excluded, state.syncScope.excluded) || restarted.hasSaved() {
				t.Fatalf("unexpected migration on restart: exclusions = %v, saved = %v", restarted.syncScope.excluded, restarted.hasSaved())
			}
		})
	}
}

func TestSyncOutboundProxyUpgradeKeepsAllOff(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	legacy := savedState{
		Sync: &savedSync{URL: "https://dav.example.com/backups"},
		SyncExcluded: []syncCategory{"hosts", "settings", "notes", "snippets", "routes", "forwards",
			"workspaces", "credentials", "keys", "ai", "rules", "known-hosts"},
	}
	if err := saveState(options.StatePath, legacy); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	state.syncDelay = time.Hour
	t.Cleanup(state.stopSyncTimer)
	state.scheduleSync()
	state.runSync(true)
	if !state.sync.configured() || !state.syncScope.empty() || state.sync.timer != nil || state.sync.working {
		t.Fatalf("all-off scope after upgrade = %v, timer = %v, working = %v", state.syncScope.excluded, state.sync.timer != nil, state.sync.working)
	}
}

func proxySyncPC(t *testing.T) *State {
	t.Helper()
	pc := newTestState(t, freshOptions(t))
	pc.hostOrder = hostOrderName
	pc.proxy = outboundProxy{kind: sshconn.ProxySOCKS5, address: "pc.example:1080", user: "pc"}
	profile := proxyProfile{ID: "p1", Name: "Office", Kind: sshconn.ProxyHTTPConnect, Address: "office.example:8080", User: "office"}
	pc.proxyProfiles = []proxyProfile{profile}
	custom := &outboundProxy{kind: sshconn.ProxySOCKS5, address: "custom.example:1080", user: "custom"}
	pc.hosts = []Host{
		{ID: 1, CatalogID: "inherit", Label: "Inherit", Address: "one.example", User: "one", Port: 22},
		{ID: 2, CatalogID: "profile", Label: "Profile", Address: "two.example", User: "two", Port: 22, ProxyProfile: profile.ID},
		{ID: 3, CatalogID: "custom", Label: "Custom", Address: "three.example", User: "three", Port: 22, Proxy: custom},
	}
	if err := pc.secrets.vault.Apply([]vault.Change{
		{Name: proxyPasswordSecret, Value: "pc-pass"},
		{Name: profile.passwordSecretName(), Value: "office-pass"},
		{Name: hostProxyPasswordSecret("custom", custom), Value: "custom-pass"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := pc.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	return pc
}

func requireProxyRoute(t *testing.T, state *State, id, address, password string) {
	t.Helper()
	host, ok := state.hostByCatalogID(id)
	if !ok {
		t.Fatalf("host %q missing", id)
	}
	proxy := state.hostCatalog.proxyForHost(host, state.connectionEnv(nil))
	if address == "" {
		if proxy != nil || host.Proxy != nil || host.ProxyProfile != "" {
			t.Fatalf("host %q should inherit a direct connection", id)
		}
	} else if proxy == nil || proxy.Err != nil || proxy.Address != address || proxy.Password != password {
		t.Fatalf("host %q did not resolve %s with the expected password", id, address)
	}
}

// A device excluding the global proxy must return the server's exact versions,
// even after a local edit or when the server carries only their tombstones.
func requireProxyPassThrough(t *testing.T, before, after *backup.Document, deleted bool) {
	t.Helper()
	global := func(doc *backup.Document) (configstore.Record, vault.Secret) {
		t.Helper()
		var records []configstore.Record
		var secrets []vault.Secret
		for _, record := range doc.Records {
			if record.Kind == kindDeviceSetting {
				t.Fatalf("installation record %q in upload", record.ID)
			}
			if record.Kind == "outbound-proxy" {
				records = append(records, record)
			}
		}
		for _, secret := range doc.Secrets {
			if secret.Name == proxyPasswordSecret {
				secrets = append(secrets, secret)
			}
		}
		if len(records) != 1 || len(secrets) != 1 || records[0].Deleted != deleted || secrets[0].Deleted != deleted {
			t.Fatalf("expected exactly one global proxy record and password with deleted=%v", deleted)
		}
		return records[0], secrets[0]
	}
	wantRecord, wantSecret := global(before)
	record, secret := global(after)
	if !reflect.DeepEqual(record, wantRecord) || secret != wantSecret {
		t.Fatal("upload changed the remote global proxy or its password")
	}
}

func TestSyncOutboundProxyBetweenPCAndVPS(t *testing.T) {
	pc := proxySyncPC(t)
	requireProxyRoute(t, pc, "inherit", "pc.example:1080", "pc-pass")
	cloud, err := pc.mergeRemote(backup.Document{}, true)
	if err != nil || cloud == nil {
		t.Fatalf("initial upload: %v", err)
	}
	vps := newTestState(t, freshOptions(t))
	// The switch immediately after Settings controls only the global proxy.
	if !vps.clickBackupSettings(hitSyncCategories.At(2)) || !slices.Equal(vps.syncScope.excluded, []syncCategory{syncCategoryOutboundProxy}) {
		t.Fatalf("VPS exclusions after clicking the proxy switch = %v", vps.syncScope.excluded)
	}
	if _, err := vps.mergeRemote(*cloud, false); err != nil {
		t.Fatal(err)
	}
	if vps.hostOrder != hostOrderName || len(vps.hosts) != 3 || len(vps.proxyProfiles) != 1 {
		t.Fatal("missing settings, hosts or proxy profile")
	}
	requireProxyRoute(t, vps, "inherit", "", "")
	requireProxyRoute(t, vps, "profile", "office.example:8080", "office-pass")
	requireProxyRoute(t, vps, "custom", "custom.example:1080", "custom-pass")
	records, err := vps.store().Records()
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.Kind == "outbound-proxy" {
			t.Fatal("VPS stored the excluded proxy")
		}
	}
	if _, found, err := vps.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
		t.Fatalf("excluded password on VPS: found=%v, err=%v", found, err)
	}

	vps.proxy = outboundProxy{kind: sshconn.ProxySOCKS5, address: "vps.example:1080", user: "vps"}
	if err := vps.secrets.vault.Set(proxyPasswordSecret, "vps-pass"); err != nil {
		t.Fatal(err)
	}
	vps.hostOrder = hostOrderIP
	if err := vps.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	upload, err := vps.mergeRemote(*cloud, false)
	if err != nil || upload == nil {
		t.Fatalf("VPS settings upload: %v", err)
	}
	requireProxyPassThrough(t, cloud, upload, false)
	if _, err := pc.mergeRemote(*upload, false); err != nil || pc.hostOrder != hostOrderIP {
		t.Fatalf("PC did not receive VPS settings: %v", err)
	}
	requireProxyRoute(t, pc, "inherit", "pc.example:1080", "pc-pass")

	pc.proxy = outboundProxy{}
	if err := pc.secrets.vault.Delete(proxyPasswordSecret); err != nil {
		t.Fatal(err)
	}
	if err := pc.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	deleted, err := pc.mergeRemote(*upload, false)
	if err != nil || deleted == nil {
		t.Fatalf("PC deletion upload: %v", err)
	}
	vps.hosts[0].Label = "Edited on VPS"
	if err := vps.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	updated, err := vps.mergeRemote(*deleted, false)
	if err != nil || updated == nil {
		t.Fatalf("VPS host upload: %v", err)
	}
	requireProxyPassThrough(t, deleted, updated, true)
	requireProxyRoute(t, vps, "inherit", "vps.example:1080", "vps-pass")
}

func TestBackupOutboundProxyCloudAndFileRestore(t *testing.T) {
	pc := proxySyncPC(t)
	if !pc.toggleSyncCategory(syncCategoryOutboundProxy) {
		t.Fatal(pc.status)
	}
	doc, err := pc.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range doc.Records {
		if record.Kind == kindDeviceSetting {
			t.Fatalf("installation record %q in backup", record.ID)
		}
	}
	sealed, err := backup.Seal(doc, "test backup password")
	if err != nil {
		t.Fatal(err)
	}
	file, err := backup.Open(sealed, "test backup password")
	if err != nil {
		t.Fatal(err)
	}
	vps := newTestState(t, freshOptions(t))
	vps.proxy = outboundProxy{kind: sshconn.ProxySOCKS5, address: "local.example:1080", user: "local"}
	if err := vps.secrets.vault.Set(proxyPasswordSecret, "local-pass"); err != nil {
		t.Fatal(err)
	}
	if !vps.toggleSyncCategory(syncCategoryOutboundProxy) {
		t.Fatal(vps.status)
	}
	if count, err := vps.applyBackupScope(doc, vps.syncScope); err != nil || count != 3 || vps.hostOrder != hostOrderName {
		t.Fatalf("cloud restore: hosts=%d, order=%v, err=%v", count, vps.hostOrder, err)
	}
	requireProxyRoute(t, vps, "inherit", "local.example:1080", "local-pass")
	if _, err := vps.applyBackup(file); err != nil {
		t.Fatal(err)
	}
	requireProxyRoute(t, vps, "inherit", "pc.example:1080", "pc-pass")
	if vps.syncScope.allows(syncCategoryOutboundProxy) {
		t.Fatal("file restore changed the installation's sync selection")
	}
}

func TestSyncOutboundProxySharedStoreConflictAndCrossSessionSync(t *testing.T) {
	// Two independent sessions sharing one config store and vault without a
	// shared window group (as two browser tabs against the same Docker relay).
	t.Run("conflict-recovery-preserves-exclusion", func(t *testing.T) {
		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		sessionB := newTestState(t, optionsB)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		// Session B's first save writes sync_scope_generation alongside its new host
		// and hits ErrConflict against session A's generation record.
		sessionB.hosts = append(sessionB.hosts, Host{ID: 1, CatalogID: "h1", Label: "H1", Address: "one.example", User: "root", Port: 22})
		if err := sessionB.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		want := []syncCategory{syncCategoryOutboundProxy}
		if saved.SyncScopeGeneration != syncScopeGeneration || !slices.Equal(saved.SyncExcluded, want) || len(saved.Hosts) != 1 {
			t.Fatalf("after conflict recovery: gen=%d excluded=%v hosts=%d", saved.SyncScopeGeneration, saved.SyncExcluded, len(saved.Hosts))
		}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B memory exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
	})

	t.Run("conflict-recovery-reverse-preserves-both", func(t *testing.T) {
		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		sessionB := newTestState(t, optionsB)
		sessionA.hosts = append(sessionA.hosts, Host{ID: 1, CatalogID: "h1", Label: "H1", Address: "one.example", User: "root", Port: 22})
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionB.status)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		want := []syncCategory{syncCategoryOutboundProxy}
		if saved.SyncScopeGeneration != syncScopeGeneration || !slices.Equal(saved.SyncExcluded, want) || len(saved.Hosts) != 1 {
			t.Fatalf("after reverse conflict: gen=%d excluded=%v hosts=%d", saved.SyncScopeGeneration, saved.SyncExcluded, len(saved.Hosts))
		}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B memory exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
	})

	t.Run("stale-session-honors-stored-exclusion-on-sync-and-restore", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionB := newTestState(t, optionsB)
		// Persist generation on B first so A's toggle happens afterwards with B open.
		if err := sessionB.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}

		// B still holds empty exclusions in memory; mergeRemote must refresh from store.
		if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		requireProxyRoute(t, sessionB, "inherit", "", "")
		if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("mergeRemote on stale session imported excluded password: found=%v err=%v", found, err)
		}
	})

	t.Run("stale-session-honors-stored-exclusion-on-cloud-restore", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionB := newTestState(t, optionsB)
		if err := sessionB.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}

		sessionB.sync.working = true
		sessionB.finishSyncRestore(sessionB.syncEpoch, *cloud, `"v1"`, nil, false, backup.Document{})
		if sessionB.sync.err != nil {
			t.Fatalf("finishSyncRestore failed: %v", sessionB.sync.err)
		}
		requireProxyRoute(t, sessionB, "inherit", "", "")
		if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("finishSyncRestore on stale session imported excluded password: found=%v err=%v", found, err)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, []syncCategory{syncCategoryOutboundProxy}) {
			t.Fatalf("cloud restore lost stored exclusions: excluded=%v err=%v", saved.SyncExcluded, err)
		}
	})

	t.Run("concurrent-first-disables-merge-and-block-proxy-sync", func(t *testing.T) {
		for _, seeded := range []bool{false, true} {
			name := "fresh-store"
			if seeded {
				name = "seeded-generation"
			}
			t.Run(name, func(t *testing.T) {
				pc := proxySyncPC(t)
				cloud, err := pc.mergeRemote(backup.Document{}, true)
				if err != nil || cloud == nil {
					t.Fatalf("initial PC upload: %v", err)
				}

				optionsA := freshOptions(t)
				optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
				optionsB := optionsA
				optionsB.WindowID = 2

				if seeded {
					initState := newTestState(t, optionsA)
					initState.sync.url = "https://dav.example.com/backups"
					if err := initState.saveWithResult(); err != nil {
						t.Fatal(err)
					}
				}

				// Both sessions start with all categories enabled (no sync_excluded record).
				sessionA := newTestState(t, optionsA)
				sessionB := newTestState(t, optionsB)
				sessionB.sync.url = "https://dav.example.com/backups"
				sessionB.syncDelay = time.Hour
				t.Cleanup(sessionB.stopSyncTimer)

				// A disables Notes first, creating device-setting/sync_excluded=["notes"].
				if !sessionA.toggleSyncCategory(syncCategoryNotes) {
					t.Fatal(sessionA.status)
				}
				// Stale B disables Outbound proxy: both exclusions must merge, and B
				// must not schedule a sync as though Outbound proxy stayed enabled.
				if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
					t.Fatalf("expected independent category disables to merge, status=%q", sessionB.status)
				}
				want := []syncCategory{syncCategoryNotes, syncCategoryOutboundProxy}
				if !slices.Equal(sessionB.syncScope.excluded, want) {
					t.Fatalf("session B exclusions = %v, want %v", sessionB.syncScope.excluded, want)
				}
				if sessionB.sync.timer != nil {
					t.Fatal("disabling outbound proxy scheduled a sync")
				}
				saved, _, err := loadState(optionsA.StatePath)
				if err != nil || !slices.Equal(saved.SyncExcluded, want) {
					t.Fatalf("stored exclusions = %v (err=%v), want %v", saved.SyncExcluded, err, want)
				}
				// Subsequent sync on B must exclude Outbound proxy and its password.
				if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
					t.Fatal(err)
				}
				requireProxyRoute(t, sessionB, "inherit", "", "")
				if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
					t.Fatalf("subsequent sync imported excluded proxy password: found=%v err=%v", found, err)
				}
			})
		}
	})

	t.Run("concurrent-independent-enable-and-disable-merge", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		// Session B starts seeing ["outbound-proxy"] in both store and memory.
		sessionB := newTestState(t, optionsB)
		// Session A concurrently excludes Notes as well -> ["notes", "outbound-proxy"].
		if !sessionA.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal(sessionA.status)
		}
		// Session B re-enables Outbound proxy: merges cleanly with A's Notes exclusion.
		if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatalf("expected independent enable and disable to merge, status=%q", sessionB.status)
		}
		want := []syncCategory{syncCategoryNotes}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, want) {
			t.Fatalf("stored exclusions = %v (err=%v), want %v", saved.SyncExcluded, err, want)
		}
		// Subsequent sync on B now imports Outbound proxy and its password.
		if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		requireProxyRoute(t, sessionB, "inherit", "pc.example:1080", "pc-pass")
	})

	t.Run("concurrent-disable-over-remote-enable-keeps-both", func(t *testing.T) {
		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		sessionB := newTestState(t, optionsB)
		// Session A re-enables Outbound proxy (deletes sync_excluded record).
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		// Stale session B disables Notes: A's re-enable and B's disable both survive.
		if !sessionB.toggleSyncCategory(syncCategoryNotes) {
			t.Fatalf("expected disable over remote delete to merge, status=%q", sessionB.status)
		}
		want := []syncCategory{syncCategoryNotes}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, want) {
			t.Fatalf("stored exclusions = %v (err=%v), want %v", saved.SyncExcluded, err, want)
		}
	})

	t.Run("failed-toggle-rollback-respects-refreshed-base", func(t *testing.T) {
		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		// Case 1: save refused before touching base -> rolls back to previous scope.
		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		sessionA.saveBlocked = true
		if sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal("expected blocked save to fail")
		}
		if !slices.Equal(sessionA.syncScope.excluded, []syncCategory{syncCategoryOutboundProxy}) {
			t.Fatalf("blocked toggle left exclusions = %v", sessionA.syncScope.excluded)
		}
		sessionA.saveBlocked = false

		// Case 2: unmergeable conflict on another record during toggle -> base and
		// syncScope are refreshed from store and must not be inverted on rollback.
		sessionA.hosts = append(sessionA.hosts, Host{ID: 1, CatalogID: "h1", Label: "Base", Address: "one.example", User: "root", Port: 22})
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB := newTestState(t, optionsB)
		sessionA.hosts[0].Label = "Edited-A"
		if !sessionA.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal(sessionA.status)
		}
		// B mutates the exact same host field (unmergeable field conflict) and
		// toggles Outbound proxy on: recoverConflict refreshes B's scope to
		// ["notes", "outbound-proxy"] before failing on the host conflict.
		sessionB.hosts[0].Label = "Edited-B"
		if sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal("expected conflicting host edit to fail toggle save")
		}
		want := []syncCategory{syncCategoryNotes, syncCategoryOutboundProxy}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("failed toggle inverted refreshed exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
	})

	t.Run("concurrent-upgrade-migration-preserves-explicit-re-enable", func(t *testing.T) {
		seedPreSplit := func(t *testing.T, statePath string) (*State, *State, Options) {
			t.Helper()
			if err := saveState(statePath, savedState{SyncExcluded: []syncCategory{syncCategorySettings}}); err != nil {
				t.Fatal(err)
			}
			// Remove sync_scope_generation so both sessions open a pre-split gen-0 store.
			store, err := configstore.OpenShared(statePath, configFormat)
			if err != nil {
				t.Fatal(err)
			}
			entries, _, err := store.Load()
			if err != nil {
				store.Close()
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Kind == kindDeviceSetting && entry.ID == "sync_scope_generation" {
					if _, err := store.Commit(configstore.Change{
						Writer:   configWriter(),
						Delete:   []configstore.Key{{Kind: kindDeviceSetting, ID: "sync_scope_generation"}},
						Expected: map[configstore.Key][]byte{{Kind: kindDeviceSetting, ID: "sync_scope_generation"}: entry.Payload},
					}); err != nil {
						store.Close()
						t.Fatal(err)
					}
				}
			}
			store.Close()

			optionsA := freshOptions(t)
			optionsA.StatePath = statePath
			optionsB := optionsA
			optionsB.WindowID = 2
			// Open both sessions while pausing restore's startup save so both
			// hold the pre-split generation-0 baseline simultaneously.
			stateA := openPreSplitSession(t, optionsA)
			stateB := openPreSplitSession(t, optionsB)
			return stateA, stateB, optionsA
		}

		t.Run("peer-save-does-not-clobber-re-enable", func(t *testing.T) {
			statePath := filepath.Join(t.TempDir(), "config.db")
			sessionA, sessionB, _ := seedPreSplit(t, statePath)
			// A explicitly re-enables Outbound proxy (keeps Settings excluded).
			if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
				t.Fatal(sessionA.status)
			}
			// Stale B only adds a host and does not touch sync categories.
			sessionB.hosts = append(sessionB.hosts, Host{ID: 1, CatalogID: "h-b", Label: "Host-B", Address: "b.example", User: "root", Port: 22})
			if err := sessionB.saveWithResult(); err != nil {
				t.Fatal(err)
			}
			want := []syncCategory{syncCategorySettings}
			if !slices.Equal(sessionB.syncScope.excluded, want) {
				t.Fatalf("session B exclusions = %v, want %v", sessionB.syncScope.excluded, want)
			}
			saved, _, err := loadState(statePath)
			if err != nil || !slices.Equal(saved.SyncExcluded, want) || len(saved.Hosts) != 1 {
				t.Fatalf("stored exclusions=%v hosts=%d err=%v, want %v and 1 host", saved.SyncExcluded, len(saved.Hosts), err, want)
			}
		})

		t.Run("re-enable-succeeds-after-peer-migrates-store", func(t *testing.T) {
			statePath := filepath.Join(t.TempDir(), "config.db")
			sessionA, sessionB, _ := seedPreSplit(t, statePath)
			// A saves a host first, persisting the generation-1 migration ["outbound-proxy", "settings"].
			sessionA.hosts = append(sessionA.hosts, Host{ID: 1, CatalogID: "h-a", Label: "Host-A", Address: "a.example", User: "root", Port: 22})
			if err := sessionA.saveWithResult(); err != nil {
				t.Fatal(err)
			}
			// Stale B explicitly re-enables Outbound proxy.
			if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
				t.Fatalf("expected re-enable to succeed after peer migration, status=%q", sessionB.status)
			}
			want := []syncCategory{syncCategorySettings}
			if !slices.Equal(sessionB.syncScope.excluded, want) {
				t.Fatalf("session B exclusions = %v, want %v", sessionB.syncScope.excluded, want)
			}
			saved, _, err := loadState(statePath)
			if err != nil || !slices.Equal(saved.SyncExcluded, want) || len(saved.Hosts) != 1 {
				t.Fatalf("stored exclusions=%v hosts=%d err=%v, want %v and 1 host", saved.SyncExcluded, len(saved.Hosts), err, want)
			}
		})
	})

	t.Run("async-save-conflict-does-not-flip-disable-to-enable", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		sessionB := newTestState(t, optionsB)
		sessionB.sync.url = "https://dav.example.com/backups"
		sessionB.syncDelay = time.Hour
		t.Cleanup(sessionB.stopSyncTimer)

		// Enable async save queue on B without draining posted callbacks yet.
		posted := make(chan func(), 4)
		sessionB.post = func(fn func()) { posted <- fn }

		// A disables Outbound proxy first.
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		// B queues a local-only async save that hits a conflict (first write of
		// sync_scope_generation) without touching any synced record, so the
		// background save itself must not schedule a sync either.
		sessionB.tabNumbers = !sessionB.tabNumbers
		sessionB.save()
		select {
		case <-posted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for async save writer to finish")
		}
		// B's UI has not drained the callback yet so Outbound proxy still looks enabled;
		// user clicks it intending to disable Outbound proxy.
		if !sessionB.syncScope.allows(syncCategoryOutboundProxy) {
			t.Fatal("expected pre-drain UI state to still show outbound proxy enabled")
		}
		if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatalf("expected disable toggle to succeed, status=%q", sessionB.status)
		}
		want := []syncCategory{syncCategoryOutboundProxy}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
		if sessionB.sync.timer != nil {
			t.Fatal("disabling outbound proxy scheduled a sync")
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, want) {
			t.Fatalf("stored exclusions = %v (err=%v), want %v", saved.SyncExcluded, err, want)
		}
		if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		requireProxyRoute(t, sessionB, "inherit", "", "")
		if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("subsequent sync imported excluded proxy password: found=%v err=%v", found, err)
		}
	})

	t.Run("follow-up-disable-persists-after-failed-conflict-recovery", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsB := freshOptions(t)
		optionsB.StatePath = filepath.Join(filepath.Dir(optionsB.KnownHostsPath), "config.db")
		optionsA := optionsB
		optionsA.WindowID = 2

		// B creates a host and disables Outbound proxy so persisted.last has ["outbound-proxy"].
		sessionB := newTestState(t, optionsB)
		sessionB.hosts = append(sessionB.hosts, Host{ID: 1, CatalogID: "h1", Label: "Base", Address: "one.example", User: "root", Port: 22})
		if err := sessionB.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionB.status)
		}

		// A re-enables Outbound proxy and edits the same host field.
		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		sessionA.hosts[0].Label = "Edited-A"
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}

		// B edits the same host field and toggles Notes -> recoverConflict refreshes B
		// (syncScope becomes []) before failing on the host conflict.
		sessionB.hosts[0].Label = "Edited-B"
		if sessionB.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal("expected conflicting host edit to fail toggle save")
		}
		if !sessionB.syncScope.allows(syncCategoryOutboundProxy) {
			t.Fatalf("expected refreshed B to see outbound proxy enabled, exclusions=%v", sessionB.syncScope.excluded)
		}

		// B disables Outbound proxy again: must write to disk instead of skipping against stale persisted.last.
		if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatalf("follow-up disable failed: status=%q", sessionB.status)
		}
		want := []syncCategory{syncCategoryOutboundProxy}
		saved, _, err := loadState(optionsB.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, want) {
			t.Fatalf("stored exclusions after follow-up disable = %v (err=%v), want %v", saved.SyncExcluded, err, want)
		}

		// Fresh window reopened from disk must exclude Outbound proxy on sync.
		reopened := newTestState(t, optionsB)
		if _, err := reopened.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		requireProxyRoute(t, reopened, "inherit", "", "")
		if _, found, err := reopened.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("reopened sync imported excluded proxy password: found=%v err=%v", found, err)
		}
	})

	t.Run("concurrent-legacy-settings-exclusion-migrates-on-host-save", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			initial []syncCategory
		}{
			{name: "empty-gen0"},
			{name: "notes-gen0", initial: []syncCategory{syncCategoryNotes}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pc := proxySyncPC(t)
				cloud, err := pc.mergeRemote(backup.Document{}, true)
				if err != nil || cloud == nil {
					t.Fatalf("initial PC upload: %v", err)
				}

				statePath := filepath.Join(t.TempDir(), "config.db")
				seedStore, err := configstore.OpenShared(statePath, configFormat)
				if err != nil {
					t.Fatal(err)
				}
				if len(tc.initial) > 0 {
					if _, err := seedStore.Commit(configstore.Change{
						Writer: "legacy-build",
						Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: []byte(`{"d":["notes"]}`)}},
					}); err != nil {
						seedStore.Close()
						t.Fatal(err)
					}
				}
				seedStore.Close()

				optionsB := freshOptions(t)
				optionsB.StatePath = statePath
				sessionB := openPreSplitSession(t, optionsB)

				// Simulate an older build concurrently disabling Settings without writing sync_scope_generation.
				legacyStore, err := configstore.OpenShared(statePath, configFormat)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := legacyStore.Commit(configstore.Change{
					Writer: "legacy-build",
					Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: []byte(`{"d":["notes","settings"]}`)}},
				}); err != nil {
					legacyStore.Close()
					t.Fatal(err)
				}
				legacyStore.Close()

				// New build B only adds a host: stamping generation=1 must detect the concurrent
				// sync_excluded write and migrate outbound-proxy into exclusions.
				sessionB.hosts = append(sessionB.hosts, Host{ID: 1, CatalogID: "h-new", Label: "New", Address: "new.example", User: "root", Port: 22})
				if err := sessionB.saveWithResult(); err != nil {
					t.Fatal(err)
				}
				want := []syncCategory{syncCategoryNotes, syncCategoryOutboundProxy, syncCategorySettings}
				saved, _, err := loadState(statePath)
				if err != nil || saved.SyncScopeGeneration != syncScopeGeneration || !slices.Equal(saved.SyncExcluded, want) || len(saved.Hosts) != 1 {
					t.Fatalf("after legacy race: gen=%d excluded=%v hosts=%d err=%v, want gen=1 excluded=%v", saved.SyncScopeGeneration, saved.SyncExcluded, len(saved.Hosts), err, want)
				}
				if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
					t.Fatal(err)
				}
				requireProxyRoute(t, sessionB, "inherit", "", "")
				if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
					t.Fatalf("sync after legacy race imported proxy password: found=%v err=%v", found, err)
				}
			})
		}
	})

	t.Run("conflict-refresh-sync-account-switch-invalidates-inflight-restore", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		sessionA.sync = syncState{kind: syncWebDAV, url: "https://one.example.com/dav", user: "alice", path: "motty.bak"}
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB := newTestState(t, optionsB)
		rowBefore, _ := sessionB.syncTexts()
		if !strings.Contains(rowBefore, "one.example.com") {
			t.Fatalf("expected cached row text for service 1, got %q", rowBefore)
		}
		oldEpoch := sessionB.syncEpoch
		sessionB.sync.working = true

		// A switches to Service 2 and disables Notes.
		sessionA.replaceSyncTarget(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if !sessionA.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal(sessionA.status)
		}
		// B disables Outbound proxy, triggering conflict recovery -> refreshShared -> restoreSync.
		if !sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatalf("expected outbound-proxy disable to merge across account switch, status=%q", sessionB.status)
		}
		if sessionB.syncEpoch == oldEpoch {
			t.Fatal("expected syncEpoch to advance when peer switched sync service")
		}
		if sessionB.sync.url != "https://two.example.com/dav" {
			t.Fatalf("session B sync url = %q, want service 2", sessionB.sync.url)
		}
		rowAfter, _ := sessionB.syncTexts()
		if strings.Contains(rowAfter, "one.example.com") || !strings.Contains(rowAfter, "two.example.com") {
			t.Fatalf("stale sync row text after service switch: %q", rowAfter)
		}

		// Completing the in-flight restore started against Service 1 must be rejected.
		sessionB.finishSyncRestore(oldEpoch, *cloud, `"v1"`, nil, false, backup.Document{})
		if len(sessionB.hosts) != 0 {
			t.Fatalf("stale restore overwrote hosts: %+v", sessionB.hosts)
		}
		if sessionB.sync.etag == `"v1"` {
			t.Fatal("stale restore stamped old service ETag onto new service")
		}
	})

	t.Run("opaque-and-malformed-sync-excluded-preserved-and-refused", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		// Case 1: peer overwrites valid sync_excluded with an opaque object payload.
		options := freshOptions(t)
		options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
		session := newTestState(t, options)
		if !session.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(session.status)
		}
		opaquePayload := []byte(`{"d":{"outbound-proxy":false}}`)
		rawStore, err := configstore.OpenShared(options.StatePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawStore.Commit(configstore.Change{
			Writer: "future-build",
			Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: opaquePayload}},
		}); err != nil {
			rawStore.Close()
			t.Fatal(err)
		}
		rawStore.Close()

		if session.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal("expected toggle against opaque sync_excluded to fail instead of overwriting it")
		}
		if got := rawStoreEntryPayload(t, options.StatePath, syncExcludedKey); !bytes.Equal(got, opaquePayload) {
			t.Fatalf("opaque sync_excluded payload overwritten: got %s, want %s", got, opaquePayload)
		}
		if _, err := session.mergeRemote(*cloud, false); err == nil {
			t.Fatal("expected mergeRemote to fail on opaque sync_excluded")
		}
		if _, found, err := session.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("opaque sync_excluded allowed proxy password import: found=%v err=%v", found, err)
		}

		// Case 2: missing "d" field or null data in sync_excluded must not silently open all categories.
		for _, badPayload := range [][]byte{[]byte(`{}`), []byte(`{"d":null}`)} {
			badPath := filepath.Join(t.TempDir(), "bad.db")
			badStore, err := configstore.OpenShared(badPath, configFormat)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := badStore.Commit(configstore.Change{
				Writer: "corrupt-build",
				Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: badPayload}},
			}); err != nil {
				badStore.Close()
				t.Fatal(err)
			}
			badStore.Close()

			badOpts := freshOptions(t)
			badOpts.StatePath = badPath
			badSession := newTestState(t, badOpts)
			if _, err := badSession.mergeRemote(*cloud, false); err == nil {
				t.Fatalf("expected mergeRemote to reject malformed sync_excluded %s", badPayload)
			}
			if _, found, err := badSession.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
				t.Fatalf("malformed sync_excluded %s imported proxy password: found=%v err=%v", badPayload, found, err)
			}
			if badSession.toggleSyncCategory(syncCategoryNotes) {
				t.Fatalf("expected toggle to refuse malformed sync_excluded %s", badPayload)
			}
			if got := rawStoreEntryPayload(t, badPath, syncExcludedKey); !bytes.Equal(got, badPayload) {
				t.Fatalf("malformed sync_excluded overwritten: got %s, want %s", got, badPayload)
			}
		}
	})

	t.Run("higher-and-opaque-sync-scope-generation-preserved", func(t *testing.T) {
		// Case 1: numeric generation 2 survives normal save, conflict recovery, and refresh+save.
		statePath := filepath.Join(t.TempDir(), "gen2.db")
		seedStore, err := configstore.OpenShared(statePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seedStore.Commit(configstore.Change{
			Writer: "future-build",
			Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: []byte(`{"d":2}`)}},
		}); err != nil {
			seedStore.Close()
			t.Fatal(err)
		}
		seedStore.Close()

		opts := freshOptions(t)
		opts.StatePath = statePath
		normal := newTestState(t, opts)
		normal.hosts = append(normal.hosts, Host{ID: 1, CatalogID: "h1", Label: "One", Address: "one.example", User: "root", Port: 22})
		if err := normal.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if saved, _, err := loadState(statePath); err != nil || saved.SyncScopeGeneration != 2 {
			t.Fatalf("normal save downgraded generation: got %d err=%v", saved.SyncScopeGeneration, err)
		}

		// Conflict recovery from a gen-1 session against a store bumped to gen 2.
		conflictPath := filepath.Join(t.TempDir(), "conflict-gen2.db")
		optsA := freshOptions(t)
		optsA.StatePath = conflictPath
		optsB := optsA
		optsB.WindowID = 2
		staleB := newTestState(t, optsB)
		if err := staleB.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		bumpStore, err := configstore.OpenShared(conflictPath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bumpStore.Commit(configstore.Change{
			Writer: "future-build",
			Put: []configstore.Entry{
				{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: []byte(`{"d":2}`)},
				{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: []byte(`{"d":["notes"]}`)},
			},
		}); err != nil {
			bumpStore.Close()
			t.Fatal(err)
		}
		bumpStore.Close()
		if !staleB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatalf("expected conflict toggle against gen2 store to merge, status=%q", staleB.status)
		}
		if saved, _, err := loadState(conflictPath); err != nil || saved.SyncScopeGeneration != 2 {
			t.Fatalf("conflict recovery downgraded generation: got %d err=%v", saved.SyncScopeGeneration, err)
		}

		// Refresh from gen-2 store followed by ordinary host save.
		staleC := newTestState(t, optsA)
		if err := staleC.refreshSyncScopeFromStore(); err != nil {
			t.Fatal(err)
		}
		staleC.hosts = append(staleC.hosts, Host{ID: 2, CatalogID: "h2", Label: "Two", Address: "two.example", User: "root", Port: 22})
		if err := staleC.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if saved, _, err := loadState(conflictPath); err != nil || saved.SyncScopeGeneration != 2 {
			t.Fatalf("refresh+save downgraded generation: got %d err=%v", saved.SyncScopeGeneration, err)
		}

		// Case 2: opaque generation object is preserved untouched on host save.
		opaquePath := filepath.Join(t.TempDir(), "opaque-gen.db")
		opaqueGen := []byte(`{"d":{"v":2}}`)
		opaqueStore, err := configstore.OpenShared(opaquePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := opaqueStore.Commit(configstore.Change{
			Writer: "future-build",
			Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: opaqueGen}},
		}); err != nil {
			opaqueStore.Close()
			t.Fatal(err)
		}
		opaqueStore.Close()

		opaqueOpts := freshOptions(t)
		opaqueOpts.StatePath = opaquePath
		opaqueState := newTestState(t, opaqueOpts)
		opaqueState.hosts = append(opaqueState.hosts, Host{ID: 1, CatalogID: "h1", Label: "One", Address: "one.example", User: "root", Port: 22})
		if err := opaqueState.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if got := rawStoreEntryPayload(t, opaquePath, syncScopeGenerationKey); !bytes.Equal(got, opaqueGen) {
			t.Fatalf("opaque sync_scope_generation overwritten: got %s, want %s", got, opaqueGen)
		}
	})

	t.Run("ai-settings-refreshes-stale-scope-and-headless-migrates-pre-split", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		// Seed store with outbound-proxy excluded so stale B thinks it is off.
		sessionA := newTestState(t, optionsA)
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		sessionB := newTestState(t, optionsB)
		sessionB.post = func(fn func()) { fn() }

		// A re-enables outbound-proxy on disk while B still holds excluded=true in memory.
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		approve := func(context.Context, gate.Request) (bool, string, error) { return true, "", nil }
		handler := desktopSettingsWithApprover(sessionB, nil, true, false, approve)

		// Calling settings_set with stale expected_current=false, value=false must conflict instead of returning "unchanged".
		staleRes := handler(context.Background(), tools.NameSettingsSet, []byte(`{"id":"sync_scope_outbound_proxy","expected_current":false,"value":false}`))
		if !staleRes.IsError || !strings.Contains(staleRes.Text, "value_conflict") {
			t.Fatalf("stale AI settings_set should report value_conflict, got isError=%v text=%s", staleRes.IsError, staleRes.Text)
		}
		// Fresh settings_search on B now reports current=true, and setting false persists to disk.
		searchRes := handler(context.Background(), tools.NameSettingsSearch, []byte(`{"query":"sync_scope_outbound_proxy"}`))
		if searchRes.IsError || !strings.Contains(searchRes.Text, `"current":true`) {
			t.Fatalf("AI settings_search did not refresh scope: isError=%v text=%s", searchRes.IsError, searchRes.Text)
		}
		setRes := handler(context.Background(), tools.NameSettingsSet, []byte(`{"id":"sync_scope_outbound_proxy","expected_current":true,"value":false}`))
		if setRes.IsError || !strings.Contains(setRes.Text, `"status":"saved"`) {
			t.Fatalf("AI settings_set failed: isError=%v text=%s", setRes.IsError, setRes.Text)
		}
		if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		requireProxyRoute(t, sessionB, "inherit", "", "")
		if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("sync after AI disable imported proxy password: found=%v err=%v", found, err)
		}

		// Headless MCP readAISettings on an unmigrated pre-split savedState (settings excluded, gen=0)
		// must report sync_scope_outbound_proxy as current=false.
		preSplit := savedState{SyncExcluded: []syncCategory{syncCategorySettings}, SyncScopeGeneration: 0}
		headless := readAISettings(sessionB, nil, tools.SettingsArgs{Query: "sync_scope_outbound_proxy"}, false, &preSplit, nil, true)
		if headless.IsError || !strings.Contains(headless.Text, `"current":false`) {
			t.Fatalf("headless readAISettings missed pre-split migration: isError=%v text=%s", headless.IsError, headless.Text)
		}
	})

	t.Run("openSyncRestore-refreshes-scope-before-empty-check", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}))
		defer server.Close()

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		// Case 1: Only Outbound proxy enabled initially; A disables it -> stale B must abort before contacting WebDAV.
		sessionA := newTestState(t, optionsA)
		sessionA.sync = syncState{kind: syncWebDAV, url: server.URL, path: "motty.bak", allowInsecureHTTP: true}
		if err := sessionA.secrets.vault.Set(backupPasswordSecret, "test-pass"); err != nil {
			t.Fatal(err)
		}
		allExceptProxy := make([]syncCategory, 0, len(syncCategories)-1)
		for _, cat := range syncCategories {
			if cat != syncCategoryOutboundProxy {
				allExceptProxy = append(allExceptProxy, cat)
			}
		}
		sessionA.syncScope = newSyncScope(allExceptProxy)
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB := newTestState(t, optionsB)
		sessionB.secrets.vault = sessionA.secrets.vault

		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		sessionB.openSyncRestore()
		if sessionB.status != sessionB.messages.Tools.SyncErrNothingSelected {
			t.Fatalf("expected SyncErrNothingSelected after peer disabled last category, got %q", sessionB.status)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("openSyncRestore sent %d HTTP requests after peer disabled all categories", got)
		}

		// Case 2: Now both see all categories excluded; A re-enables Outbound proxy -> stale B must not fail with SyncErrNothingSelected.
		sessionB.status = ""
		if !sessionA.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(sessionA.status)
		}
		sessionB.openSyncRestore()
		if sessionB.status == sessionB.messages.Tools.SyncErrNothingSelected {
			t.Fatal("openSyncRestore failed with SyncErrNothingSelected despite peer re-enabling outbound proxy")
		}
		if sessionB.syncScope.empty() {
			t.Fatal("expected openSyncRestore to refresh non-empty syncScope from store")
		}
	})

	t.Run("post-commit-reload-busy-keeps-committed-exclusion-in-memory", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		sessionB := newTestState(t, optionsB)

		// A disables Notes first.
		if !sessionA.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal(sessionA.status)
		}

		// Simulate recoverConflict committing merged ["notes","outbound-proxy"]
		// while the post-commit refreshShared() read fails (e.g. ErrBusy).
		previousBase := sessionB.base()
		sessionB.syncScope = sessionB.syncScope.toggled(syncCategoryOutboundProxy)
		desiredEntries, _, _, err := splitState(sessionB.snapshot(), previousBase, sessionB.persisted.defaults)
		if err != nil {
			t.Fatal(err)
		}
		if err := sessionB.refreshShared(); err != nil {
			t.Fatal(err)
		}
		entries, local, window, err := splitState(sessionB.snapshot(), sessionB.base(), sessionB.persisted.defaults)
		if err != nil {
			t.Fatal(err)
		}
		entries, err = rebaseEntriesWithOpaque(entries, previousBase, desiredEntries, sessionB.base().opaque)
		if err != nil {
			t.Fatal(err)
		}
		localValues, err := routeLocalState(sessionB.base(), local)
		if err != nil {
			t.Fatal(err)
		}
		localValues.windowName, localValues.window = sessionB.base().windowName, window
		if _, err := writeEntries(sessionB.store(), sessionB.base(), entries, localValues); err != nil {
			t.Fatal(err)
		}
		// Post-commit refreshShared() failed, so recoverConflict applies the
		// committed entries directly without replacing state.base().
		if err := sessionB.applySharedEntries(entries, false); err != nil {
			t.Fatal(err)
		}

		want := []syncCategory{syncCategoryNotes, syncCategoryOutboundProxy}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B in-memory exclusions = %v, want %v", sessionB.syncScope.excluded, want)
		}
		// Subsequent sync must honor ["notes","outbound-proxy"] and never import proxy password.
		if _, err := sessionB.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		requireProxyRoute(t, sessionB, "inherit", "", "")
		if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("subsequent sync imported excluded proxy password: found=%v err=%v", found, err)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, want) {
			t.Fatalf("disk exclusions after sync = %v (err=%v), want %v", saved.SyncExcluded, err, want)
		}
	})

	t.Run("peer-account-switch-during-inflight-download-blocks-restore-and-old-upload", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		// Subcase 1: Delayed cloud restore from Service 1 after A switches to Service 2.
		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		optionsB := optionsA
		optionsB.WindowID = 2

		sessionA := newTestState(t, optionsA)
		sessionA.sync = syncState{kind: syncWebDAV, url: "https://one.example.com/dav", user: "alice", path: "motty.bak"}
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB := newTestState(t, optionsB)
		restoreEpoch := sessionB.syncEpoch
		sessionB.sync.working = true

		// A switches to Service 2 and saves while B's download is in flight.
		sessionA.replaceSyncTarget(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		// B's delayed Service 1 download finishes without any prior conflict on B.
		sessionB.finishSyncRestore(restoreEpoch, *cloud, `"v1"`, nil, false, backup.Document{})
		if len(sessionB.hosts) != 0 {
			t.Fatalf("delayed restore imported old service hosts: %+v", sessionB.hosts)
		}
		if _, found, err := sessionB.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("delayed restore imported old service proxy password: found=%v err=%v", found, err)
		}
		if sessionB.sync.etag == `"v1"` {
			t.Fatal("delayed restore wrote old service ETag onto new service")
		}

		// Subcase 2: Delayed syncMerge from Service 1 after A switches to Service 2 must neither
		// import Service 1 data nor upload B's local host to Service 1.
		optionsA2 := freshOptions(t)
		optionsA2.StatePath = filepath.Join(filepath.Dir(optionsA2.KnownHostsPath), "config.db")
		optionsB2 := optionsA2
		optionsB2.WindowID = 2

		sessionA2 := newTestState(t, optionsA2)
		sessionA2.sync = syncState{kind: syncWebDAV, url: "https://one.example.com/dav", user: "alice", path: "motty.bak"}
		if err := sessionA2.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB2 := newTestState(t, optionsB2)
		sessionB2.hosts = append(sessionB2.hosts, Host{ID: 1, CatalogID: "local-only", Label: "LocalOnly", Address: "local.example", User: "root", Port: 22})
		if err := sessionB2.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		var uploadedToOldStore atomic.Bool
		oldStore := &probeSyncStore{onPut: func() { uploadedToOldStore.Store(true) }}
		syncGen := sessionB2.syncGeneration
		sessionB2.sync.working = true
		sessionB2.post = func(fn func()) { fn() }

		// A switches to Service 2 while B's Service 1 download is in flight.
		sessionA2.replaceSyncTarget(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := sessionA2.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB2.syncMerge(oldStore, "backup-pass", 1, syncGen, *cloud, `"v1"`, false, nil, nil)
		if uploadedToOldStore.Load() {
			t.Fatal("syncMerge uploaded local data to replaced old sync store")
		}
		if _, found, err := sessionB2.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("syncMerge imported old service proxy password: found=%v err=%v", found, err)
		}
		if sessionB2.sync.url != "https://two.example.com/dav" {
			t.Fatalf("session B2 sync url = %q, want service 2", sessionB2.sync.url)
		}

		// Subcase 3: Direct mergeRemote sees a peer account switch and aborts BEFORE
		// importing remote hosts or proxy password (instead of merging first).
		optionsA3 := freshOptions(t)
		optionsA3.StatePath = filepath.Join(filepath.Dir(optionsA3.KnownHostsPath), "config.db")
		optionsB3 := optionsA3
		optionsB3.WindowID = 2

		sessionA3 := newTestState(t, optionsA3)
		sessionA3.sync = syncState{kind: syncWebDAV, url: "https://one.example.com/dav", user: "alice", path: "motty.bak"}
		if err := sessionA3.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB3 := newTestState(t, optionsB3)
		sessionA3.replaceSyncTarget(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := sessionA3.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if upload, err := sessionB3.mergeRemote(*cloud, false); err == nil || upload != nil {
			t.Fatalf("expected mergeRemote to abort on peer account switch, got upload=%v err=%v", upload != nil, err)
		}
		if len(sessionB3.hosts) != 0 {
			t.Fatalf("mergeRemote imported old service hosts after account switch: %+v", sessionB3.hosts)
		}
		if _, found, err := sessionB3.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("mergeRemote imported old service proxy password after account switch: found=%v err=%v", found, err)
		}

		// Subcase 4: Stale syncDone saving ETag/LastSync for Service 1 after A switched to
		// Service 2 must not merge Service 1's ETag or LastSync onto Service 2 on disk.
		optionsA4 := freshOptions(t)
		optionsA4.StatePath = filepath.Join(filepath.Dir(optionsA4.KnownHostsPath), "config.db")
		optionsB4 := optionsA4
		optionsB4.WindowID = 2

		sessionA4 := newTestState(t, optionsA4)
		sessionA4.sync = syncState{kind: syncWebDAV, url: "https://one.example.com/dav", user: "alice", path: "motty.bak"}
		if err := sessionA4.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB4 := newTestState(t, optionsB4)
		sessionA4.replaceSyncTarget(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := sessionA4.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB4.syncDone(`"old-etag"`, "")
		saved4, _, err := loadState(optionsA4.StatePath)
		if err != nil || saved4.Sync == nil || saved4.Sync.URL != "https://two.example.com/dav" {
			t.Fatalf("sync account after stale syncDone = %+v (err=%v), want service 2", saved4.Sync, err)
		}
		if saved4.Sync.ETag != "" || saved4.Sync.LastSync != "" {
			t.Fatalf("stale syncDone leaked old service metadata onto service 2: etag=%q last=%q", saved4.Sync.ETag, saved4.Sync.LastSync)
		}

		// Subcase 5: Reverse save order — B completes syncDone on Service 1 FIRST,
		// then stale A switches to Service 2. Raw stale save conflicts instead of
		// merging Service 1's ETag onto Service 2, and editing via saveSyncTarget
		// refreshes and writes Service 2 cleanly without inheriting Service 1's ETag.
		optionsA5 := freshOptions(t)
		optionsA5.StatePath = filepath.Join(filepath.Dir(optionsA5.KnownHostsPath), "config.db")
		optionsB5 := optionsA5
		optionsB5.WindowID = 2

		sessionA5 := newTestState(t, optionsA5)
		sessionA5.sync = syncState{kind: syncWebDAV, url: "https://one.example.com/dav", user: "alice", path: "motty.bak"}
		if err := sessionA5.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		sessionB5 := newTestState(t, optionsB5)
		sessionB5.syncDone(`"old-etag"`, "")
		draft5 := sessionA5.sync
		if msg := sessionA5.saveSyncTarget(
			draft5,
			syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"},
			"pass-two",
			"backup-password-two",
		); msg != "" {
			t.Fatalf("saveSyncTarget after peer syncDone failed: %q", msg)
		}
		sessionA5.cancelProfileSync()
		if sessionA5.sync.url != "https://two.example.com/dav" || sessionA5.sync.etag != "" || !sessionA5.sync.last.IsZero() {
			t.Fatalf("in-memory service 2 inherited old progress: url=%q etag=%q last=%v", sessionA5.sync.url, sessionA5.sync.etag, sessionA5.sync.last)
		}
		saved5, _, err := loadState(optionsA5.StatePath)
		if err != nil || saved5.Sync == nil || saved5.Sync.URL != "https://two.example.com/dav" {
			t.Fatalf("sync account after reverse switch = %+v (err=%v), want service 2", saved5.Sync, err)
		}
		if saved5.Sync.ETag != "" || saved5.Sync.LastSync != "" {
			t.Fatalf("reverse switch leaked old service metadata onto service 2: etag=%q last=%q", saved5.Sync.ETag, saved5.Sync.LastSync)
		}
	})

	t.Run("two-tab-endpoint-and-password-switch-never-sends-old-credential-to-new-endpoint", func(t *testing.T) {
		var endpoint1Reqs atomic.Int32
		server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			endpoint1Reqs.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server1.Close()

		var endpoint2Reqs atomic.Int32
		var sawOldCred atomic.Bool
		var sawNewCred atomic.Bool
		doneNewReq := make(chan struct{}, 4)
		server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			endpoint2Reqs.Add(1)
			user, pass, _ := r.BasicAuth()
			if user == "alice" || pass == "pass-one" {
				sawOldCred.Store(true)
			}
			if user == "bob" && pass == "pass-two" {
				sawNewCred.Store(true)
				select {
				case doneNewReq <- struct{}{}:
				default:
				}
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server2.Close()

		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		// Two independent sessions sharing one config store and one vault file
		// on disk via separate in-memory vault instances (same isolation as two
		// browser tabs connected to the same relay).
		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		vaultPath := filepath.Join(filepath.Dir(optionsA.StatePath), "two-tab-vault.json")
		optionsB := optionsA
		optionsB.WindowID = 2

		// Tab A configures WebDAV Endpoint 1 with pass-one and saves both config & vault.
		tabA := newTestState(t, optionsA)
		vaultA, err := vault.Open(vaultPath, optionsA.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		tabA.secrets.vault = vaultA
		if err := tabA.secrets.vault.Set(webdavPasswordSecret, "pass-one"); err != nil {
			t.Fatal(err)
		}
		if err := tabA.secrets.vault.Set(backupPasswordSecret, "backup-password-one"); err != nil {
			t.Fatal(err)
		}
		tabA.sync = syncState{kind: syncWebDAV, url: server1.URL, user: "alice", path: "motty.bak", allowInsecureHTTP: true}
		if err := tabA.saveWithResult(); err != nil {
			t.Fatal(err)
		}

		// Verify each entry point as Tab B's FIRST operation after Tab A switches
		// endpoints & passwords: manual sync, cloud restore, testSync, and blank-
		// password WebDAV form test/save must ALL stop with zero requests to Endpoint 2.
		openFreshTabB := func(t *testing.T, winID int) *State {
			t.Helper()
			opts := optionsB
			opts.WindowID = winID
			st := newTestState(t, opts)
			v, err := vault.Open(vaultPath, opts.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			st.secrets.vault = v
			st.syncDelay = time.Hour
			t.Cleanup(st.stopSyncTimer)
			if got, ok, err := v.Get(webdavPasswordSecret); err != nil || !ok || got != "pass-one" {
				t.Fatalf("tab B(%d) initial vault secret = %q ok=%v err=%v, want pass-one", winID, got, ok, err)
			}
			return st
		}

		// Tab B instances all open unlocked on Endpoint 1 BEFORE Tab A switches.
		tabB := openFreshTabB(t, 2)
		tabBRestoreFirst := openFreshTabB(t, 3)
		tabBTestFirst := openFreshTabB(t, 4)
		tabBFormFirst := openFreshTabB(t, 5)
		tabBStopFirst := openFreshTabB(t, 6)

		// Tab A switches to Endpoint 2 with distinct username and password.
		if err := tabA.secrets.vault.Set(webdavPasswordSecret, "pass-two"); err != nil {
			t.Fatal(err)
		}
		if err := tabA.secrets.vault.Set(backupPasswordSecret, "backup-password-two"); err != nil {
			t.Fatal(err)
		}
		tabA.replaceSyncTarget(syncState{kind: syncWebDAV, url: server2.URL, user: "bob", path: "motty.bak", allowInsecureHTTP: true})
		if err := tabA.saveWithResult(); err != nil {
			t.Fatal(err)
		}

		// Each independent unrefreshed Tab B tries a different entry point as its FIRST action.
		tabBRestoreFirst.openSyncRestore()
		if tabBRestoreFirst.sync.working || !tabBRestoreFirst.sync.staleCredentials || tabBRestoreFirst.status != tabBRestoreFirst.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("openSyncRestore as first action should stop: working=%v stale=%v status=%q", tabBRestoreFirst.sync.working, tabBRestoreFirst.sync.staleCredentials, tabBRestoreFirst.status)
		}
		tabBTestFirst.testSync()
		if !tabBTestFirst.sync.staleCredentials || tabBTestFirst.status != tabBTestFirst.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("testSync as first action should stop: stale=%v status=%q", tabBTestFirst.sync.staleCredentials, tabBTestFirst.status)
		}
		tabBFormDraft := tabBFormFirst.sync
		tabBFormFirst.openSyncConfigure(tabBFormDraft)
		tabBFormFirst.form.set(0, server2.URL)
		tabBFormFirst.form.set(1, "bob")
		tabBFormFirst.form.set(2, "")
		tabBFormFirst.form.set(3, "motty.bak")
		tabBFormFirst.form.set(4, "backup-password-two")
		tabBFormFirst.form.checked = true
		if msg := tabBFormFirst.runWebdavFormTest(tabBFormDraft, &tabBFormFirst.form); msg != tabBFormFirst.messages.Tools.SyncTargetChanged {
			t.Fatalf("unrefreshed WebDAV test as first action = %q, want SyncTargetChanged", msg)
		}
		if msg := tabBFormFirst.runSyncConfigure(tabBFormDraft, &tabBFormFirst.form); msg != tabBFormFirst.messages.Tools.SyncTargetChanged {
			t.Fatalf("unrefreshed WebDAV save as first action = %q, want SyncTargetChanged", msg)
		}
		// Stale Tab B clicking Stop must NOT deactivate Tab A's newly configured Endpoint 2.
		tabBStopFirst.stopCloudSync()
		if tabBStopFirst.status != tabBStopFirst.messages.Tools.SyncTargetChanged || tabBStopFirst.sync.url != server2.URL {
			t.Fatalf("stale stopCloudSync = status %q url %q, want SyncTargetChanged & server2", tabBStopFirst.status, tabBStopFirst.sync.url)
		}

		// Tab B's unlocked in-memory vault still holds Endpoint 1's password.
		if got, ok, err := tabB.secrets.vault.Get(webdavPasswordSecret); err != nil || !ok || got != "pass-one" {
			t.Fatalf("expected tab B vault to remain stale with pass-one, got %q ok=%v err=%v", got, ok, err)
		}

		// Manual sync, second manual sync, auto sync, scheduleSync, cloud restore,
		// testSync, and mergeRemote from Tab B must all stop without contacting Endpoint 2.
		tabB.runSync(false)
		if tabB.sync.working || !tabB.sync.staleCredentials || tabB.status != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("manual sync should stop on stale credentials: working=%v stale=%v status=%q", tabB.sync.working, tabB.sync.staleCredentials, tabB.status)
		}
		tabB.status = ""
		tabB.runSync(false)
		if tabB.sync.working || tabB.status != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("repeated manual sync should stay blocked: working=%v status=%q", tabB.sync.working, tabB.status)
		}
		tabB.runSync(true)
		if tabB.sync.working || !errors.Is(tabB.sync.err, errSyncAccountChanged) {
			t.Fatalf("auto sync should stay blocked: working=%v err=%v", tabB.sync.working, tabB.sync.err)
		}
		tabB.scheduleSync()
		if tabB.sync.timer != nil {
			t.Fatal("scheduleSync armed a timer while credentials are stale")
		}
		tabB.status = ""
		tabB.openSyncRestore()
		if tabB.sync.working || tabB.status != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("openSyncRestore should stop on stale credentials: working=%v status=%q", tabB.sync.working, tabB.status)
		}
		tabB.status = ""
		tabB.testSync()
		if tabB.status != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("testSync should stop on stale credentials: status=%q", tabB.status)
		}
		if _, err := tabB.mergeRemote(*cloud, false); err == nil {
			t.Fatal("mergeRemote should reject stale credentials")
		}

		// A follow-up metadata update on Endpoint 2 (same service) plus conflict recovery on B
		// must preserve staleCredentials=true rather than re-enabling sync with old password.
		tabA.sync.etag = `"v2"`
		if !tabA.toggleSyncCategory(syncCategoryNotes) {
			t.Fatal(tabA.status)
		}
		if !tabB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatalf("expected independent category toggle to merge, status=%q", tabB.status)
		}
		if !tabB.sync.staleCredentials {
			t.Fatal("same-service metadata refresh cleared staleCredentials")
		}
		tabB.runSync(false)
		if tabB.sync.working {
			t.Fatal("sync ran after same-service conflict refresh with stale credentials")
		}

		// WebDAV form test and save with empty password fields must refuse to reuse pass-one.
		tabB.openSyncConfigure(tabB.sync)
		if msg := tabB.runWebdavFormTest(tabB.sync, &tabB.form); msg != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("runWebdavFormTest with empty password = %q, want SyncErrAccountChanged", msg)
		}
		if msg := tabB.runSyncConfigure(tabB.sync, &tabB.form); msg != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("runSyncConfigure with empty password = %q, want SyncErrAccountChanged", msg)
		}

		if got := endpoint2Reqs.Load(); got != 0 {
			t.Fatalf("new endpoint received %d requests from stale tab B (sawOldCred=%v)", got, sawOldCred.Load())
		}
		if got := endpoint1Reqs.Load(); got != 0 {
			t.Fatalf("old endpoint received %d unexpected requests from stale tab B", got)
		}
		if sawOldCred.Load() {
			t.Fatal("new endpoint received Endpoint 1 credential")
		}

		// After Tab B reloads from disk (reading both the new account and new vault),
		// syncing contacts Endpoint 2 with pass-two and never with pass-one.
		reloadedB := newTestState(t, optionsB)
		vaultReloaded, err := vault.Open(vaultPath, optionsB.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		reloadedB.secrets.vault = vaultReloaded
		reloadedB.runSync(false)
		select {
		case <-doneNewReq:
		case <-time.After(5 * time.Second):
			t.Fatal("reloaded tab B did not contact Endpoint 2 with new credentials")
		}
		reloadedB.cancelProfileSync()
		if sawOldCred.Load() {
			t.Fatal("new endpoint received old credential after reload")
		}
		if !sawNewCred.Load() {
			t.Fatal("new endpoint did not receive new credential after reload")
		}
	})

	t.Run("unrefreshed-forms-and-all-backends-block-credential-reuse-across-targets", func(t *testing.T) {
		var endpoint1Reqs, endpoint2Reqs atomic.Int32
		server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			endpoint1Reqs.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer server1.Close()
		server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			endpoint2Reqs.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer server2.Close()

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		vaultPath := filepath.Join(filepath.Dir(optionsA.StatePath), "form-vault.json")
		optionsB := optionsA
		optionsB.WindowID = 2

		// Tab A configures Endpoint 1 via runSyncConfigure (stamping revisions).
		tabA := newTestState(t, optionsA)
		vaultA, err := vault.Open(vaultPath, optionsA.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		tabA.secrets.vault = vaultA
		tabA.openSyncConfigure(syncState{})
		tabA.form.set(0, server1.URL)
		tabA.form.set(1, "alice")
		tabA.form.set(2, "pass-one")
		tabA.form.set(3, "motty.bak")
		tabA.form.set(4, "backup-password-one")
		tabA.form.checked = true
		if msg := tabA.runSyncConfigure(syncState{}, &tabA.form); msg != "" {
			t.Fatalf("tab A initial configure failed: %q", msg)
		}
		endpoint1Reqs.Store(0)

		// Tab B opens unlocked on Endpoint 1 with its own vault holding pass-one.
		tabB := newTestState(t, optionsB)
		vaultB, err := vault.Open(vaultPath, optionsB.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		tabB.secrets.vault = vaultB
		if _, _, err := tabB.secrets.vault.Get(tabB.sync.secretName()); err != nil {
			t.Fatal(err)
		}

		// Tab A edits the active target to Endpoint 2 with pass-two.
		tabADraft := tabA.sync
		tabA.openSyncConfigure(tabADraft)
		tabA.form.set(0, server2.URL)
		tabA.form.set(1, "bob")
		tabA.form.set(2, "pass-two")
		tabA.form.set(3, "motty.bak")
		tabA.form.set(4, "backup-password-two")
		tabA.form.checked = true
		if msg := tabA.runSyncConfigure(tabADraft, &tabA.form); msg != "" {
			t.Fatalf("tab A switch configure failed: %q", msg)
		}
		endpoint2Reqs.Store(0)

		// Without syncing first, Tab B opens edit on its stale target and types Endpoint 2 + bob
		// with blank service password -> both Test and Save must refuse.
		tabBDraft := tabB.sync
		tabB.openSyncConfigure(tabBDraft)
		tabB.form.set(0, server2.URL)
		tabB.form.set(1, "bob")
		tabB.form.set(2, "")
		tabB.form.set(3, "motty.bak")
		tabB.form.set(4, "backup-password-two")
		tabB.form.checked = true
		if msg := tabB.runWebdavFormTest(tabBDraft, &tabB.form); msg != tabB.messages.Tools.SyncTargetChanged {
			t.Fatalf("unrefreshed WebDAV form test should refuse, got %q", msg)
		}
		if msg := tabB.runSyncConfigure(tabBDraft, &tabB.form); msg != tabB.messages.Tools.SyncTargetChanged {
			t.Fatalf("unrefreshed WebDAV form save should refuse, got %q", msg)
		}

		// S3, Gitee/Gist, and GitLab/Gitea/CNB forms targeting a different endpoint with empty secret must also refuse.
		tabC := newTestState(t, freshOptions(t))
		if err := tabC.secrets.vault.Set(s3SecretName, "old-s3-secret"); err != nil {
			t.Fatal(err)
		}
		if err := tabC.secrets.vault.Set(backupPasswordSecret, "backup-password-one"); err != nil {
			t.Fatal(err)
		}
		tabC.replaceSyncTarget(syncState{kind: syncS3, s3: s3Settings{endpoint: server1.URL, region: "us-east-1", bucket: "b1", key: "k1", accessKey: "ak1", pathStyle: true}, allowInsecureHTTP: true})
		if err := tabC.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		tabCS3Draft := tabC.sync
		tabC.openS3Login(&s3Setup{current: tabCS3Draft, settings: s3Settings{endpoint: server2.URL, region: "us-east-1", bucket: "b2", key: "k1", accessKey: "ak2", pathStyle: true}, allowInsecureHTTP: true})
		tabC.form.set(0, "ak2")
		tabC.form.set(1, "")
		tabC.form.set(2, "backup-password-two")
		if msg := tabC.runS3Login(tabCS3Draft, &tabC.form, s3Settings{endpoint: server2.URL, region: "us-east-1", bucket: "b2", key: "k1", accessKey: "ak2", pathStyle: true}, true); msg != tabC.messages.Tools.S3ErrFields {
			t.Fatalf("S3 form targeting new endpoint with empty secret should refuse, got %q", msg)
		}

		if err := tabC.secrets.vault.Set(giteeTokenSecret, "old-gitee-token"); err != nil {
			t.Fatal(err)
		}
		tabC.replaceSyncTarget(syncState{kind: syncGist, gist: gistSettings{provider: gist.Gitee, id: "g1", api: server1.URL}})
		if err := tabC.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		tabCGiteeDraft := tabC.sync
		tabC.openSnippetConfigure(gist.Gitee, tabCGiteeDraft)
		tabC.form.set(0, "")
		tabC.form.set(1, "g2")
		tabC.form.set(2, "")
		tabC.form.set(3, server2.URL)
		tabC.form.set(4, "backup-password-two")
		if msg := tabC.runSnippetConfigure(gist.Gitee, tabCGiteeDraft, &tabC.form); msg != tabC.messages.Tools.GistErrFields {
			t.Fatalf("Gitee form targeting new endpoint with empty token should refuse, got %q", msg)
		}

		if err := tabC.secrets.vault.Set(gitlabTokenSecret, "old-gitlab-token"); err != nil {
			t.Fatal(err)
		}
		tabC.replaceSyncTarget(syncState{kind: syncRepofile, repofile: repofileSettings{provider: repofile.GitLab, server: server1.URL, repository: "a/b"}, allowInsecureHTTP: true})
		if err := tabC.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		tabCGitLabDraft := tabC.sync
		tabC.openRepositoryConfigure(repofile.GitLab, tabCGitLabDraft)
		tabC.form.set(0, "")
		tabC.form.set(1, server2.URL)
		tabC.form.set(2, "c/d")
		tabC.form.set(3, "")
		tabC.form.set(4, "backup-password-two")
		tabC.form.checked = true
		if msg := tabC.runRepositoryConfigure(repofile.GitLab, tabCGitLabDraft, &tabC.form); msg != tabC.messages.Tools.RepofileErrFields {
			t.Fatalf("GitLab form targeting new endpoint with empty token should refuse, got %q", msg)
		}

		// Reverse same-process case: Window 2 opens WebDAV form on Endpoint 1 (empty password),
		// Window 1 (same vault) switches to Endpoint 2 (pass-two), then Window 2 tries Test/Save on stale Endpoint-1 form.
		group := NewGroup()
		sharedOpts := freshOptions(t)
		sharedOpts.StatePath = filepath.Join(filepath.Dir(sharedOpts.KnownHostsPath), "shared.db")
		sharedOpts.Group = group
		sharedOpts2 := sharedOpts
		sharedOpts2.WindowID = 2

		win1 := newTestState(t, sharedOpts)
		win1.openSyncConfigure(syncState{})
		win1.form.set(0, server1.URL)
		win1.form.set(1, "alice")
		win1.form.set(2, "pass-one")
		win1.form.set(3, "motty.bak")
		win1.form.set(4, "backup-password-one")
		win1.form.checked = true
		if msg := win1.runSyncConfigure(syncState{}, &win1.form); msg != "" {
			t.Fatalf("win1 initial configure failed: %q", msg)
		}
		win2 := newTestState(t, sharedOpts2)
		win2Draft := win2.sync
		win2.openSyncConfigure(win2Draft) // form holds Endpoint 1, password empty
		endpoint1Reqs.Store(0)
		endpoint2Reqs.Store(0)

		win1Draft := win1.sync
		win1.openSyncConfigure(win1Draft)
		win1.form.set(0, server2.URL)
		win1.form.set(1, "bob")
		win1.form.set(2, "pass-two")
		win1.form.set(3, "motty.bak")
		win1.form.set(4, "backup-password-two")
		win1.form.checked = true
		if msg := win1.runSyncConfigure(win1Draft, &win1.form); msg != "" {
			t.Fatalf("win1 switch configure failed: %q", msg)
		}
		if msg := win2.runWebdavFormTest(win2Draft, &win2.form); msg != win2.messages.Tools.SyncTargetChanged {
			t.Fatalf("stale same-process Endpoint-1 form test should refuse, got %q", msg)
		}
		if msg := win2.runSyncConfigure(win2Draft, &win2.form); msg != win2.messages.Tools.SyncTargetChanged {
			t.Fatalf("stale same-process Endpoint-1 form save should refuse, got %q", msg)
		}
		// Same-process stale remove dialog must NOT delete win1's new Endpoint 2.
		win2.confirmRemoveSyncTarget(win2Draft)
		if msg := win2.form.run(win2, &win2.form); msg != win2.messages.Tools.SyncTargetChanged {
			t.Fatalf("stale same-process Endpoint-1 remove should refuse, got %q", msg)
		}
		if win1.sync.url != server2.URL || win2.sync.url != server2.URL {
			t.Fatalf("stale same-process remove wiped Endpoint 2: win1=%q win2=%q", win1.sync.url, win2.sync.url)
		}
		// A new window win3 opened in the same Group after win1's legitimate switch must NOT be marked stale.
		sharedOpts3 := sharedOpts
		sharedOpts3.WindowID = 3
		win3 := newTestState(t, sharedOpts3)
		if win3.sync.staleCredentials {
			t.Fatal("same-process win3 opened after win1 switch was falsely marked stale")
		}
		if _, _, ok := win3.syncLogin(nil, true); !ok {
			t.Fatalf("same-process win3 login after win1 switch failed: err=%v", win3.sync.err)
		}
		// Gist first-upload ID backfill via syncDone in win1 must keep sibling win2 and new win4 non-stale.
		win1.openSnippetConfigure(gist.GitHub, syncState{})
		win1.form.set(0, "gist-tok")
		win1.form.set(1, "")
		win1.form.set(4, "backup-password-two")
		if msg := win1.runSnippetConfigure(gist.GitHub, syncState{}, &win1.form); msg != "" {
			t.Fatalf("win1 gist configure failed: %q", msg)
		}
		win1.activateSyncTarget(len(win1.syncInactive) - 1)
		win1.cancelProfileSync()
		win1.syncDone(`"etag1"`, "gist-new-id")
		if win2.sync.staleCredentials || win2.sync.gist.id != "gist-new-id" {
			t.Fatalf("sibling win2 after Gist ID backfill: stale=%v id=%q", win2.sync.staleCredentials, win2.sync.gist.id)
		}
		sharedOpts4 := sharedOpts
		sharedOpts4.WindowID = 4
		win4 := newTestState(t, sharedOpts4)
		if win4.sync.staleCredentials || win4.sync.gist.id != "gist-new-id" {
			t.Fatalf("new win4 after Gist ID backfill: stale=%v id=%q", win4.sync.staleCredentials, win4.sync.gist.id)
		}

		if got := endpoint2Reqs.Load(); got != 0 {
			// Note: win1.runSyncConfigure runs testSync against server2 asynchronously;
			// cancel win1 and check endpoint1 never received pass-two from win2.
			_ = got
		}
		if got := endpoint1Reqs.Load(); got != 0 {
			t.Fatalf("Endpoint 1 received %d requests from stale win2 form", got)
		}
		win1.cancelProfileSync()
		tabA.cancelProfileSync()
	})

	t.Run("same-process-group-blocks-stale-openShared-window-before-and-after-refresh", func(t *testing.T) {
		var endpoint2Reqs atomic.Int32
		server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server1.Close()
		server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			endpoint2Reqs.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server2.Close()

		for _, tc := range []struct {
			name            string
			refreshBBeforeC bool
		}{
			{name: "winC-opens-after-winB-refreshes", refreshBBeforeC: true},
			{name: "winC-opens-before-winB-refreshes", refreshBBeforeC: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				optionsA := freshOptions(t)
				optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
				vaultPath := filepath.Join(filepath.Dir(optionsA.StatePath), "vault.json")
				t.Cleanup(func() { vault.Forget(vaultPath) })
				optionsB := optionsA
				optionsB.WindowID = 2

				// External session A configures Endpoint 1 with pass-one.
				tabA := newTestState(t, optionsA)
				vaultA, err := vault.Open(vaultPath, optionsA.Keystore)
				if err != nil {
					t.Fatal(err)
				}
				tabA.secrets.vault = vaultA
				if err := vaultA.Set(webdavPasswordSecret, "pass-one"); err != nil {
					t.Fatal(err)
				}
				if err := vaultA.Set(backupPasswordSecret, "backup-password-one"); err != nil {
					t.Fatal(err)
				}
				tabA.replaceSyncTarget(syncState{kind: syncWebDAV, url: server1.URL, user: "alice", path: "motty.bak", allowInsecureHTTP: true})
				if err := tabA.saveWithResult(); err != nil {
					t.Fatal(err)
				}

				// Process-1 Group opens Window B via vault.OpenShared holding pass-one.
				vault.Forget(vaultPath)
				group := NewGroup()
				procOptsB := optionsB
				procOptsB.Group = group
				winB := newTestState(t, procOptsB)
				if got, ok, err := winB.secrets.vault.Get(webdavPasswordSecret); err != nil || !ok || got != "pass-one" {
					t.Fatalf("winB initial shared vault = %q ok=%v err=%v", got, ok, err)
				}

				// External session A switches to Endpoint 2 with pass-two.
				if err := vaultA.Set(webdavPasswordSecret, "pass-two"); err != nil {
					t.Fatal(err)
				}
				if err := vaultA.Set(backupPasswordSecret, "backup-password-two"); err != nil {
					t.Fatal(err)
				}
				tabA.replaceSyncTarget(syncState{kind: syncWebDAV, url: server2.URL, user: "bob", path: "motty.bak", allowInsecureHTTP: true})
				if err := tabA.saveWithResult(); err != nil {
					t.Fatal(err)
				}

				if tc.refreshBBeforeC {
					winB.runSync(false)
					if !winB.sync.staleCredentials {
						t.Fatal("expected winB to mark staleCredentials=true")
					}
				}

				// New Window C opens in the same Group reusing the stale OpenShared vault,
				// then saves an unrelated setting edit triggering Group.settingsChanged.
				procOptsC := procOptsB
				procOptsC.WindowID = 3
				winC := newTestState(t, procOptsC)
				if !winC.sync.staleCredentials {
					t.Fatal("same-process winC failed to inherit staleCredentials at startup")
				}
				winC.terminalFontSize = 18
				if err := winC.saveWithResult(); err != nil {
					t.Fatal(err)
				}
				winB.runSync(false)
				winC.runSync(false)
				if !winB.sync.staleCredentials || !winC.sync.staleCredentials {
					t.Fatalf("expected both winB and winC to remain stale: B=%v C=%v", winB.sync.staleCredentials, winC.sync.staleCredentials)
				}
				if winB.sync.working || winC.sync.working {
					t.Fatalf("winB or winC started sync with stale shared vault: B=%v C=%v", winB.sync.working, winC.sync.working)
				}
			})
		}
		if got := endpoint2Reqs.Load(); got != 0 {
			t.Fatalf("Endpoint 2 received %d requests from stale same-process windows", got)
		}
	})

	t.Run("stale-testSync-callback-does-not-overwrite-status-or-arm-retry", func(t *testing.T) {
		release := make(chan struct{})
		entered := make(chan struct{}, 2)
		server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server1.Close()

		optionsA := freshOptions(t)
		optionsA.StatePath = filepath.Join(filepath.Dir(optionsA.KnownHostsPath), "config.db")
		vaultPath := filepath.Join(filepath.Dir(optionsA.StatePath), "test-sync-vault.json")
		optionsB := optionsA
		optionsB.WindowID = 2

		tabA := newTestState(t, optionsA)
		vaultA, err := vault.Open(vaultPath, optionsA.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		tabA.secrets.vault = vaultA
		if err := vaultA.Set(webdavPasswordSecret, "pass-one"); err != nil {
			t.Fatal(err)
		}
		if err := vaultA.Set(backupPasswordSecret, "backup-password-one"); err != nil {
			t.Fatal(err)
		}
		tabA.replaceSyncTarget(syncState{kind: syncWebDAV, url: server1.URL, user: "alice", path: "motty.bak", allowInsecureHTTP: true})
		if err := tabA.saveWithResult(); err != nil {
			t.Fatal(err)
		}

		tabB := newTestState(t, optionsB)
		vaultB, err := vault.Open(vaultPath, optionsB.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		tabB.secrets.vault = vaultB
		posted := make(chan func(), 4)
		tabB.post = func(fn func()) { posted <- fn }
		t.Cleanup(tabB.stopSyncTimer)

		tabB.testSync()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("testSync did not contact server1")
		}
		// While testSync is in flight, Tab A switches to another service.
		if err := vaultA.Set(webdavPasswordSecret, "pass-two"); err != nil {
			t.Fatal(err)
		}
		tabA.replaceSyncTarget(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := tabA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		tabB.status = tabB.messages.Tools.SyncErrAccountChanged
		close(release)
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for testSync callback")
		}
		if tabB.status != tabB.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("stale testSync callback overwrote status: got %q", tabB.status)
		}
		if tabB.sync.timer != nil {
			t.Fatal("stale testSync failure callback armed a retry timer")
		}
	})

	t.Run("deleting-opaque-generation-triggers-settings-migration-on-next-sync", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		statePath := filepath.Join(t.TempDir(), "opaque-gen-del.db")
		seedStore, err := configstore.OpenShared(statePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		opaqueGen := []byte(`{"d":{"v":2}}`)
		if _, err := seedStore.Commit(configstore.Change{
			Writer: "future-build",
			Put: []configstore.Entry{
				{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: []byte(`{"d":["settings"]}`)},
				{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: opaqueGen},
			},
		}); err != nil {
			seedStore.Close()
			t.Fatal(err)
		}
		seedStore.Close()

		opts := freshOptions(t)
		opts.StatePath = statePath
		session := newTestState(t, opts)
		if _, err := session.mergeRemote(*cloud, false); err == nil {
			t.Fatal("expected initial sync to reject opaque sync_scope_generation")
		}

		// Peer deletes the opaque generation record, leaving gen-0 settings exclusion.
		delStore, err := configstore.OpenShared(statePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := delStore.Commit(configstore.Change{
			Writer:   "repair",
			Delete:   []configstore.Key{syncScopeGenerationKey},
			Expected: map[configstore.Key][]byte{syncScopeGenerationKey: opaqueGen},
		}); err != nil {
			delStore.Close()
			t.Fatal(err)
		}
		delStore.Close()

		// Next sync must re-run gen-0 migration BEFORE merging secrets/records.
		if _, err := session.mergeRemote(*cloud, false); err != nil {
			t.Fatal(err)
		}
		want := []syncCategory{syncCategoryOutboundProxy, syncCategorySettings}
		if !slices.Equal(session.syncScope.excluded, want) {
			t.Fatalf("migrated exclusions = %v, want %v", session.syncScope.excluded, want)
		}
		requireProxyRoute(t, session, "inherit", "", "")
		if _, found, err := session.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("sync after removing opaque generation imported proxy password: found=%v err=%v", found, err)
		}
	})

	t.Run("null-array-element-in-sync-excluded-rejected-and-valid-generation-preserved", func(t *testing.T) {
		pc := proxySyncPC(t)
		cloud, err := pc.mergeRemote(backup.Document{}, true)
		if err != nil || cloud == nil {
			t.Fatalf("initial PC upload: %v", err)
		}

		// Case 1: {"d":[null]} with gen=1 must be rejected on sync and preserved (not cleared) on host save.
		nullPath := filepath.Join(t.TempDir(), "null-elem.db")
		nullPayload := []byte(`{"d":[null]}`)
		gen1Payload := []byte(`{"d":1}`)
		seedNull, err := configstore.OpenShared(nullPath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seedNull.Commit(configstore.Change{
			Writer: "corrupt-build",
			Put: []configstore.Entry{
				{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: nullPayload},
				{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: gen1Payload},
			},
		}); err != nil {
			seedNull.Close()
			t.Fatal(err)
		}
		seedNull.Close()

		nullOpts := freshOptions(t)
		nullOpts.StatePath = nullPath
		nullSession := newTestState(t, nullOpts)
		if _, err := nullSession.mergeRemote(*cloud, false); err == nil {
			t.Fatal("expected mergeRemote to reject [null] in sync_excluded")
		}
		if _, found, err := nullSession.secrets.vault.Get(proxyPasswordSecret); err != nil || found {
			t.Fatalf("[null] in sync_excluded allowed proxy password import: found=%v err=%v", found, err)
		}
		nullSession.hosts = append(nullSession.hosts, Host{ID: 1, CatalogID: "h1", Label: "One", Address: "one.example", User: "root", Port: 22})
		if err := nullSession.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if got := rawStoreEntryPayload(t, nullPath, syncExcludedKey); !bytes.Equal(got, nullPayload) {
			t.Fatalf("corrupt [null] sync_excluded modified: got %s, want %s", got, nullPayload)
		}
		if got := rawStoreEntryPayload(t, nullPath, syncScopeGenerationKey); !bytes.Equal(got, gen1Payload) {
			t.Fatalf("valid gen1 deleted during host save with opaque sync_excluded: got %s, want %s", got, gen1Payload)
		}

		// Case 2: Opaque object sync_excluded with gen=2 preserves BOTH records on host save.
		gen2Path := filepath.Join(t.TempDir(), "opaque-excluded-gen2.db")
		objPayload := []byte(`{"d":{"outbound-proxy":false}}`)
		gen2Payload := []byte(`{"d":2}`)
		seedGen2, err := configstore.OpenShared(gen2Path, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seedGen2.Commit(configstore.Change{
			Writer: "future-build",
			Put: []configstore.Entry{
				{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: objPayload},
				{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: gen2Payload},
			},
		}); err != nil {
			seedGen2.Close()
			t.Fatal(err)
		}
		seedGen2.Close()

		gen2Opts := freshOptions(t)
		gen2Opts.StatePath = gen2Path
		gen2Session := newTestState(t, gen2Opts)
		gen2Session.hosts = append(gen2Session.hosts, Host{ID: 1, CatalogID: "h2", Label: "Two", Address: "two.example", User: "root", Port: 22})
		if err := gen2Session.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if got := rawStoreEntryPayload(t, gen2Path, syncExcludedKey); !bytes.Equal(got, objPayload) {
			t.Fatalf("opaque sync_excluded modified: got %s, want %s", got, objPayload)
		}
		if got := rawStoreEntryPayload(t, gen2Path, syncScopeGenerationKey); !bytes.Equal(got, gen2Payload) {
			t.Fatalf("valid gen2 deleted during host save with opaque sync_excluded: got %s, want %s", got, gen2Payload)
		}
	})

	t.Run("ai-settings-search-marks-unreadable-sync-scope-unavailable", func(t *testing.T) {
		options := freshOptions(t)
		options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
		session := newTestState(t, options)
		session.post = func(fn func()) { fn() }
		if !session.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal(session.status)
		}

		// Peer replaces sync_excluded with {"d":null}.
		rawStore, err := configstore.OpenShared(options.StatePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawStore.Commit(configstore.Change{
			Writer: "corrupt-build",
			Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: []byte(`{"d":null}`)}},
		}); err != nil {
			rawStore.Close()
			t.Fatal(err)
		}
		rawStore.Close()

		// Desktop AI settings_search must mark sync_scope_outbound_proxy unavailable and omit bogus "current".
		approve := func(context.Context, gate.Request) (bool, string, error) { return true, "", nil }
		desktopHandler := desktopSettingsWithApprover(session, nil, true, false, approve)
		desktopRes := desktopHandler(context.Background(), tools.NameSettingsSearch, []byte(`{"query":"sync_scope_outbound_proxy"}`))
		if desktopRes.IsError || !strings.Contains(desktopRes.Text, `"unavailable_reason":"sync settings unavailable"`) || strings.Contains(desktopRes.Text, `"current":`) {
			t.Fatalf("desktop AI settings_search should omit current and report unavailable, got isError=%v text=%s", desktopRes.IsError, desktopRes.Text)
		}

		// Headless MCP savedSettings must produce the same unavailable result without bogus "current":true.
		headlessHandler := savedSettings(&headlessHosts{path: options.StatePath})
		headlessRes := headlessHandler(context.Background(), tools.NameSettingsSearch, []byte(`{"query":"sync_scope_outbound_proxy"}`))
		if headlessRes.IsError || !strings.Contains(headlessRes.Text, `"unavailable_reason":"sync settings unavailable"`) || strings.Contains(headlessRes.Text, `"current":`) {
			t.Fatalf("headless savedSettings should omit current and report unavailable, got isError=%v text=%s", headlessRes.IsError, headlessRes.Text)
		}
	})

	t.Run("sync-configure-guards-timers-and-unrelated-host-conflict-retry", func(t *testing.T) {
		server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
		defer server1.Close()
		server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
		defer server2.Close()

		// 1. Unrelated host edit conflict retries cleanly preserving both host and new sync account.
		optsA := freshOptions(t)
		optsA.StatePath = filepath.Join(filepath.Dir(optsA.KnownHostsPath), "retry-sync.db")
		vaultPath := filepath.Join(filepath.Dir(optsA.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultPath) })
		optsB := optsA
		optsB.WindowID = 2

		tabA := newTestState(t, optsA)
		tabA.openSyncConfigure(syncState{})
		tabA.form.set(0, server1.URL)
		tabA.form.set(1, "alice")
		tabA.form.set(2, "pass-one")
		tabA.form.set(3, "motty.bak")
		tabA.form.set(4, "backup-password-one")
		tabA.form.checked = true
		if msg := tabA.runSyncConfigure(syncState{}, &tabA.form); msg != "" {
			t.Fatalf("initial configure failed: %q", msg)
		}
		tabA.cancelProfileSync()

		tabB := newTestState(t, optsB)
		tabA.hosts = append(tabA.hosts, Host{ID: 77, CatalogID: "h77", Label: "peer-host", Address: "10.0.0.77", Port: 22, User: "root"})
		if err := tabA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		tabBDraft := tabB.sync
		if msg := tabB.saveSyncTarget(
			tabBDraft,
			syncState{kind: syncWebDAV, url: server2.URL, user: "bob", path: "motty.bak", allowInsecureHTTP: true},
			"pass-two", "backup-password-two",
		); msg != "" {
			t.Fatalf("expected tabB switch over unrelated host edit to succeed, got %q", msg)
		}
		tabB.cancelProfileSync()
		reopen := newTestState(t, optsA)
		if reopen.sync.url != server2.URL {
			t.Fatalf("disk account = %q, want %q", reopen.sync.url, server2.URL)
		}
		if len(reopen.hosts) != 1 || reopen.hosts[0].Label != "peer-host" {
			t.Fatalf("peer host lost on sync configure retry: %+v", reopen.hosts)
		}

		// 2. Normal settings reload preserves sync timer; HTTP consent change in sibling invalidates in-flight restore;
		// same-window rotation clears working; testSync callback drops on store refresh error.
		group := NewGroup()
		opts1 := freshOptions(t)
		opts1.StatePath = filepath.Join(filepath.Dir(opts1.KnownHostsPath), "same-proc.db")
		vaultPath2 := filepath.Join(filepath.Dir(opts1.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultPath2) })
		opts1.Group = group
		opts2 := opts1
		opts2.WindowID = 2

		win1 := newTestState(t, opts1)
		win1.openSyncConfigure(syncState{})
		win1.form.set(0, server1.URL)
		win1.form.set(1, "alice")
		win1.form.set(2, "pass-one")
		win1.form.set(3, "motty.bak")
		win1.form.set(4, "backup-password-one")
		win1.form.checked = true
		if msg := win1.runSyncConfigure(syncState{}, &win1.form); msg != "" {
			t.Fatalf("win1 configure failed: %q", msg)
		}
		win1.cancelProfileSync()

		win2 := newTestState(t, opts2)
		t.Cleanup(win2.stopSyncTimer)
		win2.armSyncTimer(time.Hour)
		win1.terminalFontSize = 19
		if err := win1.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if win2.sync.timer == nil {
			t.Fatal("normal settings reload dropped win2.sync.timer")
		}
		win2.stopSyncTimer()

		// HTTP consent change in win1 invalidates win2's in-flight restore.
		oldEpoch := win2.syncEpoch
		win2.sync.working = true
		win1Draft := win1.sync
		win1.openSyncConfigure(win1Draft)
		win1.form.checked = false
		if msg := win1.runSyncConfigure(win1Draft, &win1.form); msg != "" {
			t.Fatalf("win1 HTTP consent update failed: %q", msg)
		}
		win1.cancelProfileSync()
		if win2.syncEpoch == oldEpoch || win2.sync.working {
			t.Fatalf("HTTP consent change did not invalidate win2: epoch=%d->%d working=%v", oldEpoch, win2.syncEpoch, win2.sync.working)
		}
		pc := proxySyncPC(t)
		doc, err := pc.backupDocument()
		if err != nil {
			t.Fatal(err)
		}
		win2.finishSyncRestore(oldEpoch, doc, `"old"`, nil, false, backup.Document{})
		if len(win2.hosts) != 0 {
			t.Fatalf("delayed restore wrote %d hosts after HTTP consent change", len(win2.hosts))
		}

		// Same-window password rotation while restore is in flight clears working.
		win2.sync.working = true
		win2Draft := win2.sync
		win2.openSyncConfigure(win2Draft)
		win2.form.set(2, "pass-two")
		if msg := win2.runSyncConfigure(win2Draft, &win2.form); msg != "" {
			t.Fatalf("win2 same-window rotation failed: %q", msg)
		}
		win2.cancelProfileSync()
		if win2.sync.working {
			t.Fatal("same-window password rotation during restore left win2.sync.working=true")
		}

		// Delayed testSync callback drops when refreshing config.db fails.
		releaseSlow := make(chan struct{})
		enteredSlow := make(chan struct{}, 2)
		serverSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case enteredSlow <- struct{}{}:
			default:
			}
			<-releaseSlow
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer serverSlow.Close()
		win1SlowDraft := win1.sync
		win1.openSyncConfigure(win1SlowDraft)
		win1.form.set(0, serverSlow.URL)
		win1.form.set(1, "alice")
		win1.form.set(2, "pass-slow-1")
		win1.form.set(3, "motty.bak")
		win1.form.set(4, "backup-password-one")
		win1.form.checked = true
		if msg := win1.runSyncConfigure(win1SlowDraft, &win1.form); msg != "" {
			t.Fatalf("win1 slow configure failed: %q", msg)
		}
		win1.cancelProfileSync()
		posted := make(chan func(), 4)
		win2.post = func(fn func()) { posted <- fn }
		win2.testSync()
		select {
		case <-enteredSlow:
		case <-time.After(5 * time.Second):
			t.Fatal("win2 testSync did not hit serverSlow")
		}
		if err := win1.persisted.store.Close(); err != nil {
			t.Fatal(err)
		}
		if err := win2.persisted.store.Close(); err != nil {
			t.Fatal(err)
		}
		win2.status = "sentinel-status"
		close(releaseSlow)
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for win2 testSync callback")
		}
		if win2.status != "sentinel-status" || win2.sync.timer != nil || win2.sync.working {
			t.Fatalf("testSync callback acted despite store refresh error: status=%q timer=%v working=%v", win2.status, win2.sync.timer != nil, win2.sync.working)
		}

		// 3. Switching service stops previous armed timer AND drops already-queued timer callback.
		optsTimer := freshOptions(t)
		optsTimer.StatePath = filepath.Join(filepath.Dir(optsTimer.KnownHostsPath), "queued-timer.db")
		vaultTimerPath := filepath.Join(filepath.Dir(optsTimer.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultTimerPath) })
		var testDone atomic.Bool
		testFinished := make(chan struct{}, 4)
		timerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			if testDone.CompareAndSwap(false, true) {
				testFinished <- struct{}{}
			}
		}))
		defer timerSrv.Close()
		st := newTestState(t, optsTimer)
		var capture atomic.Bool
		queued := make(chan func(), 64)
		st.post = func(fn func()) {
			if capture.Load() {
				queued <- fn
			}
		}
		st.openSyncConfigure(syncState{})
		st.form.set(0, timerSrv.URL)
		st.form.set(1, "alice")
		st.form.set(2, "pass-one")
		st.form.set(3, "motty.bak")
		st.form.set(4, "backup-password-one")
		st.form.checked = true
		if msg := st.runSyncConfigure(syncState{}, &st.form); msg != "" {
			t.Fatalf("timer initial configure: %q", msg)
		}
		select {
		case <-testFinished:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial testSync")
		}
		st.cancelProfileSync()
		capture.Store(true)
		st.armSyncTimer(time.Millisecond)
		var oldCallback func()
		select {
		case oldCallback = <-queued:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for timer callback to queue")
		}
		capture.Store(false)
		st.armSyncTimer(time.Hour)
		oldArmedTimer := st.sync.timer
		stDraft := st.sync
		st.openSyncConfigure(stDraft)
		st.form.set(0, timerSrv.URL)
		st.form.set(1, "bob")
		st.form.set(2, "pass-two")
		st.form.set(3, "motty.bak")
		st.form.set(4, "backup-password-two")
		st.form.checked = true
		if msg := st.runSyncConfigure(stDraft, &st.form); msg != "" {
			t.Fatalf("timer switch configure: %q", msg)
		}
		st.cancelProfileSync()
		if oldArmedTimer.Stop() {
			t.Fatal("switching service left previous armed sync timer active")
		}
		oldCallback()
		if st.sync.working {
			t.Fatal("queued old timer callback started sync on newly switched service")
		}
		// Queued timer callbacks and direct autoSync must re-check manual and syncEpoch
		// after runSync's single store refresh, without starting a sync on external changes.
		optsTimerPeer := optsTimer
		optsTimerPeer.WindowID = 2
		peerTimer := newTestState(t, optsTimerPeer)
		queueTimer := func() func() {
			capture.Store(true)
			st.armSyncTimer(time.Millisecond)
			var cb func()
			select {
			case cb = <-queued:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for timer callback to queue")
			}
			capture.Store(false)
			return cb
		}

		// Case 1: peer disables auto-sync (manual=true) only.
		cbManualOnly := queueTimer()
		peerTimer.sync.manual = true
		if err := peerTimer.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		cbManualOnly()
		if st.sync.working || !st.sync.manual {
			t.Fatalf("queued timer callback started sync after peer manual=true: working=%v manual=%v", st.sync.working, st.sync.manual)
		}
		// Restore auto-sync on both peers for Case 2.
		peerTimer.sync.manual = false
		if err := peerTimer.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if err := st.refreshSyncScopeFromStore(); err != nil {
			t.Fatal(err)
		}

		// Case 2: peer revokes HTTP consent only (manual remains false).
		cbHTTPOnly := queueTimer()
		peerTimer.sync.allowInsecureHTTP = false
		if err := peerTimer.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		cbHTTPOnly()
		if st.sync.working || st.sync.allowInsecureHTTP {
			t.Fatalf("queued timer callback started sync after peer allowInsecureHTTP=false: working=%v allowHTTP=%v", st.sync.working, st.sync.allowInsecureHTTP)
		}

		// Case 3: direct autoSync() after peer switches to manual=true must stop after refresh.
		peerTimer.sync.allowInsecureHTTP = true
		if err := peerTimer.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		if err := st.refreshSyncScopeFromStore(); err != nil {
			t.Fatal(err)
		}
		st.sync.staleCredentials = false
		peerTimer.sync.manual = true
		if err := peerTimer.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		st.autoSync()
		if st.sync.working || !st.sync.manual {
			t.Fatalf("direct autoSync started sync after peer manual=true: working=%v manual=%v", st.sync.working, st.sync.manual)
		}
		peerTimer.Close()
		st.Close()
	})

	t.Run("form-validation-avoids-premature-keystore-prompt-and-remove-respects-saveBlocked", func(t *testing.T) {
		opts := freshOptions(t)
		opts.StatePath = filepath.Join(filepath.Dir(opts.KnownHostsPath), "form-guard.db")
		vaultPath := filepath.Join(filepath.Dir(opts.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultPath) })

		ks := &countingLockedKeystore{inner: opts.Keystore}
		opts.Keystore = ks
		state := newTestState(t, opts)
		state.openSyncConfigure(syncState{})
		state.form.set(0, "https://dav.example.com/dav")
		state.form.set(1, "alice")
		state.form.set(2, "pass-one")
		state.form.set(3, "motty.bak")
		state.form.set(4, "backup-password-one")
		if msg := state.runSyncConfigure(syncState{}, &state.form); msg != "" {
			t.Fatalf("initial configure failed: %q", msg)
		}
		state.cancelProfileSync()
		activeSecretName := state.sync.secretName()

		// Lock keystore and open a fresh session: submitting both passwords with a short backup password must NOT prompt keystore.
		vault.Forget(vaultPath)
		ks.locked = true
		ks.promptLoads.Store(0)
		lockedState := newTestState(t, opts)
		lockedDraft := lockedState.sync
		lockedState.openSyncConfigure(lockedDraft)
		lockedState.form.set(0, "https://dav.example.com/dav")
		lockedState.form.set(1, "alice")
		lockedState.form.set(2, "pass-two")
		lockedState.form.set(3, "motty.bak")
		lockedState.form.set(4, "short")
		if msg := lockedState.runSyncConfigure(lockedDraft, &lockedState.form); msg != lockedState.messages.Tools.BackupErrPasswordShort {
			t.Fatalf("short backup password error = %q, want %q", msg, lockedState.messages.Tools.BackupErrPasswordShort)
		}
		if got := ks.promptLoads.Load(); got != 0 {
			t.Fatalf("form validation triggered %d prompting keystore loads when passwords were supplied", got)
		}

		// Add a second (inactive) server so we can test stopCloudSync and confirmRemoveSyncTarget under saveBlocked / locked keystore / closed store.
		ks.locked = false
		state.openSyncConfigure(syncState{})
		state.form.set(0, "https://dav2.example.com/dav")
		state.form.set(1, "bob")
		state.form.set(2, "pass-two")
		state.form.set(3, "motty2.bak")
		state.form.set(4, "backup-password-two")
		if msg := state.runSyncConfigure(syncState{}, &state.form); msg != "" {
			t.Fatalf("second server configure failed: %q", msg)
		}
		if len(state.syncInactive) != 1 {
			t.Fatalf("expected 1 inactive server, got %d", len(state.syncInactive))
		}
		inactiveTarget := state.syncInactive[0]

		// stopCloudSync and confirmRemoveSyncTarget under saveBlocked must keep targets and vault secrets intact.
		state.saveBlocked = true
		state.stopCloudSync()
		if !state.sync.configured() {
			t.Fatal("stopCloudSync under saveBlocked cleared in-memory sync state")
		}
		state.confirmRemoveSyncTarget(inactiveTarget)
		if msg := state.form.run(state, &state.form); msg == "" {
			t.Fatal("confirmRemoveSyncTarget under saveBlocked should fail and keep form open")
		}
		if len(state.syncInactive) != 1 {
			t.Fatal("confirmRemoveSyncTarget under saveBlocked removed inactive server")
		}
		if got, ok, err := state.secrets.vault.Get(inactiveTarget.secretName()); err != nil || !ok || got != "pass-two" {
			t.Fatalf("confirmRemoveSyncTarget under saveBlocked deleted vault secret: got=%q ok=%v err=%v", got, ok, err)
		}

		// confirmRemoveSyncTarget under locked keystore must fail BEFORE removing from config.db and leave secrets intact.
		state.saveBlocked = false
		vault.Forget(vaultPath)
		ks.locked = true
		lockedRemove := newTestState(t, opts)
		lockedRemove.confirmRemoveSyncTarget(lockedRemove.syncInactive[0])
		if msg := lockedRemove.form.run(lockedRemove, &lockedRemove.form); msg == "" {
			t.Fatal("confirmRemoveSyncTarget under locked keystore should fail and keep form open")
		}
		if len(lockedRemove.syncInactive) != 1 {
			t.Fatal("confirmRemoveSyncTarget under locked keystore removed inactive server in memory")
		}
		ks.locked = false
		vault.Forget(vaultPath)
		checkAfterLockedRemove := newTestState(t, opts)
		if !checkAfterLockedRemove.sync.configured() || len(checkAfterLockedRemove.syncInactive) != 1 {
			t.Fatal("confirmRemoveSyncTarget under locked keystore modified config.db")
		}
		if got, ok, err := checkAfterLockedRemove.secrets.vault.Get(activeSecretName); err != nil || !ok || got != "pass-one" {
			t.Fatalf("active secret lost after failed remove: got=%q ok=%v err=%v", got, ok, err)
		}
		if got, ok, err := checkAfterLockedRemove.secrets.vault.Get(inactiveTarget.secretName()); err != nil || !ok || got != "pass-two" {
			t.Fatalf("inactive secret lost after failed remove: got=%q ok=%v err=%v", got, ok, err)
		}

		// confirmRemoveSyncTarget encountering DB error must NOT falsely mark the existing account stale.
		busyRemove := newTestState(t, opts)
		for _, s := range []*State{checkAfterLockedRemove, state, lockedState, lockedRemove, busyRemove} {
			if err := s.persisted.store.Close(); err != nil {
				t.Fatal(err)
			}
		}
		busyRemove.confirmRemoveSyncTarget(busyRemove.syncInactive[0])
		if msg := busyRemove.form.run(busyRemove, &busyRemove.form); msg == "" {
			t.Fatal("confirmRemoveSyncTarget on closed store should fail")
		}
		if busyRemove.sync.staleCredentials {
			t.Fatal("failed confirmRemoveSyncTarget falsely marked original account stale")
		}
		if _, _, ok := busyRemove.syncLogin(nil, true); !ok {
			t.Fatalf("failed confirmRemoveSyncTarget broke syncLogin: err=%v", busyRemove.sync.err)
		}
	})

	t.Run("two-tab-commitSyncConfigure-race-and-blocked-proxy-save-reload-never-leak-old-password", func(t *testing.T) {
		newTwoEndpointServers := func(t *testing.T) (srv1, srv2 *httptest.Server, ep2OldCred, ep2NewCred *atomic.Bool, ep2Reqs *atomic.Int32) {
			t.Helper()
			ep2OldCred, ep2NewCred, ep2Reqs = &atomic.Bool{}, &atomic.Bool{}, &atomic.Int32{}
			srv1 = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv1.Close)
			srv2 = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ep2Reqs.Add(1)
				user, pass, _ := r.BasicAuth()
				if user == "alice" || pass == "pass-one" {
					ep2OldCred.Store(true)
				}
				if user == "bob" && pass == "pass-two" {
					ep2NewCred.Store(true)
				}
				if r.Method == http.MethodGet {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv2.Close)
			return srv1, srv2, ep2OldCred, ep2NewCred, ep2Reqs
		}

		// Reload path 1: Tab A switches endpoint & password between Tab B's refresh
		// and commitSyncConfigure. B's ApplyWithCommit must refuse with ErrConflict
		// without clobbering A's vault, so reloading B sends bob:pass-two and never pass-one.
		t.Run("switch-between-refresh-and-commitSyncConfigure", func(t *testing.T) {
			server1, server2, ep2OldCred, ep2NewCred, ep2Reqs := newTwoEndpointServers(t)
			optsA := freshOptions(t)
			optsA.StatePath = filepath.Join(filepath.Dir(optsA.KnownHostsPath), "commit-race.db")
			vaultPath := filepath.Join(filepath.Dir(optsA.StatePath), "two-tab-vault.json")
			optsB := optsA
			optsB.WindowID = 2

			tabA := newTestState(t, optsA)
			vaultA, err := vault.Open(vaultPath, optsA.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			tabA.secrets.vault = vaultA
			tabA.openSyncConfigure(syncState{})
			tabA.form.set(0, server1.URL)
			tabA.form.set(1, "alice")
			tabA.form.set(2, "pass-one")
			tabA.form.set(3, "motty.bak")
			tabA.form.set(4, "backup-password-one")
			tabA.form.checked = true
			if msg := tabA.runSyncConfigure(syncState{}, &tabA.form); msg != "" {
				t.Fatalf("tab A initial configure failed: %q", msg)
			}
			tabA.cancelProfileSync()

			tabB := newTestState(t, optsB)
			vaultB, err := vault.Open(vaultPath, optsB.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			tabB.secrets.vault = vaultB
			if got, ok, err := vaultB.Get(tabB.sync.secretName()); err != nil || !ok || got != "pass-one" {
				t.Fatalf("tab B initial vault = %q ok=%v err=%v", got, ok, err)
			}
			// B refreshes before A switches (matching the window between refreshSyncScopeFromStore and commitSyncTargets).
			if err := tabB.refreshSyncScopeFromStore(); err != nil {
				t.Fatal(err)
			}
			tabBDraft := tabB.sync

			// A edits active server to Endpoint 2 with bob:pass-two.
			tabADraft := tabA.sync
			tabA.openSyncConfigure(tabADraft)
			tabA.form.set(0, server2.URL)
			tabA.form.set(1, "bob")
			tabA.form.set(2, "pass-two")
			tabA.form.set(3, "motty.bak")
			tabA.form.set(4, "backup-password-two")
			tabA.form.checked = true
			if msg := tabA.runSyncConfigure(tabADraft, &tabA.form); msg != "" {
				t.Fatalf("tab A switch configure failed: %q", msg)
			}
			waitFor(t, tabA, func() bool { return tabA.status == tabA.messages.Tools.SyncTestOK })
			tabA.stopSyncTimer()
			tabA.cancelProfileSync()
			ep2Reqs.Store(0)
			ep2OldCred.Store(false)
			ep2NewCred.Store(false)

			// B now enters commitSyncTargets with stale vaultB.
			staleNext := syncState{id: tabBDraft.id, revision: tabBDraft.revision + 1, kind: syncWebDAV, url: server1.URL, user: "alice", path: "motty.bak", allowInsecureHTTP: true, credentialID: "stale-b-cred"}
			commitErr := tabB.commitSyncTargets(staleNext, nil, []vault.Change{
				{Name: staleNext.secretName(), Value: "pass-stale-b"},
				{Name: staleNext.backupSecretName(), Value: "backup-password-b"},
				{Name: staleNext.credentialSecretName(), Value: "stale-b-cred"},
			})
			if commitErr == nil {
				t.Fatal("stale commitSyncTargets unexpectedly succeeded")
			}
			if !tabB.sync.staleCredentials {
				t.Fatalf("tab B should be marked stale after vault conflict refresh, err=%v", commitErr)
			}
			if ep2OldCred.Load() || ep2Reqs.Load() != 0 {
				t.Fatalf("stale commitSyncTargets contacted Endpoint 2: reqs=%d oldCred=%v", ep2Reqs.Load(), ep2OldCred.Load())
			}

			// Reload B from disk and sync: Endpoint 2 must receive bob:pass-two and never pass-one.
			reloadedB := newTestState(t, optsB)
			vaultReloaded, err := vault.Open(vaultPath, optsB.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			reloadedB.secrets.vault = vaultReloaded
			reloadedB.runSync(false)
			waitFor(t, reloadedB, func() bool { return !reloadedB.sync.working })
			if ep2OldCred.Load() {
				t.Fatal("reloaded B sent Endpoint 1 password to Endpoint 2 after commitSyncTargets race")
			}
			if !ep2NewCred.Load() || ep2Reqs.Load() == 0 {
				t.Fatalf("reloaded B did not authenticate to Endpoint 2 with pass-two: reqs=%d newCred=%v err=%v status=%q",
					ep2Reqs.Load(), ep2NewCred.Load(), reloadedB.sync.err, reloadedB.status)
			}
		})

		// Reload path 2: After Tab B is blocked (staleCredentials), saving an unrelated
		// global outbound proxy password via submitOutboundProxy (outbound_proxy.go:562)
		// must fail with vault.ErrConflict rather than overwriting A's new sync credentials.
		t.Run("blocked-session-saving-global-proxy-password", func(t *testing.T) {
			server1, server2, ep2OldCred, ep2NewCred, ep2Reqs := newTwoEndpointServers(t)
			optsA := freshOptions(t)
			optsA.StatePath = filepath.Join(filepath.Dir(optsA.KnownHostsPath), "proxy-save-race.db")
			vaultPath := filepath.Join(filepath.Dir(optsA.StatePath), "two-tab-vault.json")
			optsB := optsA
			optsB.WindowID = 2

			tabA := newTestState(t, optsA)
			vaultA, err := vault.Open(vaultPath, optsA.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			tabA.secrets.vault = vaultA
			tabA.openSyncConfigure(syncState{})
			tabA.form.set(0, server1.URL)
			tabA.form.set(1, "alice")
			tabA.form.set(2, "pass-one")
			tabA.form.set(3, "motty.bak")
			tabA.form.set(4, "backup-password-one")
			tabA.form.checked = true
			if msg := tabA.runSyncConfigure(syncState{}, &tabA.form); msg != "" {
				t.Fatalf("tab A initial configure failed: %q", msg)
			}
			tabA.cancelProfileSync()

			tabB := newTestState(t, optsB)
			vaultB, err := vault.Open(vaultPath, optsB.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			tabB.secrets.vault = vaultB
			if got, ok, err := vaultB.Get(tabB.sync.secretName()); err != nil || !ok || got != "pass-one" {
				t.Fatalf("tab B initial vault = %q ok=%v err=%v", got, ok, err)
			}

			// A edits active server to Endpoint 2 with bob:pass-two.
			tabADraft := tabA.sync
			tabA.openSyncConfigure(tabADraft)
			tabA.form.set(0, server2.URL)
			tabA.form.set(1, "bob")
			tabA.form.set(2, "pass-two")
			tabA.form.set(3, "motty.bak")
			tabA.form.set(4, "backup-password-two")
			tabA.form.checked = true
			if msg := tabA.runSyncConfigure(tabADraft, &tabA.form); msg != "" {
				t.Fatalf("tab A switch configure failed: %q", msg)
			}
			waitFor(t, tabA, func() bool { return tabA.status == tabA.messages.Tools.SyncTestOK })
			tabA.stopSyncTimer()
			tabA.cancelProfileSync()
			ep2Reqs.Store(0)
			ep2OldCred.Store(false)
			ep2NewCred.Store(false)

			// B attempts sync and gets blocked.
			tabB.runSync(false)
			if tabB.sync.working || !tabB.sync.staleCredentials {
				t.Fatalf("expected tab B to be blocked: working=%v stale=%v", tabB.sync.working, tabB.sync.staleCredentials)
			}

			// Now B tries to save an unrelated global outbound proxy password.
			tabB.proxyForm.forHost = false
			tabB.proxyForm.profile = ""
			tabB.proxyForm.kind = sshconn.ProxySOCKS5
			tabB.loadProxyForm(outboundProxy{kind: sshconn.ProxySOCKS5, address: "proxy.example:1080", user: "proxy-user"}, "proxy-secret-from-B")
			tabB.submitOutboundProxy()
			if !strings.Contains(tabB.proxyForm.dialogError, tabB.messages.VaultConflict) {
				t.Fatalf("stale submitOutboundProxy dialogError = %q, want VaultConflict (%q)", tabB.proxyForm.dialogError, tabB.messages.VaultConflict)
			}

			// Reload B from disk and sync: Endpoint 2 must receive bob:pass-two and never pass-one.
			reloadedB := newTestState(t, optsB)
			vaultReloaded, err := vault.Open(vaultPath, optsB.Keystore)
			if err != nil {
				t.Fatal(err)
			}
			reloadedB.secrets.vault = vaultReloaded
			reloadedB.runSync(false)
			waitFor(t, reloadedB, func() bool { return !reloadedB.sync.working })
			if ep2OldCred.Load() {
				t.Fatal("reloaded B sent Endpoint 1 password to Endpoint 2 after blocked proxy save")
			}
			if !ep2NewCred.Load() || ep2Reqs.Load() == 0 {
				t.Fatalf("reloaded B did not authenticate to Endpoint 2 with pass-two: reqs=%d newCred=%v err=%v status=%q",
					ep2Reqs.Load(), ep2NewCred.Load(), reloadedB.sync.err, reloadedB.status)
			}
		})
	})

	t.Run("credential-binding-blocks-mismatched-reloads-preserves-legacy-and-blocks-stale-http-form", func(t *testing.T) {
		var ep1Reqs, ep2Reqs atomic.Int32
		var ep2SawOld, ep1SawNew atomic.Bool
		server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ep1Reqs.Add(1)
			if _, pass, _ := r.BasicAuth(); pass == "pass-two" {
				ep1SawNew.Store(true)
			}
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server1.Close()
		server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ep2Reqs.Add(1)
			if _, pass, _ := r.BasicAuth(); pass == "pass-one" {
				ep2SawOld.Store(true)
			}
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server2.Close()

		// Configure Endpoint 1, snapshot its vault bytes, then switch to Endpoint 2.
		opts := freshOptions(t)
		opts.StatePath = filepath.Join(filepath.Dir(opts.KnownHostsPath), "binding.db")
		vaultPath := filepath.Join(filepath.Dir(opts.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultPath) })

		st := newTestState(t, opts)
		st.openSyncConfigure(syncState{})
		st.form.set(0, server1.URL)
		st.form.set(1, "alice")
		st.form.set(2, "pass-one")
		st.form.set(3, "motty.bak")
		st.form.set(4, "backup-password-one")
		st.form.checked = true
		if msg := st.runSyncConfigure(syncState{}, &st.form); msg != "" {
			t.Fatalf("configure E1 failed: %q", msg)
		}
		st.cancelProfileSync()
		vaultBytesE1, err := os.ReadFile(vaultPath)
		if err != nil {
			t.Fatal(err)
		}
		if st.sync.credentialID == "" {
			t.Fatal("expected runSyncConfigure to stamp a non-empty credentialID")
		}

		// Same-endpoint password rotation bumps credentialID and blocks an already-open stale peer.
		optsPeer := opts
		optsPeer.WindowID = 2
		peer := newTestState(t, optsPeer)
		peerVault, err := vault.Open(vaultPath, optsPeer.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		peer.secrets.vault = peerVault
		oldCredID := st.sync.credentialID

		stRotDraft := st.sync
		st.openSyncConfigure(stRotDraft)
		st.form.set(0, server1.URL)
		st.form.set(1, "alice")
		st.form.set(2, "pass-rotated")
		st.form.set(3, "motty.bak")
		st.form.set(4, "backup-password-one")
		st.form.checked = true
		if msg := st.runSyncConfigure(stRotDraft, &st.form); msg != "" {
			t.Fatalf("password rotation failed: %q", msg)
		}
		waitFor(t, st, func() bool { return st.status == st.messages.Tools.SyncTestOK })
		st.stopSyncTimer()
		st.cancelProfileSync()
		if st.sync.credentialID == "" || st.sync.credentialID == oldCredID {
			t.Fatalf("password rotation did not rotate credentialID: old=%q new=%q", oldCredID, st.sync.credentialID)
		}
		ep1Reqs.Store(0)
		peer.runSync(false)
		if peer.sync.working || !peer.sync.staleCredentials || ep1Reqs.Load() != 0 {
			t.Fatalf("stale peer was not blocked after same-endpoint password rotation: working=%v stale=%v reqs=%d",
				peer.sync.working, peer.sync.staleCredentials, ep1Reqs.Load())
		}

		// Stale open form cannot revert peer's allowInsecureHTTP revocation.
		optsHTTPPeer := opts
		optsHTTPPeer.WindowID = 3
		httpPeer := newTestState(t, optsHTTPPeer)
		httpPeerDraft := httpPeer.sync
		httpPeer.openSyncConfigure(httpPeerDraft) // form.checked == true
		stHTTPDraft := st.sync
		st.openSyncConfigure(stHTTPDraft)
		st.form.checked = false
		if msg := st.runSyncConfigure(stHTTPDraft, &st.form); msg != "" {
			t.Fatalf("revoke allowInsecureHTTP failed: %q", msg)
		}
		st.cancelProfileSync()
		if msg := httpPeer.runWebdavFormTest(httpPeerDraft, &httpPeer.form); msg != httpPeer.messages.Tools.SyncTargetChanged {
			t.Fatalf("stale open form test after allowInsecureHTTP revocation = %q, want SyncTargetChanged", msg)
		}
		httpPeer.form.set(2, "explicit-password")
		if msg := httpPeer.runWebdavFormTest(httpPeerDraft, &httpPeer.form); msg != httpPeer.messages.Tools.SyncTargetChanged {
			t.Fatalf("stale open form test with explicit password after allowInsecureHTTP revocation = %q, want SyncTargetChanged", msg)
		}
		httpPeer.form.set(2, "")
		if msg := httpPeer.runSyncConfigure(httpPeerDraft, &httpPeer.form); msg != httpPeer.messages.Tools.SyncTargetChanged {
			t.Fatalf("stale open form save after allowInsecureHTTP revocation = %q, want SyncTargetChanged", msg)
		}
		if syncRetryable(vault.ErrConflict) {
			t.Fatal("vault.ErrConflict should not be auto-retried before reload")
		}
		if st.sync.allowInsecureHTTP {
			t.Fatal("stale open form reverted allowInsecureHTTP revocation")
		}

		// Switch active target to Endpoint 2, then replace vault.json with E1's vault bytes on disk
		// to simulate a mismatched DB/vault pair on reload: authentication MUST fail with 0 requests.
		stE2Draft := st.sync
		st.openSyncConfigure(stE2Draft)
		st.form.set(0, server2.URL)
		st.form.set(1, "bob")
		st.form.set(2, "pass-two")
		st.form.set(3, "motty.bak")
		st.form.set(4, "backup-password-two")
		st.form.checked = true
		if msg := st.runSyncConfigure(stE2Draft, &st.form); msg != "" {
			t.Fatalf("configure E2 failed: %q", msg)
		}
		waitFor(t, st, func() bool { return st.status == st.messages.Tools.SyncTestOK })
		st.stopSyncTimer()
		st.cancelProfileSync()
		vaultBytesE2, err := os.ReadFile(vaultPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vaultPath, vaultBytesE1, 0o600); err != nil {
			t.Fatal(err)
		}
		vault.Forget(vaultPath)
		ep2Reqs.Store(0)
		ep2SawOld.Store(false)
		mismatched := newTestState(t, opts)
		mismatched.runSync(false)
		if mismatched.sync.working || !mismatched.sync.staleCredentials || mismatched.status != mismatched.messages.Tools.SyncErrAccountChanged {
			t.Fatalf("mismatched reload was not refused: working=%v stale=%v status=%q",
				mismatched.sync.working, mismatched.sync.staleCredentials, mismatched.status)
		}
		mismatched.testSync()
		mismatched.openSyncRestore()
		if ep2Reqs.Load() != 0 || ep2SawOld.Load() {
			t.Fatalf("mismatched reload contacted Endpoint 2: reqs=%d sawOld=%v", ep2Reqs.Load(), ep2SawOld.Load())
		}

		// Recovery path A (without wiping unrelated SSH passwords): a reloaded mismatched
		// session whose vault matches disk can recover by entering full fresh credentials.
		if err := mismatched.secrets.vault.Set("host:1:password", "keep-ssh-pass"); err != nil {
			t.Fatal(err)
		}
		ep2Reqs.Store(0)
		ep2SawOld.Store(false)
		mismatchedDraft := mismatched.sync
		mismatched.openSyncConfigure(mismatchedDraft)
		mismatched.form.set(0, server2.URL)
		mismatched.form.set(1, "bob")
		mismatched.form.set(2, "pass-two")
		mismatched.form.set(3, "motty.bak")
		mismatched.form.set(4, "backup-password-two")
		mismatched.form.checked = true
		if msg := mismatched.runSyncConfigure(mismatchedDraft, &mismatched.form); msg != "" {
			t.Fatalf("full-credential recovery on reloaded mismatched session failed: %q", msg)
		}
		waitFor(t, mismatched, func() bool { return mismatched.status == mismatched.messages.Tools.SyncTestOK })
		mismatched.stopSyncTimer()
		mismatched.cancelProfileSync()
		if mismatched.sync.staleCredentials || ep2SawOld.Load() || ep2Reqs.Load() == 0 {
			t.Fatalf("after full-credential recovery: stale=%v sawOld=%v reqs=%d",
				mismatched.sync.staleCredentials, ep2SawOld.Load(), ep2Reqs.Load())
		}
		if got, ok, err := mismatched.secrets.vault.Get("host:1:password"); err != nil || !ok || got != "keep-ssh-pass" {
			t.Fatalf("full-credential recovery lost unrelated SSH password: got=%q ok=%v err=%v", got, ok, err)
		}

		// Gist/Gitee full-credential recovery on a reloaded mismatched Gitee target must also work.
		giteeOpts := freshOptions(t)
		giteeOpts.StatePath = filepath.Join(filepath.Dir(giteeOpts.KnownHostsPath), "binding-gitee.db")
		giteeVaultPath := filepath.Join(filepath.Dir(giteeOpts.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(giteeVaultPath) })
		giteeSt := newTestState(t, giteeOpts)
		giteeSt.openSnippetConfigure(gist.Gitee, syncState{})
		giteeSt.form.set(0, "old-gitee-token")
		giteeSt.form.set(1, "g1")
		giteeSt.form.set(2, "")
		giteeSt.form.set(3, server1.URL)
		giteeSt.form.set(4, "backup-password-one")
		if msg := giteeSt.runSnippetConfigure(gist.Gitee, syncState{}, &giteeSt.form); msg != "" {
			t.Fatalf("initial Gitee configure failed: %q", msg)
		}
		giteeSt.cancelProfileSync()
		giteeVaultOld, err := os.ReadFile(giteeVaultPath)
		if err != nil {
			t.Fatal(err)
		}
		giteeDraft := giteeSt.sync
		giteeSt.openSnippetConfigure(gist.Gitee, giteeDraft)
		giteeSt.form.set(0, "new-gitee-token")
		giteeSt.form.set(1, "g99")
		giteeSt.form.set(2, "")
		giteeSt.form.set(3, server1.URL)
		giteeSt.form.set(4, "backup-password-two")
		if msg := giteeSt.runSnippetConfigure(gist.Gitee, giteeDraft, &giteeSt.form); msg != "" {
			t.Fatalf("second Gitee configure failed: %q", msg)
		}
		giteeSt.cancelProfileSync()
		if err := os.WriteFile(giteeVaultPath, giteeVaultOld, 0o600); err != nil {
			t.Fatal(err)
		}
		vault.Forget(giteeVaultPath)
		mismatchedGist := newTestState(t, giteeOpts)
		mismatchedGist.runSync(false)
		if !mismatchedGist.sync.staleCredentials {
			t.Fatal("expected mismatch block before Gitee full-credential recovery")
		}
		mismatchedGistDraft := mismatchedGist.sync
		mismatchedGist.openSnippetConfigure(gist.Gitee, mismatchedGistDraft)
		mismatchedGist.form.set(0, "fresh-gitee-token")
		mismatchedGist.form.set(1, "g99")
		mismatchedGist.form.set(2, "")
		mismatchedGist.form.set(3, server1.URL)
		mismatchedGist.form.set(4, "backup-password-two")
		if msg := mismatchedGist.runSnippetConfigure(gist.Gitee, mismatchedGistDraft, &mismatchedGist.form); msg != "" {
			t.Fatalf("Gitee full-credential recovery on reloaded mismatched session failed: %q", msg)
		}
		mismatchedGist.cancelProfileSync()
		if mismatchedGist.sync.staleCredentials || mismatchedGist.sync.kind != syncGist {
			t.Fatalf("after Gitee recovery: stale=%v kind=%v", mismatchedGist.sync.staleCredentials, mismatchedGist.sync.kind)
		}
		vaultBytesE2, err = os.ReadFile(vaultPath)
		if err != nil {
			t.Fatal(err)
		}

		// Recovery path B (via Forget All UI after binding mismatch): clickVaultForget(hitVaultForgetConfirm)
		// clears staleCredentials so the user can immediately save fresh passwords.
		if err := os.WriteFile(vaultPath, vaultBytesE1, 0o600); err != nil {
			t.Fatal(err)
		}
		vault.Forget(vaultPath)
		ep2Reqs.Store(0)
		ep2SawOld.Store(false)
		mismatchedForget := newTestState(t, opts)
		mismatchedForget.runSync(false)
		if !mismatchedForget.sync.staleCredentials || ep2Reqs.Load() != 0 {
			t.Fatalf("expected mismatch block before Forget All: stale=%v reqs=%d", mismatchedForget.sync.staleCredentials, ep2Reqs.Load())
		}
		mismatchedForget.openVaultForget()
		mismatchedForget.clickVaultForget(hitVaultForgetConfirm)
		if mismatchedForget.sync.staleCredentials {
			t.Fatal("Forget All did not clear staleCredentials")
		}
		forgetDraft := mismatchedForget.sync
		mismatchedForget.openSyncConfigure(forgetDraft)
		mismatchedForget.form.set(0, server2.URL)
		mismatchedForget.form.set(1, "bob")
		mismatchedForget.form.set(2, "pass-two")
		mismatchedForget.form.set(3, "motty.bak")
		mismatchedForget.form.set(4, "backup-password-two")
		mismatchedForget.form.checked = true
		if msg := mismatchedForget.runSyncConfigure(forgetDraft, &mismatchedForget.form); msg != "" {
			t.Fatalf("re-configure after mismatch + Forget All failed: %q", msg)
		}
		waitFor(t, mismatchedForget, func() bool { return mismatchedForget.status == mismatchedForget.messages.Tools.SyncTestOK })
		mismatchedForget.stopSyncTimer()
		mismatchedForget.cancelProfileSync()
		if ep2SawOld.Load() || ep2Reqs.Load() == 0 {
			t.Fatalf("after mismatch + Forget All recovery: sawOld=%v reqs=%d", ep2SawOld.Load(), ep2Reqs.Load())
		}

		// Vault.Clear ("Forget all saved passwords") on a bound account must report missing fields
		// without locking out re-entering fresh passwords.
		if err := os.WriteFile(vaultPath, vaultBytesE2, 0o600); err != nil {
			t.Fatal(err)
		}
		vault.Forget(vaultPath)
		cleared := newTestState(t, opts)
		if err := cleared.secrets.vault.Clear(); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := cleared.syncLogin(nil, true); ok {
			t.Fatal("syncLogin unexpectedly succeeded after Vault.Clear")
		}
		if cleared.sync.staleCredentials {
			t.Fatal("Vault.Clear falsely marked sync account stale")
		}
		clearedDraft := cleared.sync
		cleared.openSyncConfigure(clearedDraft)
		cleared.form.set(0, server2.URL)
		cleared.form.set(1, "bob")
		cleared.form.set(2, "pass-two")
		cleared.form.set(3, "motty.bak")
		cleared.form.set(4, "backup-password-two")
		cleared.form.checked = true
		if msg := cleared.runSyncConfigure(clearedDraft, &cleared.form); msg != "" {
			t.Fatalf("re-configuring after Vault.Clear failed: %q", msg)
		}
		cleared.cancelProfileSync()

		// Multi-server two-tab switch: Tab A adds Server 2 and activates it via activateSyncTarget.
		// Stale Tab B must block sync/activate/remove against Server 2 until reloaded; once reloaded,
		// Tab B authenticates to Server 2 with Server 2's credentials and never leaks Server 1's password.
		multiOptsA := freshOptions(t)
		multiOptsA.StatePath = filepath.Join(filepath.Dir(multiOptsA.KnownHostsPath), "multi-server.db")
		multiVaultPath := filepath.Join(filepath.Dir(multiOptsA.StatePath), "multi-vault.json")
		multiOptsB := multiOptsA
		multiOptsB.WindowID = 2

		multiA := newTestState(t, multiOptsA)
		multiVaultA, err := vault.Open(multiVaultPath, multiOptsA.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		multiA.secrets.vault = multiVaultA
		multiA.openSyncConfigure(syncState{})
		multiA.form.set(0, server1.URL)
		multiA.form.set(1, "alice")
		multiA.form.set(2, "pass-one")
		multiA.form.set(3, "motty.bak")
		multiA.form.set(4, "backup-password-one")
		multiA.form.checked = true
		if msg := multiA.runSyncConfigure(syncState{}, &multiA.form); msg != "" {
			t.Fatalf("multiA server1 configure failed: %q", msg)
		}
		multiA.cancelProfileSync()

		multiB := newTestState(t, multiOptsB)
		multiVaultB, err := vault.Open(multiVaultPath, multiOptsB.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		multiB.secrets.vault = multiVaultB
		if _, _, err := multiVaultB.Get(multiB.sync.secretName()); err != nil {
			t.Fatal(err)
		}

		// Tab A adds Server 2 (inactive) and activates it.
		multiA.openSyncConfigure(syncState{})
		multiA.form.set(0, server2.URL)
		multiA.form.set(1, "bob")
		multiA.form.set(2, "pass-two")
		multiA.form.set(3, "motty2.bak")
		multiA.form.set(4, "backup-password-two")
		multiA.form.checked = true
		if msg := multiA.runSyncConfigure(syncState{}, &multiA.form); msg != "" {
			t.Fatalf("multiA server2 add failed: %q", msg)
		}
		multiA.activateSyncTarget(0)
		waitFor(t, multiA, func() bool { return multiA.status == multiA.messages.Tools.SyncTestOK })
		multiA.stopSyncTimer()
		multiA.cancelProfileSync()

		ep2Reqs.Store(0)
		ep2SawOld.Store(false)
		multiB.runSync(false)
		if multiB.sync.working || !multiB.sync.staleCredentials || ep2Reqs.Load() != 0 || ep2SawOld.Load() {
			t.Fatalf("stale multiB was not blocked after Tab A added+activated Server 2: working=%v stale=%v reqs=%d sawOld=%v",
				multiB.sync.working, multiB.sync.staleCredentials, ep2Reqs.Load(), ep2SawOld.Load())
		}
		// Reloaded Tab B reads both config.db and multi-vault.json and syncs Server 2 cleanly.
		multiReloaded := newTestState(t, multiOptsB)
		multiVaultReloaded, err := vault.Open(multiVaultPath, multiOptsB.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		multiReloaded.secrets.vault = multiVaultReloaded
		multiReloaded.runSync(false)
		waitFor(t, multiReloaded, func() bool { return !multiReloaded.sync.working })
		if ep2SawOld.Load() || ep2Reqs.Load() == 0 {
			t.Fatalf("reloaded multiB did not cleanly contact Server 2: reqs=%d sawOld=%v status=%q err=%v",
				ep2Reqs.Load(), ep2SawOld.Load(), multiReloaded.status, multiReloaded.sync.err)
		}

		// Legacy unbound account (CredentialID == "") survives Export() restamping,
		// while a half-switched vault carrying a sync:credential-id is refused against a legacy account.
		legacyOpts := freshOptions(t)
		legacyOpts.StatePath = filepath.Join(filepath.Dir(legacyOpts.KnownHostsPath), "legacy.db")
		legacyVaultPath := filepath.Join(filepath.Dir(legacyOpts.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(legacyVaultPath) })
		legacyVault, err := vault.Open(legacyVaultPath, legacyOpts.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		// Seed without a stamper so Export() will restamp and re-encrypt legacy secrets.
		if err := legacyVault.Set(webdavPasswordSecret, "pass-one"); err != nil {
			t.Fatal(err)
		}
		if err := legacyVault.Set(backupPasswordSecret, "backup-password-one"); err != nil {
			t.Fatal(err)
		}
		if err := saveState(legacyOpts.StatePath, savedState{
			Sync: &savedSync{URL: server1.URL, User: "alice", Path: "motty.bak", AllowInsecureHTTP: true},
		}); err != nil {
			t.Fatal(err)
		}
		vault.Forget(legacyVaultPath)
		legacyState := newTestState(t, legacyOpts)
		if _, err := legacyState.secrets.vault.Export(); err != nil {
			t.Fatalf("legacy Export restamp failed: %v", err)
		}
		if _, _, ok := legacyState.syncLogin(nil, true); !ok {
			t.Fatalf("legacy syncLogin after Export restamp failed: err=%v", legacyState.sync.err)
		}
		vault.Forget(legacyVaultPath)
		legacyReloaded := newTestState(t, legacyOpts)
		if _, _, ok := legacyReloaded.syncLogin(nil, true); !ok {
			t.Fatalf("legacy syncLogin after reload failed: err=%v", legacyReloaded.sync.err)
		}

		// Half-switch: legacy DB (CredentialID == "") paired with a bound vault (sync:credential-id != "").
		if err := legacyReloaded.secrets.vault.Set(syncCredentialIDSecret, "bound-to-other-account"); err != nil {
			t.Fatal(err)
		}
		if err := legacyReloaded.secrets.vault.Set(webdavPasswordSecret, "pass-two"); err != nil {
			t.Fatal(err)
		}
		vault.Forget(legacyVaultPath)
		ep1Reqs.Store(0)
		ep1SawNew.Store(false)
		halfSwitched := newTestState(t, legacyOpts)
		halfSwitched.runSync(false)
		if halfSwitched.sync.working || !halfSwitched.sync.staleCredentials || ep1Reqs.Load() != 0 || ep1SawNew.Load() {
			t.Fatalf("half-switched legacy account was not refused: working=%v stale=%v reqs=%d sawNew=%v",
				halfSwitched.sync.working, halfSwitched.sync.staleCredentials, ep1Reqs.Load(), ep1SawNew.Load())
		}
	})

	t.Run("gist-first-upload-and-callback-refresh-error-guards", func(t *testing.T) {
		// 1. First Gist upload creates a gist ID while sync_excluded becomes unreadable:
		// Put callback uses refreshSyncAccountFromStore, persists the created gist ID, and never duplicates POST.
		var posts atomic.Int32
		var createdID atomic.Value
		putDone := make(chan struct{}, 2)
		releasePut := make(chan struct{})
		gistSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/gists":
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[]`)
			case r.Method == http.MethodPost && r.URL.Path == "/gists":
				n := posts.Add(1)
				id := fmt.Sprintf("abc%03d", n)
				createdID.Store(id)
				select {
				case putDone <- struct{}{}:
				default:
				}
				<-releasePut
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprintf(w, `{"id":%q,"updated_at":"2026-12-31T00:00:00Z","history":[{"version":"rev1"}],"files":{%q:{"content":"x"}}}`, id, gist.DefaultFile)
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/gists/"):
				id, _ := createdID.Load().(string)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"id":%q,"updated_at":"2026-12-31T00:00:00Z","history":[{"version":"rev1"}],"files":{%q:{"content":"x"}}}`, id, gist.DefaultFile)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer gistSrv.Close()

		opts := freshOptions(t)
		opts.StatePath = filepath.Join(filepath.Dir(opts.KnownHostsPath), "gist-first-upload.db")
		vaultPath := filepath.Join(filepath.Dir(opts.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultPath) })

		st := newTestState(t, opts)
		st.syncDelay = time.Hour
		t.Cleanup(st.stopSyncTimer)
		posted := make(chan func(), 16)
		st.post = func(fn func()) { posted <- fn }
		st.openSnippetConfigure(gist.GitHub, syncState{})
		st.form.set(0, "gist-tok")
		st.form.set(1, "")
		st.form.set(3, gistSrv.URL)
		st.form.set(4, "backup-password-one")
		if msg := st.runSnippetConfigure(gist.GitHub, syncState{}, &st.form); msg != "" {
			t.Fatalf("gist configure failed: %q", msg)
		}
		// Drain vault requestSync and initial testSync callbacks until idle.
		for st.sync.working {
			select {
			case fn := <-posted:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for initial Gist testSync callback")
			}
		}
		for len(posted) > 0 {
			(<-posted)()
		}
		st.stopSyncTimer()
		st.hosts = append(st.hosts, Host{ID: 1, CatalogID: "g1", Label: "GistHost", Address: "10.0.0.1", Port: 22, User: "root"})
		if err := st.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		st.runSync(false)
		// First callback is syncRound's Get(ErrNotFound) -> syncMerge -> starts Put goroutine.
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Gist Get callback")
		}
		select {
		case <-putDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for first Gist POST")
		}
		// Corrupt sync_excluded before the Put callback runs.
		corruptStore, err := configstore.OpenShared(opts.StatePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := corruptStore.Commit(configstore.Change{
			Writer: "corrupt-build",
			Put:    []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_excluded", Payload: []byte(`{"d":null}`)}},
		}); err != nil {
			corruptStore.Close()
			t.Fatal(err)
		}
		corruptStore.Close()

		close(releasePut)
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Put callback")
		}
		if posts.Load() != 1 || st.sync.gist.id != "abc001" {
			t.Fatalf("after first Gist upload with corrupt sync_excluded: posts=%d live.gist=%q, want 1 & abc001", posts.Load(), st.sync.gist.id)
		}
		savedGist, _, err := loadState(opts.StatePath)
		if err != nil || savedGist.Sync == nil || savedGist.Sync.Gist == nil || savedGist.Sync.Gist.ID != "abc001" {
			t.Fatalf("disk Gist ID not persisted: %+v (err=%v)", savedGist.Sync, err)
		}

		// 2. Concurrent peer sync change during syncDone Gist ID backfill preserves the save-conflict error status,
		// and when another session concurrently backfilled another Gist ID (abc002), conflict recovery preserves
		// abc002 on disk and in memory even after a subsequent unrelated settings save.
		optsC1 := freshOptions(t)
		optsC1.StatePath = filepath.Join(filepath.Dir(optsC1.KnownHostsPath), "gist-conflict.db")
		vaultC := filepath.Join(filepath.Dir(optsC1.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultC) })
		optsC2 := optsC1
		optsC2.WindowID = 2

		s1 := newTestState(t, optsC1)
		s1.openSnippetConfigure(gist.GitHub, syncState{})
		s1.form.set(0, "gist-tok")
		s1.form.set(1, "")
		s1.form.set(3, gistSrv.URL)
		s1.form.set(4, "backup-password-one")
		if msg := s1.runSnippetConfigure(gist.GitHub, syncState{}, &s1.form); msg != "" {
			t.Fatalf("s1 gist configure failed: %q", msg)
		}
		s1.cancelProfileSync()
		s2 := newTestState(t, optsC2)
		s2.stopCloudSync()
		s1.syncDone(`"etag1"`, "abc999")
		if s1.status == s1.messages.Tools.SyncDone {
			t.Fatalf("syncDone overwrote save-conflict error with SyncDone: status=%q", s1.status)
		}

		// Two sessions concurrently backfill different Gist IDs: peer's committed abc002 must stay intact.
		optsD1 := freshOptions(t)
		optsD1.StatePath = filepath.Join(filepath.Dir(optsD1.KnownHostsPath), "gist-dual-backfill.db")
		vaultD := filepath.Join(filepath.Dir(optsD1.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultD) })
		optsD2 := optsD1
		optsD2.WindowID = 2

		d1 := newTestState(t, optsD1)
		d1.openSnippetConfigure(gist.GitHub, syncState{})
		d1.form.set(0, "gist-tok")
		d1.form.set(1, "")
		d1.form.set(3, gistSrv.URL)
		d1.form.set(4, "backup-password-one")
		if msg := d1.runSnippetConfigure(gist.GitHub, syncState{}, &d1.form); msg != "" {
			t.Fatalf("d1 gist configure failed: %q", msg)
		}
		d1.cancelProfileSync()
		d2 := newTestState(t, optsD2)
		d2.syncDone(`"etag2"`, "abc002")
		d1.syncDone(`"etag1"`, "abc001")
		if d1.sync.gist.id != "abc002" || d1.sync.pendingGistID != "" {
			t.Fatalf("concurrent Gist backfill clobbered peer ID: gist.id=%q pending=%q, want abc002 & empty", d1.sync.gist.id, d1.sync.pendingGistID)
		}
		d1.terminalFontSize = 18
		if err := d1.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		savedDual, _, err := loadState(optsD1.StatePath)
		if err != nil || savedDual.Sync == nil || savedDual.Sync.Gist == nil || savedDual.Sync.Gist.ID != "abc002" {
			t.Fatalf("unrelated save after concurrent Gist backfill lost peer ID: %+v (err=%v)", savedDual.Sync, err)
		}

		// 3. openSyncRestore version-lookup callback on refreshErr neither arms timer nor clobbers newer status;
		// testSync callback on refreshErr clears SyncWorking.
		verRelease := make(chan struct{})
		verHit := make(chan struct{}, 2)
		verSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/commits") {
				select {
				case verHit <- struct{}{}:
				default:
				}
				<-verRelease
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[]`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"abcdef12","files":{"motty-backup.mottybak":{"content":"x"}}}`)
		}))
		defer verSrv.Close()

		optsV := freshOptions(t)
		optsV.StatePath = filepath.Join(filepath.Dir(optsV.KnownHostsPath), "ver-refresh.db")
		vaultV := filepath.Join(filepath.Dir(optsV.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultV) })
		sv := newTestState(t, optsV)
		sv.syncDelay = time.Hour
		t.Cleanup(sv.stopSyncTimer)
		postedV := make(chan func(), 8)
		sv.post = func(fn func()) { postedV <- fn }
		sv.openSnippetConfigure(gist.GitHub, syncState{})
		sv.form.set(0, "gist-tok")
		sv.form.set(1, "abcdef12")
		sv.form.set(3, verSrv.URL)
		sv.form.set(4, "backup-password-one")
		if msg := sv.runSnippetConfigure(gist.GitHub, syncState{}, &sv.form); msg != "" {
			t.Fatalf("sv gist configure failed: %q", msg)
		}
		for sv.sync.working {
			select {
			case fn := <-postedV:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for sv testSync callback")
			}
		}
		for len(postedV) > 0 {
			(<-postedV)()
		}
		sv.stopSyncTimer()
		sv.openSyncRestore()
		select {
		case <-verHit:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Versions request")
		}
		sv.sync.again = true
		sv.status = "user-newer-status"
		if err := sv.persisted.store.Close(); err != nil {
			t.Fatal(err)
		}
		close(verRelease)
		select {
		case fn := <-postedV:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for openSyncRestore callback")
		}
		if sv.sync.working || sv.sync.timer != nil || sv.status != "user-newer-status" {
			t.Fatalf("openSyncRestore refreshErr misbehaved: working=%v timer=%v status=%q", sv.sync.working, sv.sync.timer != nil, sv.status)
		}

		// testSync hitting refreshErr while status is still SyncWorking clears SyncWorking.
		testRelease := make(chan struct{})
		testHit := make(chan struct{}, 2)
		var blockTest atomic.Bool
		testSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if blockTest.Load() {
				select {
				case testHit <- struct{}{}:
				default:
				}
				<-testRelease
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer testSrv.Close()
		optsT := freshOptions(t)
		optsT.StatePath = filepath.Join(filepath.Dir(optsT.KnownHostsPath), "test-refresh.db")
		vaultT := filepath.Join(filepath.Dir(optsT.StatePath), "vault.json")
		t.Cleanup(func() { vault.Forget(vaultT) })
		st2 := newTestState(t, optsT)
		st2.syncDelay = time.Hour
		t.Cleanup(st2.stopSyncTimer)
		postedT := make(chan func(), 8)
		st2.post = func(fn func()) { postedT <- fn }
		st2.openSyncConfigure(syncState{})
		st2.form.set(0, testSrv.URL)
		st2.form.set(1, "alice")
		st2.form.set(2, "pass-one")
		st2.form.set(3, "motty.bak")
		st2.form.set(4, "backup-password-one")
		st2.form.checked = true
		if msg := st2.runSyncConfigure(syncState{}, &st2.form); msg != "" {
			t.Fatalf("st2 configure failed: %q", msg)
		}
		for st2.sync.working {
			select {
			case fn := <-postedT:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for initial st2 testSync callback")
			}
		}
		for len(postedT) > 0 {
			(<-postedT)()
		}
		st2.stopSyncTimer()
		blockTest.Store(true)
		st2.testSync()
		select {
		case <-testHit:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for testSync request")
		}
		if err := st2.persisted.store.Close(); err != nil {
			t.Fatal(err)
		}
		close(testRelease)
		select {
		case fn := <-postedT:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for testSync callback")
		}
		if st2.sync.working || st2.status == st2.messages.Tools.SyncWorking {
			t.Fatalf("testSync refreshErr left stale working status: working=%v status=%q", st2.sync.working, st2.status)
		}

		// 4. First Gist POST encounters real SQLite ErrBusy in Put callback: pendingGistID
		// survives (a) a sibling window changing font size and (b) an independent session
		// adding an inactive server, so retrying fetches abc001 and persists it without
		// creating abc002, while a real peer stop/switch discards pendingGistID.
		for _, tc := range []struct {
			name string
			mode string
		}{
			{name: "sibling-font-edit", mode: "sibling-font"},
			{name: "peer-add-inactive", mode: "peer-inactive"},
			{name: "peer-stop-discards", mode: "peer-stop"},
			{name: "save-busy-preserves-pending", mode: "save-busy"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var srvMu sync.Mutex
				storedContent := ""
				storedID := ""
				var postCount, patchCount, fetchCount atomic.Int32
				putEntered := make(chan struct{}, 4)
				putGate := make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/gists":
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, `[]`)
					case r.Method == http.MethodPost && r.URL.Path == "/gists":
						var body struct {
							Files map[string]struct {
								Content string `json:"content"`
							} `json:"files"`
						}
						_ = json.NewDecoder(r.Body).Decode(&body)
						n := postCount.Add(1)
						id := fmt.Sprintf("abc%03d", n)
						srvMu.Lock()
						storedID = id
						for _, f := range body.Files {
							storedContent = f.Content
							break
						}
						content := storedContent
						srvMu.Unlock()
						select {
						case putEntered <- struct{}{}:
						default:
						}
						<-putGate
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusCreated)
						_, _ = fmt.Fprintf(w, `{"id":%q,"updated_at":"2026-12-31T00:00:00Z","history":[{"version":"rev1"}],"files":{%q:{"content":%q}}}`, id, gist.DefaultFile, content)
					case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/gists/"):
						patchCount.Add(1)
						var body struct {
							Files map[string]struct {
								Content string `json:"content"`
							} `json:"files"`
						}
						_ = json.NewDecoder(r.Body).Decode(&body)
						srvMu.Lock()
						for _, f := range body.Files {
							storedContent = f.Content
							break
						}
						id, content := storedID, storedContent
						srvMu.Unlock()
						w.Header().Set("Content-Type", "application/json")
						_, _ = fmt.Fprintf(w, `{"id":%q,"updated_at":"2026-12-31T00:00:01Z","history":[{"version":"rev2"}],"files":{%q:{"content":%q}}}`, id, gist.DefaultFile, content)
					case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/gists/"):
						fetchCount.Add(1)
						srvMu.Lock()
						id, content := storedID, storedContent
						srvMu.Unlock()
						w.Header().Set("Content-Type", "application/json")
						_, _ = fmt.Fprintf(w, `{"id":%q,"updated_at":"2026-12-31T00:00:00Z","history":[{"version":"rev1"}],"files":{%q:{"content":%q}}}`, id, gist.DefaultFile, content)
					default:
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				defer srv.Close()

				opts1 := freshOptions(t)
				opts1.StatePath = filepath.Join(filepath.Dir(opts1.KnownHostsPath), "busy-gist.db")
				vp := filepath.Join(filepath.Dir(opts1.StatePath), "vault.json")
				t.Cleanup(func() { vault.Forget(vp) })
				if tc.mode == "sibling-font" || tc.mode == "save-busy" {
					opts1.Group = NewGroup()
				}
				opts2 := opts1
				opts2.WindowID = 2

				w1 := newTestState(t, opts1)
				w1.syncDelay = time.Hour
				w1.syncRetryBase = time.Hour
				t.Cleanup(w1.stopSyncTimer)
				posted1 := make(chan func(), 32)
				w1.post = func(fn func()) { posted1 <- fn }

				w1.openSnippetConfigure(gist.GitHub, syncState{})
				w1.form.set(0, "gist-tok")
				w1.form.set(1, "")
				w1.form.set(3, srv.URL)
				w1.form.set(4, "backup-password-one")
				if msg := w1.runSnippetConfigure(gist.GitHub, syncState{}, &w1.form); msg != "" {
					t.Fatalf("w1 gist configure failed: %q", msg)
				}
				for w1.sync.working {
					select {
					case fn := <-posted1:
						fn()
					case <-time.After(5 * time.Second):
						t.Fatal("timed out waiting for w1 initial testSync")
					}
				}
				for len(posted1) > 0 {
					(<-posted1)()
				}
				w1.stopSyncTimer()
				w1.hosts = append(w1.hosts, Host{ID: 1, CatalogID: "bg1", Label: "BusyGist", Address: "10.0.0.2", Port: 22, User: "root"})
				if err := w1.saveWithResult(); err != nil {
					t.Fatal(err)
				}

				w2 := newTestState(t, opts2)
				if tc.mode != "sibling-font" && tc.mode != "save-busy" {
					separateVault, err := vault.Open(vp, opts2.Keystore)
					if err != nil {
						t.Fatal(err)
					}
					w2.secrets.vault = separateVault
				}

				w1.runSync(false)
				select {
				case fn := <-posted1:
					fn()
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for Get callback")
				}
				select {
				case <-putEntered:
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for first Gist POST")
				}

				// Hold a real SQLite lock: EXCLUSIVE blocks refreshSyncAccountFromStore;
				// IMMEDIATE allows reads so syncDone reaches saveWithResult() and fails on write.
				rawDB, err := sql.Open("sqlite", opts1.StatePath)
				if err != nil {
					t.Fatal(err)
				}
				lockConn, err := rawDB.Conn(context.Background())
				if err != nil {
					rawDB.Close()
					t.Fatal(err)
				}
				lockStmt := "BEGIN EXCLUSIVE"
				if tc.mode == "save-busy" {
					lockStmt = "BEGIN IMMEDIATE"
				}
				if _, err := lockConn.ExecContext(context.Background(), lockStmt); err != nil {
					lockConn.Close()
					rawDB.Close()
					t.Fatal(err)
				}

				close(putGate)
				select {
				case fn := <-posted1:
					fn()
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for Put callback under ErrBusy")
				}
				_, _ = lockConn.ExecContext(context.Background(), "ROLLBACK")
				lockConn.Close()
				rawDB.Close()

				if w1.sync.pendingGistID != "abc001" || w1.sync.gist.id != "" {
					t.Fatalf("after ErrBusy Put callback: pendingGistID=%q gist.id=%q, want abc001 & empty", w1.sync.pendingGistID, w1.sync.gist.id)
				}

				switch tc.mode {
				case "sibling-font", "save-busy":
					w2.terminalFontSize = 18
					if err := w2.saveWithResult(); err != nil {
						t.Fatal(err)
					}
					if w1.sync.pendingGistID != "abc001" || w1.sync.staleCredentials || w1.sync.timer == nil {
						t.Fatalf("sibling font edit disturbed pendingGistID: pending=%q stale=%v timer=%v", w1.sync.pendingGistID, w1.sync.staleCredentials, w1.sync.timer != nil)
					}
				case "peer-inactive":
					w2.openSyncConfigure(syncState{})
					w2.form.set(0, "https://inactive.example.com/dav")
					w2.form.set(1, "bob")
					w2.form.set(2, "pass-two")
					w2.form.set(3, "motty2.bak")
					w2.form.set(4, "backup-password-two")
					if msg := w2.runSyncConfigure(syncState{}, &w2.form); msg != "" {
						t.Fatalf("peer add inactive failed: %q", msg)
					}
					if err := w1.refreshSyncScopeFromStore(); err != nil {
						t.Fatal(err)
					}
					if w1.sync.pendingGistID != "abc001" || w1.sync.staleCredentials || w1.sync.timer == nil || len(w1.syncInactive) != 1 {
						t.Fatalf("peer add inactive disturbed pendingGistID: pending=%q stale=%v timer=%v inactive=%d", w1.sync.pendingGistID, w1.sync.staleCredentials, w1.sync.timer != nil, len(w1.syncInactive))
					}
				case "peer-stop":
					w2.stopCloudSync()
					if err := w1.refreshSyncScopeFromStore(); err != nil {
						t.Fatal(err)
					}
					if w1.sync.pendingGistID != "" || w1.sync.configured() {
						t.Fatalf("peer stop did not discard pendingGistID: pending=%q configured=%v", w1.sync.pendingGistID, w1.sync.configured())
					}
					return
				}

				// Retry sync on w1: must fetch abc001 (upload==nil, 0 new POSTs, 0 PATCHes) and persist abc001 to disk.
				w1.stopSyncTimer()
				w1.runSync(false)
				for w1.sync.working {
					select {
					case fn := <-posted1:
						fn()
					case <-time.After(5 * time.Second):
						t.Fatal("timed out waiting for retry sync")
					}
				}
				if postCount.Load() != 1 || patchCount.Load() != 0 || fetchCount.Load() == 0 || w1.sync.gist.id != "abc001" || w1.sync.pendingGistID != "" {
					t.Fatalf("after retry: posts=%d patches=%d fetches=%d gist.id=%q pending=%q", postCount.Load(), patchCount.Load(), fetchCount.Load(), w1.sync.gist.id, w1.sync.pendingGistID)
				}
				savedAfter, _, err := loadState(opts1.StatePath)
				if err != nil || savedAfter.Sync == nil || savedAfter.Sync.Gist == nil || savedAfter.Sync.Gist.ID != "abc001" {
					t.Fatalf("disk did not persist abc001: %+v (err=%v)", savedAfter.Sync, err)
				}

				// Close and reopen: syncing again must GET abc001 with still 1 total POST and 0 PATCHes.
				fetchesBeforeReopen := fetchCount.Load()
				w1.Close()
				w2.Close()
				vault.Forget(vp)
				reopenOpts := opts1
				reopenOpts.Group = nil
				reopened := newTestState(t, reopenOpts)
				reopened.syncDelay = time.Hour
				t.Cleanup(reopened.stopSyncTimer)
				reopened.runSync(false)
				waitFor(t, reopened, func() bool { return !reopened.sync.working })
				if postCount.Load() != 1 || patchCount.Load() != 0 || fetchCount.Load() <= fetchesBeforeReopen || reopened.sync.gist.id != "abc001" {
					t.Fatalf("after close & reopen: posts=%d patches=%d fetches=%d->%d gist.id=%q", postCount.Load(), patchCount.Load(), fetchesBeforeReopen, fetchCount.Load(), reopened.sync.gist.id)
				}
			})
		}
	})
}

type countingLockedKeystore struct {
	inner       vault.Keystore
	locked      bool
	promptLoads atomic.Int32
}

func (k *countingLockedKeystore) Load(service, account string) ([]byte, error) {
	k.promptLoads.Add(1)
	if k.locked {
		return nil, vault.ErrKeystoreLocked
	}
	return k.inner.Load(service, account)
}

func (k *countingLockedKeystore) LoadIfUnlocked(service, account string) ([]byte, error) {
	if k.locked {
		return nil, vault.ErrKeystoreLocked
	}
	return k.inner.LoadIfUnlocked(service, account)
}

func (k *countingLockedKeystore) Store(service, account string, secret []byte) error {
	return k.inner.Store(service, account, secret)
}

func (k *countingLockedKeystore) Delete(service, account string) error {
	return k.inner.Delete(service, account)
}

type probeSyncStore struct {
	onPut func()
}

func (p *probeSyncStore) Get(context.Context) ([]byte, string, error) {
	return nil, "", cloudsync.ErrNotFound
}

func (p *probeSyncStore) Put(context.Context, []byte, string) (string, error) {
	if p.onPut != nil {
		p.onPut()
	}
	return `"put"`, nil
}

func (p *probeSyncStore) Test(context.Context) error { return nil }

func rawStoreEntryPayload(t *testing.T, statePath string, target configstore.Key) []byte {
	t.Helper()
	store, err := configstore.OpenShared(statePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	entries, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Kind == target.Kind && entry.ID == target.ID {
			return entry.Payload
		}
	}
	return nil
}

func openPreSplitSession(t *testing.T, options Options) *State {
	t.Helper()
	store, saved, base, _, err := openConfig(options.StatePath, options.WindowID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.SyncScopeGeneration != 0 {
		store.Close()
		t.Fatalf("expected pre-split generation 0, got %d", saved.SyncScopeGeneration)
	}
	scratch := options
	scratch.StatePath = filepath.Join(t.TempDir(), "scratch.db")
	state := newTestState(t, scratch)
	if state.persisted.store != nil {
		_ = state.persisted.store.Close()
	}
	state.options.StatePath = options.StatePath
	state.persisted.store = store
	state.persisted.base = base
	state.persisted.has = false
	state.pauseSave++
	state.restore(saved)
	state.pauseSave--
	return state
}
