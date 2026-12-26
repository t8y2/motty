package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// sidebarMenuRow is the open menu row named label.
func sidebarMenuRow(t *testing.T, driver *app.Driver, label string) gfx.Hit {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label {
			return hit
		}
	}
	t.Fatalf("no menu row %q", label)
	return gfx.Hit{}
}

func clickSidebarHit(t *testing.T, driver *app.Driver, hit gfx.Hit) {
	t.Helper()
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
}

func clickSidebarButton(t *testing.T, driver *app.Driver, id gfx.ID, label string) {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id && hit.Label == label {
			clickSidebarHit(t, driver, hit)
			return
		}
	}
	t.Fatalf("no button %q", label)
}

func openDesktopNotesSidebar(t *testing.T, state *State, driver *app.Driver) *notesUI {
	t.Helper()
	toggle := hitOf(t, driver, hitNotesPanel)
	clickSidebarHit(t, driver, toggle)
	if !state.noteSidebarVisible() {
		t.Fatal("notes sidebar did not open")
	}
	return &state.noteSidebarState().content
}

func selectSidebarRow(t *testing.T, state *State, driver *app.Driver, n *notesUI, index int) string {
	t.Helper()
	rowID := n.page.tree.RowID(index)
	clickSidebarHit(t, driver, hitOf(t, driver, rowID))
	if len(n.view.treeScratch.rows) <= index {
		t.Fatalf("notes tree has no row %d", index)
	}
	id := n.view.treeScratch.rows[index].id
	if n.selected != id {
		t.Fatalf("row %d chose %q, want %q", index, n.selected, id)
	}
	return id
}

// TestNotesSidebarMoreActionsDeletesNote: a note in the panel beside the
// terminals offers the library's row actions, and deleting it through that
// menu and the confirmation removes it from the shared library.
func TestNotesSidebarMoreActionsDeletesNote(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)
	// Pinned notes are the two in the list.
	hitOf(t, driver, hitNoteListScroll)
	deleted := selectSidebarRow(t, state, driver, n, 0)
	more := hitOf(t, driver, hitNoteRowMore.At(n.view.noteTokens[deleted]))
	clickSidebarHit(t, driver, more)
	row := sidebarMenuRow(t, driver, state.noteText("Delete note", "删除笔记", "Удалить заметку"))
	clickSidebarHit(t, driver, row)
	if n.confirm != "note" {
		t.Fatalf("confirm = %q after choosing delete", n.confirm)
	}
	clickSidebarButton(t, driver, hitNoteCancel, state.noteText("Cancel", "取消", "Отмена"))
	if n.confirm != "" || state.noteIndex(deleted) < 0 {
		t.Fatalf("cancelling the confirmation: confirm=%q noteIndex=%d", n.confirm, state.noteIndex(deleted))
	}
	more = hitOf(t, driver, hitNoteRowMore.At(n.view.noteTokens[deleted]))
	clickSidebarHit(t, driver, more)
	row = sidebarMenuRow(t, driver, state.noteText("Delete note", "删除笔记", "Удалить заметку"))
	clickSidebarHit(t, driver, row)
	clickSidebarButton(t, driver, hitNoteConfirm, state.noteText("Confirm", "确认", "Удалить"))
	if state.noteIndex(deleted) >= 0 {
		t.Fatalf("note %q survived deletion", deleted)
	}
	if n.selected != "" {
		t.Fatalf("panel still selects deleted note %q", n.selected)
	}
	if len(state.notes.list) != 1 {
		t.Fatalf("library has %d notes after deleting one, want 1", len(state.notes.list))
	}
}

// TestNotesSidebarRightClickDeletesNote: right-clicking a sidebar row opens the
// same actions, and a folder row offers folder deletion.
func TestNotesSidebarRightClickDeletesNote(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)
	rowID := n.page.tree.RowID(0)
	hit := hitOf(t, driver, rowID)
	x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := driver.ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if n.view.menu != "note" {
		t.Fatalf("menu = %q after right-clicking a note row", n.view.menu)
	}
	row := sidebarMenuRow(t, driver, state.noteText("Delete note", "删除笔记", "Удалить заметку"))
	clickSidebarHit(t, driver, row)
	if n.confirm != "note" {
		t.Fatalf("confirm = %q after choosing delete", n.confirm)
	}
	deleted := n.selected
	clickSidebarButton(t, driver, hitNoteConfirm, state.noteText("Confirm", "确认", "Удалить"))
	if state.noteIndex(deleted) >= 0 {
		t.Fatalf("note %q survived deletion", deleted)
	}
}

// TestNotesSidebarFolderMenuDeletesFolder: a folder row in the panel offers
// deletion, keeping its notes by default and removing them with Delete all
// contents.
func TestNotesSidebarFolderMenuDeletesFolder(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	state.notes.folders = []savedNoteFolder{{ID: "folder-one", Name: "Folder"}}
	state.notes.list[0].Folder = "folder-one"
	state.notes.list[0].Pinned = false
	state.notes.list[1].Pinned = true
	state.notes.list[1].Title = "Loose"
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)
	// Show all notes so the folder's unpinned note is listed too.
	clickSidebarHit(t, driver, hitOf(t, driver, hitNoteSideLinked))
	n.view.expanded["folder-one"] = true
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	found := -1
	for i, row := range n.view.treeScratch.rows {
		if row.folder && row.id == "folder-one" {
			found = i
		}
	}
	if found < 0 {
		t.Fatalf("folder row not listed: %+v", n.view.treeScratch.rows)
	}
	rowID := n.page.tree.RowID(found)
	hit := hitOf(t, driver, rowID)
	x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := driver.ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if n.view.menu != "folder" {
		t.Fatalf("menu = %q after right-clicking a folder row", n.view.menu)
	}
	row := sidebarMenuRow(t, driver, state.noteText("Delete folder", "删除文件夹", "Удалить папку"))
	clickSidebarHit(t, driver, row)
	if n.confirm != "folder" {
		t.Fatalf("confirm = %q after choosing folder delete", n.confirm)
	}
	clickSidebarButton(t, driver, hitNoteConfirm, state.noteText("Confirm", "确认", "Удалить"))
	if _, ok := state.noteFolder("folder-one"); ok {
		t.Fatal("folder survived deletion")
	}
	if len(state.notes.list) != 2 || state.notes.list[0].Folder != "" {
		t.Fatalf("notes after keeping folder contents = %+v", state.notes.list)
	}
}

// TestNotesSidebarRenameTakesKeyboard: choosing Rename in a sidebar row's menu
// puts the keyboard in the inline name field even while the terminal beside it
// keeps asking for the keyboard, and Enter applies the new title.
func TestNotesSidebarRenameTakesKeyboard(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	n := openDesktopNotesSidebar(t, state, driver)
	id := selectSidebarRow(t, state, driver, n, 0)
	more := hitOf(t, driver, hitNoteRowMore.At(n.view.noteTokens[id]))
	clickSidebarHit(t, driver, more)
	row := sidebarMenuRow(t, driver, state.noteText("Rename", "重命名", "Переименовать"))
	clickSidebarHit(t, driver, row)
	hitOf(t, driver, hitNoteInline)
	if got := driver.Snapshot().Focused; got != hitNoteInline {
		t.Fatalf("focus after Rename = %v, want the inline field %v", got, hitNoteInline)
	}
	if err := driver.Type("Renamed"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if got := state.notes.list[state.noteIndex(id)].Title; got != "Renamed" {
		t.Fatalf("title after inline rename = %q, want Renamed", got)
	}
}
