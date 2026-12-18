package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"
)

// switchBox declares a two-state switch in the application's look. The switch
// control is the only pointer target: the words that name a setting are plain
// text beside it, so a press on them never flips the value (#3378). The hand
// pointer rests over the control and the arrow over the words. The hit stays
// on the track itself: SwitchBase's outset would reach over neighbouring
// controls and the text beside the switch.
func (state *State) switchBox(id gfx.ID, value *bool, on bool, label string) ui.Box {
	return ui.SwitchBase(value, label).
		HitOutset(0, 0, 0, 0).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleSwitch, Checked: on, Cursor: gfx.PointerCursorHand}).
		Draw(func(d *ui.DrawContext) { state.paintSwitchTrack(d, id) }).
		Shrink(0)
}

// paintSwitchTrack paints a switchBox's track and thumb as the page's Switch
// recipe draws them, with the thumb's travel animated under the switch's id.
func (state *State) paintSwitchTrack(d *ui.DrawContext, id gfx.ID) {
	theme := state.switchTheme()
	target := float32(0)
	if d.State.Checked {
		target = 1
	}
	progress := d.Canvas.Animate(id, components.SwitchCheckedSlot, target, style.MotionFor(&theme, style.SwitchMotion))
	look := state.switchLook(theme, d.State, progress)
	scale := theme.Metrics.ControlHeight / 32
	track := d.Rect
	radius := track.Height / 2
	if look.RingWidth > 0 {
		d.Canvas.Rounded(gfx.Rect{
			X: track.X - look.RingWidth, Y: track.Y - look.RingWidth,
			Width: track.Width + 2*look.RingWidth, Height: track.Height + 2*look.RingWidth,
		}, radius+look.RingWidth, look.Ring)
	}
	d.Canvas.Rounded(track, radius, look.Track)
	thumb := 16 * scale
	gap := (track.Height - thumb) / 2
	d.Canvas.Rounded(gfx.Rect{
		X: gfx.Lerp(track.X+gap, track.X+track.Width-thumb-gap, progress),
		Y: track.Y + gap, Width: thumb, Height: thumb,
	}, thumb/2, look.Thumb)
}
