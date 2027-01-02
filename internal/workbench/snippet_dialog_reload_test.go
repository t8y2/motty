package workbench

import "testing"

func TestSnippetVariablesAfterEarlierSnippetDeletedInAnotherWindow(t *testing.T) {
	for _, tc := range []struct {
		name               string
		fillSend, trailing bool
	}{
		{name: "send with stale slot", trailing: true},
		{name: "send with stale index out of range"},
		{name: "fill send with stale slot", fillSend: true, trailing: true},
		{name: "fill send with stale index out of range", fillSend: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.snippets.list = []snippet{
				{Name: "A", Command: "echo FIRST", Run: true},
				{Name: "B", Command: "echo {{x}}", Run: true},
			}
			if tc.trailing {
				state.snippets.list = append(state.snippets.list, snippet{Name: "C", Command: "echo THIRD"})
			}
			state.refreshSnippets()
			if !state.saveResult() {
				t.Fatalf("seed save failed: %s", state.status)
			}
			other := newTestState(t, state.options)
			before := shell.typed()
			targetID := state.snippets.list[1].recordID
			if tc.fillSend {
				state.snippetSend.target = sendAll
				state.openSnippetPicker()
				state.fillSnippetSend(1)
			} else if !state.sendSnippet(1) {
				t.Fatal("send snippet failed")
			}
			if state.modal != modalSnippetVariables {
				t.Fatal("variable prompt missing")
			}
			state.snippetPrompt.editors[0].Insert("SECOND")
			other.deleteSnippet(0)
			if err := state.reloadSettings(); err != nil {
				t.Fatal(err)
			}
			if got := state.snippetIndexByRecordID(targetID); got != 0 {
				t.Fatalf("target index after reload = %d, want 0", got)
			}
			state.submitSnippetVariables()
			if tc.fillSend {
				if state.modal != modalCommandPalette || state.snippetSend.input.String() != "echo SECOND" || state.snippetSend.sourceID != targetID {
					t.Fatalf("fill after reload: modal=%v, draft=%q, source=%q; want source %q", state.modal, state.snippetSend.input.String(), state.snippetSend.sourceID, targetID)
				}
				if got := shell.typed(); got != before {
					t.Fatalf("filling a draft typed %q, previously %q", got, before)
				}
			} else if got := shell.typed(); got != before+"echo SECOND\r" || state.modal != modalNone {
				t.Fatalf("send after reload: typed=%q, modal=%v", got, state.modal)
			}
		})
	}
}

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
