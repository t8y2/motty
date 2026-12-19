package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

const (
	tabColorNone = "none"
	// The swatches must not decide how wide the menu is: they shrink to the
	// width the menu already has, so the menu keeps the width its labels ask for
	// (about 166px in Chinese) instead of being stretched by a row of colours.
	// 21px is the cap, where a swatch nearly fills a 24px menu row.
	tabColorSwatchSize   = float32(21)
	tabColorSwatchGap    = float32(2)
	tabColorPaletteInset = float32(2)
	// The footer holds the swatches in a single row of the same height as a menu
	// item, with the swatches centred vertically inside it.
	tabColorFooterRows   = 1
	tabColorFooterHeight = contextMenuRow * tabColorFooterRows
)

// tabColored reports whether a tab draws a colour at all. An unset or malformed
// colour leaves the tab in the palette's ordinary greys.
func tabColored(color string) bool {
	return hostAccent(color).Alpha > 0
}

const (
	// A coloured tab at rest or under the pointer keeps the palette's quiet fill
	// with a faint wash of its colour, so the tab stays recessed. The open tab is
	// the one tab that shows its colour: a soft tint of it in the fill with a
	// clear border carrying the colour. Both stay gentle: a solid colour or a
	// near-pure stroke reads as a bright block beside the calm greys around it.
	tabColorWash       = float32(.12)
	tabColorActiveTint = float32(.34)
	tabColorBorderTint = float32(.60)

	// An open tab without a colour takes the accent as its outline, and in the
	// dark palette a wash of it in the fill, so it reads as the selected pill
	// without a mark of its own. The light palette already has the brightest
	// active fill, so mixing its accent there would dull it. The outline is
	// mixed only part way to the accent, which keeps it a quiet line instead of
	// a hard dark or white rim.
	tabActiveBorderTint = float32(.50)
	tabActiveAccentWash = float32(.12)

	// tabColorInkFloor is the least contrast a tab's name may fall to over its
	// fill. Painted names are small and medium weight, where 4.5:1 is the
	// readable floor. tabColorSoftening is the step a too-bright colour is mixed
	// in less by, and the steps bound how far that search runs.
	tabColorInkFloor       = float32(4.5)
	tabColorSoftening      = float32(.85)
	tabColorSofteningSteps = 12
)

// tabFill is the painted fill of a tab whose plain fill is base. A tab at rest
// or hovered gets the wash. The open tab gets its colour at full amount, mixed
// in a step at a time less when the colour is bright enough to sink the name
// below tabColorInkFloor: the tab then shows the colour it was given in the
// strongest form its name can be read over.
func tabFill(pal *palette, base gfx.Color, color string, active bool) gfx.Color {
	if !tabColored(color) {
		if active && pal.dark {
			return base.Mix(pal.accent, tabActiveAccentWash)
		}
		return base
	}
	if !active {
		return tintHostSurface(base, color, tabColorWash)
	}
	amount := tabColorActiveTint
	for range tabColorSofteningSteps {
		fill := tintHostSurface(base, color, amount)
		if inkContrast(fill, pal.text) >= tabColorInkFloor {
			return fill
		}
		amount *= tabColorSoftening
	}
	return base
}

// tabBorderColor is the outline of a tab: quiet at rest, and for the open tab
// the strong stroke close to its colour.
func tabBorderColor(pal *palette, color string, active bool) gfx.Color {
	if !active {
		return pal.line
	}
	if !tabColored(color) {
		return pal.windowStroke.Mix(pal.accent, tabActiveBorderTint)
	}
	return tintHostSurface(pal.windowStroke, color, tabColorBorderTint)
}

// tabShadow is the elevation of a tab: the open tab is raised above the strip
// with Viva's shadow-sm, which is the level meant for a selected tab.
func tabShadow(active bool) gfx.ShadowLevel {
	if active {
		return gfx.ShadowSM
	}
	return gfx.ShadowNone
}

// tabNumberInk dims a tab's number beside its name. The open coloured tab has
// less contrast to spare for that, so its number keeps the name's ink.
func tabNumberInk(foreground gfx.Color, color string, active bool) gfx.Color {
	if active && tabColored(color) {
		return foreground
	}
	return tabNumberColor(foreground)
}

