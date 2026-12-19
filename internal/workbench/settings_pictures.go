package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// A picture row is a choice whose options are easier seen than named: each
// option is a card with a small drawing of what it does above its name, as the
// theme, the cursor or the tab strip. The cards go under the setting's name and
// fold onto more lines in a narrow card. They are one radio group: Tab reaches
// the chosen card, and the arrow keys move along the cards and choose as they
// move (settingsPictureKey), as a page Choice does.

const (
	settingsPictureWidth  = float32(66)
	settingsPictureHeight = float32(42)
	settingsPictureCard   = float32(80) // the thumbnail, the padding and the border
)

var settingsPictureHits = tree.Feature("settings-pictures")

// The cards of each picture row, by the option's index.
var (
	hitSettingsPictureAppearance = tree.Sub(settingsPictureHits, tree.Name("appearance"))
	hitSettingsPictureTabs       = tree.Sub(settingsPictureHits, tree.Name("tab-orientation"))
	hitSettingsPictureToolbar    = tree.Sub(settingsPictureHits, tree.Name("toolbar-position"))
	hitSettingsPictureIcon       = tree.Sub(settingsPictureHits, tree.Name("icon-color"))
	hitSettingsPictureGutter     = tree.Sub(settingsPictureHits, tree.Name("gutter"))
	hitSettingsPictureCursor     = tree.Sub(settingsPictureHits, tree.Name("cursor-style"))
	hitSettingsPictureIntense    = tree.Sub(settingsPictureHits, tree.Name("intense"))
	hitSettingsPicturePath       = tree.Sub(settingsPictureHits, tree.Name("path-style"))
)

// settingsPictureGroup is a picture row the page declared, for the arrow keys.
type settingsPictureGroup struct {
	scope gfx.Scope
	count int
}

// settingsPictureRow is a row whose options are cards: value is what the cards
// write, picture declares an option's drawing, and changed runs after the user
// picks another option, when value already holds it.
func settingsPictureRow[T comparable](page *settingsPage, scope gfx.Scope, label, description string, value *T, choices []T, name func(T) string, cardWidth float32, picture func(T), changed func()) {
	state := page.state
	pal := state.pal
	view := &state.settings
	view.pictures = append(view.pictures, settingsPictureGroup{scope: scope, count: len(choices)})
	page.separator()
	row := ui.Column().MinHeight(page.rowHeight).PadSides(12, 18, 12, 18).Gap(8)
	page.markRow(row)
	page.matchAnchor(label, row, 0)
	row.Children(func() {
		ui.Column().FillWidth().Children(func() {
			ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
			if description == "" {
				return
			}
			ui.Paragraph(description, settingsDescLines).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15).MarginSides(1, 0, 0, 0)
		})
		// Every card of the row is as wide as its longest name needs, so no
		// name is cut and the cards line up.
		for _, option := range choices {
			cardWidth = max(cardWidth, page.canvas().TextWidth(name(option), metrics.FontSizeS)+16)
		}
		picked := -1
		ui.Flow().Gap(8).LineGap(8).FillWidth().Children(func() {
			for index, option := range choices {
				words := name(option)
				chosen := *value == option
				// The border is the same width on every card, so choosing one moves
				// none of them; the chosen card's ring is drawn over it.
				border, ink := pal.line, pal.muted
				if chosen {
					border, ink = pal.text, pal.text
				}
				// The card has no identity of its own (its hit is the page's), so
				// it takes its hover, press and focus looks from the canvas.
				id := scope.At(index)
				canvas := page.canvas()
				background := pal.surface
				switch {
				case canvas != nil && canvas.Pressed() == id:
					background = pal.surfaceHot
				case canvas != nil && canvas.Hovered() == id:
					background = pal.surfaceSoft
				}
				card := ui.Column().Width(cardWidth).Shrink(0).PadSides(5, 5, 4, 5).Gap(3).Items(ui.Center).
					Background(background).Radius(radius.control).Border(1, border)
				if canvas != nil && canvas.FocusVisible() == id {
					card = card.Ring(2, pal.focus)
				}
				if chosen {
					card.DrawOver(func(d *ui.DrawContext) {
						d.Canvas.RoundedOutline(d.Rect, radius.control, 2, border)
					})
				}
				card.Children(func() {
					picture(option)
					ui.Text(words).FontSize(metrics.FontSizeS).Color(ink).LineHeight(16).Ellipsis().MaxWidth(cardWidth - 12)
				})
				// The hit is the page's, painted once it is laid out, so a card
				// scrolled out of view stays a stop of the keyboard, as the page's
				// other controls do.
				page.hitOn(card, id, words, gfx.HitOptions{
					Role: gfx.RoleRadio, Value: words, Checked: chosen, Selected: chosen, SkipTab: !chosen, Cursor: gfx.PointerCursorHand,
				})
				if canvas != nil && canvas.Clicked(id) {
					picked = index
				}
			}
		})
		if picked >= 0 && *value != choices[picked] {
			*value = choices[picked]
			if changed != nil {
				changed()
			}
		}
	})
}

