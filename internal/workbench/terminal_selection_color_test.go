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
