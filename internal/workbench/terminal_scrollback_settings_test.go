package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func typeScrollback(t *testing.T, state *State, value string) {
	t.Helper()
	state.Click(hitSettingsScrollbackValue)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: hitSettingsScrollbackValue})
	if input == nil {
		t.Fatal("the scrollback stepper has no page editor")
	}
	input.Editor.Insert(value)
	state.Key(gfx.KeyEvent{Target: hitSettingsScrollbackValue, Key: gfx.KeyEnter})
}
