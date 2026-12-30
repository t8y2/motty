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
