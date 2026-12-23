package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// activeTabStyle selects how the window bar marks the tab in front. The fill
// and border still take the host colour where the style calls for it; this
// only picks the marker that a busy strip, a bright host colour or a dark
// theme cannot hide.
type activeTabStyle uint8

const (
	tabActiveAccent activeTabStyle = iota
	tabActiveUnderline
)

// defaultActiveTabStyle is the solid accent tab, the most visible marker on a
// busy strip and on either appearance.
func defaultActiveTabStyle() activeTabStyle { return tabActiveAccent }

func (style activeTabStyle) String() string {
	if style == tabActiveUnderline {
		return "underline"
	}
	return "accent"
}

func activeTabStyleFromString(value string) activeTabStyle {
	if strings.TrimSpace(value) == "underline" {
		return tabActiveUnderline
	}
	return tabActiveAccent
}

var settingsActiveTabStyleChoices = [...]activeTabStyle{tabActiveAccent, tabActiveUnderline}

func (state *State) settingsActiveTabStyleLabel(style activeTabStyle) string {
	m := state.messages
	if style == tabActiveAccent {
		return m.SettingsActiveTabAccent
	}
	return m.SettingsActiveTabUnderline
}

// activeTabLook is the painted appearance of one active tab under the chosen
// style. mark is the short centred indicator stripe painted inside the pill;
// accent marks a solid primary-coloured tab whose close hover uses the
// accent's own hot colour.
type activeTabLook struct {
	fill, edge, foreground gfx.Color
	border                 float32
	mark                   bool
	accent                 bool
}

func (state *State) activeTabLook(color string) activeTabLook {
	pal := state.pal
	if state.activeTabStyle == tabActiveAccent {
		edge := pal.accentHot
		if tabColored(color) {
			edge = tabBorderColor(pal, color, true)
		}
		return activeTabLook{
			fill: pal.accent, edge: edge, foreground: pal.onAccent, border: 1, accent: true,
		}
	}
	return activeTabLook{
		fill: tabFill(pal, pal.tabActive, color, true), edge: tabBorderColor(pal, color, true), foreground: pal.text, border: 1, mark: true,
	}
}

// tabActiveMark is shared by the window's tab declarations; see
// activeTabLook.mark.
func tabActiveMark(color gfx.Color, vertical bool) {
	if vertical {
		ui.Slot().Absolute().Left(0).Top(9).Bottom(9).Width(3).Radius(1.5).Background(color)
		return
	}
	ui.Slot().Absolute().Left(28).Right(28).Bottom(1).Height(2).Radius(1).Background(color)
}
