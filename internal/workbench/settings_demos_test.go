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

// TestRightPasteRowHintsShiftForTheMenu checks that the right-click paste row
// explains the alternate menu gesture only when right-click pastes.
func TestRightPasteRowHintsShiftForTheMenu(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	size := gfx.Size{Width: 1400, Height: 5000}
	hint := state.messages.Tools.RightPasteShiftHint

	var canvas gfx.Canvas
	for _, on := range []bool{true, false} {
		state.terminalRightClickPaste = on
		demoPaint(state, &canvas, size)
		if texts := demoTexts(&canvas); contains(texts, hint) != on {
			t.Fatalf("right-click paste on=%v: unexpected visibility of hint %q", on, hint)
		}
	}
}

func TestMiddleClickZeroValueUsesPasteChoiceAndDemo(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.terminalMiddleClick = ""
	if got, want := state.settingsDemoCaption(settingsDemoMiddlePaste), state.messages.SettingsDemos.MiddlePaste; got != want {
		t.Fatalf("zero middle-click caption = %q, want %q", got, want)
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	if hit := settingsChoiceHitInRow(t, state, state.messages.Tools.MiddleClickRow, state.messages.Tools.MiddleClickPaste); !hit.Checked {
		t.Fatal("zero middle-click value did not select Paste")
	}
}

func TestSettingsHintsFollowActiveOptions(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.Click(hitSettings)
	m := state.messages
	var canvas gfx.Canvas
	check := func(label, hint string, visible bool) {
		t.Helper()
		demoPaint(state, &canvas, gfx.Size{Width: 1600, Height: 4500})
		texts := demoTexts(&canvas)
		if !contains(texts, label) || contains(texts, hint) != visible {
			t.Errorf("%q: expected hint %q visible=%v", label, hint, visible)
		}
	}
	for _, on := range []bool{false, true} {
		state.selectSettingsCategory(settingsFiles)
		state.sftpTerminalFollow = on
		check(m.Tools.FilesTerminalFollow, m.Tools.FilesTerminalFollowHint, on)
		state.selectSettingsCategory(settingsConnection)
		state.acceptNewHostKeys = on
		state.sshSyncLoad()
		state.sshSync.file.Enabled = false
		check(m.SettingsSSHAcceptNewHostKeys, m.SettingsSSHAcceptNewHostKeysDescription, on)
		check(m.SettingsSSHAcceptNewHostKeys, m.SettingsSSHSyncedHostKeysHint, false)
		state.sshSync.file.Enabled = true
		hint := m.SettingsSSHSyncedHostKeysHint
		if on {
			hint = m.SettingsSSHAcceptNewHostKeysDescription + " " + hint
		}
		check(m.SettingsSSHAcceptNewHostKeys, hint, true)
		state.sshSync.file.Enabled = false
		state.selectSettingsCategory(settingsTerminal)
		state.selectSettingsTab(settingsTabTerminalInput)
		state.pasteImageOff = !on
		check(m.Tools.PasteImageRow, m.Tools.PasteImageHint, on)
	}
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
			m.Tools.MiddleClickRow:    m.Tools.MiddleClickDescription,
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
	if seen != 19 {
		t.Fatalf("checked %d demo rows, want 19", seen)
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

// demoPress presses the control itself, not the words that label it.
func demoPress(t *testing.T, view *headless.Session, state *State, id gfx.ID) {
	t.Helper()
	hit := demoHit(t, view, state, id)
	if err := view.Click(hit.X+hit.Width/2, hit.Y+hit.Height/2); err != nil {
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

	demoPress(t, view, state, rightPaste)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatalf("pressing ▶ opened %v", state.settings.demo.open)
	}
	demoPress(t, view, state, hitSettingsRightClickPaste)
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
	demoPress(t, view, state, rightPaste)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("the ▶ did not open the demo again after Escape")
	}
	// Its own ▶ closes it.
	demoPress(t, view, state, rightPaste)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("its own ▶ left the demo open")
	}
	// Another ▶ replaces it, and a press on another row closes it.
	demoPress(t, view, state, rightPaste)
	demoPress(t, view, state, hitSettingsDemos.At(int(settingsDemoClickMove)))
	if state.settings.demo.open != settingsDemoClickMove {
		t.Fatalf("the second ▶ opened %v", state.settings.demo.open)
	}
	demoPress(t, view, state, hitSettingsLinkDetect)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatalf("a press on another row left %v open", state.settings.demo.open)
	}
	// Tab moves from the ▶ to the row's own switch, then on, which closes it.
	demoPress(t, view, state, rightPaste)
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
	demoPress(t, view, state, rightPaste)
	state.selectSettingsTab(settingsTabTerminalAssist)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("another sub-page left the demo open")
	}
}

