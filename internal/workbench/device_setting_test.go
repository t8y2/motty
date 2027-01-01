package workbench

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/configstore"
)

// TestSyncAccountIsStoredAsInstallationRecord guards the Docker Web fix: the
// sync service and its category selection live in the configuration store as
// installation records, so every browser that reads the relay's store gets the
// same account instead of each browser profile keeping its own.
func TestSyncAccountIsStoredAsInstallationRecord(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	state := newTestState(t, options)
	state.sync.url = "https://dav.example.com/backups"
	state.sync.user = "me"
	state.sync.path = "motty/backup.mottybak"
	state.sync.manual = true
	state.syncScope = newSyncScope([]syncCategory{syncCategoryNotes})
	state.save()
	if state.status != "" && state.status != state.messages.StatusReadyIdle {
		t.Fatalf("save status = %q", state.status)
	}

	records, err := state.store().Records()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, record := range records {
		if record.Kind == kindDeviceSetting && !record.Deleted {
			found[record.ID] = true
		}
		if record.Kind == kindSetting && deviceSettings[record.ID] {
			t.Fatalf("sync setting stored as a synced setting record: %+v", record)
		}
	}
	if !found["sync"] || !found["sync_excluded"] || !found["sync_scope_generation"] {
		t.Fatalf("installation records = %v, want sync, sync_excluded and sync_scope_generation", found)
	}

	_, local, err := state.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	var localFields map[string]json.RawMessage
	if err := json.Unmarshal(local[localKey], &localFields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sync", "sync_excluded", "sync_scope_generation"} {
		if _, present := localFields[name]; present {
			t.Fatalf("device-local state still holds %q: %s", name, local[localKey])
		}
	}

	// Another window or another browser on the same relay reads the account back.
	restarted := newTestState(t, options)
	if restarted.sync.url != state.sync.url || restarted.sync.user != "me" || restarted.sync.path != state.sync.path || !restarted.sync.manual {
		t.Fatalf("restarted sync account = %+v", restarted.sync)
	}
	if len(restarted.syncScope.excluded) != 1 || restarted.syncScope.excluded[0] != syncCategoryNotes {
		t.Fatalf("restarted sync selection = %v", restarted.syncScope.excluded)
	}
}

// TestSyncAccountStaysOutOfExchangedRecords keeps the installation records out
// of cloud sync and backup files, which go to other installations that have
// their own sync account.
func TestSyncAccountStaysOutOfExchangedRecords(t *testing.T) {
	records := []configstore.Record{
		{Kind: kindDeviceSetting, ID: "sync", Stamp: "000000000001.0000.deadbeef", Payload: []byte(`{"url":"https://dav.example.com"}`)},
		{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: []byte(`{"d":1}`)},
		{Kind: kindSetting, ID: "host_order", Stamp: "000000000001.0000.deadbeef", Payload: []byte(`{}`)},
		{Kind: "host", ID: "a", Stamp: "000000000001.0000.deadbeef", Payload: []byte(`{}`)},
	}
	scope := syncScope{}
	if scope.allowsRecord(kindDeviceSetting) {
		t.Fatal("cloud sync allows installation records")
	}
	for name, filtered := range map[string][]configstore.Record{
		"scope":  scope.filterRecords(records),
		"backup": withoutDeviceRecords(records),
	} {
		if len(filtered) != 2 {
			t.Fatalf("%s kept %d records, want 2: %+v", name, len(filtered), filtered)
		}
		for _, record := range filtered {
			if record.Kind == kindDeviceSetting {
				t.Fatalf("%s kept installation record %+v", name, record)
			}
		}
	}
}

