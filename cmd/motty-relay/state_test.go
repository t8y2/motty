package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/configstore"
)

func newStateTestServer(t *testing.T) (*http.ServeMux, *configstore.Store) {
	t.Helper()
	store, err := configstore.Open(filepath.Join(t.TempDir(), "config.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	mux := http.NewServeMux()
	registerState(mux, store, "token")
	return mux, store
}

func stateRequest(t *testing.T, mux *http.ServeMux, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	request := httptest.NewRequest(method, target, reader)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

// TestStateMergePersistsSyncedRecords covers the browser path that lost synced
// records: a record merged from the cloud file must be written to the relay's
// collection, so another browser and later commits see it.
func TestStateMergePersistsSyncedRecords(t *testing.T) {
	mux, store := newStateTestServer(t)
	if _, err := store.Commit(configstore.Change{Put: []configstore.Entry{{Kind: "host", ID: "local", Payload: []byte(`{"name":"local"}`)}}}); err != nil {
		t.Fatal(err)
	}
	remoteStamp := configstore.Stamp(fmt.Sprintf("%012x.%04x.deadbeef", time.Now().Add(time.Hour).UnixMilli(), 0))
	response := stateRequest(t, mux, http.MethodPost, "/state/merge?token=token", stateMergeDocument{
		Records: []configstore.Record{
			{Kind: "host", ID: "synced", Stamp: remoteStamp, Payload: []byte(`{"name":"synced"}`)},
			{Kind: "host", ID: "bad", Stamp: "nonsense", Payload: []byte(`1`)},
		},
	})
	if response.Code != http.StatusOK {
		t.Fatalf("merge status %d: %s", response.Code, response.Body.String())
	}
	var reply stateMergeDocumentReply
	if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Applied) != 1 || reply.Applied[0].ID != "synced" || reply.Refused != 1 {
		t.Fatalf("merge result = %+v", reply)
	}
	ids := map[string]bool{}
	for _, record := range reply.Records {
		ids[record.ID] = true
	}
	if !ids["local"] || !ids["synced"] {
		t.Fatalf("records after merge = %v", ids)
	}
	stored, err := store.Records()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range stored {
		if record.ID == "synced" {
			found = true
			if record.Stamp != remoteStamp || string(record.Payload) != `{"name":"synced"}` {
				t.Fatalf("persisted synced record = %+v", record)
			}
		}
	}
	if !found {
		t.Fatal("merged record was not persisted on the relay")
	}
	// Another browser loading the state sees the merged record too.
	response = stateRequest(t, mux, http.MethodGet, "/state?token=token", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("state status %d", response.Code)
	}
	var state stateDocument
	if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, record := range state.Records {
		if record.ID == "synced" {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("GET /state does not include the merged record: %+v", state.Records)
	}
}

// TestStateObserveAdvancesTheRelayClock makes sure a page that observed a
// remote stamp gets a later stamp from the relay for its next edit.
func TestStateObserveAdvancesTheRelayClock(t *testing.T) {
	mux, _ := newStateTestServer(t)
	remote := configstore.Stamp(fmt.Sprintf("%012x.%04x.deadbeef", time.Now().Add(time.Hour).UnixMilli(), 0))
	response := stateRequest(t, mux, http.MethodPost, "/state/observe?token=token", stateObserveDocument{Stamps: []configstore.Stamp{remote, "nonsense"}})
	if response.Code != http.StatusNoContent {
		t.Fatalf("observe status %d: %s", response.Code, response.Body.String())
	}
	response = stateRequest(t, mux, http.MethodPost, "/state/stamp?token=token", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("stamp status %d: %s", response.Code, response.Body.String())
	}
	var reply stateStampReply
	if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Stamp <= remote {
		t.Fatalf("relay issued stamp %q, which does not outrank observed %q", reply.Stamp, remote)
	}
}

func TestStatePruneForgetsOldTombstones(t *testing.T) {
	mux, store := newStateTestServer(t)
	if _, err := store.Commit(configstore.Change{Put: []configstore.Entry{{Kind: "host", ID: "gone", Payload: []byte(`1`)}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(configstore.Change{Delete: []configstore.Key{{Kind: "host", ID: "gone"}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	response := stateRequest(t, mux, http.MethodPost, "/state/prune?token=token", statePruneDocument{KeepMillis: 1})
	if response.Code != http.StatusOK {
		t.Fatalf("prune status %d: %s", response.Code, response.Body.String())
	}
	var reply statePruneReply
	if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Pruned != 1 {
		t.Fatalf("pruned %d, want 1", reply.Pruned)
	}
	records, err := store.Records()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("records after prune = %+v", records)
	}
}

func TestStateEndpointsRequireTheToken(t *testing.T) {
	mux, _ := newStateTestServer(t)
	for _, target := range []struct{ method, path string }{
		{http.MethodGet, "/state"},
		{http.MethodPost, "/state/merge"},
		{http.MethodPost, "/state/restore"},
		{http.MethodPost, "/state/observe"},
		{http.MethodPost, "/state/prune"},
		{http.MethodPost, "/state/stamp"},
	} {
		response := stateRequest(t, mux, target.method, target.path, stateMergeDocument{})
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s %s without token = %d, want 403", target.method, target.path, response.Code)
		}
	}
}

func TestRelayRestoreKeepsPreviousDatabasesAndStopsOnSnapshotError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	store, err := configstore.Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mux := http.NewServeMux()
	registerState(mux, store, "token")
	entry := func(value string) configstore.Entry {
		return configstore.Entry{Kind: "host", ID: "one", Payload: []byte(value)}
	}
	if _, err := store.Commit(configstore.Change{Put: []configstore.Entry{entry("1")}, Local: map[string][]byte{"opaque": []byte("kept")}}); err != nil {
		t.Fatal(err)
	}
	restore := func(value string, want int) {
		t.Helper()
		response := stateRequest(t, mux, http.MethodPost, "/state/restore?token=token", configstore.ChangeDocument{Put: []configstore.Entry{entry(value)}})
		if response.Code != want {
			t.Fatalf("restore HTTP %d: %s", response.Code, response.Body.String())
		}
	}
	check := func(file, want string) {
		t.Helper()
		entries, local, err := configstore.ReadOnly(file, 1)
		if err != nil || len(entries) != 1 || string(entries[0].Payload) != want || string(local["opaque"]) != "kept" {
			t.Fatalf("reopening %s: got %v, %v, %v", file, entries, local, err)
		}
	}
	copyPath := path + ".before-restore"
	restore("2", http.StatusOK)
	check(copyPath, "1")
	restore("3", http.StatusOK)
	check(copyPath, "2")
	older, err := filepath.Glob(copyPath + ".*")
	if err != nil || len(older) != 1 {
		t.Fatalf("earlier recovery copy: %v, %v", older, err)
	}
	check(older[0], "1")
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(copyPath, 0700); err != nil {
		t.Fatal(err)
	}
	restore("4", http.StatusInternalServerError)
	entries, _, err := store.Load()
	if err != nil || len(entries) != 1 || string(entries[0].Payload) != "3" {
		t.Fatalf("snapshot failure changed live records: %v, %v", entries, err)
	}
}