// The demos are the settings' own: each page has the ▶s of its demo rows and
// no more.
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

// The scene plays on a clock, holds still under the pointer and in a
// background window without asking for frames, and picks up where it was.
func TestSettingsDemoPausedAsksForNoFrames(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openSettingsDemo(settingsDemoReconnect)
	var canvas gfx.Canvas
	now := time.Second
	canvas.SetClock(func() time.Duration { return now })
	frame := func() (time.Duration, bool) {
		canvas.BeginFrame()
		state.settingsDemoTime(&canvas)
		canvas.EndFrame()
		return canvas.NextFrame()
	}
	frame()
	now += 100 * time.Millisecond
	if _, more := frame(); !more {
		t.Fatal("a playing scene asked for no next frame")
	}
	if state.settings.demo.elapsed != 100*time.Millisecond {
		t.Fatalf("the scene played %v in 100ms", state.settings.demo.elapsed)
	}
	canvas.SetInteraction(hitSettingsDemoScene, gfx.ID{}, gfx.ID{}, false)
	now += time.Second
	if _, more := frame(); more {
		t.Fatal("the scene under the pointer asked for frames")
	}
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, gfx.ID{}, false)
	canvas.SetWindowActive(false)
	now += time.Second
	if _, more := frame(); more {
		t.Fatal("the scene in a background window asked for frames")
	}
	canvas.SetWindowActive(true)
	now += time.Second
	frame()
	if state.settings.demo.elapsed != 100*time.Millisecond {
		t.Fatalf("the held time counted: %v", state.settings.demo.elapsed)
	}
}

// Opening a search result for a row with a demo shows the demo, and it stays
// open once the page has scrolled there with the keyboard still in the box.
func TestSettingsSearchOpensTheDemoOfItsRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	view := demoWindow(t, state)
	// The keyboard reaches the box, as it does for one who never takes the
	// mouse: its focus is then a visible one.
	for range 40 {
		if view.Snapshot().Focused == hitSettingsSearch {
			break
		}
		demoKey(t, view, gfx.KeyTab)
	}
	if view.Snapshot().Focused != hitSettingsSearch {
		t.Fatal("Tab never reached the search box")
	}
	if err := view.Driver().Type(state.messages.SettingsConnectionReconnect); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	demoKey(t, view, gfx.KeyEnter)
	for range 4 {
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.settings.demo.open != settingsDemoReconnect {
		t.Fatalf("opening the result showed demo %v", state.settings.demo.open)
	}
}

// A press just past the panel's edge closes it; one inside it does not.
func TestSettingsDemoClosesOnAPressPastItsEdge(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	demoPress(t, view, state, hitSettingsDemos.At(int(settingsDemoRightPaste)))
	scene, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsDemoScene)
	if !ok {
		t.Fatal("the panel has no scene")
	}
	press := func(x, y float32) {
		if err := view.Click(x, y); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	// Under the scene the panel holds a one-line caption and its padding:
	// 33 px with the default font.
	bottom := scene.Bounds.Y + scene.Bounds.Height + 33
	press(scene.Bounds.X+4, bottom-4)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("a press inside the panel closed it")
	}
	press(scene.Bounds.X+4, bottom+6)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("a press just past the panel left it open")
	}
}

// The keyboard alone opens a demo and Escape closes it.
func TestSettingsDemoEscapeClosesAKeyboardOpenedDemo(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	id := hitSettingsDemos.At(int(settingsDemoRightPaste))
	for range 40 {
		if view.Snapshot().Focused == id {
			break
		}
		demoKey(t, view, gfx.KeyTab)
	}
	if view.Snapshot().Focused != id {
		t.Fatal("Tab never reached the ▶")
	}
	demoKey(t, view, gfx.KeyEnter)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("Enter on the ▶ did not open its demo")
	}
	demoKey(t, view, gfx.KeyEscape)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("Escape left a keyboard-opened demo open")
	}
}

