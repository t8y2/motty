package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
)

func TestCommandDrawerDrag(t *testing.T) {
	for _, placement := range commandsPlacementChoices {
		state, _, _, shell := liveSession(t)
		state.commands.shown = true
		state.commands.placement = placement
		state.commands.sort = commandsSortCustom
		state.snippets.list = []snippet{
			{Name: "first", Group: "A", Command: "echo first"},
			{Name: "second", Group: "A", Command: "echo second"},
			{Name: "third", Group: "B", Command: "echo third"},
		}
		state.refreshSnippets()
		if !state.saveResult() {
			t.Fatal(state.status)
		}
		before := shell.typed()
		driver := paneDriver(t, state, gfx.Size{Width: 1040, Height: 660})
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(driver.Paint())
		drag := func(source, target gfx.ID, after, cancel bool) {
			t.Helper()
			from, to := hitOf(t, driver, source).Bounds, hitOf(t, driver, target).Bounds
			x, y := to.X+to.Width/2, to.Y+to.Height/2
			fraction := float32(0.2)
			if after {
				fraction = 0.8
			}
			if placement == commandsPlacementSide {
				y = to.Y + to.Height*fraction
			} else {
				x = to.X + to.Width*fraction
			}
			must(driver.Press(from.X+from.Width/2, from.Y+from.Height/2, gfx.PointerButtonPrimary))
			must(driver.Move(x, y))
			must(driver.Paint())
			if !state.commands.drag.state.Dragging() {
				t.Fatalf("no drag at placement %v", placement)
			}
			if cancel {
				must(driver.Key(gfx.KeyEscape, 0))
			}
			must(driver.Release(x, y, gfx.PointerButtonPrimary))
			must(driver.Paint())
			if shell.typed() != before {
				t.Fatalf("drag sent input %q", shell.typed())
			}
		}
		drag(hitCommandsTag.At(0), hitCommandsTag.At(1), true, true)
		if state.snippets.list[0].Name != "first" {
			t.Fatal("Esc committed a move")
		}
		drag(hitCommandsTag.At(0), hitCommandsTag.At(1), true, false)
		if state.snippets.list[0].Name != "second" {
			t.Fatal("row order unchanged")
		}
		drag(hitCommandsGroupHeading.At(1), hitCommandsGroupHeading.At(0), false, false)
		if state.commandSections()[0].path != "B" || len(state.commands.collapsedGroups) != 0 {
			t.Fatalf("heading folded or order lost: %v", state.snippets.groups)
		}
		drag(hitCommandsTag.At(1), hitCommandsTag.At(2), true, false)
		if state.snippets.list[2].Name != "first" || state.snippets.list[2].Group != "B" {
			t.Fatal("drop missed other group")
		}
		reopened := newTestState(t, state.options)
		if reopened.commands.sort != commandsSortCustom || !slices.Equal(reopened.commandDisplayOrder(), []int{1, 2, 0}) || reopened.snippets.list[2].Name != "first" {
			t.Fatalf("restart lost order: %v %v", reopened.snippets.groups, reopened.commandDisplayOrder())
		}
		reopened.commands.sort = commandsSortCreated
		if !slices.Equal(reopened.commandDisplayOrder(), []int{2, 1, 0}) {
			t.Fatalf("creation order changed: %v", reopened.commandDisplayOrder())
		}
		tag := hitOf(t, driver, hitCommandsTag.At(2)).Bounds
		must(driver.Click(tag.X+tag.Width/2, tag.Y+tag.Height/2))
		if shell.typed() != before+"echo first" {
			t.Fatalf("ordinary click sent %q", shell.typed())
		}
	}
}

