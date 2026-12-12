// Code generated from terminal-encoding.svg.
// Custom vector icon matching Motty's 24x24 Lucide outline style.

package icons

import "github.com/vivaui/viva/gfx"

// TerminalEncoding is a compiled vector icon depicting CJK/Latin character-set
// switching (文 ⇄ A) so the terminal encoding button reads distinctly from the
// globe used for the SSH browser and proxies.
var TerminalEncoding = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  2.0,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		// Top-left "文"
		gfx.MoveTo(7.0, 3.0),
		gfx.LineTo(7.0, 5.0),
		gfx.MoveTo(3.0, 5.5),
		gfx.LineTo(11.0, 5.5),
		gfx.MoveTo(9.5, 5.5),
		gfx.CubicTo(8.9, 8.3, 7.0, 10.5, 3.5, 11.5),
		gfx.MoveTo(4.8, 7.6),
		gfx.CubicTo(6.0, 9.2, 7.9, 10.5, 10.2, 11.3),
		// Bottom-right "A"
		gfx.MoveTo(13.5, 21.0),
		gfx.LineTo(17.0, 12.5),
		gfx.LineTo(20.5, 21.0),
		gfx.MoveTo(14.7, 18.5),
		gfx.LineTo(19.3, 18.5),
		// Top-right clockwise switch arrow
		gfx.MoveTo(14.5, 4.5),
		gfx.CubicTo(17.4, 4.5, 19.6, 6.6, 20.0, 9.5),
		gfx.MoveTo(17.8, 8.2),
		gfx.LineTo(20.0, 9.5),
		gfx.LineTo(21.0, 7.2),
		// Bottom-left counter-clockwise switch arrow
		gfx.MoveTo(9.5, 19.5),
		gfx.CubicTo(6.6, 19.5, 4.4, 17.4, 4.0, 14.5),
		gfx.MoveTo(6.2, 15.8),
		gfx.LineTo(4.0, 14.5),
		gfx.LineTo(3.0, 16.8),
	},
}
