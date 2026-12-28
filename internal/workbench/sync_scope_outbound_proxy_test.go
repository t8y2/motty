package workbench

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"motty/internal/backup"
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

	t.Run("failed-toggle-conflict-keeps-refreshed-store-scope", func(t *testing.T) {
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
		// Session B tries to re-enable Outbound proxy against a stale base:
		// save fails with conflict, and B's in-memory scope must match the
		// refreshed store scope rather than inverting it back to allowed.
		if sessionB.toggleSyncCategory(syncCategoryOutboundProxy) {
			t.Fatal("expected concurrent sync_excluded edit to report conflict")
		}
		want := []syncCategory{syncCategoryNotes, syncCategoryOutboundProxy}
		if !slices.Equal(sessionB.syncScope.excluded, want) {
			t.Fatalf("session B exclusions after failed toggle = %v, want %v", sessionB.syncScope.excluded, want)
		}
		// A subsequent unrelated save on B must preserve A's stored exclusions.
		sessionB.hosts = append(sessionB.hosts, Host{ID: 1, CatalogID: "h1", Label: "H1", Address: "one.example", User: "root", Port: 22})
		if err := sessionB.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		saved, _, err := loadState(optionsA.StatePath)
		if err != nil || !slices.Equal(saved.SyncExcluded, want) {
			t.Fatalf("stored exclusions after B host save = %v (err=%v), want %v", saved.SyncExcluded, err, want)
		}
	})
}
