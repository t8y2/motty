package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"strings"
)

const aiCommandHeight = 38

var aiCommands = []string{"/compact", "/usage"}

func matchAICommands(value string, composing bool) []string {
	if composing || !strings.HasPrefix(value, "/") {
		return nil
	}
	var out []string
	for _, name := range aiCommands {
		if strings.HasPrefix(name, value) {
			out = append(out, name)
		}
	}
	return out
}
func (a *aiState) commands() []string {
	_, ime := a.input.Composition()
	v := a.input.String()
	if a.meter.dismissed == v {
		return nil
	}
	return matchAICommands(v, ime)
}
func (s *State) commandKey(k gfx.Key) bool {
	a := &s.ai
	list := a.commands()
	if len(list) == 0 {
		return false
	}
	i := a.meter.selected % len(list)
	if k == gfx.KeyUp || k == gfx.KeyDown {
		a.meter.navigated = true
	}
	switch k {
	case gfx.KeyEscape:
		a.meter.dismissed = a.input.String()
	case gfx.KeyDown:
		a.meter.selected = (i + 1) % len(list)
	case gfx.KeyUp:
		a.meter.selected = (i + len(list) - 1) % len(list)
	case gfx.KeyTab:
		a.input = text.Editor{}
		a.input.Insert(list[i])
		a.meter.selected = 0
	case gfx.KeyEnter:
		if a.input.String() != list[i] && !a.meter.navigated {
			return s.commandKey(gfx.KeyTab)
		}
		s.runCommand(list[i])
	default:
		return false
	}
	return true
}
func (s *State) runCommand(name string) {
	a := &s.ai
	a.input = text.Editor{}
	a.meter.selected = 0
	a.meter.dismissed = ""
	a.meter.navigated = false
	switch name {
	case "/compact":
		s.requestAICompact()
	case "/usage":
		s.updateAIMeter()
		a.meter.show()
	}
}
func (s *State) declareCommands() {
	a := &s.ai
	list := a.commands()
	if len(list) == 0 {
		return
	}
	ui.Column().FillWidth().Pad(4).Border(1, s.pal.line).Background(s.pal.surface).Radius(radius.popup).Children(func() {
		for i, name := range list {
			bg := s.pal.surface
			selected := i == a.meter.selected%len(list)
			if selected {
				bg = s.pal.surfaceHot
			}
			id := hitAICommands.At(i)
			ui.Row().FillWidth().Height(aiCommandHeight).Items(ui.Center).Gap(9).PadX(10).Radius(radius.item).Background(bg).Hover(ui.Look{}.Background(s.pal.surfaceHot)).HitWith(id, name, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true}).Children(func() {
				icon := iconGauge
				if name == "/compact" {
					icon = iconChevronsCollapse
				}
				ui.Icon(lucideIcons[icon]).Size(16, 16).Color(s.pal.muted).Shrink(0)
				ui.Text(name).Color(s.pal.text).Weight(gfx.WeightMedium).Width(83).Shrink(0)
				desc := s.messages.AISettings.UsageCommand
				if name == "/compact" {
					desc = s.compactText(0)
				}
				ui.Text(desc).Color(s.pal.muted).FontSize(aiSizes.small).Ellipsis().Grow(1).MinWidth(0)
				if selected {
					ui.Text("↵").Color(s.pal.muted).Shrink(0)
				}
			})
		}
	})
}
