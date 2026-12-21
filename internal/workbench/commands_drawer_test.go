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
	state.commands.collapsedGroups = map[string]bool{"ops": true}
	check("[ops]", "date", "pwd")
	state.commands.hiddenGroups = map[string]bool{"ops": true}
	check("date", "pwd")
	state.commands.hiddenGroups = map[string]bool{"": true}
	check("[ops]")
}

func TestCommandBarRestoresFilterButNotRootFold(t *testing.T) {
	state := &State{pal: &darkPalette, theme: darkPalette.theme()}
	state.restoreTerminalTools(savedState{
		CommandsCollapsedGroups: []string{"", "ops"},
		CommandsHiddenGroups:    []string{""},
	})
	if state.commands.collapsedGroups[""] || !state.commands.collapsedGroups["ops"] {
		t.Fatalf("restored folds = %v, want only ops", state.commands.collapsedGroups)
	}
	if state.commandGroupVisible("") || !state.commandGroupVisible("ops") {
		t.Fatalf("restored filter = %v, want only root commands hidden", state.commands.hiddenGroups)
	}
}

func TestCommandBarWrappedRootDivider(t *testing.T) {
	state := &State{theme: darkPalette.theme()}
	state.snippets.list = []snippet{{Name: "df", Group: "ops"}, {Name: "pwd"}}
	sections := state.commandSections()
	canvas := &gfx.Canvas{}
	width, _ := state.layoutCommandFlow(canvas, sections[:1], 0, nil)
	var left float32
	line := -1
	state.layoutCommandFlow(canvas, sections, width, func(_ int, index int, x float32, row int, _ float32) {
		if index == 1 {
			left, line = x, row
		}
	})
	if line != 1 || left != commandsSectionGapX {
		t.Fatalf("first root command at row %d, x %g, want a divider on the second row", line, left)
	}
}
