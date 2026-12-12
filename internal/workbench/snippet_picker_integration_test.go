package workbench

import (
	"github.com/vivaui/viva/ui"
	"testing"
)

func TestSnippetPickerPurgeClearsExpandedGroups(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "one", Group: "Ops/Linux"},
		snippet{Name: "Second", Command: "two", Group: "Other"})
	state.openSnippetPicker()
	state.foldSnippetGroup("ops", true)
	state.foldSnippetGroup("ops/linux", true)
	state.foldSnippetGroup("other", true)
	state.commandPalette.returnToPicker = true
	state.openSnippetGroupDeleteDirect("Ops")
	state.Click(hitSnippetGroupDeletePurge)
	state.Click(hitSnippetGroupDeleteConfirm)
	if state.modal != modalCommandPalette || !sameShape(pickerShape(state), []string{"#Other", "Second"}) {
		t.Fatalf("picker after purge: %v", pickerShape(state))
	}
	if state.commandPalette.groupExpanded("ops") || state.commandPalette.groupExpanded("ops/linux") ||
		!state.commandPalette.groupExpanded("other") {
		t.Fatalf("expanded groups after purge: %v", state.commandPalette.expandedGroups)
	}
}

func TestSnippetPickerReopenPreservesChosenTarget(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "one"})
	state.snippetSend.target = sendChosen
	state.openSnippetPicker()
	if state.snippetSend.target != sendChosen || state.commandPalette.usesSnippetTree() {
		t.Fatal("opening the picker changed the chosen send target")
	}
}

func TestSnippetPickerDragPreservesExpandedHierarchy(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "one", Group: "Ops/Linux"},
		snippet{Name: "Second", Command: "two", Group: "Tools"})
	state.openSnippetPicker()
	state.foldSnippetGroup("ops", true)
	state.foldSnippetGroup("ops/linux", true)
	openPickerView(t, state, 1)
	from, to := -1, -1
	for i, row := range state.commandPalette.snippetTree.rows {
		if row.folder && row.group == "Ops" {
			from = i
		}
		if row.folder && row.group == "Tools" {
			to = i
		}
	}
	if from < 0 || to < 0 {
		t.Fatal("group rows not found")
	}
	state.dropSnippetPickerTree(ui.TreeMove{From: from, To: to, Where: ui.TreeDropInside})
	if !state.commandPalette.groupExpanded("tools/ops") || !state.commandPalette.groupExpanded("tools/ops/linux") {
		t.Fatalf("expanded hierarchy after moving: %v", state.commandPalette.expandedGroups)
	}
	if !sameShape(pickerShape(state), []string{"#Tools", "#Ops", "#Linux", "First", "Second"}) {
		t.Fatalf("picker after moving: %v", pickerShape(state))
	}
}