// settingsPictureKey moves along a picture row with the arrow keys, choosing
// the card it moves to, as a radio group does.
func (state *State) settingsPictureKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	// A modified arrow is a shortcut, not a move, as for a page Choice.
	if event.Release || event.Modifiers != 0 {
		return gfx.EventResult{}, false
	}
	for _, group := range state.settings.pictures {
		if _, found := event.Target.In(group.scope); !found {
			continue
		}
		if event.Key == gfx.KeyHome || event.Key == gfx.KeyEnd {
			next := group.scope.At(0)
			if event.Key == gfx.KeyEnd {
				next = group.scope.At(group.count - 1)
			}
			return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true, Activate: next}, true
		}
		var buffer [8]components.RadioOption
		options := buffer[:0]
		for index := range group.count {
			options = append(options, components.RadioOption{ID: group.scope.At(index)})
		}
		if next, handled := components.RadioGroupKeyDown(event.Target, options, components.DirectionLTR, event.Key); handled {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true, Activate: next}, true
		}
	}
	return gfx.EventResult{}, false
}

// settingsThumbnail declares a drawing of an option, painted by paint into
// the thumbnail's rectangle.
func (state *State) settingsThumbnail(paint func(*gfx.Canvas, thumbnail)) {
	back := state.pal.surfaceSoft
	ui.Slot().Size(settingsPictureWidth, settingsPictureHeight).Shrink(0).Draw(func(d *ui.DrawContext) {
		t := thumbnail{canvas: d.Canvas, x: d.Rect.X, y: d.Rect.Y}
		t.rounded(0, 0, settingsPictureWidth, settingsPictureHeight, 5, back)
		paint(d.Canvas, t)
	})
}

// thumbnail draws in the coordinates of a 66 by 42 drawing.
type thumbnail struct {
	canvas *gfx.Canvas
	x, y   float32
}

func (t thumbnail) rect(x, y, width, height float32) gfx.Rect {
	return gfx.Rect{X: t.x + x, Y: t.y + y, Width: width, Height: height}
}

func (t thumbnail) rounded(x, y, width, height, corner float32, color gfx.Color) {
	t.canvas.Rounded(t.rect(x, y, width, height), corner, color)
}

func (t thumbnail) fill(x, y, width, height float32, color gfx.Color) {
	t.canvas.Fill(t.rect(x, y, width, height), color)
}

// text draws a line whose top is at y, height tall.
func (t thumbnail) text(value string, x, y, height float32, style gfx.TextStyle) {
	t.canvas.Label(value, t.rect(x, y, settingsPictureWidth-x, height), style)
}

// window is a small application window: a sidebar and lines of text.
func (t thumbnail) window(body, side, ink gfx.Color) {
	t.rounded(5, 5, 56, 32, 3, body)
	t.rounded(5, 5, 16, 32, 3, side)
	t.rounded(25, 12, 20, 3, 1.5, ink)
	t.rounded(25, 19, 30, 3, 1.5, withAlpha(ink, .5))
	t.rounded(25, 26, 24, 3, 1.5, withAlpha(ink, .5))
}

