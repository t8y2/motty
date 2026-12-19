package workbench

import (
	"strings"
	"testing"
)

func TestSnippetPickerBoundsHintButKeepsFullCommand(t *testing.T) {
	_, options := newWorld(t)
	command := strings.Repeat("echo hello\n", 12) + "echo finalmarker"
	seedSnippets(t, options, snippet{Name: "Script", Command: command})
	state := newTestState(t, options)
	state.openSnippetPicker()
	setCommandPaletteQuery(state, "finalmarker")
	row := commandPaletteRow(t, state, hitSnippetSendList.At(0))
	entry := state.commandPalette.entries[state.commandPalette.visible[row]]
	if entry.command != command {
		t.Fatalf("command changed to %q", entry.command)
	}
	if want := "Script\n" + commandChipPreview(command); entry.recencyHint != want || !strings.HasSuffix(entry.recencyHint, "…") {
		t.Fatalf("hint = %q, want %q", entry.recencyHint, want)
	}
}
