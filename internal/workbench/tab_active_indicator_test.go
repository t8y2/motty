package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestActiveWindowTabPaintsIndicator checks that the active window tab carries
// a clear indicator stripe, independent of its host colour, while an inactive
// tab does not.
func TestActiveWindowTabPaintsIndicator(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if len(state.hosts) < 2 {
		t.Fatal("test world needs two hosts")
	}
	state.activeTabStyle = tabActiveUnderline
	state.newHostSession(state.hosts[0])
	state.newHostSession(state.hosts[1])
	state.rebuildTabOptions()
	if len(state.workspaceTabs) < 2 {
		t.Fatalf("workspace tabs = %d, want at least 2", len(state.workspaceTabs))
	}
	state.save()

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	active := state.deck.ActiveWorkspace()
	inactive := state.workspaceTabs[0].ID
	if inactive == active {
		inactive = state.workspaceTabs[1].ID
	}
	hasMark := func(workspaceID uint32) bool {
		bounds, ok := canvas.HitBounds(hitTabList.At(int(workspaceID)))
		if !ok {
			t.Fatalf("tab %d has no hit bounds", workspaceID)
		}
		ink := rgb8(state.pal.text)
		for _, rect := range canvas.Rectangles() {
			b := rect.Bounds
			if rgb8(rect.Color) != ink || b.Height != 2 || b.Width < 20 {
				continue
			}
			// The hit box reaches barTabReach above and below the painted pill.
			if b.X >= bounds.X && b.X+b.Width <= bounds.X+bounds.Width &&
				b.Y >= bounds.Y+bounds.Height-12 && b.Y+b.Height <= bounds.Y+bounds.Height {
				left, right := b.X-bounds.X, bounds.X+bounds.Width-(b.X+b.Width)
				if diff := left - right; diff > 1 || diff < -1 {
					t.Fatalf("underline is not centred: left %v right %v", left, right)
				}
				if b.Width > bounds.Width-40 {
					t.Fatalf("underline is too long: %v of tab %v", b.Width, bounds.Width)
				}
				return true
			}
		}
		return false
	}
	if !hasMark(uint32(active)) {
		t.Fatalf("active tab %d has no indicator stripe", active)
	}
	if hasMark(uint32(inactive)) {
		t.Fatalf("inactive tab %d painted an active indicator stripe", inactive)
	}
}

// TestActiveTabStylesSelectAndPersist checks that every offered active-tab
// style reaches the painted tab and that the choice survives a restart.
func TestActiveTabStylesSelectAndPersist(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.newHostSession(state.hosts[0])
	state.newHostSession(state.hosts[1])
	state.rebuildTabOptions()
	active := state.deck.ActiveWorkspace()

	for _, tc := range []struct {
		style activeTabStyle
		name  string
	}{
		{tabActiveUnderline, "underline"},
		{tabActiveAccent, "accent"},
	} {
		if tc.style.String() != tc.name || activeTabStyleFromString(tc.name) != tc.style {
			t.Fatalf("style %v does not round-trip through %q", tc.style, tc.name)
		}
		state.activeTabStyle = tc.style
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		look := state.activeTabLook("")
		found := false
		for _, tab := range state.chrome.bar.tabs {
			if tab.workspace.ID != active {
				continue
			}
			found = true
			if rgb8(tab.background) != rgb8(look.fill) {
				t.Fatalf("%s active tab = bg %v, want %v", tc.name, rgb8(tab.background), rgb8(look.fill))
			}
		}
		if !found {
			t.Fatalf("%s: active workspace tab not painted in the window bar", tc.name)
		}
	}

	if activeTabStyleFromString("outline") != tabActiveAccent || activeTabStyleFromString("chrome") != tabActiveAccent {
		t.Fatal("removed styles did not fall back to the default accent")
	}
	if activeTabStyleFromString("") != tabActiveAccent || defaultActiveTabStyle() != tabActiveAccent {
		t.Fatal("empty or fresh state did not default to accent")
	}
	state.activeTabStyle = tabActiveUnderline
	state.save()
	restarted := newTestState(t, options)
	if restarted.activeTabStyle != tabActiveUnderline {
		t.Fatalf("restarted active tab style = %v, want underline", restarted.activeTabStyle)
	}
}
