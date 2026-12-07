package workbench

import (
	"fmt"
	"path/filepath"
	"testing"
)

// A catalog migrated from another tool is a working set, not damage: every
// snippet the store holds is restored, however many there are (#211, #2310).
// An entry with no name or command cannot be sent and is still dropped.
func TestSnippetsRestoreTheWholeCatalog(t *testing.T) {
	const count = 1366 // the migrated catalog reported in #2310
	state := newTestState(t, testOptions(t))
	saved := savedState{}
	for i := 0; i < count; i++ {
		saved.Snippets = append(saved.Snippets, savedSnippet{Name: fmt.Sprintf("cmd %d", i), Command: fmt.Sprintf("echo %d", i)})
	}
	saved.Snippets = append(saved.Snippets, savedSnippet{Command: "echo nameless"})
	state.restoreTerminalTools(saved)
	if got := len(state.snippets.list); got != count {
		t.Fatalf("restored %d snippets, want all %d", got, count)
	}
	if got, want := state.snippets.list[count-1].Name, fmt.Sprintf("cmd %d", count-1); got != want {
		t.Fatalf("last snippet is %q, want %q", got, want)
	}
}

// The save after opening a migrated catalog must write the whole list back, not
// delete the records a restore did not load: each snippet is a record of its own,
// so reopening the store has to find every one.
func TestSavingAMigratedCatalogKeepsEverySnippet(t *testing.T) {
	const count = 1366 // the migrated catalog reported in #2310
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")

	migrated := savedState{}
	for i := 0; i < count; i++ {
		migrated.Snippets = append(migrated.Snippets, savedSnippet{Name: fmt.Sprintf("cmd %d", i), Command: fmt.Sprintf("echo %d", i)})
	}
	if err := saveState(options.StatePath, migrated); err != nil {
		t.Fatal(err)
	}

	state := newTestState(t, options)
	if got := len(state.snippets.list); got != count {
		t.Fatalf("opening the catalog restored %d snippets, want %d", got, count)
	}
	state.save()

	saved, _, err := loadState(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(saved.Snippets); got != count {
		t.Fatalf("the store holds %d snippets after a save, want %d", got, count)
	}
}
