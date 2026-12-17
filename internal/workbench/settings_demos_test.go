package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

func demoPaint(state *State, canvas *gfx.Canvas, size gfx.Size) {
	canvas.Reset()
	state.Paint(canvas, size)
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

// demoWindow is the settings page in a headless window, driven by presses
// and keys as a reader drives it.
func demoWindow(t *testing.T, state *State) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Settings", Width: 1280, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	return view
}

func demoPress(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
	if !ok {
		t.Fatalf("%v is not on the page", id)
	}
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

func demoKey(t *testing.T, view *headless.Session, key gfx.Key) {
	t.Helper()
	if err := view.Driver().Key(key, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

// One demo is open at a time; it plays the value now, stays open when the
// row's switch is pressed, and closes with Escape, a press elsewhere, its own
// ▶ or another sub-page.
func TestSettingsDemoOpensOneAtATimeAndFollowsTheValue(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	state.terminalRightClickPaste = false
	view := demoWindow(t, state)
	rightPaste := hitSettingsDemos.At(int(settingsDemoRightPaste))

	demoPress(t, view, rightPaste)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatalf("pressing ▶ opened %v", state.settings.demo.open)
	}
	demoPress(t, view, hitSettingsRightClickPaste)
	if !state.terminalRightClickPaste {
		t.Fatal("the row's switch did not flip under its open demo")
	}
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatalf("the demo closed on its own switch: %v", state.settings.demo.open)
	}
	if !view.HasText(state.messages.SettingsDemos.RightPasteOn) {
		t.Fatal("the demo does not play the new value")
	}
	// Escape closes it, and the ▶ opens it again at once.
	demoKey(t, view, gfx.KeyEscape)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("Escape left the demo open")
	}
	demoPress(t, view, rightPaste)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("the ▶ did not open the demo again after Escape")
	}
	// Its own ▶ closes it.
	demoPress(t, view, rightPaste)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("its own ▶ left the demo open")
	}
	// Another ▶ replaces it, and a press on another row closes it.
	demoPress(t, view, rightPaste)
	demoPress(t, view, hitSettingsDemos.At(int(settingsDemoClickMove)))
	if state.settings.demo.open != settingsDemoClickMove {
		t.Fatalf("the second ▶ opened %v", state.settings.demo.open)
	}
	demoPress(t, view, hitSettingsPasteConfirmToggle)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatalf("a press on another row left %v open", state.settings.demo.open)
	}
	// Tab moves from the ▶ to the row's own switch, then on, which closes it.
	demoPress(t, view, rightPaste)
	demoKey(t, view, gfx.KeyTab)
	if got := view.Snapshot().Focused; got != hitSettingsRightClickPaste {
		t.Fatalf("Tab from the ▶ went to %v, want the row's switch", got)
	}
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("Tab to the row's own switch closed the demo")
	}
	demoKey(t, view, gfx.KeyTab)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("Tab out of the row left the demo over the next one")
	}
	// Another sub-page closes it.
	demoPress(t, view, rightPaste)
	state.selectSettingsTab(settingsTabTerminalAssist)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("another sub-page left the demo open")
	}
}

// The demos are the settings', not their names': a row a user names like one
// (a proxy profile called "Automatic reconnect") gets none.
func TestSettingsDemoFollowsTheSettingNotItsName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	demoPaint(state, &canvas, gfx.Size{Width: 1400, Height: 5000})
	count := 0
	for _, hit := range canvas.Hits() {
		if _, ok := hit.ID.In(hitSettingsDemos); ok {
			count++
		}
	}
	if count != 4 {
		t.Fatalf("Connection has %d demo buttons, want 4", count)
	}
}

// The scene paused under the pointer asks for no frames.
func TestSettingsDemoPausedAsksForNoFrames(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openSettingsDemo(settingsDemoReconnect)
	var canvas gfx.Canvas
	now := time.Second
	canvas.SetClock(func() time.Duration { return now })
	state.settingsDemoTime(&canvas)
	now += 100 * time.Millisecond
	state.settingsDemoTime(&canvas)
	if state.settings.demo.elapsed != 100*time.Millisecond {
		t.Fatalf("the scene played %v in 100ms", state.settings.demo.elapsed)
	}
	canvas.SetInteraction(hitSettingsDemoScene, gfx.ID{}, gfx.ID{}, false)
	now += time.Second
	state.settingsDemoTime(&canvas)
	if !state.settings.demo.paused || state.settings.demo.elapsed != 100*time.Millisecond {
		t.Fatal("the scene under the pointer kept playing")
	}
	// Leaving it picks up where it was, without the time it was held.
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, gfx.ID{}, false)
	now += time.Second
	state.settingsDemoTime(&canvas)
	if state.settings.demo.elapsed != 100*time.Millisecond {
		t.Fatalf("the held time counted: %v", state.settings.demo.elapsed)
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
