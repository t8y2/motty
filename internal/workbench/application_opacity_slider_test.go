package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestApplicationOpacitySliderHiddenOutsideCustomMode(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 1200})

	for _, mode := range []appearanceMode{appearanceFollowSystem, appearancePinnedLight, appearancePinnedDark} {
		label := state.settingsAppearanceLabel(mode)
		hit, ok := settingsChoiceInHits(driver.Snapshot().Hits, label, true)
		if !ok {
			t.Fatalf("appearance option %q is missing", label)
		}
		clickPaintedHit(t, driver, hit.ID)
		for _, h := range driver.Snapshot().Hits {
			if h.ID == hitApplicationOpacity {
				t.Fatalf("mode %v should not expose interface opacity slider hit (%+v)", mode, h)
			}
		}
		if state.applicationTheme.Opacity != nil {
			t.Fatalf("mode %v unexpectedly persisted opacity %d", mode, *state.applicationTheme.Opacity)
		}
	}

	customHit, ok := settingsChoiceInHits(driver.Snapshot().Hits, state.settingsAppearanceLabel(appearanceCustom), true)
	if !ok {
		t.Fatal("custom appearance option is missing")
	}
	clickPaintedHit(t, driver, customHit.ID)
	sliderHits := 0
	for _, h := range driver.Snapshot().Hits {
		if h.ID == hitApplicationOpacity {
			sliderHits++
		}
	}
	if sliderHits != 1 {
		t.Fatalf("custom mode should expose exactly 1 opacity slider hit (slider only, no label hit), got %d", sliderHits)
	}
}

func TestApplicationOpacitySliderLabelClickDoesNotJumpToZero(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 1200})

	customHit, ok := settingsChoiceInHits(driver.Snapshot().Hits, state.settingsAppearanceLabel(appearanceCustom), true)
	if !ok {
		t.Fatal("custom appearance option is missing")
	}
	clickPaintedHit(t, driver, customHit.ID)

	var sliderBounds gfx.Rect
	foundSlider := false
	for _, h := range driver.Snapshot().Hits {
		if h.ID == hitApplicationOpacity && h.Role != gfx.RoleButton {
			sliderBounds = h.Bounds
			foundSlider = true
		}
	}
	if !foundSlider {
		t.Fatal("interface opacity slider hit not found in custom mode")
	}

	// Click the row's left-side label area to the left of the slider track.
	labelX := sliderBounds.X - 160
	labelY := sliderBounds.Y + sliderBounds.Height/2
	if err := driver.Press(labelX, labelY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(labelX, labelY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}

	if got := state.applicationOpacity(); got != 100 {
		t.Fatalf("clicking opacity label changed opacity to %d%%, want 100%%", got)
	}
	if got := int(state.applicationThemeUI.opacity.Value); got != 100 {
		t.Fatalf("clicking opacity label changed slider value to %d%%, want 100%%", got)
	}

	// Verify dragging the slider track itself still updates and persists opacity.
	midX := sliderBounds.X + sliderBounds.Width/2
	midY := sliderBounds.Y + sliderBounds.Height/2
	if err := driver.Press(midX, midY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(midX, midY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	got := state.applicationOpacity()
	if got < 40 || got > 60 {
		t.Fatalf("clicking midpoint of opacity slider gave %d%%, want ~50%%", got)
	}
	reloaded := newTestState(t, state.options)
	if reloaded.applicationOpacity() != got {
		t.Fatalf("reloaded opacity = %d%%, want %d%%", reloaded.applicationOpacity(), got)
	}
}

func TestFindOpacitySliderLabelClickDoesNotJumpToZero(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvTerminal)))
	state.Click(hitFindSettingsOpen)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 4800})

	var sliderBounds gfx.Rect
	foundSlider := false
	for _, h := range driver.Snapshot().Hits {
		if h.ID == hitFindSettingsOpacity && h.Role != gfx.RoleButton {
			sliderBounds = h.Bounds
			foundSlider = true
		}
	}
	if !foundSlider {
		t.Fatal("find opacity slider hit not found on terminal settings page")
	}

	initial := state.terminalFindPrefs.Opacity
	if initial == 0 {
		t.Fatal("precondition failed: initial find opacity should be non-zero")
	}

	labelX := sliderBounds.X - 160
	labelY := sliderBounds.Y + sliderBounds.Height/2
	if err := driver.Press(labelX, labelY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(labelX, labelY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}

	if got := state.terminalFindPrefs.Opacity; got != initial {
		t.Fatalf("clicking find opacity label changed opacity from %d%% to %d%%", initial, got)
	}
}

func TestRestoreAppearanceDefaultsResetsApplicationTheme(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)

	state.chooseAppearanceMode(appearanceCustom)
	state.setApplicationColor("workspace", gfx.RGB(45, 65, 85))
	opacity := 35
	state.applicationTheme.Opacity = &opacity
	state.applicationThemeUI.opacity.Value = float32(opacity)
	state.save()

	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)

	if state.applicationTheme.Opacity != nil || len(state.applicationTheme.Colors) != 0 {
		t.Fatalf("restore defaults left applicationTheme populated: %+v", state.applicationTheme)
	}
	if state.applicationOpacity() != 100 || state.applicationThemeUI.opacity.Value != 100 {
		t.Fatalf("opacity after restore = %d / %v, want 100", state.applicationOpacity(), state.applicationThemeUI.opacity.Value)
	}

	// Switching back to Custom must not resurrect the cleared opacity or colors.
	state.chooseAppearanceMode(appearanceCustom)
	if state.applicationOpacity() != 100 || state.applicationThemeUI.opacity.Value != 100 {
		t.Fatalf("opacity after re-entering custom = %d / %v, want 100", state.applicationOpacity(), state.applicationThemeUI.opacity.Value)
	}

	reloaded := newTestState(t, options)
	if reloaded.applicationTheme.Opacity != nil || len(reloaded.applicationTheme.Colors) != 0 {
		t.Fatalf("reloaded applicationTheme after restore = %+v, want cleared", reloaded.applicationTheme)
	}
}