// With animations off a demo stands at its last frame and asks for none.
func TestSettingsDemoStandsStillWithAnimationsOff(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.animationsOff = true
	state.openSettingsDemo(settingsDemoReconnect)
	var canvas gfx.Canvas
	canvas.SetClock(func() time.Duration { return time.Second })
	canvas.BeginFrame()
	got := state.settingsDemoTime(&canvas)
	canvas.EndFrame()
	if got != settingsDemoStill {
		t.Fatalf("time = %v, want %v", got, settingsDemoStill)
	}
	if _, more := canvas.NextFrame(); more {
		t.Fatal("a still demo asked for frames")
	}
}

// demoHit is where the control is in the window, not the words that label it.
func demoHit(t *testing.T, view *headless.Session, state *State, id gfx.ID) gfx.Rect {
	t.Helper()
	for _, candidate := range view.Snapshot().Hits {
		if candidate.ID == id && !candidate.IsLabel && !candidate.Offscreen {
			return candidate.Bounds
		}
	}
	// The page may hold the control below its view: scroll it on as a reader
	// would, through the state the page lays out from, repainting so the
	// page's hits carry the new offset.
	maxScroll := max(state.settingsContent-state.settings.pageView, 0)
	for offset := float32(120); offset <= maxScroll+120; offset += 120 {
		state.settingsScroll = min(offset, maxScroll)
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		for _, candidate := range view.Snapshot().Hits {
			if candidate.ID == id && !candidate.IsLabel && !candidate.Offscreen {
				return candidate.Bounds
			}
		}
	}
	t.Fatalf("%v is not on the page", id)
	return gfx.Rect{}
}

// demoMove moves the mouse to the middle of a control.
func demoMove(t *testing.T, view *headless.Session, state *State, id gfx.ID) {
	t.Helper()
	at := demoHit(t, view, state, id)
	if err := view.Move(at.X+at.Width/2, at.Y+at.Height/2); err != nil {
		t.Fatal(err)
	}
}

func demoAdvance(t *testing.T, view *headless.Session, d time.Duration) {
	t.Helper()
	if err := view.Advance(d); err != nil {
		t.Fatal(err)
	}
}

// The mouse resting on a ▶ for half a second opens its demo; leaving sooner
// opens nothing. The demo stays over the switch and the panel, and closes
// a moment after the pointer leaves them.
func TestSettingsDemoOpensWhenTheMouseRestsOnItsButton(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	state.terminalRightClickPaste = false
	view := demoWindow(t, state)
	rightPaste := hitSettingsDemos.At(int(settingsDemoRightPaste))
	away := func() {
		if err := view.Move(4, 4); err != nil {
			t.Fatal(err)
		}
	}
	away()

	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 300*time.Millisecond)
	away()
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("a pointer passing over the ▶ opened its demo")
	}

	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 400*time.Millisecond)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("the demo opened before the half second")
	}
	demoAdvance(t, view, 150*time.Millisecond)
	if state.settings.demo.open != settingsDemoRightPaste || !state.settings.demo.hover {
		t.Fatalf("resting on the ▶ opened %v (hover %v)", state.settings.demo.open, state.settings.demo.hover)
	}

	// The pointer moves along the row to its switch and flips it.
	demoMove(t, view, state, hitSettingsRightClickPaste)
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("moving to the row's switch closed the hover demo")
	}
	demoPress(t, view, state, hitSettingsRightClickPaste)
	if !state.terminalRightClickPaste || state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("flipping the switch under a hover demo did not keep it playing the new value")
	}
	// Onto the panel, then off both.
	demoMove(t, view, state, hitSettingsDemoScene)
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("the pointer on the panel closed it")
	}
	away()
	demoAdvance(t, view, 100*time.Millisecond)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("the hover demo closed at once on leaving")
	}
	demoAdvance(t, view, 200*time.Millisecond)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("the hover demo stayed after the pointer left its row and panel")
	}
}

