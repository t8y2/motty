package workbench

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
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
		if sessionB.sync.err != "" {
			t.Fatalf("finishSyncRestore failed: %s", sessionB.sync.err)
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
		sessionA.switchSync(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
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
		if sessionB.status != sessionB.messages.Tools.SyncRestoreChanged {
			t.Fatalf("stale restore status = %q, want %q", sessionB.status, sessionB.messages.Tools.SyncRestoreChanged)
		}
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
		handler := desktopSettingsWithApprover(sessionB, nil, nil, true, false, approve)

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
		sessionA.switchSync(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := sessionA.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		// B's delayed Service 1 download finishes without any prior conflict on B.
		sessionB.finishSyncRestore(restoreEpoch, *cloud, `"v1"`, nil, false, backup.Document{})
		if sessionB.status != sessionB.messages.Tools.SyncRestoreChanged {
			t.Fatalf("delayed restore status = %q, want %q", sessionB.status, sessionB.messages.Tools.SyncRestoreChanged)
		}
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
		sessionA2.switchSync(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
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
		sessionA3.switchSync(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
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
		sessionA4.switchSync(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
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
		// then stale A switches to Service 2 and saves. Service 2 must not inherit
		// Service 1's ETag or LastSync in memory or on disk.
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
		sessionA5.switchSync(syncState{kind: syncWebDAV, url: "https://two.example.com/dav", user: "bob", path: "motty.bak"})
		if err := sessionA5.saveWithResult(); err != nil {
			t.Fatal(err)
		}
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
		desktopHandler := desktopSettingsWithApprover(session, nil, nil, true, false, approve)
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
