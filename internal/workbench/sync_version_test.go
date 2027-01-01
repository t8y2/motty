package workbench

import (
	"context"
	"fmt"
	"testing"
	"time"

	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/i18n"
	"motty/internal/vault"
)

type versionStore struct {
	data       []byte
	latest     []byte
	versions   []cloudsync.Version
	putVersion []struct {
		when time.Time
		data []byte
	}
	pruned []int
}

func (store *versionStore) Test(context.Context) error { return nil }
func (store *versionStore) Get(context.Context) ([]byte, string, error) {
	data := store.data
	if store.latest != nil {
		data = store.latest
	}
	if data == nil {
		return nil, "", cloudsync.ErrNotFound
	}
	return data, `"v1"`, nil
}
func (store *versionStore) Put(_ context.Context, data []byte, _ string) (string, error) {
	store.data = data
	return `"v2"`, nil
}
func (store *versionStore) PutVersion(_ context.Context, when time.Time, data []byte) error {
	store.putVersion = append(store.putVersion, struct {
		when time.Time
		data []byte
	}{when, data})
	return nil
}
func (store *versionStore) Versions(context.Context) ([]cloudsync.Version, error) {
	return store.versions, nil
}
func (store *versionStore) PruneVersions(_ context.Context, keep int) error {
	store.pruned = append(store.pruned, keep)
	return nil
}
func (store *versionStore) GetVersion(_ context.Context, id string) ([]byte, error) {
	for _, version := range store.versions {
		if version.ID == id {
			return store.data, nil
		}
	}
	return nil, cloudsync.ErrNotFound
}

type plainStore struct{}

func (store *plainStore) Test(context.Context) error { return nil }
func (store *plainStore) Get(context.Context) ([]byte, string, error) {
	return nil, "", cloudsync.ErrNotFound
}
func (store *plainStore) Put(context.Context, []byte, string) (string, error) { return "", nil }

// archivePrevious keeps the replaced copy when the service can keep one, and
// otherwise leaves the sync's old behaviour alone.
func TestArchivePreviousKeepsTheReplacedBackup(t *testing.T) {
	ctx := context.Background()
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	store := &versionStore{}
	archivePrevious(ctx, store, when, []byte("old"))
	if len(store.putVersion) != 1 || string(store.putVersion[0].data) != "old" || !store.putVersion[0].when.Equal(when) {
		t.Fatalf("archived = %+v", store.putVersion)
	}
	archivePrevious(ctx, store, when, nil)
	if len(store.putVersion) != 1 {
		t.Fatal("an empty previous backup was archived")
	}
	archivePrevious(ctx, &plainStore{}, when, []byte("old"))
}

func TestRestoreVersionChoicesPutTheNewestBackupFirst(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	newest := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	older := time.Date(2026, 12, 24, 9, 1, 2, 0, time.UTC)
	versions := []cloudsync.Version{{ID: "new", When: newest}, {ID: "old", When: older}}
	choices := state.restoreVersionChoices(versions)
	if len(choices) != 3 {
		t.Fatalf("choices = %+v", choices)
	}
	if choices[0].label != state.messages.Tools.SyncRestoreLatest || choices[0].id != "" {
		t.Fatalf("newest backup row = %+v", choices[0])
	}
	if choices[1].id != "new" || choices[1].label != newest.Local().Format("2006-01-02 15:04:05") {
		t.Fatalf("newest version row = %+v", choices[1])
	}
	if choices[2].id != "old" || choices[2].label != older.Local().Format("2006-01-02 15:04:05") {
		t.Fatalf("older version row = %+v", choices[2])
	}

	state.openSyncRestoreDialog(&versionStore{versions: versions}, "backup password", state.syncEpoch, versions)
	if state.form.count != 1 || state.form.fields[0].label != state.messages.Tools.SyncRestoreVersion {
		t.Fatalf("form = %+v", state.form)
	}
	if got := state.form.value(0); got != choices[0].label {
		t.Fatalf("initial version = %q, want %q", got, choices[0].label)
	}
	state.form.set(0, "not a listed backup")
	if message := state.form.run(state, &state.form); message != state.messages.Tools.SyncRestoreVersionInvalid {
		t.Fatalf("unlisted version message = %q", message)
	}
}

