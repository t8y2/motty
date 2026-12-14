package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// A snippet's shortcut belongs to the snippet: another computer that receives
// the snippet through cloud sync must be able to press the same key.
func TestASnippetShortcutReachesAnotherComputerThroughSync(t *testing.T) {
	server, _ := newFakeDAV(t)
	first, _, _ := backupTestState(t)
	second, _, _ := backupTestState(t)
	configureSync(t, first, server)
	configureSync(t, second, server)
	done := first.messages.Tools.SyncDone

	chord := keymap.Chord{Key: gfx.KeyF5}
	first.snippets.list = []snippet{{Name: "Restart nginx", Command: "systemctl restart nginx", Shortcut: chord}}
	first.refreshSnippets()
	first.save()
	syncAndWait(t, first, hitSyncNow, done)
	syncAndWait(t, second, hitSyncNow, done)

	if len(second.snippets.list) != 1 || second.snippets.list[0].Name != "Restart nginx" {
		t.Fatalf("snippets on the second computer: %+v", second.snippets.list)
	}
	if got := second.snippets.list[0].Shortcut; got != chord {
		t.Fatalf("shortcut on the second computer = %+v, want %+v", got, chord)
	}
}

// A shortcut's primary modifier is read as the primary key of the computer
// that reads it; every other modifier stays the key it was.
func TestASavedSnippetShortcutBindsTheReadersPrimaryKey(t *testing.T) {
	state, _, _ := backupTestState(t)
	alt := gfx.ModifierAlt
	saved := state.snapshot()
	saved.Snippets = []savedSnippet{
		{Name: "Deploy", Command: "deploy.sh", Shortcut: "1", ShortcutModifiers: uint8(alt), ShortcutPrimary: true},
		{Name: "Build", Command: "make", Shortcut: "f5", ShortcutModifiers: uint8(alt), ShortcutPrimary: true},
	}
	saved.SnippetShortcuts = nil
	state.restoreSettings(saved)
	if len(state.snippets.list) != 2 {
		t.Fatalf("snippets = %+v", state.snippets.list)
	}
	want := []keymap.Chord{{Modifiers: keymap.Primary | alt, Char: '1'}, {Modifiers: keymap.Primary | alt, Key: gfx.KeyF5}}
	for index := range want {
		if got := state.snippets.list[index].Shortcut; got != want[index] {
			t.Fatalf("snippet %d shortcut = %+v, want %+v", index, got, want[index])
		}
	}
	// Saved again it is the same portable record, not this platform's key.
	again := state.snapshot()
	for index := range want {
		if got, ok := again.Snippets[index].shortcut(); !ok || got != want[index] || again.Snippets[index].ShortcutModifiers != saved.Snippets[index].ShortcutModifiers || again.Snippets[index].ShortcutPrimary != saved.Snippets[index].ShortcutPrimary {
			t.Fatalf("snippet %d saved back as %+v", index, again.Snippets[index])
		}
	}
}

// A shortcut kept on this device by a build before it traveled with the
// snippet moves into the snippet, and so into what is synced.
func TestAShortcutKeptOnThisDeviceMovesIntoTheSnippet(t *testing.T) {
	state, _, _ := backupTestState(t)
	chord := keymap.Chord{Key: gfx.KeyF6}
	saved := state.snapshot()
	saved.Snippets = []savedSnippet{{Name: "Deploy", Command: "deploy.sh"}}
	saved.SnippetShortcuts = []savedSnippetKey{{Name: "Deploy", Key: chord.Name(), Modifiers: uint8(chord.Modifiers)}}
	state.restoreSettings(saved)
	state.save()
	if got := state.snapshot(); got.Snippets[0].Shortcut != chord.Name() || len(got.SnippetShortcuts) != 0 {
		t.Fatalf("saved snippet = %+v, device shortcuts = %+v", got.Snippets, got.SnippetShortcuts)
	}
}

// A file backup is the other way a snippet travels; its shortcut goes with it.
func TestABackupFileCarriesASnippetShortcut(t *testing.T) {
	source, _, file := backupTestState(t)
	chord := keymap.Chord{Key: gfx.KeyF5}
	source.snippets.list = []snippet{{Name: "Restart nginx", Command: "systemctl restart nginx", Shortcut: chord}}
	source.refreshSnippets()
	source.save()
	exportBackup(t, source)

	_, options := newWorld(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	target := newTestState(t, options)
	target.activeSection, target.settingsCategory = sectionSettings, settingsBackup
	target.Click(hitBackupRestore)
	fillForm(target, testBackupPassword)
	target.Click(hitFormSubmit)
	if target.modal != modalNone {
		t.Fatalf("restore refused: %q", target.form.dialogError)
	}
	if len(target.snippets.list) != 1 {
		t.Fatalf("restored snippets = %+v", target.snippets.list)
	}
	if got := target.snippets.list[0].Shortcut; got != chord {
		t.Fatalf("restored shortcut = %+v, want %+v", got, chord)
	}
}
