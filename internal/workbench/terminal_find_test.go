package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
	"motty/internal/term"
)

func openFindForTest(t testing.TB, state *State) (*Session, *terminalFind) {
	t.Helper()
	result := state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "f"})
	if !result.Handled || !result.Repaint || result.Focus != hitTerminalFindField || !result.FocusVisible {
		t.Fatalf("find shortcut result = %+v", result)
	}
	session := &state.sessions[0]
	if !session.term.find.open {
		t.Fatal("find shortcut did not open the bar")
	}
	return session, &session.term.find
}

func typeTerminalFind(t testing.TB, state *State, value string) {
	t.Helper()
	input := state.TerminalFindInput(app.TextInputContext{ID: hitTerminalFindField})
	if input == nil || input.OnEvent == nil {
		t.Fatal("find field has no native text input")
	}
	if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: value}); err != nil {
		t.Fatalf("typing find query: %v", err)
	}
}

// settleSessionBackground waits for the work a new session starts off the UI
// thread: the built-in completion catalog decodes and the session log writes
// its records. AllocsPerRun counts the allocations of every goroutine, and both
// allocate thousands of times, so a paint measured while they still run counts
// theirs; on a slow runner they outlast the few frames such a test paints first.
func settleSessionBackground(t *testing.T, state *State) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for state.completion.catalogLoading {
		if time.Now().After(deadline) {
			t.Fatal("the completion catalog did not load")
		}
		time.Sleep(time.Millisecond)
		state.Wake()
	}
	if state.sessionLogs.queue != nil {
		settleSessionLogs(t, state)
	}
	state.Wake()
}

func terminalFindFixture(t *testing.T) (*State, *Session, *terminal, *terminalFind) {
	t.Helper()
	state, session, _ := selectionState()
	state.messages = i18n.For(i18n.Chinese)
	terminal := newTerminal(30, 8)
	session.term = terminal
	state.installTerminalHandlers(session)
	terminal.screen.Write([]byte("needle one\r\nneedle two\r\nneedle three\r\n"))
	find := &terminal.find
	find.open = true
	find.start = findSessionTop
	find.setQuery("needle")
	find.refresh(terminal, state.messages, true)
	if len(find.matches) != 3 || find.active != 0 {
		t.Fatalf("matches = %+v, active = %d", find.matches, find.active)
	}
	return state, session, terminal, find
}

// toggleFindWrapOnSettingsPage flips the wrap switch where it is exposed now:
// the terminal settings page.
func toggleFindWrapOnSettingsPage(state *State) bool {
	section, category := state.activeSection, state.settingsCategory
	state.activeSection, state.settingsCategory = sectionSettings, settingsTerminal
	ok := state.clickFindPreferences(hitFindSettingsWrap)
	state.activeSection, state.settingsCategory = section, category
	return ok
}

func TestTerminalFindWrapPreferenceStopsAtEnds(t *testing.T) {
	state, _, terminal, find := terminalFindFixture(t)
	if state.terminalFindPrefs.NoWrap {
		t.Fatal("find wrapping is off by default")
	}
	if _, stop := find.move(terminal, state.messages, -1, true); stop != terminalFindStopNone || find.active != 2 {
		t.Fatalf("wrapped previous active=%d stop=%v", find.active, stop)
	}
	if _, stop := find.move(terminal, state.messages, 1, true); stop != terminalFindStopNone || find.active != 0 {
		t.Fatalf("wrapped next active=%d stop=%v", find.active, stop)
	}

	if !toggleFindWrapOnSettingsPage(state) || !state.terminalFindPrefs.NoWrap {
		t.Fatal("the wrap preference switch did not turn wrapping off")
	}
	if _, stop := find.move(terminal, state.messages, -1, false); stop != terminalFindStopFirst || find.active != 0 {
		t.Fatalf("previous past first active=%d stop=%v", find.active, stop)
	}
	if _, stop := find.move(terminal, state.messages, 1, false); stop != terminalFindStopNone || find.active != 1 {
		t.Fatalf("next inside matches active=%d stop=%v", find.active, stop)
	}
	if _, stop := find.move(terminal, state.messages, 1, false); stop != terminalFindStopNone || find.active != 2 {
		t.Fatalf("next to last active=%d stop=%v", find.active, stop)
	}
	if _, stop := find.move(terminal, state.messages, 1, false); stop != terminalFindStopLast || find.active != 2 {
		t.Fatalf("next past last active=%d stop=%v", find.active, stop)
	}
}

