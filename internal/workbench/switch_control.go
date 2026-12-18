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
	theme := state.switchTheme()
	width, height := components.SwitchExtent(theme, false)
	// The pinned Viva switch paints its own hit and ignores HitWith's cursor.
	// A slot lets the application declare the exact accessible hit it needs.
	return ui.Slot().Size(width, height).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleSwitch, Cursor: gfx.PointerCursorHand, Checked: *value}).
		Draw(func(d *ui.DrawContext) {
			control := components.BeginSwitch(d.Canvas, theme, gfx.ID{}, d.Rect, *value).
				Recipe(func(theme gfx.Theme, _ gfx.State, progress float32) components.SwitchLook {
					return state.switchLook(theme, d.State, progress)
				})
			if d.State.Disabled {
				control = control.Disabled()
			}
			control.Paint()
		}).
		Shrink(0)
}
