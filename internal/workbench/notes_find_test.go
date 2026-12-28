package workbench

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui/codeeditor"
)

func noteFindParts(t *testing.T, n *notesUI) gfx.Scope {
	t.Helper()
	parts := n.editing.bar.Parts()
	if parts.At(codeeditor.PartFind).IsZero() || parts.At(codeeditor.PartReplaceAll).IsZero() {
		t.Fatal("the notes find bar declared no parts")
	}
	return parts
}

func openNoteReplace(t *testing.T, driver *app.Driver) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		if _, err := driver.ShortcutChord(gfx.ModifierMeta|gfx.ModifierAlt, 'f'); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := driver.ShortcutChord(gfx.ModifierControl, 'h'); err != nil {
		t.Fatal(err)
	}
}

func selectedNoteText(editor *text.Editor) string {
	value := []rune(editor.String())
	selection := editor.Selection()
	start, end := min(selection.Start, selection.End), max(selection.Start, selection.End)
	return string(value[start:end])
}

// Ctrl/Command+F opens the find bar in the library, Enter steps through
// matches, Ctrl+H (or Command+Option+F) reveals replacement, Enter replaces
// the current match, Replace All writes the shared draft, and Escape returns
// the keyboard to the note.
func TestNotesFindReplaceBar(t *testing.T) {
	state, driver, n := newLibrarySelectionState(t)
	state.notes.list[0].Body = "alpha beta alpha gamma alpha"
	clickNoteRow(t, driver, n, "note-a")
	if got := driver.Snapshot().Focused; got != hitNoteBody {
		t.Fatalf("focus after choosing a note = %v, want the source editor %v", got, hitNoteBody)
	}

	if _, err := driver.ShortcutChord(keymap.Primary, 'f'); err != nil {
		t.Fatal(err)
	}
	if !n.editing.findOpen {
		t.Fatal("find in note did not open")
	}
	parts := noteFindParts(t, n)
	if got := driver.Snapshot().Focused; got != parts.At(codeeditor.PartFind) {
		t.Fatalf("focus after opening find = %v, want the query field %v", got, parts.At(codeeditor.PartFind))
	}
	if err := driver.Type("alpha"); err != nil {
		t.Fatal(err)
	}
	if got := n.editing.find.Query.String(); got != "alpha" {
		t.Fatalf("query = %q, want alpha", got)
	}
	if got := selectedNoteText(&n.body); got != "alpha" {
		t.Fatalf("first match selected %q, want alpha", got)
	}
	if _, total := n.editing.find.Position(&n.body); total != 3 {
		t.Fatalf("matches = %d, want 3", total)
	}
	first := n.body.Selection()
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	second := n.body.Selection()
	if got := selectedNoteText(&n.body); got != "alpha" {
		t.Fatalf("second match selected %q, want alpha", got)
	}
	if min(second.Start, second.End) == min(first.Start, first.End) {
		t.Fatal("Enter in the query field did not move to the next match")
	}

	openNoteReplace(t, driver)
	if !n.editing.replacing {
		t.Fatal("replacement row did not open")
	}
	replacement := hitOf(t, driver, parts.At(codeeditor.PartReplacement))
	clickSidebarHit(t, driver, replacement)
	if got := driver.Snapshot().Focused; got != parts.At(codeeditor.PartReplacement) {
		t.Fatalf("focus after clicking replacement = %v, want %v", got, parts.At(codeeditor.PartReplacement))
	}
	if err := driver.Type("omega"); err != nil {
		t.Fatal(err)
	}
	if got := n.editing.find.Replacement.String(); got != "omega" {
		t.Fatalf("replacement = %q, want omega", got)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if got, want := n.body.String(), "alpha beta omega gamma alpha"; got != want {
		t.Fatalf("body after replacing one = %q, want %q", got, want)
	}

	clickSidebarHit(t, driver, hitOf(t, driver, parts.At(codeeditor.PartReplaceAll)))
	if got, want := n.body.String(), "omega beta omega gamma omega"; got != want {
		t.Fatalf("body after replacing all = %q, want %q", got, want)
	}
	if got, want := n.editing.bar.Snapshot.Status, fmt.Sprintf(state.messages.CodeEditor.FindReplacedFmt, 2); got != want {
		t.Fatalf("replace status = %q, want %q", got, want)
	}
	if !state.flushNoteDraft() {
		t.Fatal("note draft did not flush")
	}
	if got, want := state.notes.list[state.noteIndex("note-a")].Body, "omega beta omega gamma omega"; got != want {
		t.Fatalf("stored note body = %q, want %q", got, want)
	}

	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if n.editing.findOpen {
		t.Fatal("Escape left the find bar open")
	}
	if got := driver.Snapshot().Focused; got != hitNoteBody {
		t.Fatalf("focus after closing find = %v, want the source editor %v", got, hitNoteBody)
	}
}

// The option toggles change the search, and an invalid expression shows the
// error state without replacing anything.
func TestNotesFindBarOptionsAndStatus(t *testing.T) {
	state, driver, n := newLibrarySelectionState(t)
	state.notes.list[0].Body = "Alpha beta alpha gamma\nalpha"
	clickNoteRow(t, driver, n, "note-a")
	if _, err := driver.ShortcutChord(keymap.Primary, 'f'); err != nil {
		t.Fatal(err)
	}
	parts := noteFindParts(t, n)
	if err := driver.Type("alpha"); err != nil {
		t.Fatal(err)
	}
	if _, total := n.editing.find.Position(&n.body); total != 3 {
		t.Fatalf("case-insensitive matches = %d, want 3", total)
	}

	clickSidebarHit(t, driver, hitOf(t, driver, parts.At(codeeditor.PartMatchCase)))
	if !n.editing.find.Options.CaseSensitive {
		t.Fatal("Match case did not turn on")
	}
	if _, total := n.editing.find.Position(&n.body); total != 2 {
		t.Fatalf("case-sensitive matches = %d, want 2", total)
	}
	if got := driver.Snapshot().Focused; got != parts.At(codeeditor.PartFind) {
		t.Fatalf("focus after toggling Match case = %v, want the query field %v", got, parts.At(codeeditor.PartFind))
	}

	clickSidebarHit(t, driver, hitOf(t, driver, parts.At(codeeditor.PartRegexp)))
	if !n.editing.find.Options.Regexp {
		t.Fatal("Regular expression did not turn on")
	}
	// Select the query and replace it with an invalid expression.
	if err := driver.SelectText(0, 5); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type("("); err != nil {
		t.Fatal(err)
	}
	status := n.editing.bar.Snapshot
	if !status.NoResults || !status.Disabled || status.Status != state.messages.CodeEditor.FindInvalid {
		t.Fatalf("invalid pattern status = %+v, want NoResults, Disabled and %q", status, state.messages.CodeEditor.FindInvalid)
	}
	if strings.Contains(n.body.String(), "(") {
		t.Fatalf("invalid pattern changed the note: %q", n.body.String())
	}
}

// The find bar also works in the notes sidebar beside the terminals.
func TestNotesSidebarFindReplace(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	state.notes.list = []savedNote{{ID: "note-one", Title: "First note", Body: "red blue red", Pinned: true}}
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)
	selectSidebarRow(t, state, driver, n, 0)
	clickSidebarHit(t, driver, hitOf(t, driver, hitNotePreviewText))
	if _, err := driver.ShortcutChord(keymap.Primary, 'f'); err != nil {
		t.Fatal(err)
	}
	if !n.editing.findOpen {
		t.Fatal("find did not open in the notes sidebar")
	}
	parts := noteFindParts(t, n)
	if err := driver.Type("red"); err != nil {
		t.Fatal(err)
	}
	openNoteReplace(t, driver)
	replacement := hitOf(t, driver, parts.At(codeeditor.PartReplacement))
	clickSidebarHit(t, driver, replacement)
	if err := driver.Type("green"); err != nil {
		t.Fatal(err)
	}
	clickSidebarHit(t, driver, hitOf(t, driver, parts.At(codeeditor.PartReplaceAll)))
	if got, want := n.body.String(), "green blue green"; got != want {
		t.Fatalf("sidebar body after replacing all = %q, want %q", got, want)
	}
}
