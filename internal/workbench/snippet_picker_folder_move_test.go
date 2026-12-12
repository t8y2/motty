package workbench

import "testing"

func TestSnippetPickerGroupContextMenuMovesExpandedGroupWithArrowKeys(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	addTestSnippets(state, snippet{Name: "First", Command: "one", Group: "Ops/Linux"},
		snippet{Name: "Second", Command: "two", Group: "Tools"})
	state.openSnippetPicker()
	state.foldSnippetGroup("ops", true)
	state.foldSnippetGroup("ops/linux", true)
	view := openPickerView(t, state, 1)
	row := dualHit(t, view, state.commandPalette.rowID(0))
	if err := view.RightClick(row.X+80, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.snippets.folderMenu.open || state.snippets.folderMenu.group != "Ops" {
		t.Fatal("right click did not open the group menu")
	}
	for _, key := range []string{"Home", "Down", "Down", "Enter"} {
		if err := view.Keys(key); err != nil {
			t.Fatal(err)
		}
	}
	modal := &state.snippets.moveModal
	if state.modal != modalSnippetMoveGroup || modal.sourceFolder != "Ops" || !sameShape(modal.choices, []string{"Tools"}) {
		t.Fatalf("move dialog: %v %+v", state.modal, modal)
	}
	if err := view.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalCommandPalette || !sameShape(pickerShape(state), []string{"#Tools", "#Ops", "#Linux", "First", "Second"}) {
		t.Fatalf("picker after keyboard move: %v %v", state.modal, pickerShape(state))
	}
	restored := newTestState(t, options)
	if restored.snippets.list[0].Group != "Tools/Ops/Linux" {
		t.Fatalf("restored group: %s", restored.snippets.list[0].Group)
	}
}

func TestSnippetPickerGroupMenuMovesToRoot(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "one", Group: "Ops/Linux"})
	clickPickerGroupAction(t, state, "Ops/Linux", hitSnippetFolderMenuMove)
	if state.modal != modalSnippetMoveGroup || !sameShape(state.snippets.moveModal.choices, []string{""}) {
		t.Fatalf("root destination: %+v", state.snippets.moveModal)
	}
	state.Click(hitSnippetMoveGroupConfirm)
	palette := &state.commandPalette
	if state.modal != modalCommandPalette || state.snippets.list[0].Group != "Linux" ||
		palette.entries[palette.visible[palette.selected]].foldKey != "linux" {
		t.Fatalf("picker after moving to root: %v", pickerShape(state))
	}
}
