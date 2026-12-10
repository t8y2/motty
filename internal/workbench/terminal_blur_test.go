package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// The radius belongs to the transparency it reveals: without a composited
// window and a visible desktop there is nothing to blur.
func TestTerminalBlurFollowsTheVisibleDesktop(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.WindowBlur = true
	state.terminalTransparency.Value = 60
	state.terminalBlur.Value = 35
	config := state.WindowConfig(app.Config{})
	if config.WindowBlur == nil {
		t.Fatal("a blur-capable host did not ask for a blur")
	}
	if got := config.WindowBlur(); got.Radius != 0 {
		t.Fatalf("blur before the window composited = %d, want 0", got.Radius)
	}
	state.windowComposited.Store(true)
	if got := config.WindowBlur(); got.Radius != 35 || got.Dark != state.pal.dark {
		t.Fatalf("live blur = %+v, want radius 35 and dark %v", got, state.pal.dark)
	}
	state.terminalTransparency.Value = 0
	if got := config.WindowBlur(); got.Radius != 0 {
		t.Fatalf("blur with an opaque terminal = %d, want 0", got.Radius)
	}
	state.options.WindowBlur = false
	if state.WindowConfig(app.Config{}).WindowBlur != nil {
		t.Fatal("a host without blur support got a blur callback")
	}
}

func TestTerminalBlurRadiusSliderAndSave(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.WindowBlur = true
	state.options.WindowBlurRadius = true
	state.windowComposited.Store(true)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 800})
	clickPaintedHit(t, driver, hitWindowSettings)
	clickPaintedHit(t, driver, hitSettingsCategoryList.At(int(settingsAppearance)))
	slider := hitOf(t, driver, hitTerminalBlur).Bounds
	x, y := slider.X+slider.Width/2, slider.Y+slider.Height/2
	if err := driver.Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x-slider.Width/4, y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x-slider.Width/4, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	got := int(state.terminalBlur.Value)
	if got < 15 || got > 35 {
		t.Fatalf("dragged to a quarter, got %d", got)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.TerminalBlur != got {
		t.Fatalf("saved blur = %d, state %d, err %v", saved.TerminalBlur, got, err)
	}
	again := newTestState(t, state.options)
	if int(again.terminalBlur.Value) != got {
		t.Fatalf("restored blur = %v, want %d", again.terminalBlur.Value, got)
	}
}

// A platform whose blur has a fixed strength gets a switch, not a slider whose
// value it would ignore.
func TestTerminalBlurSwitchOnFixedStrengthHosts(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.WindowBlur = true
	state.windowComposited.Store(true)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 800})
	clickPaintedHit(t, driver, hitWindowSettings)
	clickPaintedHit(t, driver, hitSettingsCategoryList.At(int(settingsAppearance)))
	clickPaintedHit(t, driver, hitTerminalBlur)
	if state.terminalBlur.Value != defaultTerminalBlur {
		t.Fatalf("switching blur on set %v, want %d", state.terminalBlur.Value, defaultTerminalBlur)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.TerminalBlur != defaultTerminalBlur {
		t.Fatalf("saved switched blur = %d, err %v", saved.TerminalBlur, err)
	}
	clickPaintedHit(t, driver, hitTerminalBlur)
	if state.terminalBlur.Value != 0 {
		t.Fatalf("switching blur off left %v", state.terminalBlur.Value)
	}
}