// The gap between the demo button and the switch belongs to the viewport.
// It can be crossed to reach the switch, but resting or pressing there
// dismisses a preview, and a press also dismisses a pinned demo.
func TestSettingsDemoDismissesOnEmptySpaceInItsRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	id := hitSettingsDemos.At(int(settingsDemoRightPaste))
	button := demoHit(t, view, state, id)
	toggle := demoHit(t, view, state, hitSettingsRightClickPaste)
	x, y := (button.X+button.Width+toggle.X)/2, button.Y+button.Height/2
	moveToGap := func() {
		t.Helper()
		if err := view.Move(x, y); err != nil {
			t.Fatal(err)
		}
		if view.Snapshot().Hovered != hitSettingsViewport {
			t.Fatal("expected empty space between the button and switch")
		}
	}
	preview := func() {
		t.Helper()
		demoMove(t, view, state, id)
		demoAdvance(t, view, settingsDemoHoverOpen+time.Second)
		if !view.HasText(state.settingsDemoCaption(settingsDemoRightPaste)) {
			t.Fatal("hover did not open the demo")
		}
	}
	preview()
	moveToGap()
	demoAdvance(t, view, settingsDemoHoverClose/2)
	demoMove(t, view, state, hitSettingsRightClickPaste)
	demoAdvance(t, view, settingsDemoHoverClose*2)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("crossing the gap to the switch closed the preview")
	}
	moveToGap()
	demoAdvance(t, view, settingsDemoHoverClose*2)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("resting on empty space kept the preview open")
	}

	for _, pin := range []bool{false, true} {
		preview()
		if pin {
			demoPress(t, view, state, id)
			moveToGap()
			demoAdvance(t, view, settingsDemoHoverClose*2)
			if state.settings.demo.open != settingsDemoRightPaste {
				t.Fatal("moving to empty space closed a pinned demo")
			}
		}
		if err := view.Click(x, y); err != nil {
			t.Fatal(err)
		}
		if state.settings.demo.open != settingsDemoNone {
			t.Fatalf("pressing empty space did not dismiss the demo (pinned=%v)", pin)
		}
		// The popover can still paint its caption during the closing animation.
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if view.HasText(state.settingsDemoCaption(settingsDemoRightPaste)) {
			t.Fatalf("the dismissed demo stayed visible (pinned=%v)", pin)
		}
	}
}

// A press keeps a demo whatever the pointer does after: a pressed demo, and a
// hover demo pressed, stay until a press elsewhere or Escape, and hovering
// another ▶ does not replace them.
func TestSettingsDemoPressedStaysWhenThePointerLeaves(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	rightPaste := hitSettingsDemos.At(int(settingsDemoRightPaste))
	clickMove := hitSettingsDemos.At(int(settingsDemoClickMove))
	away := func() {
		if err := view.Move(4, 4); err != nil {
			t.Fatal(err)
		}
	}

	// Pressed: no hover timer closes it, and resting on the same ▶ after the
	// press does not reopen or close it.
	demoPress(t, view, state, rightPaste)
	demoAdvance(t, view, time.Second)
	away()
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoRightPaste || state.settings.demo.hover {
		t.Fatal("a pressed demo closed when the pointer left")
	}
	demoMove(t, view, state, clickMove)
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatalf("hovering another ▶ replaced a pressed demo with %v", state.settings.demo.open)
	}
	demoKey(t, view, gfx.KeyEscape)

	// The press that closes a demo is not followed by its hover opening it
	// again while the pointer stays on the ▶.
	demoPress(t, view, state, rightPaste)
	demoPress(t, view, state, rightPaste)
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("the ▶ that closed its demo opened it again by hover")
	}

	// Hover opens, a press on its ▶ keeps it.
	away()
	demoAdvance(t, view, 50*time.Millisecond)
	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 600*time.Millisecond)
	if !state.settings.demo.hover {
		t.Fatal("resting on the ▶ did not open its demo")
	}
	demoPress(t, view, state, rightPaste)
	if state.settings.demo.open != settingsDemoRightPaste || state.settings.demo.hover {
		t.Fatal("a press on a hover demo's ▶ did not keep it")
	}
	away()
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("a hover demo kept by a press closed when the pointer left")
	}

	// A hover demo is replaced by resting on another ▶.
	demoKey(t, view, gfx.KeyEscape)
	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 600*time.Millisecond)
	demoMove(t, view, state, clickMove)
	demoAdvance(t, view, 600*time.Millisecond)
	if state.settings.demo.open != settingsDemoClickMove || !state.settings.demo.hover {
		t.Fatalf("resting on another ▶ showed %v", state.settings.demo.open)
	}
}

