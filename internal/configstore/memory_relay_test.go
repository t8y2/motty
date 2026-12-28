package configstore

import (
	"errors"
	"testing"
	"time"
)

// fakeWebSync stands in for the relay behind a browser store.
type fakeWebSync struct {
	records    []Record
	grants     WebGrants
	loadErr    error
	restoreErr error
	mergeDoc   []Record
	mergeReply MergeResult
	commitDoc  ChangeDocument
	committed  int
	observed   []Stamp
	pruned     int
	pruneKeep  time.Duration
	nextStamp  Stamp
	calls      map[string]int
}

func (fake *fakeWebSync) note(name string) {
	if fake.calls == nil {
		fake.calls = map[string]int{}
	}
	fake.calls[name]++
}

func (fake *fakeWebSync) Load() ([]Record, WebGrants, error) {
	fake.note("load")
	if fake.loadErr != nil {
		return nil, WebGrants{}, fake.loadErr
	}
	return append([]Record(nil), fake.records...), fake.grants, nil
}

func (fake *fakeWebSync) Commit(change ChangeDocument) (int, []Record, error) {
	fake.note("commit")
	fake.commitDoc = change
	return fake.committed, append([]Record(nil), fake.records...), nil
}

func (fake *fakeWebSync) Restore(change ChangeDocument) (int, []Record, error) {
	fake.note("restore")
	fake.commitDoc = change
	return fake.committed, append([]Record(nil), fake.records...), fake.restoreErr
}

func (fake *fakeWebSync) Merge(received []Record) (MergeResult, []Record, error) {
	fake.note("merge")
	fake.mergeDoc = append([]Record(nil), received...)
	return fake.mergeReply, append([]Record(nil), fake.records...), nil
}

func (fake *fakeWebSync) Observe(stamps []Stamp) error {
	fake.note("observe")
	fake.observed = append(fake.observed, stamps...)
	return nil
}

func (fake *fakeWebSync) Prune(keep time.Duration) (int, error) {
	fake.note("prune")
	fake.pruneKeep = keep
	return fake.pruned, nil
}

func (fake *fakeWebSync) NextStamp() (Stamp, error) {
	fake.note("nextStamps")
	return fake.nextStamp, nil
}

func openBrowserStore(t *testing.T, relay *fakeWebSync) *Store {
	t.Helper()
	mem, err := newMemoryStore(1)
	if err != nil {
		t.Fatal(err)
	}
	previous := memoryRelay
	memoryRelay = relay
	t.Cleanup(func() { memoryRelay = previous })
	return &Store{mem: mem, format: 1, now: time.Now}
}

func TestBrowserStoreLoadReadsTheRelayAgain(t *testing.T) {
	relay := &fakeWebSync{records: []Record{
		{Kind: "host", ID: "a", Stamp: Stamp("000000000000.0000.deadbeef"), Payload: []byte(`{"name":"one"}`)},
	}}
	store := openBrowserStore(t, relay)
	entries, _, err := store.Load()
	if err != nil || len(entries) != 1 || entries[0].ID != "a" {
		t.Fatalf("first load = %+v, %v", entries, err)
	}
	// Another browser commits while this page is open.
	relay.records = append(relay.records,
		Record{Kind: "host", ID: "b", Stamp: Stamp("000000000001.0000.deadbeef"), Payload: []byte(`{"name":"two"}`)})
	entries, _, err = store.Load()
	if err != nil || len(entries) != 2 || entries[1].ID != "b" {
		t.Fatalf("second load = %+v, %v", entries, err)
	}
	relay.loadErr = errors.New("relay unreachable")
	if _, _, err := store.Load(); err == nil {
		t.Fatal("load with unreachable relay succeeded")
	}
}

