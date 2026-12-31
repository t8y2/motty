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
	row := ui.Column().MinHeight(page.rowHeight).PadSides(12, settingsRowPadX, 12, settingsRowPadX).Gap(8)
	page.markRow(row, label)
	page.matchAnchor(label, row, 0)
	row.Children(func() {
		ui.Column().FillWidth().Children(func() {
			ui.Wrap(label).FontSize(metrics.FontSizeM - 1).Color(pal.text)
			if description == "" {
				return
			}
			ui.Paragraph(description, 0).FontSize(metrics.FontSizeS).Color(pal.muted).MarginSides(1, 0, 0, 0)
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
					border, ink = pal.accent, pal.accent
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
				if page.pictureOption(card, id, words, chosen) {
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

// terminal is a small terminal's dark screen.
func (t thumbnail) terminal() { t.rounded(5, 5, 56, 32, 3, pictureTerminal) }

func pictureRGB(rgb uint32) gfx.Color {
	return gfx.Color{Red: float32(rgb>>16) / 255, Green: float32((rgb>>8)&255) / 255, Blue: float32(rgb&255) / 255, Alpha: 1}
}

// The drawings' own colors: they show a light or a dark window and a terminal
// whatever the interface's colors are.
var (
	pictureLight    = pictureRGB(0xFFFFFF)
	pictureLightInk = pictureRGB(0x1D1D20)
	pictureDark     = pictureRGB(0x2A2B31)
	pictureDarkInk  = pictureRGB(0xE6E6EA)
	pictureTerminal = pictureRGB(0x1E1F24)
	picturePrompt   = pictureRGB(0x22B07D)
	pictureLine     = pictureRGB(0x8A8A96)
	pictureGutter   = pictureRGB(0x5A5B66)
	pictureIdle     = pictureRGB(0x3A3B44)
	pictureTabIdle  = pictureRGB(0xC9C9D1)
	pictureBright   = pictureRGB(0xFF7B7B)
	pictureNormal   = pictureRGB(0xC24040)
	picturePathInk  = pictureRGB(0x45454D)
	picturePathEdge = pictureRGB(0x9A9AA2)
)

func pictureMono(size float32, color gfx.Color) gfx.TextStyle {
	return gfx.TextStyle{Size: size, Color: color, Mono: true}
}

// The drawings of each picture row's options.

// pictureOption keeps a picture's full target (including its caption) and
// the keyboard stop together even when the row wraps or scrolls off screen.
func (page *settingsPage) pictureOption(box ui.Box, id gfx.ID, label string, chosen bool) bool {
	hint := ""
	if id.Scope() == hitSettingsPictureIcon {
		hint = label
	}
	page.hitOn(box, id, label, gfx.HitOptions{Hint: hint,
		Role: gfx.RoleRadio, Value: label, Checked: chosen, Selected: chosen, SkipTab: !chosen, Cursor: gfx.PointerCursorHand,
	})
	return page.canvas() != nil && page.canvas().Clicked(id)
}

// Appearance previews share the line equally. At narrow widths use two
// complete pairs, keeping the original radio order across lines.
func (state *State) paintAppearanceMode(page *settingsPage) {
	// The custom colors a custom appearance edits are the same option, so a color
	// changed further down the page marks the row that chose the appearance.
	page.editing("theme", "application_theme")
	pal := state.pal
	const gap = float32(16)
	cols := len(settingsAppearanceChoices)
	minWidth := float32(104)
	for _, mode := range settingsAppearanceChoices {
		minWidth = max(minWidth, page.canvas().TextWidth(state.settingsAppearanceLabel(mode), metrics.FontSizeM-2)+10)
	}
	for cols > 1 && float32(cols)*(minWidth+gap) > page.width+gap {
		cols /= 2
	}
	w := (page.width+gap)/float32(cols) - gap
	h := min(88, max(62, w*0.44))
	view := &state.settings
	view.pictures = append(view.pictures, settingsPictureGroup{scope: hitSettingsPictureAppearance, count: len(settingsAppearanceChoices)})
	flow := ui.Flow().FillWidth().Gap(gap).LineGap(12).MarginSides(3, 0, 13, 0)
	// The row the cards fill is the row the option marks: nothing here goes
	// through settingsPictureRow, so the mark is taken by hand.
	page.markRow(flow, state.messages.SettingsAppearance)
	page.matchAnchor(state.messages.SettingsAppearance, flow, 0)
	flow.Children(func() {
		for i, mode := range settingsAppearanceChoices {
			id := hitSettingsPictureAppearance.At(i)
			chosen := state.appearanceMode == mode
			caption := state.settingsAppearanceLabel(mode)
			card := ui.Column().Width(w).Shrink(0).Gap(7).Items(ui.Center)
			card.Children(func() {
				ink := pal.text
				r := min(radius.surface, float32(9))
				preview := ui.Column().Size(w-4, h).Radius(r).Center()
				if chosen {
					ink = pal.accent
					preview.Ring(2, ink)
				} else if page.canvas().Hovered() == id {
					preview.Ring(1, pal.muted)
				}
				if page.canvas().FocusVisible() == id {
					card.Ring(2, pal.focus)
				}
				preview.Children(func() {
					ui.Slot().Size(max(w-8, 0), h-4).Draw(func(d *ui.DrawContext) { drawThemeWindow(d, mode, min(7, r)) })
				})
				ui.Text(caption).FontSize(metrics.FontSizeM - 2).Color(ink).LineHeight(18).MaxWidth(w).Ellipsis().EllipsisTooltip(true)
			})
			if page.pictureOption(card, id, caption, chosen) && !chosen {
				state.chooseAppearanceMode(mode)
				state.save()
			}
		}
	})
}

// Draw the same window in both halves of the system preview. Clip at the
// midpoint so the chrome and text stay registered at every display scale.
func drawThemeWindow(d *ui.DrawContext, mode appearanceMode, r float32) {
	c, b := d.Canvas, d.Rect
	c.ClipRounded(b, r)
	defer c.Unclip()
	draw := func(mode appearanceMode) {
		back, body, side, ink := pictureRGB(0xEDF0F5), pictureLight, pictureRGB(0xE7EBF2), pictureRGB(0xC9CFDB)
		switch mode {
		case appearancePinnedDark:
			back, body, side, ink = pictureRGB(0x313745), pictureRGB(0x292F3C), pictureRGB(0x1D222C), pictureRGB(0x7C879C)
		case appearanceCustom:
			back, body, side = pictureRGB(0xDFE2FC), pictureRGB(0xF6F6FF), pictureRGB(0xCCD1F0)
		}
		c.Fill(b, back)
		x, y := b.X+b.Width*.10, b.Y+b.Height*.2
		width := b.Width * .8
		t := thumbnail{canvas: c, x: x, y: y}
		t.rounded(-2, -1, width+4, b.Height, 7, withAlpha(pictureTerminal, .07))
		t.rounded(-1, 0, width+2, b.Height, 6, withAlpha(pictureTerminal, .12))
		c.ClipRounded(t.rect(0, 0, width, b.Height), min(6, r))
		t.fill(0, 0, width, b.Height, body)
		t.fill(0, 0, width*.29, b.Height, side)
		for j, col := range [...]uint32{0xFF705F, 0xFFC345, 0x32CB62} {
			t.rounded(6+float32(j)*7, 6, 4, 4, 2, pictureRGB(col))
		}
		t.rounded(width*.04, b.Height*.26, width*.21, 7, 2, ink)
		for j := range 3 {
			color := ink
			if j > 0 {
				color = ink.Mix(body, .44)
			}
			t.rounded(width*.36, b.Height*.26+float32(j)*10, width*.52, 4, 2, color)
		}
		c.Unclip()
	}
	if mode != appearanceFollowSystem {
		draw(mode)
		return
	}
	draw(appearancePinnedDark)
	left := b
	left.Width /= 2
	c.ClipRounded(left, 0)
	draw(appearancePinnedLight)
	c.Unclip()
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
