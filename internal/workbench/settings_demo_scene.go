package workbench

import (
	"math"

	"github.com/vivaui/viva/gfx"
)

// demoScene is the drawing kit the demos share: a small terminal or panel,
// lines of text on a grid, a typed command, the cursor, the pointer, a pill
// and a menu, each shown or hidden along the loop's time. Every color comes
// from the theme and the terminal's own colors, so a scene looks like the
// Motty it is shown in.
type demoScene struct {
	state  *State
	canvas *gfx.Canvas
	rect   gfx.Rect
	t      float32
	cell   float32 // the width of one character
	font   gfx.MonoFace
	// ligatures is whether the terminal draws its font's ligatures.
	ligatures bool
	runs      [1]gfx.TextRun
	// fg, bg, dim, green, red, yellow and blue are the terminal's colors.
	fg, bg, dim, green, red, yellow, blue gfx.Color
}

const (
	demoFontSize = float32(11.5)
	demoLine     = float32(19)
	demoPadX     = float32(12)
	demoPadY     = float32(10)
)

func newDemoScene(state *State, canvas *gfx.Canvas, rect gfx.Rect, t float32) demoScene {
	pal := state.pal
	ansi := func(index int) gfx.Color { return gfx.RGB(pal.ansi[index][0], pal.ansi[index][1], pal.ansi[index][2]) }
	cell, _ := canvas.MonoCellSize(demoFontSize, state.terminalFontFace)
	if cell <= 0 {
		cell = demoFontSize * 0.6
	}
	return demoScene{
		state: state, canvas: canvas, rect: rect, t: t, cell: cell, font: state.terminalFontFace,
		ligatures: !state.terminalLigaturesOff,
		fg:        pal.termFG, bg: pal.terminal, dim: withAlpha(pal.termFG, 0.5),
		green: ansi(2), red: ansi(1), yellow: ansi(3), blue: ansi(4),
	}
}

// ramp is how far the loop is from a to b, from 0 to 1.
func (s *demoScene) ramp(a, b float32) float32 {
	switch {
	case s.t <= a:
		return 0
	case s.t >= b:
		return 1
	}
	return (s.t - a) / (b - a)
}

// fx is the opacity of what the setting brings about: it appears just after
// the action, at 0.45, and fades as the loop ends. fx2 is the step after it.
func (s *demoScene) fx() float32  { return s.ramp(0.42, 0.48) * (1 - s.ramp(0.94, 1)) }
func (s *demoScene) fx2() float32 { return s.ramp(0.64, 0.70) * (1 - s.ramp(0.94, 1)) }

// gone is the opacity of what the action takes away: there until 0.42 and
// back as the loop starts over.
func (s *demoScene) gone() float32 { return 1 - s.ramp(0.42, 0.46)*(1-s.ramp(0.96, 1)) }

// typed is how many characters of a command typed along the loop show; late
// types it after the action instead of before.
func (s *demoScene) typed(value string, late bool) string {
	runes := []rune(value)
	progress := s.ramp(0.08, 0.34)
	if late {
		progress = s.ramp(0.46, 0.70)
	}
	return string(runes[:int(progress*float32(len(runes))+0.5)])
}

// terminal fills the scene with the terminal's background.
func (s *demoScene) terminal() {
	s.canvas.Rounded(s.rect, 8, s.bg)
}

// panel fills the scene with the page's quieter surface, for a scene about
// Motty's own tabs and panels rather than a terminal's text.
func (s *demoScene) panel() {
	s.canvas.Rounded(s.rect, 8, s.state.pal.surfaceSoft)
}

// at is the top left of a character cell: line n, column col.
func (s *demoScene) at(n int, col float32) (float32, float32) {
	return s.rect.X + demoPadX + col*s.cell, s.rect.Y + demoPadY + float32(n)*demoLine
}

// text draws value on line n from column col in the terminal's font.
func (s *demoScene) text(n int, col float32, value string, color gfx.Color, alpha float32) float32 {
	if value == "" || alpha <= 0 {
		return col + float32(len([]rune(value)))
	}
	x, y := s.at(n, col)
	color.Alpha *= alpha
	style := gfx.TextStyle{Size: demoFontSize, Color: color, Mono: true, MonoFace: s.font}
	// Words in the reader's language are set as words, not one character a
	// cell: the grid would spread Chinese apart.
	bounds := gfx.Rect{X: x, Y: y, Width: s.rect.X + s.rect.Width - x, Height: demoLine}
	if demoProse(value) {
		style = gfx.TextStyle{Size: demoFontSize, Color: color}
		s.canvas.Label(value, bounds, style)
		return col + float32(math.Ceil(float64(s.canvas.TextWidthStyle(value, style)/s.cell)))
	}
	// One run on the cell grid, shaped as a terminal line is: a font's
	// programming ligatures only where the terminal would draw them.
	cells := int32(len([]rune(value)))
	s.runs[0] = gfx.TextRun{Bytes: int32(len(value)), Cells: cells, Color: color, Ligatures: s.ligatures && cells > 1}
	s.canvas.LabelRuns(value, gfx.Rect{X: x, Y: y, Width: float32(cells) * s.cell, Height: demoLine}, style, s.cell, s.runs[:1])
	return col + float32(cells)
}

