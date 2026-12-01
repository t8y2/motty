package workbench

import (
	"fmt"
	"strings"
	"testing"
)

// The cap bounds what a damaged state file may carry, not what a user may
// keep: a migration from another tool arrives with hundreds of commands
// (#211), and restoring takes as many as the cap allows.
func TestSnippetsTakeUpToTheCapWhenRestored(t *testing.T) {
	state := newTestState(t, testOptions(t))
	saved := savedState{}
	for i := 0; i < maxSnippets+40; i++ {
		saved.Snippets = append(saved.Snippets, savedSnippet{Name: fmt.Sprintf("cmd %d", i), Command: fmt.Sprintf("echo %d", i)})
	}
	state.restoreTerminalTools(saved)
	if len(state.snippets.list) != maxSnippets {
		t.Fatalf("restored %d snippets, want the cap of %d", len(state.snippets.list), maxSnippets)
	}
	if state.snippets.list[maxSnippets-1].Name != fmt.Sprintf("cmd %d", maxSnippets-1) {
		t.Fatalf("the cap kept the wrong end: last is %q", state.snippets.list[maxSnippets-1].Name)
	}
}

// A list that came back short is not a list that quietly lost entries: the
// page says how many did not fit, because the next write drops their records.
func TestSnippetsOverTheCapSayHowManyWereLeftBehind(t *testing.T) {
	state := newTestState(t, testOptions(t))
	saved := savedState{}
	for i := 0; i < maxSnippets+40; i++ {
		saved.Snippets = append(saved.Snippets, savedSnippet{Name: fmt.Sprintf("cmd %d", i), Command: fmt.Sprintf("echo %d", i)})
	}
	// An entry with no name is unusable rather than dropped for the cap, and
	// saying it was left behind would be a lie.
	saved.Snippets = append(saved.Snippets, savedSnippet{Command: "echo nameless"})
	state.restoreTerminalTools(saved)
	if state.snippets.dropped != 40 {
		t.Fatalf("dropped = %d, want the 40 that did not fit", state.snippets.dropped)
	}
	state.activeSection = sectionSnippets
	_, texts := paintedTexts(state)
	want := fmt.Sprintf("%d snippets were not loaded", 40)
	if !contains(texts, want) {
		t.Fatalf("the page hides the 40 left behind: %q", strings.Join(texts, " | "))
	}
}

// A list that fits says nothing: no warn line, no leftovers.
func TestSnippetsUnderTheCapSayNothing(t *testing.T) {
	state := newTestState(t, testOptions(t))
	saved := savedState{}
	for i := 0; i < 3; i++ {
		saved.Snippets = append(saved.Snippets, savedSnippet{Name: fmt.Sprintf("cmd %d", i), Command: fmt.Sprintf("echo %d", i)})
	}
	state.restoreTerminalTools(saved)
	if state.snippets.dropped != 0 {
		t.Fatalf("dropped = %d, want 0", state.snippets.dropped)
	}
	state.activeSection = sectionSnippets
	_, texts := paintedTexts(state)
	if contains(texts, "snippets were not loaded") {
		t.Fatalf("a list that fits shows a warning: %q", strings.Join(texts, " | "))
	}
}
