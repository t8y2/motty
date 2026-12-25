package workbench

import (
	"context"
	"fmt"
	"testing"
	"time"

	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/i18n"
)

type versionStore struct {
	data       []byte
	versions   []cloudsync.Version
	putVersion []struct {
		when time.Time
		data []byte
	}
}

func (store *versionStore) Test(context.Context) error { return nil }
func (store *versionStore) Get(context.Context) ([]byte, string, error) {
	if store.data == nil {
		return nil, "", cloudsync.ErrNotFound
	}
	return store.data, `"v1"`, nil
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