// demoProse reports whether value has a character beyond ASCII and the
// signs a terminal font draws: a word of an interface language.
func demoProse(value string) bool {
	for _, r := range value {
		if r >= 0x2E80 {
			return true
		}
	}
	return false
}

// prompt draws the shell's prompt on line n and returns the column after it.
func (s *demoScene) prompt(n int) float32 {
	return s.text(n, 0, "~$ ", s.green, 1)
}

// cursor draws the block cursor at a cell, blinking once a second while the
// loop plays.
func (s *demoScene) cursor(n int, col float32, alpha float32) {
	if alpha <= 0 {
		return
	}
	if s.t < settingsDemoStill && int(s.t*8)%2 == 1 {
		return
	}
	x, y := s.at(n, col)
	color := s.fg
	color.Alpha *= alpha
	s.canvas.Fill(gfx.Rect{X: x, Y: y + 2, Width: s.cell, Height: demoLine - 4}, color)
}

// selection draws a selection that grows over cols columns of line n.
func (s *demoScene) selection(n int, col, cols float32) {
	grow := s.ramp(0.10, 0.38) * (1 - s.ramp(0.94, 1))
	if grow <= 0 {
		return
	}
	x, y := s.at(n, col)
	s.canvas.Fill(gfx.Rect{X: x, Y: y, Width: cols * s.cell * grow, Height: demoLine}, withAlpha(s.state.pal.selection, 0.75))
}

// pointer draws the mouse pointer moving from one point to another by 0.35
// and the ring of its click just after, at scene coordinates.
func (s *demoScene) pointer(ax, ay, bx, by float32) {
	move := s.ramp(0, 0.35)
	move = move * move * (3 - 2*move)
	x, y := s.rect.X+ax+(bx-ax)*move, s.rect.Y+ay+(by-ay)*move
	if ring := s.ramp(0.38, 0.52); ring > 0 && ring < 1 {
		size := 6 + 16*ring
		alpha := min(ring*6, 1) * (1 - ring)
		s.canvas.RoundedOutline(gfx.Rect{X: x - size/2, Y: y - size/2, Width: size, Height: size}, size/2, 2, withAlpha(s.state.pal.accent, alpha))
	}
	arrow := gfx.NewPath(14, 18,
		gfx.MoveTo(1, 1), gfx.LineTo(1, 15), gfx.LineTo(5, 11.5), gfx.LineTo(7.6, 17),
		gfx.LineTo(9.8, 16), gfx.LineTo(7.2, 10.6), gfx.LineTo(13, 10.6), gfx.ClosePath())
	s.canvas.DrawPath(arrow, gfx.Rect{X: x, Y: y, Width: 14, Height: 18}, gfx.PathStyle{
		Fill: gfx.RGB(255, 255, 255), Stroke: gfx.RGB(17, 17, 17), StrokeWidth: 1.2,
	})
}

// pointerAt is pointer to a character cell.
func (s *demoScene) pointerAt(ax, ay float32, n int, col float32) {
	x, y := s.at(n, col)
	s.pointer(ax, ay, x-s.rect.X, y-s.rect.Y+demoLine/2)
}

// pill draws a small label in the scene's top right corner, or at the
// bottom when low is set.
func (s *demoScene) pill(value string, color gfx.Color, alpha float32, low bool) {
	if alpha <= 0 {
		return
	}
	pal := s.state.pal
	width := s.canvas.TextWidth(value, metrics.FontSizeS) + 16
	box := gfx.Rect{X: s.rect.X + s.rect.Width - width - 10, Y: s.rect.Y + 10, Width: width, Height: 22}
	if low {
		box.Y = s.rect.Y + s.rect.Height - box.Height - 10
	}
	s.chip(box, value, color, alpha, pal.surface)
}

// chip draws words on a rounded surface.
func (s *demoScene) chip(box gfx.Rect, value string, color gfx.Color, alpha float32, fill gfx.Color) {
	pal := s.state.pal
	fill.Alpha *= alpha
	border := withAlpha(pal.line, alpha)
	s.canvas.RoundedBorder(box, 6, 1, border, fill)
	color.Alpha *= alpha
	s.canvas.LabelCenter(value, box, gfx.TextStyle{Size: metrics.FontSizeS, Color: color})
}

