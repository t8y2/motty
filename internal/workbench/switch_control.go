package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// switchBox declares a two-state switch in the application's look. The switch
// control is the only pointer target: the words that name a setting are plain
// text beside it, so a press on them never flips the value (#3378). The hit
// stays on the track itself, with the hand pointer over the control and the
// arrow over the words.
func (state *State) switchBox(id gfx.ID, value *bool, label string) ui.Box {
	width, height := components.SwitchExtent(state.switchTheme(), false)
	return ui.Switch(value, "").Size(width, height).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleSwitch, Cursor: gfx.PointerCursorHand}).
		HitExact().
		Shrink(0)
}
