package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
)

func TestSettingsSchemeSwatchesFitNarrowAndWideCards(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	for _, width := range []float32{720, 1400} {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: width, Height: 1400})
		for _, index := range state.schemeQuickPicks() {
			card, ok := canvas.HitBounds(schemeHit(index))
			const strip = 3*swatchPitch + swatchSize
			if !ok || card.Width < strip+2*10 {
				t.Fatalf("window %v: scheme %d has no room for four swatches and padding: %v", width, index, card)
			}
		}
	}
}

// What a tab does and how it is numbered sit with the tab's name on Terminal ›
// Behavior, and the saved passwords offered at a prompt with the autofill
// rules on Completion & automation.
func TestSettingsTerminalHoldsTheTabAndPromptRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	m := state.messages
	texts := func(category settingsCategory, tab settingsTab) []string {
		state.selectSettingsCategory(category)
		if tab != settingsTabNone {
			state.selectSettingsTab(tab)
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 5000})
		var out []string
		for _, text := range canvas.Texts() {
			out = append(out, text.Value)
		}
		return out
	}
	moved := []string{m.SettingsTabDoubleClick, m.SettingsTabNumbers, m.SettingsTabIPSuffix, m.SettingsNumberDuplicateTabs, m.SettingsTabNumberKeys}
	general := texts(settingsGeneral, settingsTabNone)
	behavior := texts(settingsTerminal, settingsTabTerminalBehavior)
	for _, label := range moved {
		if contains(general, label) {
			t.Errorf("General still shows %q", label)
		}
		if !contains(behavior, label) {
			t.Errorf("Terminal › Behavior does not show %q", label)
		}
	}
	// The hint is the row right after the autofill rules' own, in their card:
	// nothing else's title stands between them.
	state.selectSettingsTab(settingsTabTerminalAssist)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 5000})
	var groupY, hintY float32
	for _, text := range canvas.Texts() {
		switch text.Value {
		case m.Autofill.Group:
			groupY = text.Bounds.Y
		case m.Tools.PasswordHintRow:
			hintY = text.Bounds.Y
		}
	}
	if groupY == 0 || hintY <= groupY {
		t.Fatalf("the password hint (y=%v) is not under the autofill section (y=%v)", hintY, groupY)
	}
	for _, text := range canvas.Texts() {
		if text.Bounds.Y > groupY && text.Bounds.Y < hintY && text.Bounds.Height >= 22 && text.Value != m.Autofill.Row {
			for _, title := range []string{m.Tools.HighlightGroup, m.Completion.Group} {
				if text.Value == title {
					t.Fatalf("%q stands between the autofill section and the password hint", title)
				}
			}
		}
	}
	// Restore defaults on Behavior brings the number keys back too.
	state.selectSettingsTab(settingsTabTerminalBehavior)
	state.setTabNumberModifier(hitSettingsTabNumbersAlt)
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if got := state.tabNumberModifierID(); got != hitSettingsTabNumbersPrimary {
		t.Fatalf("after Restore defaults the number keys are %v", got)
	}
	// A digit another action now holds keeps the number keys where they are,
	// and that action its chord.
	state.setTabNumberModifier(hitSettingsTabNumbersAlt)
	taken := keymap.Chord{Modifiers: primaryModifier, Char: '2'}
	if _, ok := state.shortcuts.bind(shortcutZoomIn, taken); !ok {
		t.Fatal("could not bind the zoom to a digit")
	}
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if got := state.shortcuts.chords.Chord(shortcutZoomIn); got != taken {
		t.Fatalf("Restore defaults took the zoom's chord: %+v", got)
	}
	if got := state.tabNumberModifierID(); got != hitSettingsTabNumbersAlt {
		t.Fatalf("the number keys moved onto a taken digit: %v", got)
	}
	// Restore defaults follows the rows: Behavior resets them, General does not.
	general2, _ := settingsDefaultsFor(settingsGeneral, settingsTabNone)
	behavior2, _ := settingsDefaultsFor(settingsTerminal, settingsTabTerminalBehavior)
	for _, field := range []string{"tab_double_click", "tab_numbers", "tab_ip_suffix", "number_duplicate_tabs"} {
		inGeneral, inBehavior := false, false
		for _, f := range general2.fields {
			inGeneral = inGeneral || f == field
		}
		for _, f := range behavior2.fields {
			inBehavior = inBehavior || f == field
		}
		if inGeneral || !inBehavior {
			t.Errorf("%s: reset on General %v, on Behavior %v", field, inGeneral, inBehavior)
		}
	}
}
