package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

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
	moved := []string{m.SettingsTabDoubleClick, m.SettingsTabNumbers, m.SettingsNumberDuplicateTabs, m.SettingsTabNumberKeys}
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
	assist := texts(settingsTerminal, settingsTabTerminalAssist)
	if !contains(assist, m.Tools.PasswordHintRow) || !contains(assist, m.Autofill.Group) {
		t.Error("the password hint is not with the autofill rules")
	}
	// Restore defaults follows the rows: Behavior resets them, General does not.
	general2, _ := settingsDefaultsFor(settingsGeneral, settingsTabNone)
	behavior2, _ := settingsDefaultsFor(settingsTerminal, settingsTabTerminalBehavior)
	for _, field := range []string{"tab_double_click", "tab_numbers", "number_duplicate_tabs"} {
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
