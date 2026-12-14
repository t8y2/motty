// Custom vector icon for the containerd container engine (24x24 ViewBox).

package icons

import "github.com/vivaui/viva/gfx"

// Containerd is a compiled vector icon depicting a container layer stack,
// distinct from Docker's whale and Podman's octagonal seal.
var Containerd = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  1.85,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		// Outer container body, drawn as a cube in the Lucide line style.
		gfx.MoveTo(12, 3),
		gfx.LineTo(20, 7.5),
		gfx.LineTo(20, 16.5),
		gfx.LineTo(12, 21),
		gfx.LineTo(4, 16.5),
		gfx.LineTo(4, 7.5),
		gfx.ClosePath(),
		// Top face split and the front edge between the two visible faces.
		gfx.MoveTo(4, 7.5),
		gfx.LineTo(12, 12),
		gfx.LineTo(20, 7.5),
		gfx.MoveTo(12, 12),
		gfx.LineTo(12, 21),
	},
}