// terminal is a small terminal's dark screen.
func (t thumbnail) terminal() { t.rounded(5, 5, 56, 32, 3, pictureTerminal) }

func pictureRGB(rgb uint32) gfx.Color {
	return gfx.Color{Red: float32(rgb>>16) / 255, Green: float32((rgb>>8)&255) / 255, Blue: float32(rgb&255) / 255, Alpha: 1}
}

// The drawings' own colors: they show a light or a dark window and a terminal
// whatever the interface's colors are.
var (
	pictureLight     = pictureRGB(0xFFFFFF)
	pictureLightSide = pictureRGB(0xEDEDF1)
	pictureLightInk  = pictureRGB(0x1D1D20)
	pictureDark      = pictureRGB(0x2A2B31)
	pictureDarkSide  = pictureRGB(0x1E1F24)
	pictureDarkInk   = pictureRGB(0xE6E6EA)
	pictureTerminal  = pictureRGB(0x1E1F24)
	picturePrompt    = pictureRGB(0x22B07D)
	pictureLine      = pictureRGB(0x8A8A96)
	pictureGutter    = pictureRGB(0x5A5B66)
	pictureIdle      = pictureRGB(0x3A3B44)
	pictureTabIdle   = pictureRGB(0xC9C9D1)
	pictureBright    = pictureRGB(0xFF7B7B)
	pictureNormal    = pictureRGB(0xC24040)
	picturePathInk   = pictureRGB(0x45454D)
	picturePathEdge  = pictureRGB(0x9A9AA2)
	pictureCustom    = pictureRGB(0x1F2A3A)
	pictureCustomBar = pictureRGB(0x18222F)
	pictureCustomInk = pictureRGB(0xE2E7EE)
	pictureCustomDot = pictureRGB(0xF5A524)
)

func pictureMono(size float32, color gfx.Color) gfx.TextStyle {
	return gfx.TextStyle{Size: size, Color: color, Mono: true}
}

// The drawings of each picture row's options.

func (state *State) pictureAppearance(mode appearanceMode) {
	state.settingsThumbnail(func(canvas *gfx.Canvas, t thumbnail) {
		switch mode {
		case appearancePinnedLight:
			t.window(pictureLight, pictureLightSide, pictureLightInk)
		case appearancePinnedDark:
			t.window(pictureDark, pictureDarkSide, pictureDarkInk)
		case appearanceCustom:
			t.window(pictureCustom, pictureCustomBar, pictureCustomInk)
			canvas.Rounded(t.rect(46, 25, 12, 12), 6, pictureLight)
			canvas.Rounded(t.rect(47.5, 26.5, 9, 9), 4.5, pictureCustomDot)
		default:
			// The system's own: dark, with its left part light.
			t.window(pictureDark, pictureDarkSide, pictureDarkInk)
			canvas.ClipRounded(t.rect(5, 5, 28, 32), 0)
			t.window(pictureLight, pictureLightSide, pictureLightInk)
			canvas.Unclip()
		}
	})
}

func (state *State) pictureTabOrientation(orientation tabOrientation) {
	state.settingsThumbnail(func(_ *gfx.Canvas, t thumbnail) {
		t.rounded(5, 5, 56, 32, 3, pictureLight)
		if orientation == tabsVertical {
			t.rounded(8, 8, 14, 5, 2, pictureLightInk)
			t.rounded(8, 15, 14, 5, 2, pictureTabIdle)
			t.rounded(8, 22, 14, 5, 2, pictureTabIdle)
			t.rounded(25, 8, 33, 26, 2, pictureTerminal)
			return
		}
		t.rounded(8, 8, 14, 5, 2, pictureLightInk)
		t.rounded(24, 8, 14, 5, 2, pictureTabIdle)
		t.rounded(40, 8, 14, 5, 2, pictureTabIdle)
		t.rounded(8, 16, 50, 18, 2, pictureTerminal)
	})
}

