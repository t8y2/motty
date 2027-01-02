package workbench

import "testing"

func TestSnippetVariablesAfterTargetDeletedInAnotherWindow(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.snippets.list = []snippet{
		{Name: "A", Command: "echo {{x}}", Run: true},
		{Name: "B", Command: "echo SECOND", Run: true},
	}
	state.refreshSnippets()
	if !state.saveResult() {
		t.Fatalf("seed save failed: %s", state.status)
	}
	other := newTestState(t, state.options)
	before := shell.typed()
	if !state.sendSnippet(0) || state.modal != modalSnippetVariables {
		t.Fatal("variable prompt missing")
	}
	state.snippetPrompt.editors[0].Insert("FIRST")
	other.deleteSnippet(0)
	if err := state.reloadSettings(); err != nil {
		t.Fatal(err)
	}
	if entries := state.snippets.list; len(entries) != 1 || entries[0].Name != "B" {
		t.Fatalf("reload did not remove the target: %+v", entries)
	}
	state.submitSnippetVariables()
	if got := shell.typed(); got != before {
		t.Fatalf("submitting a deleted snippet typed %q, previously %q", got, before)
	}
	if state.snippetPrompt.dialogError != state.messages.Tools.SnippetCancelled {
		t.Fatalf("dialog error = %q, want cancellation", state.snippetPrompt.dialogError)
	}
}

func TestSnippetDeleteAfterTargetDeletedInAnotherWindow(t *testing.T) {
	options := freshOptions(t)
	seedSnippets(t, options,
		snippet{Name: "A", Command: "echo FIRST"},
		snippet{Name: "B", Command: "echo SECOND"},
	)
	first := newTestState(t, options)
	second := newTestState(t, options)
	first.openSnippetDelete(0)
	if first.modal != modalSnippetDelete {
		t.Fatal("delete confirmation missing")
	}
	second.deleteSnippet(0)
	if err := first.reloadSettings(); err != nil {
		t.Fatal(err)
	}
	if entries := first.snippets.list; len(entries) != 1 || entries[0].Name != "B" {
		t.Fatalf("reload did not remove the target: %+v", entries)
	}
	first.clickSnippetDeleteDialog(hitSnippetDeleteConfirm)
	if first.modal != modalNone {
		t.Fatal("delete confirmation stayed open")
	}
	if entries := first.snippets.list; len(entries) != 1 || entries[0].Name != "B" {
		t.Fatalf("confirming a deleted snippet changed another snippet: %+v", entries)
	}
	if entries := newTestState(t, options).snippets.list; len(entries) != 1 || entries[0].Name != "B" {
		t.Fatalf("surviving snippet was not preserved in the store: %+v", entries)
	}
}
