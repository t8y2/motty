// Code generated from latency.svg.
// Custom vector icon matching Motty's 24x24 Lucide outline style.

package icons

import "github.com/vivaui/viva/gfx"

// Latency is a compiled vector icon depicting ascending network signal bars
// paired with a response-time clock so the latency entry reads distinctly from
// system process / activity waveforms.
var Latency = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  2.0,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		// Top-left response-time clock (cx=7.4, cy=7.4, r=5.2)
		gfx.MoveTo(12.6, 7.4),
		gfx.CubicTo(12.6, 10.2719, 10.2719, 12.6, 7.4, 12.6),
		gfx.CubicTo(4.5281, 12.6, 2.2, 10.2719, 2.2, 7.4),
		gfx.CubicTo(2.2, 4.5281, 4.5281, 2.2, 7.4, 2.2),
		gfx.CubicTo(10.2719, 2.2, 12.6, 4.5281, 12.6, 7.4),
		gfx.ClosePath(),
		// Clock hands
		gfx.MoveTo(7.4, 4.9),
		gfx.LineTo(7.4, 7.4),
		gfx.LineTo(9.2, 8.5),
		// Four ascending ping signal bars (equal 5.3 spacing, baseline y=20.5)
		gfx.MoveTo(4.5, 17.8),
		gfx.LineTo(4.5, 20.5),
		gfx.MoveTo(9.8, 15.5),
		gfx.LineTo(9.8, 20.5),
		gfx.MoveTo(15.1, 10.8),
		gfx.LineTo(15.1, 20.5),
		gfx.MoveTo(20.4, 5.0),
		gfx.LineTo(20.4, 20.5),
	},
}
