package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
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

func TestTerminalFindWrapPreferenceStopsAtEnds(t *testing.T) {
	state, session, terminal, find := terminalFindFixture(t)
	if state.terminalFindPrefs.NoWrap {
		t.Fatal("find wrapping is off by default")
	}
	if _, stop := find.move(terminal, state.messages, -1, true); stop != terminalFindStopNone || find.active != 2 {
		t.Fatalf("wrapped previous active=%d stop=%v", find.active, stop)
	}
	if _, stop := find.move(terminal, state.messages, 1, true); stop != terminalFindStopNone || find.active != 0 {
		t.Fatalf("wrapped next active=%d stop=%v", find.active, stop)
	}

	state.findSettingsUI.open = true
	state.findSettingsUI.session = session.ID
	if !state.clickFindPreferences(hitFindSettingsWrap) || !state.terminalFindPrefs.NoWrap {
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
	state.findSettingsUI.open = true
	state.findSettingsUI.session = session.ID
	if !state.clickFindPreferences(hitFindSettingsWrap) || !state.terminalFindPrefs.NoWrap {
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

func TestTerminalFindCountSlotFitsLongLabels(t *testing.T) {
	var canvas gfx.Canvas
	zh := i18n.For(i18n.Chinese)
	zhTW := i18n.For(i18n.TraditionalChinese)
	en := i18n.For(i18n.English)
	labels := []string{
		fmt.Sprintf(zh.TerminalFindCountFmt, 8, 250),
		fmt.Sprintf(zh.TerminalFindTruncatedFmt, 1000, 1000),
		zh.TerminalFindNoMatches,
		zh.TerminalFindInvalidRegex,
		fmt.Sprintf(zhTW.TerminalFindTruncatedFmt, 1000, 1000),
		zhTW.TerminalFindInvalidRegex,
		fmt.Sprintf(en.TerminalFindCountFmt, 8, 250),
		fmt.Sprintf(en.TerminalFindTruncatedFmt, 1000, 1000),
		en.TerminalFindNoMatches,
		en.TerminalFindInvalidRegex,
	}
	for _, label := range labels {
		textWidth := canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium)
		slotWidth := terminalFindCountSlotWidth(&canvas, label, 800)
		if slotWidth < terminalFindCountWidth {
			t.Fatalf("%q slotWidth = %.1f, want >= %.1f", label, slotWidth, terminalFindCountWidth)
		}
		if slotWidth < textWidth+terminalFindCountPad {
			t.Fatalf("%q slotWidth = %.1f, want >= %.1f (text %.1f + pad %.1f)", label, slotWidth, textWidth+terminalFindCountPad, textWidth, terminalFindCountPad)
		}
		if got, want := terminalFindControlsWidth(slotWidth), slotWidth+terminalFindButtonsWidth; got != want {
			t.Fatalf("%q controlsWidth = %.1f, want %.1f", label, got, want)
		}
		if got := elide(&canvas, label, metrics.FontSizeS, gfx.WeightMedium, slotWidth-terminalFindCountPad); got != label {
			t.Fatalf("%q elided unexpectedly on wide bar to %q", label, got)
		}
	}
	if got := terminalFindCountSlotWidth(&canvas, "", 800); got != terminalFindCountWidth {
		t.Fatalf("empty count slotWidth = %.1f, want %.1f", got, terminalFindCountWidth)
	}

	// At minimum bar width (360px), long labels must stay capped so the query
	// input keeps at least terminalFindQueryMinWidth and paint with ellipsis.
	longLabel := en.TerminalFindInvalidRegex
	narrowSlot := terminalFindCountSlotWidth(&canvas, longLabel, terminalFindMinWidth)
	if narrowSlot != terminalFindCountWidth {
		t.Fatalf("narrow slotWidth = %.1f, want %.1f", narrowSlot, terminalFindCountWidth)
	}
	if remaining := terminalFindMinWidth - terminalFindControlsWidth(narrowSlot); remaining < terminalFindQueryMinWidth {
		t.Fatalf("narrow bar leaves %.1fpx for query, want >= %.1fpx", remaining, terminalFindQueryMinWidth)
	}
	elided := elide(&canvas, longLabel, metrics.FontSizeS, gfx.WeightMedium, narrowSlot-terminalFindCountPad)
	if !strings.HasSuffix(elided, "…") {
		t.Fatalf("narrow elided label = %q, want ellipsis suffix", elided)
	}
	if got := canvas.TextWidthWeight(elided, metrics.FontSizeS, gfx.WeightMedium); got > narrowSlot-terminalFindCountPad+0.5 {
		t.Fatalf("narrow elided width = %.1f, want <= %.1f", got, narrowSlot-terminalFindCountPad)
	}

	// At a medium split width (420px), the truncated Chinese count fits in full
	// while the very long English regex error is capped and elided.
	zhTruncated := fmt.Sprintf(zh.TerminalFindTruncatedFmt, 1000, 1000)
	mediumSlot := terminalFindCountSlotWidth(&canvas, zhTruncated, 420)
	if got := elide(&canvas, zhTruncated, metrics.FontSizeS, gfx.WeightMedium, mediumSlot-terminalFindCountPad); got != zhTruncated {
		t.Fatalf("medium bar elided %q to %q", zhTruncated, got)
	}
	if got := terminalFindCountSlotWidth(&canvas, longLabel, 420); got > 420-terminalFindButtonsWidth-terminalFindQueryMinWidth {
		t.Fatalf("medium bar long label slotWidth = %.1f leaves less than %.1fpx for query", got, terminalFindQueryMinWidth)
	}
}