func (state *State) pictureToolbarPosition(position terminalToolbarPosition) {
	state.settingsThumbnail(func(_ *gfx.Canvas, t thumbnail) {
		t.terminal()
		left, right := pictureIdle, pictureGutter
		if position == terminalToolbarLeft {
			left, right = pictureGutter, pictureIdle
		}
		t.rounded(7, 7, 5, 28, 2, left)
		t.fill(16, 12, 26, 2.5, picturePrompt)
		t.fill(16, 17, 34, 2.5, pictureLine)
		t.rounded(54, 7, 5, 28, 2, right)
	})
}

func (state *State) pictureCursorStyle(style terminalCursorStyle) {
	state.settingsThumbnail(func(_ *gfx.Canvas, t thumbnail) {
		t.terminal()
		t.text("$ ls", 11, 15, 12, pictureMono(10, picturePrompt))
		switch style {
		case cursorBar:
			t.fill(38, 16, 1.6, 11, pictureDarkInk)
		case cursorUnderline:
			t.fill(38, 26, 6, 1.8, pictureDarkInk)
		default:
			t.fill(38, 16, 6, 11, pictureDarkInk)
		}
	})
}

func (state *State) pictureGutter(gutter terminalGutter) {
	state.settingsThumbnail(func(canvas *gfx.Canvas, t thumbnail) {
		t.terminal()
		style := pictureMono(5.5, pictureGutter)
		// The lines start after the gutter's widest label, measured.
		x := float32(10)
		for line, label := range [3][2]string{{"1", "09:12"}, {"2", "09:12"}, {"3", "09:13"}} {
			var words string
			switch gutter {
			case gutterNumbers:
				words = label[0]
			case gutterTime:
				words = label[1]
			case gutterBoth:
				words = label[0] + " " + label[1]
			default:
				continue
			}
			t.text(words, 8, 8+7*float32(line), 8, style)
			x = max(x, 8+canvas.TextWidthStyle(words, style)+3)
		}
		room := 58 - x
		for line, share := range [3]float32{.75, 1, .6} {
			t.fill(x, 11+7*float32(line), room*share, 2.5, pictureLine)
		}
	})
}

func (state *State) pictureIntense(style terminalIntense) {
	state.settingsThumbnail(func(_ *gfx.Canvas, t thumbnail) {
		t.terminal()
		color, weight := pictureNormal, float32(gfx.WeightRegular)
		if style == intenseBoth || style == intenseBright {
			color = pictureBright
		}
		if style == intenseBoth || style == intenseBold {
			weight = gfx.WeightBold
		}
		t.text("Error", 11, 15, 12, gfx.TextStyle{Size: 10, Weight: weight, Color: color, Mono: true})
	})
}

func (state *State) picturePath(input bool) {
	state.settingsThumbnail(func(canvas *gfx.Canvas, t thumbnail) {
		// The path stays inside its field.
		canvas.ClipRounded(t.rect(5, 14, 56, 13), 3)
		defer canvas.Unclip()
		if input {
			canvas.RoundedBorder(t.rect(5, 14, 56, 13), 3, 1, picturePathEdge, pictureLight)
			t.text("/var/log", 8, 16, 9, pictureMono(6.5, picturePathInk))
			return
		}
		t.rounded(5, 14, 56, 13, 3, pictureLight)
		t.text("var › log › nginx", 8, 16, 9, gfx.TextStyle{Size: 6.5, Color: picturePathInk})
	})
}

// pictureIcon is the application's icon in a color, as the Dock shows it, on
// a thumbnail of the same size as the other rows' drawings.
func (state *State) pictureIcon(color iconColor) {
	ui.Column().Size(settingsPictureWidth, settingsPictureHeight).Shrink(0).Radius(5).Background(state.pal.surfaceSoft).Center().Children(func() {
		ui.Image(color.previewBitmap()).Size(30, 30).Shrink(0)
	})
}
