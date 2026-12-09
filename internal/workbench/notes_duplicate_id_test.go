package workbench

import (
	"encoding/json"
	"testing"

	"motty/internal/configstore"
)

// legacyNoteRecord builds a note record the way an older save could: the record
// key is unique but the note inside still carries a duplicated ID.
func legacyNoteRecord(key, noteID, title, body string, ord int64) configstore.Entry {
	n := savedNote{ID: noteID, Title: title, Body: body, Revision: "rev-" + title}
	return configstore.Entry{
		Kind:    "note",
		ID:      key,
		Payload: mustNoteJSON(recordPayload{Ord: ord, Data: mustNoteJSON(n)}),
	}
}

// TestNotesDuplicateRecordIDsOpenAsDistinctNotes guards the crash behind
// issue 2673: two note records that carried one ID used to load as two notes
// with that same ID, and the notes tree panicked with "two siblings have the
// key 5 in one paint". The record key is the note's identity, so the two must
// open as distinct notes and both must keep their text.
func TestNotesDuplicateRecordIDsOpenAsDistinctNotes(t *testing.T) {
	_, options := newWorld(t)
	store, err := configstore.OpenShared(options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Commit(configstore.Change{Put: []configstore.Entry{
		legacyNoteRecord("dup", "dup", "First", "one", 1),
		legacyNoteRecord("dup#2", "dup", "Second", "two", 2),
	}}); err != nil {
		store.Close()
		t.Fatal(err)
	}
	store.Close()

	s := newTestState(t, options)
	if len(s.notes.list) != 2 {
		t.Fatalf("notes = %d, want 2: %+v", len(s.notes.list), s.notes.list)
	}
	if s.notes.list[0].ID == s.notes.list[1].ID {
		t.Fatalf("both notes kept the ID %q", s.notes.list[0].ID)
	}
	bodies := map[string]bool{}
	for _, n := range s.notes.list {
		bodies[n.Body] = true
	}
	if !bodies["one"] || !bodies["two"] {
		t.Fatalf("a note lost its text: %+v", s.notes.list)
	}
	// Opening the notes page used to panic on the duplicate key.
	s.Click(hitNotes)
	paintedTexts(s)
}

// TestNotesDuplicateIDsSaveWithDistinctIdentities checks the save side: a list
// that holds two notes with one ID is written so each record's key and the
// note's own ID agree, and a reload yields two distinct notes.
func TestNotesDuplicateIDsSaveWithDistinctIdentities(t *testing.T) {
	notes := []savedNote{
		{ID: "dup", Title: "First", Body: "one", Revision: "r1"},
		{ID: "dup", Title: "Second", Body: "two", Revision: "r2"},
	}
	entries, local, _, err := splitState(savedState{Notes: notes}, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		var payload recordPayload
		if err = json.Unmarshal(entry.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		var n savedNote
		if err = json.Unmarshal(payload.Data, &n); err != nil {
			t.Fatal(err)
		}
		if n.ID != entry.ID {
			t.Fatalf("record %q carries note ID %q", entry.ID, n.ID)
		}
		if seen[n.ID] {
			t.Fatalf("two records carry the ID %q", n.ID)
		}
		seen[n.ID] = true
	}
	db, err := decodeNoteStore(entries, local)
	if err != nil {
		t.Fatal(err)
	}
	if len(db.notes) != 2 {
		t.Fatalf("decoded %d notes, want 2", len(db.notes))
	}
	if db.notes[0].ID == db.notes[1].ID {
		t.Fatalf("decoded notes share the ID %q", db.notes[0].ID)
	}
}
