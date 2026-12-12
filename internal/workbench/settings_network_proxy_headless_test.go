//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

func TestNetworkProxySettingThroughNativeDriver(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.Click(hitSettings)
	view, err := headless.Open(app.Config{Title: "Local terminal proxy settings", Width: 1280, Height: 3100, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize}, nil, headless.Options{Scale: 1.25})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	find := func(id gfx.ID) gfx.Hit {
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id {
				return hit
			}
		}
		t.Fatalf("setting hit %v is missing", id)
		return gfx.Hit{}
	}
	terminal := find(hitSettingsCategoryList.At(int(settingsTerminal)))
	if err := view.Click(terminal.Bounds.X+terminal.Bounds.Width/2, terminal.Bounds.Y+terminal.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	advanced := find(hitSettingsAdvancedGroup.At(int(settingsAdvTerminal)))
	if err := view.Click(advanced.Bounds.X+advanced.Bounds.Width/2, advanced.Bounds.Y+advanced.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	choice := func(label string) (gfx.Hit, bool) {
		for _, hit := range view.Snapshot().Hits {
			if hit.Label == label && hit.Role == gfx.RoleRadio {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	findChoice := func(label string) gfx.Hit {
		hit, ok := choice(label)
		if !ok {
			t.Fatalf("choice %q is missing", label)
		}
		return hit
	}
	directLabel := state.messages.SettingsNetworkProxyDirect
	systemLabel := state.messages.SettingsNetworkProxySystem
	// The proxy row sits low on the long connection page, below the fold of
	// this window: a row out of view is not painted, so reach it the way a
	// user does, by wheeling the page until the whole row is in view.
	viewport := find(hitSettingsViewport).Bounds
	for attempt := 0; ; attempt++ {
		direct, directOK := choice(directLabel)
		system, systemOK := choice(systemLabel)
		if directOK && systemOK && direct.Bounds.Y >= viewport.Y && system.Bounds.Y+system.Bounds.Height <= viewport.Y+viewport.Height {
			break
		}
		if attempt == 20 {
			t.Fatalf("scrolling the connection page never brought the proxy choices into view (scroll %v of %v)", state.settingsScroll, state.settingsContent-state.settings.pageView)
		}
		if err := view.Scroll(gfx.ScrollEvent{X: viewport.X + viewport.Width/2, Y: viewport.Y + viewport.Height/2, DeltaY: 120, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if hit := findChoice(directLabel); !hit.Selected {
		t.Fatal("leaving the proxy unset is not the default selection")
	}
	system := findChoice(systemLabel)
	if err := view.Click(system.Bounds.X+system.Bounds.Width/2, system.Bounds.Y+system.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.networkProxy != networkProxySystem || !findChoice(systemLabel).Selected || findChoice(directLabel).Selected {
		t.Fatal("the native driver did not select follow system")
	}
}