// A restore of a selected older copy goes through the same download, decrypt
// and apply path as the newest backup.
func TestRestoreFromAVersionCopy(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	sealed, err := backup.Seal(backup.Document{Format: configFormat}, "backup password")
	if err != nil {
		t.Fatal(err)
	}
	version := cloudsync.Version{ID: "old", When: time.Date(2026, 12, 24, 9, 1, 2, 0, time.UTC)}
	store := &versionStore{data: sealed, versions: []cloudsync.Version{version}}
	if message := state.runSyncRestore(store, "backup password", state.syncEpoch, version.ID); message != "" {
		t.Fatalf("runSyncRestore = %q", message)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		state.drainAI()
		if !state.sync.working {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the restore did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	want := fmt.Sprintf(state.messages.Tools.BackupRestoredFmt, len(state.hosts))
	if state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}
}

// Restoring an older snapshot must make that snapshot newer than the server's
// latest, so the next sync does not merge the newer server value back over it.
func TestRestoredOldVersionWinsTheNextMerge(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	if state.secrets.vault == nil {
		t.Fatal("the test state has no vault")
	}
	name := hostSecretName("version-test", hostPasswordPart)
	if err := state.secrets.vault.Set(name, "new"); err != nil {
		t.Fatal(err)
	}
	exported, err := state.secrets.vault.Export()
	if err != nil {
		t.Fatal(err)
	}
	var serverStamp string
	for _, secret := range exported {
		if secret.Name == name {
			serverStamp = secret.Stamp
		}
	}
	if serverStamp == "" {
		t.Fatal("the server value has no stamp")
	}
	old := backup.Document{Format: configFormat, Secrets: []vault.Secret{{Name: name, Value: "old"}}}
	if _, err := state.applyBackupScopeRestamp(old, syncScope{}, true); err != nil {
		t.Fatal(err)
	}
	if got, found, err := state.secrets.vault.Get(name); err != nil || !found || got != "old" {
		t.Fatalf("restored secret = %q, %v, found=%v", got, err, found)
	}
	exported, err = state.secrets.vault.Export()
	if err != nil {
		t.Fatal(err)
	}
	var restoredStamp string
	for _, secret := range exported {
		if secret.Name == name {
			restoredStamp = secret.Stamp
		}
	}
	if restoredStamp <= serverStamp {
		t.Fatalf("restored stamp %q did not pass the server's %q", restoredStamp, serverStamp)
	}
	remote := backup.Document{Format: configFormat, Secrets: []vault.Secret{{Name: name, Value: "new", Stamp: serverStamp}}}
	upload, err := state.mergeRemote(remote, false)
	if err != nil {
		t.Fatal(err)
	}
	if upload == nil {
		t.Fatal("the next merge saw nothing to upload; the newer server value was not replaced")
	}
	var uploaded string
	for _, secret := range upload.Secrets {
		if secret.Name == name {
			uploaded = secret.Value
		}
	}
	if uploaded != "old" {
		t.Fatalf("the next merge would upload %q, want the restored old value", uploaded)
	}
}

// The real restore path must move the clock past a server backup stamped after
// this computer's clock, then stamp the old snapshot later still.
func TestOldVersionRestoreOutranksNewerServerBackup(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	password := "backup password"
	name := hostSecretName("version-test", hostPasswordPart)
	old := backup.Document{Format: configFormat, Secrets: []vault.Secret{{Name: name, Value: "old"}}}
	oldSealed, err := backup.Seal(old, password)
	if err != nil {
		t.Fatal(err)
	}
	future := fmt.Sprintf("%012x.%04x.%s", time.Now().Add(time.Hour).UnixMilli(), 0, "deadbeef")
	latest := backup.Document{Format: configFormat, Secrets: []vault.Secret{{Name: name, Value: "new", Stamp: future}}}
	latestSealed, err := backup.Seal(latest, password)
	if err != nil {
		t.Fatal(err)
	}
	store := &versionStore{data: oldSealed, latest: latestSealed, versions: []cloudsync.Version{{ID: "old", When: time.Now()}}}
	if message := state.runSyncRestore(store, password, state.syncEpoch, "old"); message != "" {
		t.Fatalf("runSyncRestore = %q", message)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		state.drainAI()
		if !state.sync.working {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the restore did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got, found, err := state.secrets.vault.Get(name); err != nil || !found || got != "old" {
		t.Fatalf("restored secret = %q, %v, found=%v", got, err, found)
	}
	upload, err := state.mergeRemote(latest, false)
	if err != nil {
		t.Fatal(err)
	}
	if upload == nil {
		t.Fatal("the newer server value was not replaced")
	}
	for _, secret := range upload.Secrets {
		if secret.Name == name && secret.Value != "old" {
			t.Fatalf("the next merge uploaded %q, want old", secret.Value)
		}
	}
}

// A deletion in the selected snapshot must also outrank a live value that was
// recreated on the server after that snapshot.
func TestOldVersionRestoreKeepsSnapshotTombstone(t *testing.T) {
	state := newTestState(t, testOptions(t))
	password := "backup password"
	name := hostSecretName("version-delete-test", hostPasswordPart)
	old := backup.Document{Format: configFormat, Secrets: []vault.Secret{{Name: name, Deleted: true}}}
	oldSealed, err := backup.Seal(old, password)
	if err != nil {
		t.Fatal(err)
	}
	future := fmt.Sprintf("%012x.%04x.%s", time.Now().Add(time.Hour).UnixMilli(), 0, "deadbeef")
	latest := backup.Document{Format: configFormat, Secrets: []vault.Secret{{Name: name, Value: "new", Stamp: future}}}
	latestSealed, err := backup.Seal(latest, password)
	if err != nil {
		t.Fatal(err)
	}
	store := &versionStore{data: oldSealed, latest: latestSealed, versions: []cloudsync.Version{{ID: "old", When: time.Now()}}}
	if message := state.runSyncRestore(store, password, state.syncEpoch, "old"); message != "" {
		t.Fatalf("runSyncRestore = %q", message)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		state.drainAI()
		if !state.sync.working {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the restore did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, found, err := state.secrets.vault.Get(name); err != nil || found {
		t.Fatalf("the restored tombstone is live: found=%v, err=%v", found, err)
	}
	upload, err := state.mergeRemote(latest, false)
	if err != nil {
		t.Fatal(err)
	}
	if upload == nil {
		t.Fatal("the recreated server value was not marked for replacement")
	}
	found := false
	for _, secret := range upload.Secrets {
		if secret.Name == name {
			found = true
			if !secret.Deleted {
				t.Fatalf("the next merge uploaded a live value for %q", name)
			}
		}
	}
	if !found {
		t.Fatalf("the next merge did not carry the restored tombstone")
	}
}

// Pruning keeps the count the user chose: ten until they change it, and the
// stored count after, both for the running window and after a restart.
func TestSyncPrunesVersionsWithTheConfiguredCount(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.sync.url = "https://dav.example.invalid/backups"

	runRound := func(store *versionStore) {
		t.Helper()
		state.sync.working = true
		state.syncMerge(store, "backup password", 1, state.syncGeneration, backup.Document{}, "", true, nil, nil)
		deadline := time.Now().Add(3 * time.Second)
		for {
			state.drainAI()
			if !state.sync.working {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the sync did not finish")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	store := &versionStore{}
	runRound(store)
	if len(store.pruned) != 1 || store.pruned[0] != versionKeep {
		t.Fatalf("pruned with %v, want the default %d", store.pruned, versionKeep)
	}

	if !state.setSyncKeepVersions(4) || state.syncKeepCount() != 4 {
		t.Fatalf("stored keep = %d, want 4", state.syncKeepCount())
	}
	store = &versionStore{}
	runRound(store)
	if len(store.pruned) != 1 || store.pruned[0] != 4 {
		t.Fatalf("pruned with %v, want 4", store.pruned)
	}

	restarted := newTestState(t, options)
	if got := restarted.syncKeepCount(); got != 4 {
		t.Fatalf("keep after restart = %d, want 4", got)
	}
}

// The stepper clamps typed and stepped counts to the bounds the sync service
// supports, and a stored count outside them falls back to the default.
func TestSyncKeepCountStaysWithinBounds(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if got := state.syncKeepCount(); got != versionKeep {
		t.Fatalf("default keep = %d, want %d", got, versionKeep)
	}
	state.setSyncKeepVersions(0)
	if got := state.syncKeepCount(); got != minVersionKeep {
		t.Fatalf("keep after storing 0 = %d, want %d", got, minVersionKeep)
	}
	state.setSyncKeepVersions(maxVersionKeep + 50)
	if got := state.syncKeepCount(); got != maxVersionKeep {
		t.Fatalf("keep after storing %d = %d, want %d", maxVersionKeep+50, got, maxVersionKeep)
	}
	state.syncKeepVersions = maxVersionKeep + 50
	if got := state.syncKeepCount(); got != versionKeep {
		t.Fatalf("damaged stored keep = %d, want the default %d", got, versionKeep)
	}
}
