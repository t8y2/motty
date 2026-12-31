package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalSelectionColorFollowsScheme(t *testing.T) {
	dark := darkPalette
	dark.termFG = gfx.RGB(0xf8, 0xf8, 0xf2)
	if got, want := terminalSelectionColor(&dark), withAlpha(dark.termFG, 0.50); got != want {
		t.Fatalf("dark selection = %+v, want %+v", got, want)
	}

	light := lightPalette
	blue := light.ansi[4]
	wantLight := withAlpha(gfx.RGB(blue[0], blue[1], blue[2]), 0.25)
	gotLight := terminalSelectionColor(&light)
	if gotLight != wantLight {
		t.Fatalf("light selection = %+v, want %+v", gotLight, wantLight)
	}
	if gotLight.Blue <= gotLight.Red {
		t.Fatalf("light selection should read as blue, got %+v", gotLight)
	}

	custom := lightPalette
	custom.customSelection = true
	custom.selection = gfx.RGB(1, 2, 3)
	if got := terminalSelectionColor(&custom); got != custom.selection {
		t.Fatalf("custom selection = %+v, want %+v", got, custom.selection)
	}
}

func TestDefaultSelectionTintMatchesEditorDefault(t *testing.T) {
	fg := gfx.RGB(0xf0, 0xf0, 0xf5)
	if tint, alpha := defaultSelectionTint(true, fg, [3]uint8{1, 2, 3}); tint != fg || alpha != 0.50 {
		t.Fatalf("dark tint = %+v @%v, want foreground @0.50", tint, alpha)
	}
	blue := [3]uint8{36, 98, 198}
	if tint, alpha := defaultSelectionTint(false, fg, blue); tint != gfx.RGB(blue[0], blue[1], blue[2]) || alpha != 0.25 {
		t.Fatalf("light tint = %+v @%v, want ansi blue @0.25", tint, alpha)
	}

	light := colorScheme{
		background: [3]uint8{244, 244, 247},
		foreground: [3]uint8{38, 38, 42},
		ansi:       lightPalette.ansi,
	}
	e := themeEditorState{draft: light}
	e.loadDraft()
	if e.draft.selection != rgb8(gfx.RGB(244, 244, 247).Mix(gfx.RGB(blue[0], blue[1], blue[2]), 0.25)) {
		t.Fatalf("light editor selection = %v, want the blue blend", e.draft.selection)
	}
	saved := e.collectDraft()
	if !saved.customSelection || saved.selection[2] <= saved.selection[0] {
		t.Fatalf("saved light scheme selection = %v, want a custom blue", saved.selection)
	}
}
