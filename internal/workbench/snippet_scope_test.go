//go:build windows || darwin || linux

package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// A quick command limited to one server is not offered by completion, the
// ghost or the snippet picker on another server, and the send path refuses it.
func TestSnippetScopeLimitsOffersAndSends(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)
	state.Wake()
	state.activeSection = sectionTerminal
	session := &state.sessions[0]
	session.host.CatalogID = "host-a"
	addTestSnippets(state,
		snippet{Name: "A only", Command: "echo a-only", Scope: []string{"host-a"}},
		snippet{Name: "B only", Command: "echo b-only", Scope: []string{"host-b"}},
		snippet{Name: "Global", Command: "echo global"},
	)

	candidates, _ := state.completionCandidates(session, "echo ")
	var commands []string
	for _, candidate := range candidates {
		if candidate.Snippet {
			commands = append(commands, candidate.Text)
		}
	}
	if !slices.Contains(commands, "echo a-only") || !slices.Contains(commands, "echo global") || slices.Contains(commands, "echo b-only") {
		t.Fatalf("completion offered %v", commands)
	}
	if rest, ok := state.snippetGhost(session, "echo b"); ok || rest != "" {
		t.Fatalf("ghost offered the other server's command: %q %v", rest, ok)
	}
	if rest, ok := state.snippetGhost(session, "echo a"); !ok || rest != "-only" {
		t.Fatalf("ghost for this server = %q %v", rest, ok)
	}

	state.openSnippetPicker()
	labels := map[string]bool{}
	for _, index := range state.commandPalette.visible {
		entry := state.commandPalette.entries[index]
		labels[entry.label] = true
	}
	if labels["B only"] || !labels["A only"] || !labels["Global"] {
		t.Fatalf("picker labels = %v", labels)
	}
	state.closeCommandPalette()
	for _, index := range state.commandDisplayOrder() {
		if state.snippets.list[index].Name == "B only" {
			t.Fatal("the command bar offered the other server's command")
		}
	}

	if state.sendSnippetTo(1, session) {
		t.Fatal("send accepted a command limited to another server")
	}
	if shell.typed() != "" {
		t.Fatalf("the shell heard %q", shell.typed())
	}
	if state.status != state.messages.Tools.StatusSnippetScopeMismatch {
		t.Fatalf("status = %q", state.status)
	}
	if !state.sendSnippetTo(0, session) || shell.typed() != "echo a-only" {
		t.Fatalf("the matching server heard %q", shell.typed())
	}
}

// With several terminals open, the page's picker lists only the ones the
// snippet applies to. When none applies, the page says why instead of sending.
func TestSnippetPageSendChoosesOnlyScopedTerminals(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sessions = []Session{
		{ID: 1, Title: "a", host: Host{CatalogID: "host-a"}, term: &terminal{}},
		{ID: 2, Title: "b", host: Host{CatalogID: "host-a"}, term: &terminal{}},
	}
	addTestSnippets(state, snippet{Name: "A only", Command: "echo a-only", Scope: []string{"host-a"}})

	state.sendSnippetFromPage(0, gfx.Point{})
	if !state.snippetMenu.open || !state.snippetMenu.pick {
		t.Fatalf("the scoped terminal picker did not open: %+v", state.snippetMenu)
	}
	if len(state.sessions) != 2 || state.sessions[1].host.CatalogID != "host-a" {
		t.Fatal("fixture changed")
	}

	state.snippetMenu = snippetMenu{}
	for index := range state.sessions {
		state.sessions[index].host.CatalogID = "host-b"
	}
	state.sendSnippetFromPage(0, gfx.Point{})
	if state.snippetMenu.open || state.status != state.messages.Tools.StatusSnippetScopeMismatch {
		t.Fatalf("unscoped target was not refused: menu=%+v status=%q", state.snippetMenu, state.status)
	}
}
