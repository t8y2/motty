package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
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
