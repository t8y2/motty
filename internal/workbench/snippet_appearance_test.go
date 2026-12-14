package workbench

import (
	"path/filepath"
	"slices"
	"testing"

	"motty/internal/configstore"
)

// A group is painted with a color: one it was given, or one no other group in
// the list uses. Both kinds travel with the group's record, so two computers
// that sync snippets show the same colors.
func TestSnippetGroupColorsAreAssignedAndSurviveReload(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(testProfileDir(t), "config.db")
	state := newTestState(t, options)
	addTestSnippets(state,
		snippet{Name: "deploy", Command: "kubectl apply -f staging/", Group: "Ops"},
		snippet{Name: "logs", Command: "journalctl -fu app", Group: "Ops/Web"},
		snippet{Name: "editor", Command: "code .", Group: "dev"},
	)

	// Every group, including the ancestors a nested path creates, has a color,
	// and no two share one while the palette lasts.
	seen := make(map[string]string, len(state.snippets.groups))
	for _, group := range state.snippets.groups {
		color := state.snippets.groupColor(group)
		if color == "" {
			t.Fatalf("group %q has no color", group)
		}
		if other, taken := seen[color]; taken {
			t.Fatalf("groups %q and %q share color %s", other, group, color)
		}
		seen[color] = group
	}
	webColor := state.snippets.groupColor("Ops/Web")

	state.snippets.setGroupColor("Ops", "#ef4444")
	state.save()

	reloaded := newTestState(t, options)
	if got := reloaded.snippets.groupColor("Ops"); got != "#ef4444" {
		t.Fatalf("chosen color after reload = %q, want #ef4444", got)
	}
	if got := reloaded.snippets.groupColor("Ops/Web"); got != webColor {
		t.Fatalf("nested group color after reload = %q, want %q", got, webColor)
	}
}

// Renaming a group carries its color, and every descendant's, to the new path:
// a folder must not turn a different color because it was renamed.
func TestSnippetGroupRenameMovesItsColor(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	addTestSnippets(state,
		snippet{Name: "deploy", Command: "kubectl apply -f staging/", Group: "Ops"},
		snippet{Name: "logs", Command: "journalctl -fu app", Group: "Ops/Web"},
	)
	state.snippets.setGroupColor("Ops", "#3b82f6")
	state.snippets.setGroupColor("Ops/Web", "#a855f7")

	if !state.renameSnippetGroup("Ops", "Prod", "") {
		t.Fatal("renameSnippetGroup failed")
	}
	if got := state.snippets.groupColor("Prod"); got != "#3b82f6" {
		t.Fatalf("renamed group color = %q, want #3b82f6", got)
	}
	if got := state.snippets.groupColor("Prod/Web"); got != "#a855f7" {
		t.Fatalf("renamed descendant color = %q, want #a855f7", got)
	}
	if got := state.snippets.groupColor("Ops"); got != "" {
		t.Fatalf("the old path kept color %q", got)
	}
}

// A deleted group takes its color with it, so a group named the same later is
// not handed a color nobody chose for it.
func TestSnippetGroupDeleteDropsItsColor(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	addTestSnippets(state,
		snippet{Name: "deploy", Command: "kubectl apply -f staging/", Group: "Ops"},
		snippet{Name: "logs", Command: "journalctl -fu app", Group: "Ops/Web"},
	)
	state.deleteSnippetGroup("Ops/Web")
	if got := state.snippets.groupColor("Ops/Web"); got != "" {
		t.Fatalf("deleted group kept color %q", got)
	}
	if got := state.snippets.groupColor("Ops"); got == "" {
		t.Fatal("deleting a child dropped its parent's color")
	}
}

// A snippet's icon is part of the snippet, so it survives the store like its
// name and command do.
func TestSnippetIconSurvivesSaveAndReload(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(testProfileDir(t), "config.db")
	state := newTestState(t, options)
	addTestSnippets(state,
		snippet{Name: "deploy", Command: "kubectl apply -f staging/", Group: "Ops", Icon: snippetIconRun},
		snippet{Name: "logs", Command: "journalctl -fu app", Group: "Ops"},
	)
	state.save()

	reloaded := newTestState(t, options)
	if len(reloaded.snippets.list) != 2 {
		t.Fatalf("reloaded %d snippets, want 2", len(reloaded.snippets.list))
	}
	if got := reloaded.snippets.list[0].Icon; got != snippetIconRun {
		t.Fatalf("reloaded icon = %v, want run", got)
	}
	if got := reloaded.snippets.list[1].Icon; got != snippetIconAuto {
		t.Fatalf("snippet without an icon reloaded as %v, want auto", got)
	}
}

// A saved name this build does not know is the automatic icon, not a broken
// snippet: a file from a newer build still lists its commands.
func TestUnknownSnippetIconFallsBackToAuto(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.restoreTerminalTools(savedState{Snippets: []savedSnippet{
		{Name: "deploy", Command: "kubectl apply -f staging/", Icon: "from-a-newer-build"},
	}})
	if len(state.snippets.list) != 1 || state.snippets.list[0].Icon != snippetIconAuto {
		t.Fatalf("restored snippets = %+v", state.snippets.list)
	}
}

// A file written before groups had colors or an explicit flag still finds its
// groups: every group record of that format was a folder the user made, and the
// color table is filled in when the page is built.
func TestSnippetGroupsFromBeforeColorsStayExplicit(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(testProfileDir(t), "config.db")
	store, err := configstore.Open(options.StatePath, 29)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Commit(configstore.Change{Put: []configstore.Entry{
		{Kind: "snippet", ID: "deploy", Payload: []byte(`{"d":{"name":"deploy","command":"kubectl apply -f staging/"}}`)},
		{Kind: "snippet-group", ID: "Empty", Payload: []byte(`{"d":{"name":"Empty"}}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	state := newTestState(t, options)
	if !slices.Contains(state.snippets.customGroups, "Empty") {
		t.Fatalf("the empty folder of the old file was not kept: %v", state.snippets.customGroups)
	}
	if got := state.snippets.groupColor("Empty"); got == "" {
		t.Fatal("the kept folder has no color")
	}
}
