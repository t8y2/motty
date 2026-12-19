package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

// TestWindowButtonStyleStylesTheButtonsPersistsAndResets walks the choice from
// the settings page's row to the style Viva paints the window buttons with.
func TestWindowButtonStyleStylesTheButtonsPersistsAndResets(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	if got := state.WindowControlsStyle().Appearance; got != app.WindowControlsAppearanceDesktop {
		t.Fatalf("default appearance = %v, want the desktop's", got)
	}
	state.windowButtons = windowButtonsTrafficLights
	if got := state.WindowControlsStyle().Appearance; got != app.WindowControlsAppearanceTrafficLights {
		t.Fatalf("appearance = %v, want the traffic lights", got)
	}
	state.save()

	reloaded := newTestState(t, options)
	if reloaded.windowButtons != windowButtonsTrafficLights {
		t.Fatalf("the saved choice came back as %v", reloaded.windowButtons)
	}
	if got := reloaded.WindowControlsStyle().Appearance; got != app.WindowControlsAppearanceTrafficLights {
		t.Fatalf("reloaded appearance = %v, want the traffic lights", got)
	}
	reloaded.restoreSettingsDefaults(settingsAppearance, settingsTabNone)
	if reloaded.windowButtons != windowButtonsDesktop {
		t.Fatalf("restoring Appearance's defaults left the window buttons at %v", reloaded.windowButtons)
	}
	if got := reloaded.WindowControlsStyle().Appearance; got != app.WindowControlsAppearanceDesktop {
		t.Fatalf("appearance after the defaults = %v", got)
	}
}

// TestWindowButtonRowShowsOnlyWhereMottyDrawsTheButtons: macOS draws its own
// traffic lights, so the choice would do nothing there and has no row.
func TestWindowButtonRowShowsOnlyWhereMottyDrawsTheButtons(t *testing.T) {
	for _, test := range []struct {
		windowControls bool
		want           bool
	}{{true, true}, {false, false}} {
		options := testOptions(t)
		options.WindowControls = test.windowControls
		state := newTestState(t, options)
		state.setLanguage(i18n.English)
		state.Click(hitSettings)
		state.selectSettingsCategory(settingsAppearance)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 8000})
		label := state.messages.SettingsWindowButtons
		found := false
		for _, text := range canvas.Texts() {
			if text.Value == label {
				found = true
				break
			}
		}
		if found != test.want {
			t.Fatalf("WindowControls=%t: the %q row shown = %t, want %t", test.windowControls, label, found, test.want)
		}
	}
}
