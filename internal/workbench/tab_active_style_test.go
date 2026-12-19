package workbench

import (
	"math"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestActiveTabFillAndBorderMarkTheOpenTab(t *testing.T) {
	for name, pal := range map[string]*palette{"dark": &darkPalette, "light": &lightPalette} {
		t.Run(name, func(t *testing.T) {
			activeFill := tabFill(pal, pal.tabActive, "", true)
			if activeFill == pal.tab {
				t.Fatal("active and inactive uncoloured tabs share a fill")
			}
			if pal.dark {
				if activeFill == pal.tabActive {
					t.Fatal("dark active uncoloured tab fill is not lifted toward the accent")
				}
			} else if activeFill != pal.tabActive {
				t.Fatalf("light active uncoloured tab fill %v is not the brightest tabActive %v", activeFill, pal.tabActive)
			}
			activeEdge := tabBorderColor(pal, "", true)
			if activeEdge == pal.windowStroke || activeEdge == pal.line {
				t.Fatalf("active uncoloured tab outline %v is not accent-tinted", activeEdge)
			}
			if inkContrast(activeEdge, pal.accent) >= inkContrast(pal.windowStroke, pal.accent) {
				t.Fatalf("active uncoloured tab outline %v is not closer to accent %v than %v", activeEdge, pal.accent, pal.windowStroke)
			}
			if contrast := inkContrast(pal.tabActive, pal.tab); contrast < 1.2 {
				t.Errorf("active and inactive tab backgrounds are too similar: %.2f", contrast)
			}
			colors := append([]string{"", "#ffffff", "#000000", "invalid"}, tabColors[1:]...)
			for _, color := range colors {
				active := tabFill(pal, pal.tabActive, color, true)
				if contrast := inkContrast(pal.text, active); contrast < tabColorInkFloor {
					t.Errorf("%q selected tab title is unreadable: %.2f", color, contrast)
				}
			}
		})
	}
}

func TestActiveTabIsRaisedWithAShadow(t *testing.T) {
	if tabShadow(false) != gfx.ShadowNone || tabShadow(true) != gfx.ShadowSM {
		t.Fatalf("tab shadow levels = %v/%v, want none/shadow-sm", tabShadow(false), tabShadow(true))
	}
	state, _, _, _ := liveSession(t)
	first := state.deck.ActiveWorkspace()
	second, _ := openNamedTestTab(t, state, "Second")
	if !state.activateTab(0) {
		t.Fatal("activating the first tab failed")
	}
	view := verticalTabsWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	rects := map[gfx.ID]gfx.Rect{}
	for _, tab := range state.chrome.bar.tabs {
		if tab.workspace.ID != 0 {
			rects[tab.id] = tab.box.Rect()
		}
	}
	hasShadow := func(id gfx.ID) bool {
		rect, ok := rects[id]
		if !ok || rect.Width == 0 {
			t.Fatalf("tab %v was not painted", id)
		}
		for _, primitive := range view.Snapshot().Primitives {
			if primitive.Kind != app.ShadowPrimitive {
				continue
			}
			if math.Abs(float64(primitive.Bounds.X-rect.X)) < 0.6 &&
				math.Abs(float64(primitive.Bounds.Y-rect.Y)) < 0.6 &&
				math.Abs(float64(primitive.Bounds.Width-rect.Width)) < 0.6 &&
				math.Abs(float64(primitive.Bounds.Height-rect.Height)) < 0.6 {
				return true
			}
		}
		return false
	}
	firstID := hitTabList.At(int(first))
	secondID := hitTabList.At(int(second))
	if !hasShadow(firstID) {
		t.Fatalf("active tab at %+v has no elevation shadow", rects[firstID])
	}
	if hasShadow(secondID) {
		t.Fatalf("inactive tab at %+v has an elevation shadow", rects[secondID])
	}
}

func TestColoredActiveTabShowsItsHostColor(t *testing.T) {
	for name, pal := range map[string]*palette{"dark": &darkPalette, "light": &lightPalette} {
		t.Run(name, func(t *testing.T) {
			for _, color := range tabColors[1:] {
				idle := tabFill(pal, pal.tab, color, false)
				active := tabFill(pal, pal.tabActive, color, true)
				if active == idle {
					t.Fatalf("%s: active fill %v equals the idle fill", color, active)
				}
				if host := hostAccent(color); host.Alpha > 0 && inkContrast(active, host) >= inkContrast(idle, host) {
					t.Fatalf("%s: active fill %v does not show more of the host colour %v than idle %v", color, active, host, idle)
				}
				edge := tabBorderColor(pal, color, true)
				if edge == pal.windowStroke || edge == pal.line {
					t.Fatalf("%s: active outline %v lost the host colour", color, edge)
				}
				if host := hostAccent(color); host.Alpha > 0 && inkContrast(edge, host) >= inkContrast(pal.windowStroke, host) {
					t.Fatalf("%s: active outline %v is not closer to the host colour %v than %v", color, edge, host, pal.windowStroke)
				}
			}
		})
	}
}
