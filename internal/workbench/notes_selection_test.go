package workbench

import (
	"runtime"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func notePrimaryModifier() gfx.Key {
	if runtime.GOOS == "darwin" {
		return gfx.KeyMetaLeft
	}
	return gfx.KeyControlLeft
}

func noteTreeRowHit(t *testing.T, driver *app.Driver, n *notesUI, id string) gfx.Hit {
	t.Helper()
	for i, row := range n.view.treeScratch.rows {
		if row.folder || row.id != id {
			continue
		}
		return hitOf(t, driver, n.page.tree.RowID(i))
	}
	t.Fatalf("notes tree has no row for %q: %+v", id, n.view.treeScratch.rows)
	return gfx.Hit{}
}

func clickNoteRow(t *testing.T, driver *app.Driver, n *notesUI, id string) {
	t.Helper()
	clickSidebarHit(t, driver, noteTreeRowHit(t, driver, n, id))
}

func withNoteModifier(t *testing.T, driver *app.Driver, key gfx.Key, fn func()) {
	t.Helper()
	if err := driver.KeyDown(key, ""); err != nil {
		t.Fatal(err)
	}
	fn()
	if err := driver.KeyUp(key, ""); err != nil {
		t.Fatal(err)
	}
}

func noteSelectedSet(state *State, n *notesUI) map[string]bool {
	set := map[string]bool{}
	for _, id := range state.noteSelectedIDs(n) {
		set[id] = true
	}
	return set
}

func newLibrarySelectionState(t *testing.T) (*State, *app.Driver, *notesUI) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.setActiveSection(sectionNotes)
	n := &state.notes
	n.folders = []savedNoteFolder{{ID: "folder", Name: "Folder"}}
	n.list = []savedNote{
		{ID: "note-a", Title: "A", Body: "A body", Order: 0},
		{ID: "note-b", Title: "B", Body: "B body", Folder: "folder", Order: 1},
		{ID: "note-c", Title: "C", Body: "C body", Order: 2},
	}
	n.view.expanded["folder"] = true
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	return state, desktopNotesDriver(t, state, size), n
}

// Shift and Primary clicks choose several notes in the library, Primary+A
// chooses every note but not folders, and the row menu deletes the whole choice
// after one confirmation.
func TestNotesLibraryMultiSelectDelete(t *testing.T) {
	state, driver, n := newLibrarySelectionState(t)
	clickNoteRow(t, driver, n, "note-c")
	withNoteModifier(t, driver, gfx.KeyShiftLeft, func() {
		clickNoteRow(t, driver, n, "note-a")
	})
	if set := noteSelectedSet(state, n); len(set) != 2 || !set["note-a"] || !set["note-c"] {
		t.Fatalf("Shift-click chose %v", set)
	}
	withNoteModifier(t, driver, notePrimaryModifier(), func() {
		clickNoteRow(t, driver, n, "note-b")
	})
	if set := noteSelectedSet(state, n); len(set) != 3 {
		t.Fatalf("Primary-click chose %d notes, want 3: %v", len(set), set)
	}
	if n.view.selection.Has(2*n.view.folderTokens["folder"] + 2) {
		t.Fatal("Primary-click put the folder in the note choice")
	}
	if _, err := driver.ShortcutChord(keymap.Primary, 'a'); err != nil {
		t.Fatal(err)
	}
	if set := noteSelectedSet(state, n); len(set) != 3 {
		t.Fatalf("Primary+A chose %d notes, want 3: %v", len(set), set)
	}
	row := noteTreeRowHit(t, driver, n, "note-b")
	x, y := row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2
	if err := driver.ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	label := state.noteText("Delete 3 notes", "删除 3 篇笔记", "Удалить заметки: 3")
	deleteRow := sidebarMenuRow(t, driver, label)
	clickSidebarHit(t, driver, deleteRow)
	if n.confirm != "note" {
		t.Fatalf("confirm = %q after choosing batch delete", n.confirm)
	}
	clickSidebarButton(t, driver, hitNoteConfirm, state.noteText("Confirm", "确认", "Удалить"))
	if len(state.notes.list) != 0 {
		t.Fatalf("%d notes survived batch deletion", len(state.notes.list))
	}
	if len(state.notes.folders) != 1 {
		t.Fatal("batch deleting notes removed the folder")
	}
	if n.selected != "" || n.view.selection.Len() != 0 {
		t.Fatalf("after batch delete: selected %q, choice %d", n.selected, n.view.selection.Len())
	}
}

