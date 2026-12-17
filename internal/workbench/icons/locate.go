package icons

import "github.com/vivaui/viva/gfx"

// locate-fixed is a compiled vector icon.
var LocateFixed = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  2.0,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(2.0, 12.0),
		gfx.LineTo(5.0, 12.0),
		gfx.MoveTo(19.0, 12.0),
		gfx.LineTo(22.0, 12.0),
		gfx.MoveTo(12.0, 2.0),
		gfx.LineTo(12.0, 5.0),
		gfx.MoveTo(12.0, 19.0),
		gfx.LineTo(12.0, 22.0),
		gfx.MoveTo(19.0, 12.0),
		gfx.CubicTo(19.0, 15.866, 15.866, 19.0, 12.0, 19.0),
		gfx.CubicTo(8.13401, 19.0, 5.0, 15.866, 5.0, 12.0),
		gfx.CubicTo(5.0, 8.13401, 8.13401, 5.0, 12.0, 5.0),
		gfx.CubicTo(15.866, 5.0, 19.0, 8.13401, 19.0, 12.0),
		gfx.ClosePath(),
		gfx.MoveTo(13.0, 12.0),
		gfx.CubicTo(13.0, 12.5523, 12.5523, 13.0, 12.0, 13.0),
		gfx.CubicTo(11.4477, 13.0, 11.0, 12.5523, 11.0, 12.0),
		gfx.CubicTo(11.0, 11.4477, 11.4477, 11.0, 12.0, 11.0),
		gfx.CubicTo(12.5523, 11.0, 13.0, 11.4477, 13.0, 12.0),
		gfx.ClosePath(),
	},
}

// folder-input is a compiled vector icon.
var FolderInput = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  2.0,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(2.0, 9.0),
		gfx.LineTo(2.0, 5.0),
		gfx.CubicTo(2.0, 3.89543, 2.89543, 3.0, 4.0, 3.0),
		gfx.LineTo(7.9, 3.0),
		gfx.CubicTo(8.5675, 3.0, 9.1929, 3.3327, 9.59, 3.9),
		gfx.LineTo(10.4, 5.1),
		gfx.CubicTo(10.7971, 5.6673, 11.4025, 6.0, 12.07, 6.0),
		gfx.LineTo(20.0, 6.0),
		gfx.CubicTo(21.1046, 6.0, 22.0, 6.89543, 22.0, 8.0),
		gfx.LineTo(22.0, 18.0),
		gfx.CubicTo(22.0, 19.1046, 21.1046, 20.0, 20.0, 20.0),
		gfx.LineTo(4.0, 20.0),
		gfx.CubicTo(2.89543, 20.0, 2.0, 19.1046, 2.0, 18.0),
		gfx.LineTo(2.0, 17.0),
		gfx.MoveTo(2.0, 13.0),
		gfx.LineTo(12.0, 13.0),
		gfx.MoveTo(9.0, 16.0),
		gfx.LineTo(12.0, 13.0),
		gfx.LineTo(9.0, 10.0),
	},
}
