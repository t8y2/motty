// Custom vector icon for Podman container engine (24x24 ViewBox).

package icons

import "github.com/vivaui/viva/gfx"

// Podman is a compiled vector icon depicting Podman's octagonal pod shield
// with twin container-seal silhouettes inside, distinct from Docker's whale.
var Podman = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  1.85,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		// Octagonal Podman crest frame
		gfx.MoveTo(8.2, 2.5),
		gfx.LineTo(15.8, 2.5),
		gfx.LineTo(21.5, 8.2),
		gfx.LineTo(21.5, 15.8),
		gfx.LineTo(15.8, 21.5),
		gfx.LineTo(8.2, 21.5),
		gfx.LineTo(2.5, 15.8),
		gfx.LineTo(2.5, 8.2),
		gfx.ClosePath(),
		// Left seal head & torso arc
		gfx.MoveTo(6.6, 16.8),
		gfx.CubicTo(6.6, 13.6, 7.3, 9.2, 9.5, 9.2),
		gfx.CubicTo(11.3, 9.2, 11.7, 12.2, 11.7, 15.2),
		// Right seal head & torso arc (slightly taller)
		gfx.MoveTo(12.2, 15.2),
		gfx.CubicTo(12.2, 11.4, 12.9, 7.6, 15.0, 7.6),
		gfx.CubicTo(17.0, 7.6, 17.5, 12.0, 17.5, 16.8),
		// Pod wave base line
		gfx.MoveTo(5.8, 16.8),
		gfx.LineTo(18.2, 16.8),
	},
}