// The ▶ has no tooltip; its name still says what it does.
func TestSettingsDemoButtonHasNoTooltip(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	rightPaste := hitSettingsDemos.At(int(settingsDemoRightPaste))
	if err := view.Move(4, 4); err != nil {
		t.Fatal(err)
	}
	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 400*time.Millisecond)
	if view.HasText(state.messages.SettingsDemos.Show) {
		t.Fatal("the ▶ shows a tooltip")
	}
	if _, ok := view.AccessByName(state.messages.SettingsDemos.Show + " (" + state.messages.Tools.RightClickPasteRow + ")"); !ok {
		t.Fatal("the ▶ lost its accessible name")
	}
}

// A hover demo stays open with the keyboard's ring on a control outside its
// row, and Escape closes it for good while the pointer stays on its ▶.
func TestSettingsDemoHoverWithTheKeyboardElsewhere(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	rightPaste := hitSettingsDemos.At(int(settingsDemoRightPaste))
	demoPress(t, view, state, hitSettingsLinkDetect)
	demoKey(t, view, gfx.KeyTab)
	if focused := view.Snapshot().Focused; focused.IsZero() || focused == rightPaste || focused == hitSettingsRightClickPaste {
		t.Fatalf("the keyboard is on %v, want a control outside the demo's row", focused)
	}
	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 600*time.Millisecond)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("resting on the ▶ did not open its demo")
	}
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoRightPaste {
		t.Fatal("the keyboard's ring elsewhere closed the hover demo")
	}
	demoKey(t, view, gfx.KeyEscape)
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("the hover opened the demo again after Escape")
	}
}

// A key pressed while the mouse rests on a ▶ cancels the hover that has not
// opened yet, and Settings shown again does not open it at once.
func TestSettingsDemoHoverTimerEndsWithAKeyOrThePage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	rightPaste := hitSettingsDemos.At(int(settingsDemoRightPaste))
	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 300*time.Millisecond)
	demoKey(t, view, gfx.KeyEnd)
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("a key press did not cancel the hover that had not opened yet")
	}
	if err := view.Move(4, 4); err != nil {
		t.Fatal(err)
	}
	demoMove(t, view, state, rightPaste)
	demoAdvance(t, view, 300*time.Millisecond)
	// Away from Settings past the half second, then back: the hover that
	// was counting does not open the demo at once.
	state.setActiveSection(sectionTerminal)
	if state.settings.demoHover.pending != settingsDemoNone {
		t.Fatal("leaving Settings kept the hover counting")
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	demoAdvance(t, view, time.Second)
	state.setActiveSection(sectionSettings)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	demoAdvance(t, view, 100*time.Millisecond)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatal("Settings shown again opened the demo without a fresh rest")
	}
}

// A ▶ the page scrolls under a pointer that has not moved opens nothing.
func TestSettingsDemoHoverWaitsForThePointerToMove(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	view := demoWindow(t, state)
	const demo = settingsDemoCopyOnSelect
	button := hitSettingsDemos.At(int(demo))
	before := demoHit(t, view, state, button)
	maxScroll := max(state.settingsContent-state.settings.pageView, 0)
	if maxScroll <= 0 {
		t.Fatalf("settings page does not scroll (content=%v view=%v)", state.settingsContent, state.settings.pageView)
	}
	// The pointer above the ▶, still, while the wheel brings it there. The
	// wheel moves one notch or, on a shorter page, all the remaining scroll,
	// so place the pointer that far above the ▶ instead of assuming a layout.
	scroll := min(maxScroll, float32(120))
	x, y := before.X+before.Width/2, before.Y+before.Height/2-scroll
	if err := view.Move(x, y); err != nil {
		t.Fatal(err)
	}
	demoAdvance(t, view, 100*time.Millisecond)
	if err := view.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: 120}); err != nil {
		t.Fatal(err)
	}
	demoAdvance(t, view, 400*time.Millisecond)
	if got := view.Snapshot().Hovered; got != button {
		t.Fatalf("the scroll left %v under the pointer, want the ▶; the test no longer puts it there", got)
	}
	demoAdvance(t, view, time.Second)
	if state.settings.demo.open != settingsDemoNone {
		t.Fatalf("a ▶ scrolled under the still pointer opened %v", state.settings.demo.open)
	}
	// A move on it is a rest.
	if err := view.Move(x+1, y); err != nil {
		t.Fatal(err)
	}
	demoAdvance(t, view, 600*time.Millisecond)
	if state.settings.demo.open != demo {
		t.Fatal("a move on the ▶ after the scroll did not open its demo")
	}
}