func TestTerminalFindWithoutWrapResumesAfterNewMatch(t *testing.T) {
	state, session, terminal, find := terminalFindFixture(t)
	state.terminalFindHistory = []string{"needle"}
	if !toggleFindWrapOnSettingsPage(state) || !state.terminalFindPrefs.NoWrap {
		t.Fatal("the wrap preference switch did not turn wrapping off")
	}
	find.active = len(find.matches) - 1
	state.navigateTerminalFind(session, 1)
	if find.active != len(find.matches)-1 {
		t.Fatalf("next past last moved active to %d", find.active)
	}
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].detail != state.messages.TerminalFindLastHint {
		t.Fatalf("next past last notices = %+v", state.fileNotices.items)
	}

	terminal.screen.Write([]byte("needle four\r\n"))
	state.navigateTerminalFind(session, 1)
	if len(find.matches) != 4 || find.active != 3 {
		t.Fatalf("next after new match: matches=%d active=%d", len(find.matches), find.active)
	}
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("advancing to a new match added a notice: %+v", state.fileNotices.items)
	}

	find.active = 0
	state.navigateTerminalFind(session, -1)
	if find.active != 0 {
		t.Fatalf("previous past first moved active to %d", find.active)
	}
	if last := state.fileNotices.items[len(state.fileNotices.items)-1]; last.detail != state.messages.TerminalFindFirstHint {
		t.Fatalf("previous past first notices = %+v", state.fileNotices.items)
	}
}

func TestTerminalFindFloatsWithoutResizingTheTerminal(t *testing.T) {
	state, session, geometry := selectionState()
	state.messages = i18n.For(i18n.Chinese)
	beforeCols, beforeRows := session.term.screen.Size()
	chrome, _ := state.terminalChromeForSession(session.ID)
	before := terminalLayoutWithChrome(state.viewport, state.cellWidth, state.cellHeight, chrome, padNormal.padding())
	openFindForTest(t, state)
	afterChrome, _ := state.terminalChromeForSession(session.ID)
	after := terminalLayoutWithChrome(state.viewport, state.cellWidth, state.cellHeight, afterChrome, padNormal.padding())
	if after.rows != before.rows || after.cols != before.cols || after.top != before.top {
		t.Fatalf("geometry changed while find is open: before %+v after %+v", before, after)
	}
	if cols, rows := session.term.screen.Size(); cols != beforeCols || rows != beforeRows {
		t.Fatalf("terminal resized while find is open: %dx%d -> %dx%d", beforeCols, beforeRows, cols, rows)
	}
	if geometry.rows != before.rows {
		t.Fatalf("fixture geometry rows = %d, want %d", geometry.rows, before.rows)
	}
}

func TestTerminalFindShortcutOptionsAndFindInSelection(t *testing.T) {
	state, _, terminal, find := terminalFindFixture(t)
	key := func(modifiers gfx.Modifiers, text string) gfx.EventResult {
		return state.Key(gfx.KeyEvent{Target: hitTerminalFindField, Modifiers: modifiers, Text: text})
	}
	if result := key(gfx.ModifierAlt, "c"); !result.Handled || !find.options.MatchCase {
		t.Fatalf("Alt+C result=%+v matchCase=%v", result, find.options.MatchCase)
	}
	if result := key(gfx.ModifierAlt, "w"); !result.Handled || !find.options.WholeWord {
		t.Fatalf("Alt+W result=%+v wholeWord=%v", result, find.options.WholeWord)
	}
	if result := key(gfx.ModifierAlt, "r"); !result.Handled || !find.options.Regexp {
		t.Fatalf("Alt+R result=%+v regexp=%v", result, find.options.Regexp)
	}
	key(gfx.ModifierAlt, "c")
	key(gfx.ModifierAlt, "w")
	key(gfx.ModifierAlt, "r")
	if find.options != (term.SearchOptions{}) || len(find.matches) != 3 {
		t.Fatalf("toggling options off left options=%+v matches=%d", find.options, len(find.matches))
	}

	// Without a selection Alt+L has nothing to limit the search to.
	if result := key(gfx.ModifierAlt, "l"); !result.Handled || find.inSelection {
		t.Fatalf("Alt+L without selection result=%+v inSelection=%v", result, find.inSelection)
	}

	base, ok := terminal.screen.RetainedFrom()
	if !ok {
		t.Fatal("terminal has no retained lines")
	}
	terminal.selection.selectRange(term.Point{Line: base + 1, Column: 0}, term.Point{Line: base + 1, Column: 5})
	if result := key(gfx.ModifierAlt, "l"); !result.Handled || !find.inSelection {
		t.Fatalf("Alt+L with selection result=%+v inSelection=%v", result, find.inSelection)
	}
	if len(find.matches) != 1 || find.matches[0].Start.Line != 1 || find.matches[0].Start.Column != 0 {
		t.Fatalf("matches in selection = %+v, want only line 1", find.matches)
	}
	if result := key(gfx.ModifierAlt, "l"); !result.Handled || find.inSelection {
		t.Fatalf("Alt+L off result=%+v inSelection=%v", result, find.inSelection)
	}
	if len(find.matches) != 3 {
		t.Fatalf("matches after leaving selection = %+v", find.matches)
	}

	// A click on a bar control brings the keyboard back to the query field.
	state.pendingFocus = gfx.ID{}
	if !state.clickTerminalFind(hitTerminalFindCase) || !find.options.MatchCase {
		t.Fatal("clicking Match Case did not toggle the option")
	}
	if state.pendingFocus != hitTerminalFindField {
		t.Fatalf("focus after clicking a bar control = %v, want the find field", state.pendingFocus)
	}
}

