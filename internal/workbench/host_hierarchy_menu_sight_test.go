package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// The hosts page's own hierarchy menus pass their open state to the painter, so
// a menu whose anchor leaves the viewport closes instead of floating over the
// page without a visible anchor.
func TestHostHierarchyMenusCloseWhenTheirAnchorLeavesView(t *testing.T) {
	const width, height = float32(1000), float32(600)
	viewport := gfx.Rect{Width: width, Height: height}
	t.Run("chip menu", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		m := &state.chipMenu
		m.tree.Build("/", "", nil, 1, func(int) components.HierarchyMenuItem {
			return components.HierarchyMenuItem{Value: "work"}
		})
		m.open, m.root = true, "team"
		m.anchor = gfx.Rect{X: 20, Y: 20, Width: 100, Height: 28}
		var canvas gfx.Canvas
		state.paintHostChipMenu(&canvas, viewport)
		if !m.open || m.popup == (gfx.Rect{}) {
			t.Fatalf("an anchor in view: open=%v popup=%v", m.open, m.popup)
		}
		m.anchor = gfx.Rect{X: 20, Y: height + 40, Width: 100, Height: 28}
		canvas = gfx.Canvas{}
		state.paintHostChipMenu(&canvas, viewport)
		if m.open || m.popup != (gfx.Rect{}) {
			t.Fatalf("an anchor out of view stayed open=%v popup=%v", m.open, m.popup)
		}
	})
	t.Run("group menu", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.hostGroupMenu = true
		state.moveGroups = &hostMoveGroupMenu{}
		state.moveGroups.tree.Build("/", "", nil, 1, func(int) components.HierarchyMenuItem {
			return components.HierarchyMenuItem{Value: "work"}
		})
		state.groupMenu.button = gfx.Rect{X: 20, Y: 20, Width: 120, Height: 32}
		var canvas gfx.Canvas
		state.paintHostGroupMenu(&canvas, gfx.Rect{Width: width, Height: height}, viewport)
		if !state.hostGroupMenu {
			t.Fatal("the group menu closed while its anchor was in view")
		}
		state.groupMenu.button = gfx.Rect{X: 20, Y: height + 40, Width: 120, Height: 32}
		canvas = gfx.Canvas{}
		state.paintHostGroupMenu(&canvas, gfx.Rect{Width: width, Height: height}, viewport)
		if state.hostGroupMenu {
			t.Fatal("the group menu stayed open with its anchor out of view")
		}
	})
}

func TestHostContextMenuKeepsGroupPickerInView(t *testing.T) {
	for _, action := range []gfx.ID{hitHostMenuMove, hitHostMenuCopyTo} {
		state := newTestState(t, testOptions(t))
		state.hostMenu = hostMenu{host: state.hosts[0].ID, at: gfx.Point{X: 240, Y: 180}}
		state.chooseHostMenu(action)
		viewport := gfx.Rect{Width: 1700, Height: 900}
		var canvas gfx.Canvas
		state.paintHostGroupMenu(&canvas, viewport, viewport)
		if !state.hostGroupMenu {
			t.Fatalf("destination picker closed on first paint for %v", action)
		}
		count := len(state.hosts)
		state.Click(hostMoveGroupChoice(t, state, "Network"))
		if action == hitHostMenuMove {
			if len(state.hosts) != count || state.hosts[0].Group != "Network" {
				t.Fatal("the host was not moved to the chosen group")
			}
		} else if len(state.hosts) != count+1 || state.hosts[count].Group != "Network" {
			t.Fatal("the host was not copied to the chosen group")
		}
	}
}
