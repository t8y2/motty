package workbench

import (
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
		name := entry.primary
		if name == "" {
			name = entry.label
		}
		primaries = append(primaries, name)
	}
	return primaries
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