// inkContrast is the WCAG contrast of two colours, which is how a name over a
// tab is judged. It compares the painted 8-bit colours, so a threshold means the
// same thing here as it does to an eye on the screen.
func inkContrast(a, b gfx.Color) float32 {
	return contrastRatio(rgb8(a), rgb8(b))
}

var hitTabColors = tree.Sub(tabMenuHits, tree.Name("tab-colors"))

// The order matches the reference design; the empty swatch clears the colour
// explicitly rather than reverting to the inherited one.
var tabColors = [...]string{tabColorNone, "#df302a", "#859900", "#b58900", "#268bd2", "#d33682", "#2aa198"}

// tabColorSwatchLayout is the side of one disc and the gap between discs for a
// row of room px. A label in a short language sets the menu's width, so seven
// swatches have to fit inside it rather than push it wider — the colour row must
// not decide how wide the menu is. tabColorSwatchSize is the largest side that
// still sits inside the 24px menu row; a menu narrower than that shows
// proportionally smaller discs and keeps its labels whole.
func tabColorSwatchLayout(room float32) (size, gap float32) {
	// Too small a disc is not worth clicking; below it the gaps tighten too, which
	// buys back more width than shrinking the disc further would.
	const minimum = float32(12)
	count := float32(len(tabColors))
	gap = tabColorSwatchGap
	size = (room - (count-1)*gap) / count
	if size > tabColorSwatchSize {
		return tabColorSwatchSize, gap
	}
	if size < minimum {
		gap = 2
		size = max((room-(count-1)*gap)/count, minimum)
	}
	return size, gap
}

func (state *State) tabColor(workspace layoutcore.WorkspaceInfo) string {
	if workspace.Color == tabColorNone {
		return ""
	}
	if workspace.Color != "" {
		return workspace.Color
	}
	// An older workspace keeps its connection's colour; only picking a swatch
	// overrides it.
	if session := state.tabSession(workspace); session != nil {
		return session.host.Color
	}
	return ""
}

func (state *State) clickTabColor(workspace layoutcore.WorkspaceID, id gfx.ID) bool {
	index, ok := id.In(hitTabColors)
	if !ok || index < 0 || index >= len(tabColors) {
		return false
	}
	if state.deck.SetColor(workspace, tabColors[index]) == nil {
		state.rebuildTabOptions()
		state.save()
	}
	return true
}

// declareTabColorRow declares the swatches of the tab menu's last row in the
// page, centred across the room the menu gave the row.
func (state *State) declareTabColorRow(bounds gfx.Rect) {
	index, ok := state.workspaceTab(state.tabMenu.workspace)
	if !ok {
		return
	}
	m := state.messages
	labels := [...]string{m.ColorNone, m.ColorRed, m.ColorGreen, m.ColorYellow, m.ColorBlue, m.ColorPink, m.ColorTeal}
	selected := state.tabColor(state.workspaceTabs[index])
	size, gap := tabColorSwatchLayout(bounds.Width - 2*tabColorPaletteInset)
	ui.Row().FillWidth().Height(bounds.Height).Items(ui.Center).Justify(ui.Center).Gap(gap).Children(func() {
		for i, color := range tabColors {
			checked := strings.EqualFold(selected, color) || selected == "" && color == tabColorNone
			ui.ColorSwatch(hostAccent(color), checked, labels[i]).Hit(hitTabColors.At(i), labels[i]).
				Size(size, size).Shrink(0).Flush().TabStop(checked)
		}
	})
}

// tabMenuColorKey moves focus across the colour row with the arrow keys, as a
// radio group does; the selected swatch is the row's single Tab stop.
func (state *State) tabMenuColorKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if !state.tabMenu.open || event.Release {
		return gfx.EventResult{}, false
	}
	var options [len(tabColors)]components.RadioOption
	for index := range tabColors {
		options[index] = components.RadioOption{ID: hitTabColors.At(index)}
	}
	next, ok := components.RadioGroupKeyDown(event.Target, options[:], components.DirectionLTR, event.Key)
	if !ok {
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true}, true
}