// In the notes sidebar, Primary-click toggles a note, Shift-click extends from
// the last anchor, and Delete on a row asks once before removing the choice.
func TestNotesSidebarMultiSelectDelete(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	state.notes.list = append(state.notes.list, savedNote{ID: "note-three", Title: "Third note", Body: "Third body", Pinned: true})
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)

	clickNoteRow(t, driver, n, "note-one")
	withNoteModifier(t, driver, notePrimaryModifier(), func() {
		clickNoteRow(t, driver, n, "note-three")
	})
	if set := noteSelectedSet(state, n); len(set) != 2 || !set["note-one"] || !set["note-three"] {
		t.Fatalf("Primary-click chose %v", set)
	}
	if n.selected != "note-three" {
		t.Fatalf("clicked note %q is not the edited note", n.selected)
	}
	withNoteModifier(t, driver, notePrimaryModifier(), func() {
		clickNoteRow(t, driver, n, "note-three")
	})
	if set := noteSelectedSet(state, n); len(set) != 1 || !set["note-one"] {
		t.Fatalf("Primary-click off chose %v", set)
	}
	if n.selected != "note-one" {
		t.Fatalf("after deselecting the edited note, editor shows %q, want note-one", n.selected)
	}
	// A plain click resets the anchor, and Shift-click selects the range.
	clickNoteRow(t, driver, n, "note-one")
	withNoteModifier(t, driver, gfx.KeyShiftLeft, func() {
		clickNoteRow(t, driver, n, "note-two")
	})
	if set := noteSelectedSet(state, n); len(set) != 2 || !set["note-one"] || !set["note-two"] {
		t.Fatalf("Shift-click chose %v", set)
	}
	if err := driver.Key(gfx.KeyDelete, 0); err != nil {
		t.Fatal(err)
	}
	if n.confirm != "note" {
		t.Fatalf("Delete key confirm = %q", n.confirm)
	}
	clickSidebarButton(t, driver, hitNoteConfirm, state.noteText("Confirm", "确认", "Удалить"))
	seen := map[string]bool{}
	for _, note := range state.notes.list {
		seen[note.ID] = true
	}
	if seen["note-one"] || seen["note-two"] || !seen["note-three"] || len(state.notes.list) != 1 {
		t.Fatalf("notes after Delete confirmation: %v", seen)
	}
}

// Right-clicking an unselected row replaces a multiple choice with that row,
// so the menu acts on the note the user right-clicked.
func TestNotesRowMenuOnUnselectedNoteCollapsesChoice(t *testing.T) {
	state, driver, n := newLibrarySelectionState(t)
	clickNoteRow(t, driver, n, "note-a")
	withNoteModifier(t, driver, gfx.KeyShiftLeft, func() {
		clickNoteRow(t, driver, n, "note-c")
	})
	if len(state.noteSelectedIDs(n)) != 2 {
		t.Fatalf("setup choice has %d notes", len(state.noteSelectedIDs(n)))
	}
	row := noteTreeRowHit(t, driver, n, "note-b")
	x, y := row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2
	if err := driver.ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if set := noteSelectedSet(state, n); len(set) != 1 || !set["note-b"] {
		t.Fatalf("right-click on unselected note chose %v", set)
	}
	sidebarMenuRow(t, driver, state.noteText("Delete note", "删除笔记", "Удалить заметку"))
}

// The keyboard extends the tree's choice too, and moving the current row
// without choosing leaves the choice alone.
func TestNotesSidebarKeyboardSelection(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	state.notes.list = append(state.notes.list, savedNote{ID: "note-three", Title: "Third note", Body: "Third body", Pinned: true})
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)
	clickNoteRow(t, driver, n, "note-one")
	if err := driver.Key(gfx.KeyDown, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if set := noteSelectedSet(state, n); len(set) != 2 || !set["note-one"] || !set["note-two"] {
		t.Fatalf("Shift+Down chose %v", set)
	}
	if n.selected != "note-two" {
		t.Fatalf("Shift+Down edits %q, want note-two", n.selected)
	}
	if err := driver.Key(gfx.KeyDown, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if set := noteSelectedSet(state, n); len(set) != 3 || !set["note-three"] {
		t.Fatalf("second Shift+Down chose %v", set)
	}
	if err := driver.Key(gfx.KeyUp, keymap.Primary); err != nil {
		t.Fatal(err)
	}
	if set := noteSelectedSet(state, n); len(set) != 3 {
		t.Fatalf("Primary+Up changed the choice to %v", set)
	}
	if n.selected != "note-two" {
		t.Fatalf("Primary+Up edits %q, want note-two", n.selected)
	}
}
