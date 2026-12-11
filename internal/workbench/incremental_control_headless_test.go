//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostGridControlRouteIsReleasedWhenTheViewChanges(t *testing.T) {
	state := manyHostsState(t, 1)
	state.hostView = hostViewGrid
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	var grid gfx.Hit
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == state.messages.NavHosts && hit.Role == gfx.RoleGroup {
			grid = hit
			break
		}
	}
	if grid.ID.IsZero() {
		t.Fatal("the host grid control is not published")
	}
	x, y := grid.Bounds.X+grid.Bounds.Width/2, grid.Bounds.Y+grid.Bounds.Height-20
	if err := view.Driver().ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if !state.hostBlankMenu.open {
		t.Fatal("the grid's blank-area press did not reach its control handler")
	}
	if err := view.Keys("Escape"); err != nil {
		t.Fatal(err)
	}
	if state.hostBlankMenu.open {
		t.Fatal("Escape did not close the blank-area menu")
	}
	toggle, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostViewList)
	if !ok {
		t.Fatal("the list view toggle is not published")
	}
	if err := view.Driver().Click(toggle.Bounds.X+toggle.Bounds.Width/2, toggle.Bounds.Y+toggle.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.hostView != hostViewList {
		t.Fatal("the view did not switch to the host list")
	}
	result := state.windowPage().Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: grid.ID, X: x, Y: y,
	})
	if result.Handled || state.hostBlankMenu.open {
		t.Fatal("the unmounted grid's stale target still opened its menu")
	}
}
