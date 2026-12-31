package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
)

func TestLinkTextNotes(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, ext := range []string{"md", "markdown", "txt", "json", "xml", "config"} {
		path := filepath.Join(dir, "sample."+ext)
		if err := os.WriteFile(path, []byte("\ufeffhello\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	options := freshOptions(t)
	options.OpenFiles = func(opts app.OpenFileOptions) ([]string, error) {
		if !opts.AllowMultiple || len(opts.Filters) == 0 {
			t.Fatal("expected a multi-file picker with a text file filter")
		}
		for _, path := range paths {
			if !slices.Contains(strings.Split(opts.Filters[0].Pattern, ";"), "*"+filepath.Ext(path)) {
				t.Errorf("filter %q omits %s", opts.Filters[0].Pattern, path)
			}
		}
		return paths, nil
	}
	state := newTestState(t, options)
	state.linkNotes()
	if len(state.notes.list) != len(paths) {
		t.Fatalf("linked %d notes, want %d: %s", len(state.notes.list), len(paths), state.notes.error)
	}
	for _, path := range paths {
		id := state.noteLinkedTo(path)
		if id == "" || state.noteMemoryBody(id) != "hello\r\n" {
			t.Fatalf("missing linked text for %s", path)
		}
		note := state.notes.list[state.noteIndex(id)]
		note.Body = "edited\r\n"
		state.noteLinkWrite(note)
		if data, err := os.ReadFile(path); err != nil || string(data) != "\ufeffedited\r\n" {
			t.Errorf("saved %s = %q, %v", path, data, err)
		}
	}

	id := state.noteLinkedTo(paths[2])
	renamed := filepath.Join(dir, "renamed")
	if err := os.Rename(paths[2], renamed); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(opts app.OpenFileOptions) ([]string, error) {
		if len(opts.Filters) != 0 {
			t.Fatal("locating a renamed file must still allow any extension")
		}
		return []string{renamed}, nil
	}
	state.noteLinkLocate(id)
	if state.noteLinkPath(id) != renamed {
		t.Fatal("could not locate the renamed file")
	}
}

func TestLinkedTextPreservesLineEndingsOnEnter(t *testing.T) {
	for _, tc := range []struct {
		name, original, saved string
	}{
		{"uniform CRLF", "\ufeffone=1\r\ntwo=2\r\n", "\ufeff\r\none=1\r\ntwo=2\r\n"},
		{"mixed", "\ufeffone=1\r\ntwo=2\nthree=3\r\n", "\ufeff\none=1\r\ntwo=2\nthree=3\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.config")
			if err := os.WriteFile(path, []byte(tc.original), 0600); err != nil {
				t.Fatal(err)
			}
			state := newTestState(t, freshOptions(t))
			state.setActiveSection(sectionNotes)
			if !state.linkNotePaths([]string{path}) {
				t.Fatal(state.notes.error)
			}
			input := state.NotesInput(app.TextInputContext{ID: hitNoteBody})
			if input == nil {
				t.Fatal("linked file has no source input")
			}
			for _, event := range []app.TextEvent{
				{Kind: app.TextSetSelection, Selection: app.TextRange{}},
				{Kind: app.TextCommandEvent, Command: app.TextInsertNewline},
			} {
				if _, err := input.OnEvent(event); err != nil {
					t.Fatal(err)
				}
			}
			state.save()
			got, err := os.ReadFile(path)
			if err != nil || string(got) != tc.saved {
				t.Fatalf("saved file = %q, %v; want %q", got, err, tc.saved)
			}
			if id := state.noteLinkedTo(path); state.noteMemoryBody(id) != strings.TrimPrefix(tc.saved, "\ufeff") {
				t.Fatal("file and note have different saved contents")
			}
			if state.notes.noteDraft.changed() {
				t.Fatal("successful save left the editor dirty")
			}
		})
	}
}

func TestLinkedTextSourceMode(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setActiveSection(sectionNotes)
	n := &state.notes
	n.view.mode = notePreview
	for ext, want := range map[string]string{"txt": "txt", "JSON": "json", "xml": "xml", "config": "ini", "md": "markdown", "markdown": "markdown"} {
		path := filepath.Join(t.TempDir(), "sample."+ext)
		if err := os.WriteFile(path, []byte("{\"name\": \"**text**\"}"), 0600); err != nil {
			t.Fatal(err)
		}
		if !state.linkNotePaths([]string{path}) {
			t.Fatal(n.error)
		}
		if got := n.sourceLanguage(); got != want {
			t.Errorf("%s language = %q, want %q", ext, got, want)
		}
		if want == "markdown" {
			if n.displayMode() != notePreview {
				t.Error("lost Markdown preview preference")
			}
			continue
		}
		if n.displayMode() != noteSource {
			t.Errorf("expected source for %s", ext)
		}
		before := n.body.String()
		state.formatNote(1)
		if n.body.String() != before {
			t.Errorf("formatted a %s file as Markdown", ext)
		}
		canvas, _ := paintedTexts(state)
		found := false
		for _, hit := range canvas.Hits() {
			if hit.ID == hitNoteBody {
				found = true
			}
			if _, ok := hit.ID.In(hitNoteFormats); ok {
				t.Errorf("Markdown formatting shown for %s", ext)
			}
			if _, ok := hit.ID.In(hitNoteModes); ok {
				t.Errorf("Markdown mode switch shown for %s", ext)
			}
		}
		if !found {
			t.Errorf("missing source editor for %s", ext)
		}
	}
}
