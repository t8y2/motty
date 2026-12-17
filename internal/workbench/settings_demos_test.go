package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func demoPaint(state *State, canvas *gfx.Canvas, size gfx.Size) {
	canvas.Reset()
	state.Paint(canvas, size)
}

func demoClick(state *State, canvas *gfx.Canvas, size gfx.Size, id gfx.ID) {
	canvas.Reset()
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
	demoPaint(state, canvas, size)
}

func demoTexts(canvas *gfx.Canvas) []string {
	var out []string
	for _, text := range canvas.Texts() {
		out = append(out, text.Value)
	}
	return out
}

// Every row with a demo has its ▶ where its description was, on the page the
// row is on.
func TestSettingsDemoRowsShowTheirButtonInsteadOfADescription(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	m := state.messages
	size := gfx.Size{Width: 1400, Height: 5000}
	pages := []struct {
		category settingsCategory
		tab      settingsTab
		rows     map[string]string
	}{
		{settingsGeneral, settingsTabNone, map[string]string{m.SettingsOutputAlerts: m.SettingsOutputAlertsDescription}},
		{settingsTerminal, settingsTabTerminalDisplay, map[string]string{m.SettingsTerminalLigatures: m.SettingsTerminalLigaturesDescription}},
		{settingsTerminal, settingsTabTerminalInput, map[string]string{
			m.Tools.InputClickRow: m.Tools.InputClickDescription, m.Tools.RightClickPasteRow: m.Tools.RightClickPasteDescription,
			m.Tools.LinkPlainClickRow: m.Tools.LinkPlainClickDescription, m.Tools.CopyOnSelectRow: "",
			m.SettingsTerminalClipboard: m.SettingsTerminalClipboardDescription, m.Tools.PasteConfirmRow: m.Tools.PasteConfirmDescription,
			m.Tools.PasteImageRow: m.Tools.PasteImageDescription,
		}},
		{settingsTerminal, settingsTabTerminalAssist, map[string]string{
			m.History.SuggestRow: m.History.SuggestDescription, m.Completion.TabCycleRow: m.Completion.TabCycleDescription,
			m.Tools.PasswordHintRow: m.Tools.PasswordHintDescription,
		}},
		{settingsConnection, settingsTabNone, map[string]string{
			m.SettingsShare: m.SettingsShareDescription, m.SettingsCloseOnEnd: "",
			m.SettingsRestore: m.SettingsRestoreDescription, m.SettingsConnectionReconnect: m.SettingsConnectionReconnectDescription,
		}},
		{settingsFiles, settingsTabNone, map[string]string{
			m.Tools.FilesFollow: m.Tools.FilesFollowDescription, m.Tools.FilesTerminalFollow: m.Tools.FilesTerminalFollowDescription,
		}},
	}
	seen := 0
	for _, page := range pages {
		state.selectSettingsCategory(page.category)
		if page.tab != settingsTabNone {
			state.selectSettingsTab(page.tab)
		}
		var canvas gfx.Canvas
		demoPaint(state, &canvas, size)
		texts := demoTexts(&canvas)
		for row, description := range page.rows {
			demo := state.settingsDemoFor(row)
			if demo == settingsDemoNone {
				t.Fatalf("%q has no demo", row)
			}
			if _, ok := canvas.HitBounds(hitSettingsDemos.At(int(demo))); !ok {
				t.Errorf("%q has no demo button on its page", row)
			}
			if description != "" && contains(texts, description) {
				t.Errorf("%q still shows its description beside the demo", row)
			}
			seen++
		}
	}
	if seen != 18 {
		t.Fatalf("checked %d demo rows, want 18", seen)
	}
}

// One demo is open at a time; it plays the value now, stays open when the
// row's switch is pressed, and closes with Escape or another category.
func TestSettingsDemoOpensOneAtATimeAndFollowsTheValue(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	d := state.messages.SettingsDemos
	size := gfx.Size{Width: 1400, Height: 5000}
	var canvas gfx.Canvas
	demoPaint(state, &canvas, size)

	state.terminalRightClickPaste = false
	demoClick(state, &canvas, size, hitSettingsDemos.At(int(settingsDemoRightPaste)))
	if state.settings.demo.open != settingsDemoRightPaste || !contains(demoTexts(&canvas), d.RightPasteOff) {
		t.Fatalf("pressing ▶ did not open the right-click demo: %v", state.settings.demo.open)
	}
	// A press outside the panel closes it and goes on to what it hit; on the
	// row's own switch the panel comes back with the new value.
	demoClick(state, &canvas, size, hitSettingsDemoDismiss)
	demoClick(state, &canvas, size, hitSettingsRightClickPaste)
	if !state.terminalRightClickPaste {
		t.Fatal("the switch did not flip")
	}
	if state.settings.demo.open != settingsDemoRightPaste || !contains(demoTexts(&canvas), d.RightPasteOn) {
		t.Fatalf("the demo did not stay open on its own switch: %v", state.settings.demo.open)
	}
	// Another demo replaces it.
	demoClick(state, &canvas, size, hitSettingsDemoDismiss)
	demoClick(state, &canvas, size, hitSettingsDemos.At(int(settingsDemoCopyOnSelect)))
	if state.settings.demo.open != settingsDemoCopyOnSelect {
		t.Fatalf("the second ▶ opened %v", state.settings.demo.open)
	}
	// A press elsewhere closes it for good.
	demoClick(state, &canvas, size, hitSettingsDemoDismiss)
	demoClick(state, &canvas, size, hitSettingsPasteConfirmToggle)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatalf("a press on another row left %v open", state.settings.demo.open)
	}
	// The ▶ of the open demo closes it.
	id := hitSettingsDemos.At(int(settingsDemoCopyOnSelect))
	demoClick(state, &canvas, size, id)
	demoClick(state, &canvas, size, hitSettingsDemoDismiss)
	demoClick(state, &canvas, size, id)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatalf("its own ▶ left %v open", state.settings.demo.open)
	}
	// Leaving the page closes it.
	demoClick(state, &canvas, size, id)
	state.selectSettingsTab(settingsTabTerminalAssist)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("another sub-page left the demo open")
	}
}

// Opening a search result for a row with a demo shows the demo.
func TestSettingsSearchOpensTheDemoOfItsRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1280, Height: 800}
	var canvas gfx.Canvas
	demoPaint(state, &canvas, size)
	row := state.messages.SettingsConnectionReconnect
	typeInto(state, hitSettingsSearch, row)
	demoPaint(state, &canvas, size)
	for index := range state.settings.count {
		if state.settings.results[index].anchor == row {
			state.settings.selected = index
		}
	}
	state.openSettingsResult()
	if state.settings.demo.open != settingsDemoReconnect {
		t.Fatalf("opening %q showed demo %v", row, state.settings.demo.open)
	}
}

// With animations off a demo stands at its last frame.
func TestSettingsDemoStandsStillWithAnimationsOff(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.animationsOff = true
	var canvas gfx.Canvas
	if got := state.settingsDemoTime(&canvas); got != settingsDemoStill {
		t.Fatalf("time = %v, want %v", got, settingsDemoStill)
	}
}
