package configstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestWebGrantsRelayOwnsScopeNotWindowState(t *testing.T) {
	relay := &fakeWebSync{grants: WebGrants{Hosts: []string{"a"}}}
	browser := openBrowserStore(t, relay)
	browser.mem.locals["state"] = []byte(`{"agent_hosts":["old"],"workspace":"private"}`)
	_, local, err := browser.Load()
	if err != nil || !bytes.Contains(local["state"], []byte(`"a"`)) || bytes.Contains(local["state"], []byte("old")) {
		t.Fatalf("load: %s %v", local, err)
	}
	after := []byte(`{"workspace":"private","agent_host_mode":"none"}`)
	_, err = browser.Commit(Change{LocalPatch: map[string]JSONChange{"state": {Before: local["state"], After: after}}})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(relay.commitDoc)
	if err != nil || bytes.Contains(wire, []byte("private")) || relay.commitDoc.Grants == nil || relay.commitDoc.Grants.After.Mode != "none" {
		t.Fatalf("commit: %s %v", wire, err)
	}
}

func TestWebGrantsStaleCommitAndRelativePath(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := Open("config.db", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	grant := WebGrants{Hosts: []string{"a"}}
	doc := ChangeDocument{Grants: &WebGrantsChange{After: grant}}
	if err := doc.ValidateBasic(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Commit(doc.Change()); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadLocal(t.Context(), "config.db", 1, WebGrantsKey)
	if err != nil || !bytes.Equal(raw, grant.encoded()) {
		t.Fatalf("relative path: %s %v", raw, err)
	}
	revoke := ChangeDocument{Grants: &WebGrantsChange{Before: grant}}
	if _, err = db.Commit(revoke.Change()); err != nil {
		t.Fatal(err)
	}
	stale := ChangeDocument{Grants: &WebGrantsChange{Before: grant, After: WebGrants{Hosts: []string{"a", "b"}}}}
	if _, err = db.Commit(stale.Change()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale change: %v", err)
	}
	got, err := db.WebGrants(t.Context())
	if err != nil || len(got.Hosts) != 0 {
		t.Fatalf("regranted: %+v %v", got, err)
	}
}
