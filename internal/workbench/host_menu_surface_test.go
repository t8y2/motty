//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestRightClickOnHostMenuPaddingDoesNotOpenTheBlankMenu(t *testing.T) {
	state := manyHostsState(t, 3)
	state.hostView = hostViewGrid
	state.setActiveSection(sectionHosts)
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Rest())
	card, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostList.At(int(state.hosts[0].ID)))
	if !ok {
		t.Fatal("missing host card")
	}
	x, y := card.Bounds.X+card.Bounds.Width/2, card.Bounds.Y+card.Bounds.Height/2
	must(view.RightClick(x, y))
	must(view.Rest())
	if !state.hostMenu.open {
		t.Fatal("missing host menu")
	}
	// The menu opens at the pointer. Its corner belongs to the menu even
	// though no actionable row owns it.
	must(view.RightClick(x, y))
	must(view.Rest())
	if state.hostBlankMenu.open || !state.hostMenu.open {
		t.Fatal("the menu's padding acted like empty grid space")
	}
	room := state.hostsGridViewport
	must(view.RightClick(room.X+room.Width/2, room.Y+room.Height-10))
	must(view.Rest())
	if !state.hostBlankMenu.open || state.hostMenu.open {
		t.Fatal("right click outside the menu did not reach the grid")
	}
}