func TestBrowserStoreMergeGoesThroughTheRelay(t *testing.T) {
	relay := &fakeWebSync{
		records: []Record{
			{Kind: "host", ID: "local", Stamp: Stamp("000000000000.0000.deadbeef"), Payload: []byte(`1`)},
			{Kind: "host", ID: "synced", Stamp: Stamp("000000000002.0000.cafebabe"), Payload: []byte(`2`)},
		},
		mergeReply: MergeResult{
			Applied: []Record{{Kind: "host", ID: "synced", Stamp: Stamp("000000000002.0000.cafebabe"), Payload: []byte(`2`)}},
			Refused: 1,
		},
	}
	store := openBrowserStore(t, relay)
	received := []Record{{Kind: "host", ID: "synced", Stamp: Stamp("000000000002.0000.cafebabe"), Payload: []byte(`2`)}}
	result, err := store.Merge(received)
	if err != nil {
		t.Fatal(err)
	}
	if relay.calls["merge"] != 1 || len(relay.mergeDoc) != 1 || relay.mergeDoc[0].ID != "synced" {
		t.Fatalf("relay merge calls = %d, records = %+v", relay.calls["merge"], relay.mergeDoc)
	}
	if len(result.Applied) != 1 || result.Refused != 1 {
		t.Fatalf("merge result = %+v", result)
	}
	records, err := store.Records()
	if err != nil || len(records) != 2 {
		t.Fatalf("cache after merge = %+v, %v", records, err)
	}
	// A commit made after the merge sees the relay's copy when it load-refreshes.
	entries, _, err := store.Load()
	if err != nil || len(entries) != 2 {
		t.Fatalf("load after merge = %+v, %v", entries, err)
	}
}

func TestBrowserStoreCommitSendsSharedChangesToTheRelay(t *testing.T) {
	relay := &fakeWebSync{
		committed: 1,
		records:   []Record{{Kind: "host", ID: "new", Stamp: Stamp("000000000003.0000.deadbeef"), Payload: []byte(`{"name":"new"}`)}},
	}
	store := openBrowserStore(t, relay)
	written, err := store.Commit(Change{Put: []Entry{{Kind: "host", ID: "new", Payload: []byte(`{"name":"new"}`)}}})
	if err != nil || written != 1 {
		t.Fatalf("commit = %d, %v", written, err)
	}
	if relay.calls["commit"] != 1 || len(relay.commitDoc.Put) != 1 || relay.commitDoc.Put[0].ID != "new" {
		t.Fatalf("relay commit calls = %d, change = %+v", relay.calls["commit"], relay.commitDoc)
	}
	entries, _, err := store.Load()
	if err != nil || len(entries) != 1 || entries[0].ID != "new" {
		t.Fatalf("entries after commit = %+v, %v", entries, err)
	}
	// A device-local edit stays in the page and never reaches the relay.
	if _, err := store.Commit(Change{Local: map[string][]byte{"state": []byte(`{"x":1}`)}}); err != nil {
		t.Fatal(err)
	}
	if relay.calls["commit"] != 1 {
		t.Fatalf("relay commit calls after local edit = %d", relay.calls["commit"])
	}
}

func TestBrowserStoreClockAndHousekeepingGoThroughTheRelay(t *testing.T) {
	stamp := Stamp("00000000000a.0000.deadbeef")
	relay := &fakeWebSync{nextStamp: stamp, pruned: 1}
	store := openBrowserStore(t, relay)
	if err := store.Observe(stamp); err != nil {
		t.Fatal(err)
	}
	if len(relay.observed) != 1 || relay.observed[0] != stamp {
		t.Fatalf("observed by relay = %v", relay.observed)
	}
	got, err := store.NextStamp()
	if err != nil || got != stamp {
		t.Fatalf("next stamp = %q, %v", got, err)
	}
	store.mem.mu.Lock()
	store.mem.records[Key{"host", "old"}] = Record{
		Kind: "host", ID: "old", Deleted: true,
		Stamp: CutoffStamp(time.Now().Add(-100 * 24 * time.Hour)),
	}
	store.mem.mu.Unlock()
	count, err := store.Prune(90 * 24 * time.Hour)
	if err != nil || count != 1 || relay.pruneKeep != 90*24*time.Hour {
		t.Fatalf("prune = %d, relay keep = %v, %v", count, relay.pruneKeep, err)
	}
	records, _ := store.Records()
	if len(records) != 0 {
		t.Fatalf("cache after prune = %+v", records)
	}
}

func TestBrowserRestoreRequiresRelaySafetyCopy(t *testing.T) {
	relay := &fakeWebSync{restoreErr: errors.New("cannot save safety copy")}
	store := openBrowserStore(t, relay)
	change := Change{Put: []Entry{{Kind: "host", ID: "remote", Payload: []byte(`{}`)}}}
	if _, err := store.Restore(change); !errors.Is(err, relay.restoreErr) {
		t.Fatalf("restore failed to propagate the snapshot error: %v", err)
	}
	if len(relay.commitDoc.Put) != 1 || relay.calls["commit"] != 0 {
		t.Fatalf("restore did not send the replacement with the snapshot request: %+v", relay.calls)
	}
	if _, err := store.Restore(Change{}); !errors.Is(err, relay.restoreErr) {
		t.Fatalf("a secrets-only restore skipped its safety copy: %v", err)
	}
}