// TestLegacyLocalSyncAccountMovesToInstallationRecord keeps an existing
// browser's saved account usable after the upgrade: the old device-local fields
// are read, then the next save moves them into installation records.
func TestLegacyLocalSyncAccountMovesToInstallationRecord(t *testing.T) {
	local, err := json.Marshal(map[string]json.RawMessage{
		"sync":          json.RawMessage(`{"url":"https://legacy.example/dav","manual":true}`),
		"sync_excluded": json.RawMessage(`["notes"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, base, err := joinState(nil, local)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Sync == nil || saved.Sync.URL != "https://legacy.example/dav" || len(saved.SyncExcluded) != 1 {
		t.Fatalf("legacy local account = %+v, excluded = %v", saved.Sync, saved.SyncExcluded)
	}
	entries, localOut, _, err := splitState(saved, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, entry := range entries {
		if entry.Kind == kindDeviceSetting {
			ids[entry.ID] = true
		}
	}
	if !ids["sync"] || !ids["sync_excluded"] {
		t.Fatalf("migrated entries = %+v", entries)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(localOut, &fields); err != nil {
		t.Fatal(err)
	}
	if _, present := fields["sync"]; present {
		t.Fatalf("local state still has sync after migration: %s", localOut)
	}
	if _, present := fields["sync_excluded"]; present {
		t.Fatalf("local state still has sync_excluded after migration: %s", localOut)
	}
}

// TestOpenConfigPublishesLegacyLocalSyncAccount opens a store whose local
// document still carries the sync account, as an upgraded browser profile does,
// and checks that opening it writes the account into installation records and
// removes it from the local document.
func TestOpenConfigPublishesLegacyLocalSyncAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	store, err := configstore.Open(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	localState, err := json.Marshal(map[string]json.RawMessage{
		"sync":          json.RawMessage(`{"url":"https://legacy.example/dav","manual":true}`),
		"sync_excluded": json.RawMessage(`["notes"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(configstore.Change{Local: map[string][]byte{localKey: localState}}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	store, saved, _, _, err := openConfig(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if saved.Sync == nil || saved.Sync.URL != "https://legacy.example/dav" || len(saved.SyncExcluded) != 1 {
		t.Fatalf("opened legacy sync account = %+v, excluded = %v", saved.Sync, saved.SyncExcluded)
	}
	records, err := store.Records()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, record := range records {
		if record.Kind == kindDeviceSetting && !record.Deleted {
			found[record.ID] = true
		}
	}
	if !found["sync"] || !found["sync_excluded"] {
		t.Fatalf("migrated records = %v", found)
	}
	_, local, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(local[localKey], &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sync", "sync_excluded"} {
		if _, present := fields[name]; present {
			t.Fatalf("local state still holds %q after migration: %s", name, local[localKey])
		}
	}
}

// TestLegacyLocalSettingsExclusionMigratesEvenWithStoreGeneration ensures that
// migrating a pre-split browser's local sync_excluded=["settings"] still
// excludes outbound-proxy even when another browser already wrote
// sync_scope_generation=1 to the shared relay store.
func TestLegacyLocalSettingsExclusionMigratesEvenWithStoreGeneration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	store, err := configstore.Open(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(configstore.Change{
		Put:   []configstore.Entry{{Kind: kindDeviceSetting, ID: "sync_scope_generation", Payload: []byte(`{"d":1}`)}},
		Local: map[string][]byte{localKey: []byte(`{"sync_excluded":["settings"]}`)},
	}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	options := freshOptions(t)
	options.StatePath = path
	state := newTestState(t, options)
	want := []syncCategory{syncCategoryOutboundProxy, syncCategorySettings}
	if !equalSyncCategories(state.syncScope.excluded, want) {
		t.Fatalf("migrated exclusions = %v, want %v", state.syncScope.excluded, want)
	}
	saved, _, err := loadState(path)
	if err != nil || !equalSyncCategories(saved.SyncExcluded, want) || saved.SyncScopeGeneration != syncScopeGeneration {
		t.Fatalf("stored exclusions = %v, generation = %d, err = %v", saved.SyncExcluded, saved.SyncScopeGeneration, err)
	}
}

func equalSyncCategories(a, b []syncCategory) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestSyncProgressDoesNotScheduleAnotherSync guards against a sync loop: each
// sync saves its new version and time in the installation record, and that
// save must not start the next sync. A change to synced content still does.
func TestSyncProgressDoesNotScheduleAnotherSync(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	state := newTestState(t, options)
	state.syncDelay = time.Hour
	t.Cleanup(state.stopSyncTimer)
	state.sync.url = "https://dav.example.com/backups"
	state.save()
	if state.sync.timer != nil {
		t.Fatal("saving the sync account and scope generation scheduled a sync")
	}

	state.sync.etag, state.sync.last = `"v2"`, time.Now()
	state.save()
	if state.sync.timer != nil {
		t.Fatal("saving the sync's own progress scheduled another sync")
	}

	state.hosts = append(state.hosts, Host{ID: state.nextHostID, CatalogID: "host_loop", Label: "loop", Address: "loop.example.com", User: "me", Port: 22})
	state.nextHostID++
	state.save()
	if state.sync.timer == nil {
		t.Fatal("a host change did not schedule a sync")
	}
}

func TestSyncScopeGenerationIncrementalSave(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	changes := changedSavedFields(savedState{}, savedState{SyncScopeGeneration: syncScopeGeneration})
	shared, handled, err := writeChangedFields(state.store(), state.base(), state.persisted.defaults, changes)
	if err != nil || !handled || shared {
		t.Fatalf("incremental generation write: handled=%v, shared=%v, err=%v", handled, shared, err)
	}
	entries, local, err := state.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Kind != kindDeviceSetting || entries[0].ID != "sync_scope_generation" {
		t.Fatalf("expected only the installation generation record, got %v", entries)
	}
	saved, _, err := joinState(entries, local[localKey])
	if err != nil || saved.SyncScopeGeneration != syncScopeGeneration {
		t.Fatalf("generation after incremental save = %d, err=%v", saved.SyncScopeGeneration, err)
	}
}