func TestCommandOrderSharedRecords(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options,
		snippet{Name: "same", Command: "one", Group: "Alpha/Leaf"},
		snippet{Name: "same", Command: "two", Group: "Beta"},
		snippet{Name: "hidden", Command: "hidden", Group: "Gamma"},
		snippet{Name: "root", Command: "root"})
	state := newTestState(t, options)
	state.commands.sort = commandsSortCustom
	state.commands.hiddenGroups = map[string]bool{"gamma": true}
	state.commands.collapsedGroups = map[string]bool{"alpha": true}
	src, dst := snippetTreeEntry{folder: true, group: "Alpha"}, snippetTreeEntry{folder: true, group: "Beta"}
	if !state.canDropSnippetEntries(src, dst, ui.TreeDropAfter) {
		t.Fatal("sibling drop rejected")
	}
	state.dropSnippetEntries(src, dst, ui.TreeDropAfter)
	if !slices.Equal(state.snippets.groups, []string{"Beta", "Alpha", "Alpha/Leaf", "Gamma"}) || !state.commandSections()[1].collapsed {
		t.Fatalf("lost subtree %v", state.snippets.groups)
	}
	if !state.renameSnippetGroup("Alpha", "Other", "") {
		t.Fatal("rename rejected")
	}
	state.dropSnippetEntries(snippetTreeEntry{snippet: 1, group: "Beta"}, snippetTreeEntry{snippet: 0, group: "Other/Leaf"}, ui.TreeDropBefore)
	entries, _, err := state.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	var shared []configstore.Entry
	for _, entry := range entries {
		if cat, ok := recordSyncCategory(entry.Kind); ok && cat == syncCategorySnippets {
			shared = append(shared, entry)
		}
	}
	// Receiving just the snippet category in arbitrary order must be sufficient.
	slices.Reverse(shared)
	saved, _, err := joinState(shared, nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := newTestState(t, options)
	peer.restoreTerminalTools(saved)
	peer.commands.sort = commandsSortCustom
	if !slices.Equal(peer.snippets.groups, []string{"Other", "Other/Leaf", "Gamma"}) || !slices.Equal(peer.commandDisplayOrder(), []int{0, 1, 2, 3}) || peer.snippets.list[0].Command != "two" || peer.snippets.list[1].Command != "one" {
		t.Fatalf("shared records: %v %v", peer.snippets.groups, peer.commandDisplayOrder())
	}
}

// A folded parent, an explicitly empty destination and a filtered-out
// sibling all have positions independent of their visible children.
func TestCommandDrawerEmptyGroupAndFilteredOrder(t *testing.T) {
	s, _, _, shell := liveSession(t)
	s.commands.shown = true
	s.commands.sort = commandsSortCustom
	s.snippets.customGroups = []string{"Empty", "Hidden"}
	s.snippets.list = []snippet{
		{Name: "status", Command: "one", Group: "DB/West"},
		{Name: "status", Command: "two", Group: "DB/East"},
		{Name: "invisible", Command: "three", Group: "Hidden"},
	}
	s.refreshSnippets()
	s.commands.hiddenGroups = map[string]bool{"hidden": true}
	s.commands.collapsedGroups = map[string]bool{"empty": true}
	s.snippets.selected = 0
	before := shell.typed()
	driver := paneDriver(t, s, gfx.Size{Width: 1080, Height: 640})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(driver.Paint())
	drag := func(src, dst gfx.ID) {
		t.Helper()
		a, b := hitOf(t, driver, src).Bounds, hitOf(t, driver, dst).Bounds
		must(driver.Press(a.X+a.Width/2, a.Y+a.Height/2, gfx.PointerButtonPrimary))
		must(driver.Move(b.X+5, b.Y+b.Height/2))
		must(driver.Release(b.X+5, b.Y+b.Height/2, gfx.PointerButtonPrimary))
		must(driver.Paint())
	}
	drag(hitCommandsGroupHeading.At(2), hitCommandsGroupHeading.At(1))
	if !slices.Equal(s.snippets.groups, []string{"DB", "DB/West", "DB/East", "Empty", "Hidden"}) {
		t.Fatalf("nested groups %v", s.snippets.groups)
	}
	drag(hitCommandsTag.At(1), hitCommandsGroupHeading.At(3))
	if s.snippets.list[1].Group != "Empty" || s.snippets.list[0].Group != "DB/West" || s.snippets.list[2].Group != "Hidden" || s.snippets.selected != 0 || shell.typed() != before {
		t.Fatal("drop into folded empty group lost identity or sent input")
	}
	// A configuration refresh during a gesture invalidates its source.
	from, to := hitOf(t, driver, hitCommandsTag.At(0)).Bounds, hitOf(t, driver, hitCommandsGroupHeading.At(2)).Bounds
	must(driver.Press(from.X+5, from.Y+8, gfx.PointerButtonPrimary))
	must(driver.Move(to.X+5, to.Y+8))
	s.refreshSnippets()
	must(driver.Release(to.X+5, to.Y+8, gfx.PointerButtonPrimary))
	if s.snippets.list[0].Group != "DB/West" || shell.typed() != before {
		t.Fatal("stale drag applied")
	}
}

func TestCommandGroupOrderDuringConcurrentEdit(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options, snippet{Name: "a", Command: "old", Group: "A"}, snippet{Name: "b", Command: "date", Group: "B"})
	first, second := newTestState(t, options), newTestState(t, options)
	first.snippets.list[0].Command = "new"
	first.refreshSnippets()
	if !first.saveResult() {
		t.Fatal(first.status)
	}
	second.reorderSnippetGroup("B", "A", false)
	reopened := newTestState(t, options)
	if !slices.Equal(reopened.snippets.groups, []string{"B", "A"}) || reopened.snippets.list[0].Command != "new" {
		t.Fatalf("after conflict %v %v", reopened.snippets.groups, reopened.snippets.list)
	}
}
