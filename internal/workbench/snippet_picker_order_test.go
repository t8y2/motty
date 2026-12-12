package workbench

import "testing"

func TestSnippetPickerKeyboardReordersFocusedSiblingsAndPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	addTestSnippets(state,
		snippet{Name: "First", Command: "one", Group: "Ops"},
		snippet{Name: "Other", Command: "two", Group: "Tools"},
		snippet{Name: "Last", Command: "three", Group: "Ops"},
	)
	state.openSnippetPicker()
	view := openPickerView(t, state, 1)
	press := func(key string) {
		t.Helper()
		if err := view.Keys(key); err != nil {
			t.Fatal(err)
		}
	}
	press("Up")
	if view.Snapshot().Focused != state.commandPalette.rowID(0) {
		t.Fatal("navigation from empty search did not focus the first group")
	}
	press("Right")
	press("Down")
	if view.Snapshot().Focused != state.commandPalette.rowID(1) {
		t.Fatal("Down from the empty search field did not focus the first command")
	}
	for _, key := range []string{"Alt+Down", "Alt+Up", "Alt+Down"} {
		press(key)
		palette := &state.commandPalette
		row, focused := palette.rowIndex(view.Snapshot().Focused)
		if !focused || palette.entries[palette.visible[row]].label != "First" {
			t.Fatalf("lost focus after %s: row=%d focus=%v rows=%v selected=%d list=%v", key, row, view.Snapshot().Focused, pickerShape(state), palette.selected, state.snippets.list)
		}
	}
	restored := newTestState(t, options)
	list := restored.snippets.list
	if list[0].Name != "Last" || list[1].Name != "Other" || list[2].Name != "First" {
		t.Fatalf("saved order: %v", list)
	}
}

func TestSnippetPickerFilteredRowsKeepTheirOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "One", Command: "echo one"}, snippet{Name: "Two", Command: "echo two"})
	state.openSnippetPicker()
	view := openPickerView(t, state, 1)
	if err := view.Type("echo"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Tab", "Home", "Alt+Down"} {
		if err := view.Keys(key); err != nil {
			t.Fatal(err)
		}
	}
	if view.Snapshot().Focused != state.commandPalette.rowID(0) || state.snippets.list[0].Name != "One" {
		t.Fatal("reordering changed the filtered list or its focus")
	}
}

func TestSnippetPickerMenuMovesUsePickerOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "one"}, snippet{Name: "Second", Command: "two"})
	state.snippets.filter = snippetFilter{group: "Unrelated"}
	state.openSnippetPicker()
	view := openPickerView(t, state, 1)
	for _, step := range []struct {
		row   int
		label string
		want  []string
	}{
		{0, state.messages.Tools.SnippetMoveDown, []string{"Second", "First"}},
		{1, state.messages.Tools.SnippetMoveUp, []string{"First", "Second"}},
	} {
		row := dualHit(t, view, state.commandPalette.rowID(step.row))
		if err := view.RightClick(row.X+80, row.Y+row.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(step.label); err != nil {
			t.Fatal(err)
		}
		if !sameShape(pickerShape(state), step.want) || state.modal != modalCommandPalette {
			t.Fatalf("menu move: %v", pickerShape(state))
		}
	}
}
