package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/fuzzy"
)

// clickCommandPaletteClose paints the open palette and clicks the dialog's close
// button in an event pass, as the window does.
func clickCommandPaletteClose(t testing.TB, state *State) {
	t.Helper()
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	var close gfx.ID
	for _, hit := range canvas.Hits() {
		if hit.Label == "Close dialog" && !hit.ID.IsZero() {
			close = hit.ID
			break
		}
	}
	if close.IsZero() {
		t.Fatal("the palette dialog has no close button")
	}
	canvas.Reset()
	canvas.BeginEventPass(close, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	if state.modal != modalNone {
		t.Fatalf("the close button left modal %d", state.modal)
	}
}

func paletteLists(state *State, label string) bool {
	for _, entry := range state.commandPalette.entries {
		if entry.label == label {
			return true
		}
	}
	return false
}

func commandPaletteRow(t testing.TB, state *State, target gfx.ID) int {
	t.Helper()
	for row, index := range state.commandPalette.visible {
		if state.commandPalette.entries[index].target == target {
			return row
		}
	}
	t.Fatalf("command palette target %d is not listed", target)
	return -1
}

func setCommandPaletteQuery(state *State, query string) []string {
	state.commandPalette.search = text.Editor{}
	if query != "" {
		app.TextEvent{Kind: app.TextInsert, Text: query}.Apply(state.EditorFor(hitCommandPaletteSearch))
	}
	state.refreshCommandPalette()
	primaries := make([]string, 0, len(state.commandPalette.visible))
	for _, index := range state.commandPalette.visible {
		entry := &state.commandPalette.entries[index]
		primaries = append(primaries, entry.primaryName())
	}
	return primaries
}

func TestCommandPaletteRefreshesHostsWithoutLosingSelectedCommand(t *testing.T) {
	_, state, other := workspacePickerWindows(t)
	state.openCommandPalette()
	setCommandPaletteQuery(state, "host")
	palette := &state.commandPalette
	palette.selected = commandPaletteRow(t, state, hitAddHost)

	// An exact host name outranks the New Host command for this query.
	host := addStreamHost(other, Host{Label: "Host", Address: "192.0.2.87", User: "tester"})
	other.save()
	saved, ok := state.hostByCatalogID(host.CatalogID)
	if !ok {
		t.Fatal("the workspace window did not receive the host")
	}
	target := hitConnectPickList.At(int(saved.ID))
	if row := commandPaletteRow(t, state, target); row >= palette.selected {
		t.Errorf("new host row %d did not precede selection %d", row, palette.selected)
	}
	if got := palette.entries[palette.visible[palette.selected]].target; got != hitAddHost {
		t.Fatal("saving a host changed the selected command")
	}
	if got := setCommandPaletteQuery(state, host.Address); len(got) != 1 || got[0] != host.Label || palette.fallbackShown {
		t.Fatalf("address search found %v, want only the saved host", got)
	}
	setCommandPaletteQuery(state, "")
	for _, index := range palette.visible {
		if palette.entries[index].target == target {
			t.Fatal("saved hosts should only appear during a search")
		}
	}
}

func TestCommandPaletteExactSearchEnterConnectsSavedHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Host", Address: "192.0.2.87", User: "tester"})
	state.openCommandPalette()
	setCommandPaletteQuery(state, "HOST")
	target := hitConnectPickList.At(int(host.ID))
	if row := commandPaletteRow(t, state, target); row != 0 {
		t.Fatalf("fuzzy search listed the saved host at row %d, want 0", row)
	}

	state.exactSearch = true
	state.applySearchMode()
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if len(world.configs) != 1 || world.configs[0].Host != host.Address {
		t.Fatalf("Enter in exact search did not dial the saved host: dial count %d, modal %v", len(world.configs), state.modal)
	}
}

func TestCommandPaletteExactSearchRanksLiteralFields(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.exactSearch = true
	state.openCommandPalette()
	palette := &state.commandPalette
	palette.snippets = true
	palette.entries = nil
	palette.addDetailed("Beta", "token", gfx.ID{})
	palette.add("Command", gfx.ID{})
	palette.entries[len(palette.entries)-1].setSnippet(&snippet{Name: "Command", Command: "echo beta release token"})
	palette.addDetailed("Details", "beta release token", gfx.ID{})
	palette.add("Token beta dashboards", gfx.ID{})
	palette.add("New Host", gfx.ID{})
	palette.add("关机", gfx.ID{})
	palette.entries[len(palette.entries)-1].setSnippet(&snippet{Name: "关机", Command: "shutdown"})

	if got, want := setCommandPaletteQuery(state, "TOKEN beta"), []string{"Token beta dashboards", "Details", "Command", "Beta"}; !slices.Equal(got, want) {
		t.Errorf("exact search order = %v, want %v", got, want)
	}
	for _, query := range []string{"nh", "gj"} {
		if got := setCommandPaletteQuery(state, query); len(got) != 0 {
			t.Errorf("nonliteral query %q returned %v", query, got)
		}
	}
}

// A snippet named in Chinese is found by its pinyin initials or syllables in
// the snippet picker and the Snippets page search, the way the connect picker
// finds a host by pinyin.
func TestSnippetNamePinyinFindsInSnippetPickerAndPageSearch(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options,
		snippet{Name: "关机", Command: "shutdown -h now"},
		snippet{Name: "重启 nginx", Command: "systemctl restart nginx"},
	)
	state := newTestState(t, options)
	if len(state.snippets.list) != 2 {
		t.Fatalf("loaded %d snippets, want 2", len(state.snippets.list))
	}
	state.commandPalette.snippets = true
	state.snippetSend.target = sendCurrent
	state.rebuildSnippetPicker()
	state.commandPalette.search.Insert("gj")
	state.refreshCommandPalette()
	commandPaletteRow(t, state, hitSnippetSendList.At(0))

	state.commandPalette.search = text.Editor{}
	state.commandPalette.search.Insert("cq")
	state.refreshCommandPalette()
	commandPaletteRow(t, state, hitSnippetSendList.At(1))

	state.snippets.treeSearch.Insert("gj")
	state.rebuildSnippetTreeRows()
	if len(state.snippets.visible) != 1 || state.snippets.list[state.snippets.visible[0]].Name != "关机" {
		t.Fatalf("Snippets page search for pinyin listed %v, want only 关机", state.snippets.visible)
	}
}

// The command palette's snippet rows carry the name for pinyin matching; a row
// without it, or a keyword that is not pinyin, still matches only as text.
func TestPalettePinyinMatchesSnippetName(t *testing.T) {
	entry := commandPaletteEntry{label: "Snippet: 关机", primary: "关机", pinyin: "关机", search: "snippet: 关机 shutdown -h now"}
	compiled := fuzzy.Compile("gj")
	if _, ok := scorePaletteEntry(0, &entry, compiled, paletteQueryMinScore("gj"), []string{"gj"}); !ok {
		t.Fatal("palette did not match a snippet name by pinyin initials")
	}
	plain := commandPaletteEntry{label: "Snippet: 关机", primary: "关机", search: "snippet: 关机 shutdown -h now"}
	if _, ok := scorePaletteEntry(0, &plain, compiled, paletteQueryMinScore("gj"), []string{"gj"}); ok {
		t.Fatal("a row without a pinyin name matched its query")
	}
	if matchesPinyinWords("关机", []string{"GJ"}) || matchesPinyinWords("关机", []string{"关"}) {
		t.Fatal("a non-pinyin keyword matched a name")
	}
}
