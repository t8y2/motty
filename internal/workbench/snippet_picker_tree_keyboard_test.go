package workbench

import "testing"

func TestSnippetPickerTreeTypeaheadExecutesFocusedCommand(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	addTestSnippets(state, snippet{Name: "Alpha", Command: "echo alpha"}, snippet{Name: "Bravo", Command: "echo bravo"})
	state.openSnippetPicker()
	view := openPickerView(t, state, 1)
	if err := view.Keys("Tab"); err != nil {
		t.Fatal(err)
	}
	if err := view.Keys("b"); err != nil {
		t.Fatal(err)
	}
	if view.Snapshot().Focused != state.commandPalette.rowID(1) {
		t.Fatalf("typeahead focus: %v", view.Snapshot().Focused)
	}
	if state.commandPalette.selected != 1 {
		t.Fatal("typeahead did not select the focused command")
	}
	if err := view.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if got := world.conns[0].shell(t).typed(); got != "echo bravo" {
		t.Fatalf("sent %q", got)
	}
}

func TestSnippetPickerArrowsNavigateNestedGroups(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "one", Group: "Ops/Linux"})
	state.openSnippetPicker()
	view := openPickerView(t, state, 1)
	// 第一个 Tab 聚焦展开按钮，第二个 Tab 聚焦分组行。
	if err := view.Keys("Tab"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		key, label string
		visible    int
	}{
		{"Tab", "Ops", 1}, {"Right", "Ops", 2}, {"Right", "Linux", 2},
		{"Right", "Linux", 3}, {"Right", "First", 3}, {"Left", "Linux", 3},
		{"Left", "Linux", 2}, {"Left", "Ops", 2}, {"Left", "Ops", 1},
	} {
		if err := view.Keys(step.key); err != nil {
			t.Fatal(err)
		}
		palette := &state.commandPalette
		row, ok := palette.rowIndex(view.Snapshot().Focused)
		if !ok || len(palette.visible) != step.visible || palette.entries[palette.visible[row]].label != step.label {
			t.Fatalf("%s: focus %v, rows %v, want focus on %q", step.key, view.Snapshot().Focused, pickerShape(state), step.label)
		}
	}
}
