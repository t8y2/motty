//go:build windows || darwin || linux

package workbench

import "testing"

func TestSnippetPickerGroupedOrderAndRankedSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state,
		snippet{Name: "Git first", Command: "git status", Group: "git"},
		snippet{Name: "AI", Command: "codex", Group: "ai"},
		snippet{Name: "Git second", Command: "git diff", Group: "git"},
	)
	state.openSnippetPicker()
	state.foldSnippetGroup("git", true)
	if got := pickerShape(state); !sameShape(got, []string{"#ai", "#git", "Git first", "Git second"}) {
		t.Fatalf("grouped order = %v", got)
	}
	if !state.moveSnippetPicker(2, -1) {
		t.Fatal("manual move failed")
	}
	if got := pickerShape(state); !sameShape(got, []string{"#ai", "#git", "Git second", "Git first"}) {
		t.Fatalf("moved order = %v", got)
	}
	state.commandPalette.search.Insert("git")
	state.refreshCommandPalette()
	if got := pickerShape(state); !sameShape(got, []string{"Git first", "Git second"}) {
		t.Fatalf("ranked search order = %v", got)
	}
	state.closeCommandPalette()
	state.openSnippetPicker()
	state.foldSnippetGroup("git", true)
	if got := pickerShape(state); !sameShape(got, []string{"#ai", "#git", "Git second", "Git first"}) {
		t.Fatalf("search changed saved order = %v", got)
	}
}
