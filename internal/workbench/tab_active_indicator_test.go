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

// TestColoredWorkspaceTabsKeepColorInEveryActiveStyle checks that both active
// tab indicators leave workspace colours visible: the active tab keeps its
// host colour in its edge, inactive tabs keep their wash and hovered tabs keep
// it under the pointer, for accent and underline styles.
func TestColoredWorkspaceTabsKeepColorInEveryActiveStyle(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if len(state.hosts) < 2 {
		t.Fatal("test world needs two hosts")
	}
	state.newHostSession(state.hosts[0])
	state.newHostSession(state.hosts[1])
	state.rebuildTabOptions()
	if len(state.workspaceTabs) < 2 {
		t.Fatalf("workspace tabs = %d, want at least 2", len(state.workspaceTabs))
	}
	first, second := state.workspaceTabs[0].ID, state.workspaceTabs[1].ID
	const firstColor, secondColor = "#df302a", "#268bd2"
	if err := state.deck.SetColor(first, firstColor); err != nil {
		t.Fatal(err)
	}
	if err := state.deck.SetColor(second, secondColor); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	pal := state.pal

	paintedTab := func(tabID, hovered gfx.ID) barTab {
		t.Helper()
		var canvas gfx.Canvas
		canvas.SetInteraction(hovered, gfx.ID{}, gfx.ID{}, false)
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		for _, tab := range state.chrome.bar.tabs {
			if tab.id == tabID {
				return tab
			}
		}
		t.Fatalf("tab %v was not painted", tabID)
		return barTab{}
	}

	for _, tc := range []struct {
		style activeTabStyle
		name  string
	}{
		{tabActiveAccent, "accent"},
		{tabActiveUnderline, "underline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state.activeTabStyle = tc.style
			firstLook := state.activeTabLook(firstColor)
			secondLook := state.activeTabLook(secondColor)
			if rgb8(firstLook.edge) != rgb8(tabBorderColor(pal, firstColor, true)) ||
				rgb8(secondLook.edge) != rgb8(tabBorderColor(pal, secondColor, true)) {
				t.Fatalf("%s active edge lost workspace colour: first %v, second %v", tc.name, rgb8(firstLook.edge), rgb8(secondLook.edge))
			}
			if rgb8(firstLook.edge) == rgb8(secondLook.edge) {
				t.Fatalf("%s active edge does not distinguish workspace colours", tc.name)
			}
			if tc.style == tabActiveAccent && rgb8(firstLook.fill) != rgb8(pal.accent) {
				t.Fatalf("accent active fill = %v, want accent %v", rgb8(firstLook.fill), rgb8(pal.accent))
			}

			expectedInactiveFirst := tabFill(pal, pal.tab, firstColor, false)
			expectedInactiveSecond := tabFill(pal, pal.tab, secondColor, false)
			if rgb8(expectedInactiveFirst) == rgb8(expectedInactiveSecond) {
				t.Fatal("inactive washes of two workspace colours are identical")
			}

			if !state.activateWorkspace(first) {
				t.Fatal("could not activate first workspace")
			}
			activeFirst := paintedTab(hitTabList.At(int(first)), gfx.ID{})
			inactiveSecond := paintedTab(hitTabList.At(int(second)), gfx.ID{})
			if rgb8(activeFirst.background) != rgb8(firstLook.fill) {
				t.Fatalf("%s active first tab = %v, want %v", tc.name, rgb8(activeFirst.background), rgb8(firstLook.fill))
			}
			if rgb8(inactiveSecond.background) != rgb8(expectedInactiveSecond) {
				t.Fatalf("%s inactive second tab = %v, want colour wash %v", tc.name, rgb8(inactiveSecond.background), rgb8(expectedInactiveSecond))
			}
			if rgb8(inactiveSecond.background) == rgb8(pal.tab) {
				t.Fatalf("%s inactive coloured tab uses plain tab fill", tc.name)
			}

			if !state.activateWorkspace(second) {
				t.Fatal("could not activate second workspace")
			}
			activeSecond := paintedTab(hitTabList.At(int(second)), gfx.ID{})
			inactiveFirst := paintedTab(hitTabList.At(int(first)), gfx.ID{})
			if rgb8(activeSecond.background) != rgb8(secondLook.fill) {
				t.Fatalf("%s active second tab = %v, want %v", tc.name, rgb8(activeSecond.background), rgb8(secondLook.fill))
			}
			if rgb8(inactiveFirst.background) != rgb8(expectedInactiveFirst) {
				t.Fatalf("%s inactive first tab = %v, want colour wash %v", tc.name, rgb8(inactiveFirst.background), rgb8(expectedInactiveFirst))
			}
			if rgb8(inactiveFirst.background) == rgb8(inactiveSecond.background) {
				t.Fatalf("%s inactive coloured tabs look the same: %v", tc.name, rgb8(inactiveFirst.background))
			}

			hoveredFirst := paintedTab(inactiveFirst.id, inactiveFirst.id)
			expectedHoverFirst := tabFill(pal, pal.tabHover, firstColor, false)
			if rgb8(hoveredFirst.background) != rgb8(expectedHoverFirst) {
				t.Fatalf("%s hovered inactive first tab = %v, want colour wash %v", tc.name, rgb8(hoveredFirst.background), rgb8(expectedHoverFirst))
			}
			if rgb8(hoveredFirst.background) == rgb8(pal.tabHover) {
				t.Fatalf("%s hovered coloured tab uses plain hover fill", tc.name)
			}
			if rgb8(hoveredFirst.background) == rgb8(inactiveFirst.background) {
				t.Fatalf("%s hovering a coloured tab changed no fill", tc.name)
			}
			if rgb8(expectedHoverFirst) == rgb8(tabFill(pal, pal.tabHover, secondColor, false)) {
				t.Fatal("hover washes of two workspace colours are identical")
			}
			hoveredActiveSecond := paintedTab(activeSecond.id, inactiveFirst.id)
			if rgb8(hoveredActiveSecond.background) != rgb8(secondLook.fill) {
				t.Fatalf("%s hovering another tab changed the active fill: %v, want %v", tc.name, rgb8(hoveredActiveSecond.background), rgb8(secondLook.fill))
			}
		})
	}
}
