package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

// No settings switch shares its identity with a clickable label: the words of
// a setting are plain text, so only the switch control flips the value (#3378).
// The hit covers the track itself, with no outset reaching over the words or a
// neighbouring control.
func TestSettingsSwitchesHaveNoClickableLabels(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1400, Height: 5000}
	trackWidth, trackHeight := components.SwitchExtent(state.Theme(), false)
	switches, checked := 0, 0
	for _, category := range []settingsCategory{
		settingsGeneral, settingsAppearance, settingsTerminal, settingsConnection, settingsFiles,
		settingsSecurity, settingsBackup, settingsAssistant, settingsMCP,
	} {
		state.selectSettingsCategory(category)
		var canvas gfx.Canvas
		canvas.Reset()
		state.Paint(&canvas, size)
		ids := map[gfx.ID]bool{}
		hits := canvas.Hits()
		for _, hit := range hits {
			if hit.Role == gfx.RoleSwitch && !hit.IsLabel {
				ids[hit.ID] = true
				switches++
				if hit.Cursor != gfx.PointerCursorHand {
					t.Errorf("category %v switch %v cursor = %v, want the hand pointer", category, hit.ID, hit.Cursor)
				}
				if hit.Bounds.Width != trackWidth || hit.Bounds.Height != trackHeight {
					t.Errorf("category %v switch %v hit is %vx%v, want the track's %vx%v with no outset", category, hit.ID, hit.Bounds.Width, hit.Bounds.Height, trackWidth, trackHeight)
				}
			}
		}
		for _, hit := range hits {
			if hit.IsLabel && ids[hit.ID] {
				t.Errorf("category %v switch %v is still labelled by clickable text %q", category, hit.ID, hit.Label)
				checked++
			}
		}
	}
	if switches == 0 {
		t.Fatal("no switch was painted on the settings pages")
	}
	if checked != 0 {
		t.Fatalf("%d switches still have a clickable label", checked)
	}
}

// Pressing the words of a setting does nothing; pressing the switch flips it,
// with the arrow pointer over the words and the hand pointer over the control.
func TestSettingsSwitchLabelClickDoesNotToggle(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	state.backgroundOutputAlerts = false
	view := openWorkbenchHeadless(t, state)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	labelRect := findPaintedText(t, view, state.messages.SettingsOutputAlerts)

	var switchHit gfx.Hit
	foundSwitch := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID != hitSettingsOutputAlerts {
			continue
		}
		if hit.IsLabel {
			t.Fatalf("switch %v still has a clickable label %q", hit.ID, hit.Label)
		}
		switchHit, foundSwitch = hit, true
	}
	if !foundSwitch {
		t.Fatalf("switch %v is not on the page", hitSettingsOutputAlerts)
	}
	if switchHit.Cursor != gfx.PointerCursorHand {
		t.Fatalf("switch cursor = %v, want the hand pointer", switchHit.Cursor)
	}

	labelCenter := gfx.Point{X: labelRect.X + labelRect.Width/2, Y: labelRect.Y + labelRect.Height/2}
	if err := view.Driver().Move(labelCenter.X, labelCenter.Y); err != nil {
		t.Fatal(err)
	}
	if got := view.Driver().Snapshot().Cursor; got != app.CursorArrow {
		t.Fatalf("cursor over the label = %v, want the arrow", got)
	}
	clickRectCenter(t, view, labelRect)
	if state.backgroundOutputAlerts {
		t.Fatal("clicking the label text flipped the switch")
	}

	switchCenter := gfx.Point{X: switchHit.Bounds.X + switchHit.Bounds.Width/2, Y: switchHit.Bounds.Y + switchHit.Bounds.Height/2}
	if err := view.Driver().Move(switchCenter.X, switchCenter.Y); err != nil {
		t.Fatal(err)
	}
	if got := view.Driver().Snapshot().Cursor; got != app.CursorHand {
		t.Fatalf("cursor over the switch = %v, want the hand pointer", got)
	}
	clickRectCenter(t, view, switchHit.Bounds)
	if !state.backgroundOutputAlerts {
		t.Fatal("clicking the switch did not flip it")
	}
	if err := view.Driver().Key(gfx.KeySpace, 0); err != nil {
		t.Fatal(err)
	}
	if state.backgroundOutputAlerts {
		t.Fatal("Space on the focused switch did not flip it")
	}
}
