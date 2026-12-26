package configstore

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestChangeDocumentRoundTripsRecordsAndApplies(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "config.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Commit(Change{Put: []Entry{
		{Kind: "host", ID: "a", Payload: []byte(`{"name":"one","tags":["x"]}`)},
		{Kind: "host", ID: "b", Payload: []byte(`{"name":"two"}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	// A browser-style change: put, patch guarded by before/after, delete, and
	// expected guards, serialized to the relay and committed there.
	written, err := store.Commit(Change{
		Writer: "web",
		Put: []Entry{
			{Kind: "host", ID: "a", Payload: []byte(`{"name":"one","tags":["x"]}`)},
			{Kind: "host", ID: "c", Payload: []byte(`{"name":"three"}`)},
		},
		Patch: []PatchEntry{{
			Key:        Key{Kind: "host", ID: "b"},
			JSONChange: JSONChange{Before: []byte(`{"name":"two"}`), After: []byte(`{"name":"two","color":"red"}`)},
		}},
		Delete: []Key{{Kind: "host", ID: "a"}},
		Expected: map[Key][]byte{
			{Kind: "host", ID: "b"}: []byte(`{"name":"two"}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if written != 3 {
		t.Fatalf("written = %d, want 3 (put c, patch b, delete a)", written)
	}
	document, touched := RecordsOnly(Change{
		Patch: []PatchEntry{{
			Key:        Key{Kind: "host", ID: "b"},
			JSONChange: JSONChange{Before: []byte(`{"name":"two"}`), After: []byte(`{"name":"two","color":"red"}`)},
		}},
		Delete: []Key{{Kind: "host", ID: "a"}},
		Expected: map[Key][]byte{
			{Kind: "host", ID: "b"}: []byte(`{"name":"two","color":"red"}`),
		},
	})
	if !touched {
		t.Fatal("RecordsOnly called a record change local-only")
	}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ChangeDocument
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.ValidateBasic(); err != nil {
		t.Fatal(err)
	}
	entries, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var bPayload string
	for _, entry := range entries {
		if entry.Kind == "host" && entry.ID == "b" {
			bPayload = string(entry.Payload)
		}
	}
	if !sameJSON([]byte(bPayload), []byte(`{"name":"two","color":"red"}`)) {
		t.Fatalf("patched payload = %q", bPayload)
	}
	// A document whose expected version is stale conflicts, proving guards
	// survive the wire.
	decoded.Expected = []ExpectedRecord{{
		Key:     Key{Kind: "host", ID: "b"},
		Payload: []byte(`{"name":"two"}`),
	}}
	if _, err := store.Commit(decoded.Change()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale expected guard error = %v, want ErrConflict", err)
	}
	// A local-only change never produces a remote document.
	if _, touched := RecordsOnly(Change{Local: map[string][]byte{"window": []byte(`{}`)}}); touched {
		t.Fatal("a local-only change was marked for the relay")
	}
}

func TestChangeDocumentKeepsRestamp(t *testing.T) {
	change := Change{Restamp: true, Put: []Entry{put("host", "a", `{}`)}}
	document, touched := RecordsOnly(change)
	if !touched || !document.Restamp {
		t.Fatalf("document = %+v, touched=%v", document, touched)
	}
	if got := document.Change(); !got.Restamp {
		t.Fatalf("round trip lost Restamp: %+v", got)
	}
}
