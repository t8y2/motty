package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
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

func TestCommandBarChosenIconFollowsPinAndPlacement(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.commands.shown = true
	state.snippets.list = []snippet{{Name: "Disk usage", Command: "df", Group: "Ops"}}
	state.refreshSnippets()
	driver := paneDriver(t, state, gfx.Size{Width: 940, Height: 620})
	check := func(id gfx.ID, want bool) float32 {
		t.Helper()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		bounds := hitOf(t, driver, id).Bounds
		// A command's only vector artwork is its leading glyph. Check
		// inside the hit area to exclude the pin and folder chevrons.
		painted := slices.ContainsFunc(driver.Snapshot().Primitives, func(p app.Primitive) bool {
			return p.Kind == app.TrianglePrimitive && pointInRect(p.Points[0].X, p.Points[0].Y, bounds)
		})
		if painted != want {
			t.Fatalf("icon in %v = %v, want %v", id, painted, want)
		}
		return bounds.Width
	}
	tag, pin := hitCommandsTag.At(0), hitCommandPin.At(0)
	plain := check(tag, false)
	state.setInlineSnippetIcon(snippetIconServer)
	chosen := check(tag, true)
	if chosen != plain+commandsTagIconSize+commandsTagIconGap {
		t.Fatalf("text width %g, width with icon %g", plain, chosen)
	}
	state.toggleCommandPin(0)
	if got := check(pin, true); got != chosen {
		t.Fatalf("pin width %g, strip width %g", got, chosen)
	}
	state.setCommandsPlacement(commandsPlacementSide)
	state.setAppearance(appearanceLight)
	check(tag, true)
	check(pin, true)
	state.setInlineSnippetIcon(snippetIconAuto)
	check(tag, false)
	if got := check(pin, false); got != plain {
		t.Fatalf("reset icon left the pin at width %g, want %g", got, plain)
	}
}
