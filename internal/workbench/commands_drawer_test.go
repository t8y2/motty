package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestCommandBarRootCommands(t *testing.T) {
	state := &State{theme: darkPalette.theme()}
	state.snippets.list = []snippet{
		{Name: "pwd"},
		{Name: "df", Group: "ops/disk"},
		{Name: "date"},
	}
	// Older versions could fold the synthetic heading for root commands.
	state.commands.collapsedGroups = map[string]bool{"": true}
	check := func(want ...string) {
		t.Helper()
		sections := state.commandSections()
		var rows, chips []string
		label := func(section, index int) string {
			if index < 0 {
				return "[" + sections[section].label + "]"
			}
			return state.snippets.list[index].Name
		}
		state.layoutCommandRows(sections, func(section, index int, _, _ float32) {
			rows = append(rows, label(section, index))
		})
		if !slices.Equal(rows, want) {
			t.Errorf("sidebar = %v, want %v", rows, want)
		}
		for _, width := range []float32{0, 120} {
			chips = chips[:0]
			state.layoutCommandFlow(&gfx.Canvas{}, sections, width, func(section, index int, _ float32, _ int, _ float32) {
				chips = append(chips, label(section, index))
			})
			if !slices.Equal(chips, want) {
				t.Errorf("strip at width %g = %v, want %v", width, chips, want)
			}
		}
	}
	check("[ops]", "[disk]", "df", "pwd", "date")
	state.commands.sort = commandsSortName
	state.commands.collapsedGroups["ops"] = true
	check("[ops]", "date", "pwd")
	state.commands.hiddenGroups = map[string]bool{"ops": true}
	check("date", "pwd")
	state.commands.hiddenGroups = map[string]bool{"": true}
	check("[ops]")
}
