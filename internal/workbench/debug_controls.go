//go:build dev

package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/rate"
)

// debugControls is the state of the live controls the gallery shows above its editor: every
// control here is a real Viva one, so its looks and motion can be tried with the pointer and the
// keyboard. It is dev-only, like the page.
type debugControls struct {
	started  bool
	checks   [3]bool
	disabled bool // the disabled checkbox's value, held here so a paint does not allocate it
	plan     int
	switches [7]bool
	volume   ui.SliderState
	price    ui.SliderState
	stars    *rate.Rate
	score    float32
	halves   *rate.Rate
	half     float32
	locked   *rate.Rate
	average  float32
}

// controls prepares the controls' models on first use.
func (c *debugControls) init() {
	if c.started {
		return
	}
	c.started = true
	c.checks = [3]bool{true, false, false}
	c.disabled = true
	c.switches = [7]bool{true, false, true, true, false, true, false}
	c.volume.Value, c.price.Value = 40, 70
	c.stars, c.halves, c.locked = rate.New(), rate.New().AllowHalf(), rate.New().AllowHalf().ReadOnly()
	c.score, c.half, c.average = 3, 2.5, 3.5
}

// The marks the switches' thumbs carry, and the stops the second slider shows. They are
// package values so a paint hands Viva the same ones instead of building them again.
var (
	debugPriceMarks = []ui.SliderMark{{Value: 0}, {Value: 50}, {Value: 100}}
	debugCheckMark  = gfx.Icon{ViewBox: 24, Stroke: 3, Cap: gfx.CapRound, Join: gfx.JoinRound, Commands: []gfx.PathCommand{
		gfx.MoveTo(4.5, 12.5), gfx.LineTo(9.5, 17.5), gfx.LineTo(19.5, 6.5),
	}}
	debugCrossMark = gfx.Icon{ViewBox: 24, Stroke: 3, Cap: gfx.CapRound, Join: gfx.JoinRound, Commands: []gfx.PathCommand{
		gfx.MoveTo(6, 6), gfx.LineTo(18, 18), gfx.MoveTo(18, 6), gfx.LineTo(6, 18),
	}}
)

// devDeclareControls declares the live controls: checkboxes, radios, switches of each shape,
// sliders and star ratings, in rows that wrap nowhere, so the page's editor keeps the rest.
func (state *State) devDeclareControls() {
	controls := &state.dev.controls
	controls.init()
	pal := state.pal
	label := func(text string) {
		ui.Text(text).FontSize(metrics.FontSizeS).Color(pal.muted).Width(72)
	}
	ui.Column().FillWidth().Gap(10).PadSides(8, 4, 12, 4).Children(func() {
		ui.Row().Gap(20).Items(ui.Center).Children(func() {
			label("Checkbox")
			ui.Checkbox(&controls.checks[0], "Checked")
			ui.Checkbox(&controls.checks[1], "Unchecked")
			ui.Checkbox(&controls.checks[2], "Mixed").Mixed(!controls.checks[2])
			ui.Checkbox(&controls.disabled, "Disabled").Disabled(true)
		})
		ui.Row().Gap(20).Items(ui.Center).Children(func() {
			label("Radio")
			ui.Row().Gap(20).FocusGroup(ui.FocusBoth).Children(func() {
				for index, name := range [...]string{"Free", "Team", "Business"} {
					ui.KeyInt(index)
					ui.Radio(&controls.plan, index, name)
				}
			})
		})
		ui.Row().Gap(20).Items(ui.Center).Children(func() {
			label("Switch")
			ui.KeyInt(0)
			ui.Switch(&controls.switches[0], "")
			ui.KeyInt(1)
			ui.Switch(&controls.switches[1], "").SwitchType(ui.SwitchTypeRound)
			ui.KeyInt(2)
			ui.Switch(&controls.switches[2], "").SwitchType(ui.SwitchTypeLine)
			ui.KeyInt(3)
			ui.Switch(&controls.switches[3], "").SwitchText("ON", "OFF")
			ui.KeyInt(4)
			ui.Switch(&controls.switches[4], "").SwitchIcons(debugCheckMark, debugCrossMark)
			ui.KeyInt(5)
			ui.Switch(&controls.switches[5], "").Small()
			ui.KeyInt(6)
			ui.Switch(&controls.switches[6], "").Loading(true)
		})
		ui.Row().Gap(20).Items(ui.Center).Children(func() {
			label("Slider")
			ui.Key("volume")
			ui.Slider(&controls.volume).Width(180)
			ui.Key("price")
			ui.Slider(&controls.price).Width(180).Marks(debugPriceMarks)
		})
		ui.Row().Gap(20).Items(ui.Center).Children(func() {
			label("Rate")
			ui.Key("stars")
			controls.stars.View("Rating", &controls.score)
			ui.Key("halves")
			controls.halves.View("Half stars", &controls.half)
			ui.Key("locked")
			controls.locked.View("Average", &controls.average)
		})
	})
}