// words draws interface text at scene coordinates.
func (s *demoScene) words(x, y float32, value string, color gfx.Color, alpha float32, weight float32) {
	if alpha <= 0 || value == "" {
		return
	}
	color.Alpha *= alpha
	style := gfx.TextStyle{Size: metrics.FontSizeS, Weight: weight, Color: color}
	width := s.rect.Width - x - 8
	// A longer line in a larger interface font ends in an ellipsis inside
	// the scene rather than running past it.
	if s.canvas.TextWidthStyle(value, style) > width {
		value = demoFit(s.canvas, value, style, width)
	}
	s.canvas.Label(value, gfx.Rect{X: s.rect.X + x, Y: s.rect.Y + y, Width: width, Height: 16}, style)
}

// demoFit cuts value to width with an ellipsis.
func demoFit(canvas *gfx.Canvas, value string, style gfx.TextStyle, width float32) string {
	runes := []rune(value)
	for len(runes) > 0 && canvas.TextWidthStyle(string(runes)+"…", style) > width {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "…"
}

// demoMenu is a menu or a question drawn over the terminal: an optional
// title, a dim line and its rows, of which one may be chosen.
type demoMenu struct {
	title, detail string
	rows          []string
	chosen        int
	inline        bool // the rows on one line, as a question's answers
}

// menu draws the menu with its top left at scene coordinates; width zero
// fits it to the scene's right edge.
func (s *demoScene) menu(x, y, width float32, menu demoMenu, alpha float32) {
	if alpha <= 0 {
		return
	}
	pal := s.state.pal
	if width <= 0 {
		width = s.rect.Width - x - 12
	}
	lines := len(menu.rows)
	if menu.inline {
		lines = 1
	}
	if menu.title != "" {
		lines++
	}
	if menu.detail != "" {
		lines++
	}
	box := gfx.Rect{X: s.rect.X + x, Y: s.rect.Y + y, Width: width, Height: float32(lines)*18 + 10}
	s.canvas.RoundedBorder(box, 7, 1, withAlpha(pal.line, alpha), withAlpha(pal.surface, alpha))
	line := box.Y + 5
	draw := func(value string, color gfx.Color, weight float32, left float32) {
		color.Alpha *= alpha
		s.canvas.Label(value, gfx.Rect{X: left, Y: line, Width: box.X + box.Width - left - 6, Height: 18}, gfx.TextStyle{Size: metrics.FontSizeS, Weight: weight, Color: color})
	}
	if menu.title != "" {
		draw(menu.title, pal.text, gfx.WeightSemibold, box.X+9)
		line += 18
	}
	if menu.detail != "" {
		draw(menu.detail, pal.muted, gfx.WeightRegular, box.X+9)
		line += 18
	}
	if menu.inline {
		left := box.X + 9
		for index, row := range menu.rows {
			color := pal.text
			if index != len(menu.rows)-1 {
				color = pal.accent
			}
			draw(row, color, gfx.WeightRegular, left)
			left += s.canvas.TextWidth(row, metrics.FontSizeS) + 14
		}
		return
	}
	for index, row := range menu.rows {
		color := pal.text
		if index == menu.chosen {
			s.canvas.Rounded(gfx.Rect{X: box.X + 4, Y: line, Width: box.Width - 8, Height: 18}, 4, withAlpha(pal.accentSoft, alpha))
			color = pal.accent
		}
		draw(row, color, gfx.WeightRegular, box.X+10)
		line += 18
	}
}

// polyline draws the first part of a line through the points, at scene
// coordinates: progress is how much of its length is drawn.
func (s *demoScene) polyline(points []gfx.Point, progress float32, color gfx.Color, width float32, dashed bool) {
	if progress <= 0 || len(points) < 2 {
		return
	}
	var total float32
	for index := 1; index < len(points); index++ {
		total += demoDistance(points[index-1], points[index])
	}
	left := total * min(progress, 1)
	commands := []gfx.PathCommand{gfx.MoveTo(points[0].X, points[0].Y)}
	for index := 1; index < len(points) && left > 0; index++ {
		from, to := points[index-1], points[index]
		length := demoDistance(from, to)
		if length > left {
			share := left / length
			to = gfx.Point{X: from.X + (to.X-from.X)*share, Y: from.Y + (to.Y-from.Y)*share}
		}
		commands = append(commands, gfx.LineTo(to.X, to.Y))
		left -= length
	}
	path := gfx.NewPath(s.rect.Width, s.rect.Height, commands...)
	s.canvas.DrawPath(path, s.rect, gfx.PathStyle{Stroke: color, StrokeWidth: width, Dashed: dashed, Cap: gfx.CapRound, Join: gfx.JoinRound})
}

func demoDistance(a, b gfx.Point) float32 {
	return float32(math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y)))
}
