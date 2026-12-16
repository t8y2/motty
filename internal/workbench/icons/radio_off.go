package icons

import "github.com/vivaui/viva/gfx"

// RadioTowerOff is RadioTower struck through, marking a paused connection.
var RadioTowerOff = gfx.Icon{
	ViewBox: RadioTower.ViewBox,
	Stroke:  RadioTower.Stroke,
	Cap:     RadioTower.Cap,
	Join:    RadioTower.Join,
	Commands: append(append([]gfx.PathCommand(nil), RadioTower.Commands...),
		gfx.MoveTo(3, 3),
		gfx.LineTo(21, 21),
	),
}