func TestTerminalFindInSelectionRequiresTheWholeMatch(t *testing.T) {
	state, _, terminal, find := terminalFindFixture(t)
	base, ok := terminal.screen.RetainedFrom()
	if !ok {
		t.Fatal("terminal has no retained lines")
	}
	// The selection covers "need", not the whole "needle".
	terminal.selection.selectRange(term.Point{Line: base + 1, Column: 0}, term.Point{Line: base + 1, Column: 3})
	find.inSelection = true
	find.refresh(terminal, state.messages, true)
	if len(find.matches) != 0 || find.count != state.messages.TerminalFindNoMatches {
		t.Fatalf("partial selection matches=%+v count=%q", find.matches, find.count)
	}
	// A selection that goes away turns the option off and searches everything.
	terminal.selection.clear()
	find.refresh(terminal, state.messages, true)
	if find.inSelection || len(find.matches) != 3 {
		t.Fatalf("after selection cleared inSelection=%v matches=%d", find.inSelection, len(find.matches))
	}
}

func TestTerminalFindHistoryStepsWithUpAndDown(t *testing.T) {
	state, _, terminal, find := terminalFindFixture(t)
	state.terminalFindHistory = []string{"grep", "needle"}
	find.setQuery("draft")
	find.refresh(terminal, state.messages, true)
	key := func(k gfx.Key) gfx.EventResult {
		return state.Key(gfx.KeyEvent{Target: hitTerminalFindField, Key: k})
	}
	if result := key(gfx.KeyUp); !result.Handled || find.editor.String() != "grep" {
		t.Fatalf("first Up result=%+v query=%q", result, find.editor.String())
	}
	if result := key(gfx.KeyUp); !result.Handled || find.editor.String() != "needle" {
		t.Fatalf("second Up result=%+v query=%q", result, find.editor.String())
	}
	if result := key(gfx.KeyUp); !result.Handled || find.editor.String() != "needle" {
		t.Fatalf("Up past oldest result=%+v query=%q", result, find.editor.String())
	}
	if result := key(gfx.KeyDown); !result.Handled || find.editor.String() != "grep" {
		t.Fatalf("first Down result=%+v query=%q", result, find.editor.String())
	}
	if result := key(gfx.KeyDown); !result.Handled || find.editor.String() != "draft" {
		t.Fatalf("Down back to draft result=%+v query=%q", result, find.editor.String())
	}
	if result := key(gfx.KeyDown); !result.Handled || find.editor.String() != "draft" {
		t.Fatalf("Down past draft result=%+v query=%q", result, find.editor.String())
	}
	// Typing leaves the browsed entry and starts again from the draft.
	key(gfx.KeyUp)
	if find.editor.String() != "grep" {
		t.Fatalf("Up query=%q", find.editor.String())
	}
	typeTerminalFind(t, state, "typed")
	if find.editor.String() != "typed" {
		t.Fatalf("typing over the selected history entry gave %q, want typed", find.editor.String())
	}
	key(gfx.KeyDown)
	if find.editor.String() != "typed" {
		t.Fatalf("Down after typing = %q, want the typed draft", find.editor.String())
	}
}
