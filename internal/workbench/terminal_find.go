package workbench

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

// terminalFindHits is the place of the controls this file paints.
var terminalFindHits = tree.Feature("terminal-find")

// Terminal find. The field is shared by the active
// session; the query and matches themselves stay with each terminal.
var (
	hitTerminalFindSettings = tree.ID(terminalFindHits, "terminal-find-settings")
	hitTerminalFindField    = tree.ID(terminalFindHits, "terminal-find-field")
	hitTerminalFindCase     = tree.ID(terminalFindHits, "terminal-find-case")
	hitTerminalFindWord     = tree.ID(terminalFindHits, "terminal-find-word")
	hitTerminalFindRegexp   = tree.ID(terminalFindHits, "terminal-find-regexp")
	hitTerminalFindHistory  = tree.ID(terminalFindHits, "terminal-find-history")
	hitTerminalFindPrevious = tree.ID(terminalFindHits, "terminal-find-previous")
	hitTerminalFindNext     = tree.ID(terminalFindHits, "terminal-find-next")
	hitTerminalFindClose    = tree.ID(terminalFindHits, "terminal-find-close")
)

const (
	terminalFindMaxQuery   = 256
	terminalFindMaxMatches = 1000
	terminalFindKeep       = 128
	// terminalFindHistoryMax bounds the recent queries a bar remembers, so the
	// drop-down stays a quick pick and the saved state stays small.
	terminalFindHistoryMax = 20
	// terminalFindRefreshInterval bounds how often a find bar open over moving
	// output rescans the retained buffer. A scan of 5000 lines is 1.6 ms, and
	// output can change the screen many times a second; 10 Hz keeps the count
	// close enough without spending the window thread on every chunk. A frame
	// requested by the find bar paint runs the next scan.
	terminalFindRefreshInterval = 100 * time.Millisecond
)

type terminalFind struct {
	editor    text.Editor
	input     app.TextInput
	open      bool
	matches   []term.SearchMatch
	paintRuns []gfx.TextRun
	active    int
	truncated bool
	query     string
	count     string
	// options is how the query is read. It follows the bar's own toggles and
	// keeps its value across opens, as a find widget remembers them.
	options term.SearchOptions
	// invalid records that a regular expression did not parse, so the bar can
	// say so instead of reporting "no matches".
	invalid                    bool
	start                      terminalFindOrigin
	viewTop, viewBottom        uint64
	matchBase, matchGeneration uint64
	viewGeneration             uint64
	screenState                uint64
	lastScan                   time.Duration // when the last automatic scan ran
	pending                    bool          // a version change is waiting for the next scan
	// filledSelection records the selection the bar already took as its query.
	// A split pane keeps its rows when the bar opens, so the selection survives
	// the open; without this mark, pressing the shortcut again after editing the
	// query would put the old selection back over the text just typed.
	filledSelection           bool
	filledAnchor, filledFocus term.Point
	filledBlock               bool
}

func newTerminalFind() terminalFind {
	find := terminalFind{active: -1}
	find.editor.Restrict(terminalFindRune, terminalFindMaxQuery)
	return find
}

func terminalFindRune(value rune) bool {
	return value != '\r' && value != '\n'
}

func (find *terminalFind) captureView(terminal *terminal) {
	screen := terminal.screen
	find.viewTop, find.viewBottom = 0, 0
	if first, last, ok := terminal.presentedRetainedRange(); ok {
		find.viewTop = screen.RetainedLine(first)
		find.viewBottom = screen.RetainedLine(last)
	}
	find.viewGeneration = screen.BufferGeneration()
}

func (find *terminalFind) startLine(terminal *terminal) (int, bool) {
	screen := terminal.screen
	if find.viewGeneration != screen.BufferGeneration() {
		find.captureView(terminal)
	}
	base, _ := screen.RetainedFrom()
	switch find.start {
	case findSessionTop:
		return 0, false
	case findSessionBottom:
		return max(0, screen.RetainedLines()-1), true
	case findViewTop:
		line := int(max(find.viewTop, base) - base)
		line = terminal.visibleRetainedAnchor(line, true)
		return max(0, line), false
	default:
		line := int(max(find.viewBottom, base) - base)
		line = terminal.visibleRetainedAnchor(line, false)
		return max(0, line), true
	}
}

func (find *terminalFind) refresh(terminal *terminal, messages i18n.Messages, reveal bool) {
	screen := terminal.screen
	find.pending = false
	query := find.editor.String()
	queryChanged := query != find.query
	oldActive := find.active
	var oldMatch term.SearchMatch
	if oldActive >= 0 && oldActive < len(find.matches) {
		oldMatch = find.matches[oldActive]
	}

	base, _ := screen.RetainedFrom()
	generation := screen.BufferGeneration()
	line, backward := find.startLine(terminal)
	matches, first, truncated := screen.SearchFromWith(find.matches[:0], query, find.options, terminalFindMaxMatches, line, backward)
	find.matches, find.active, find.truncated = matches, first, truncated
	find.query = query
	find.invalid = query != "" && term.ValidateSearch(query, find.options) != nil
	if !queryChanged && oldActive >= 0 && first >= 0 && generation == find.matchGeneration {
		shift := int64(find.matchBase) - int64(base)
		oldMatch.Start.Line += int(shift)
		oldMatch.End.Line += int(shift)
		for index, match := range matches {
			if match == oldMatch {
				find.active = index
				break
			}
		}
	}
	find.matchBase, find.matchGeneration = base, generation
	if reveal && find.active >= 0 {
		match := matches[find.active]
		if !terminal.presentedContainsRetained(match.Start.Line) {
			find.reveal(terminal)
		}
	}
	find.describe(messages)
	find.screenState = screen.Version()
}

// refreshIfChanged rescans when output changed the screen. now is the
// workbench clock; zero forces the scan (the configure and open paths, which
// must show the new screen at once). A change inside the interval marks the bar
// pending; paint asks for the frame that runs the trailing scan.
func (find *terminalFind) refreshIfChanged(terminal *terminal, messages i18n.Messages, now time.Duration) {
	screen := terminal.screen
	if !find.open || find.screenState == screen.Version() {
		return
	}
	if now > 0 && find.lastScan > 0 && now-find.lastScan < terminalFindRefreshInterval {
		find.pending = true
		return
	}
	find.refresh(terminal, messages, false)
	find.lastScan = now
	find.pending = false
}

func (find *terminalFind) describe(messages i18n.Messages) {
	switch {
	case find.query == "":
		find.count = ""
	case find.invalid:
		find.count = messages.TerminalFindInvalidRegex
	case len(find.matches) == 0:
		find.count = messages.TerminalFindNoMatches
	case find.truncated:
		find.count = fmt.Sprintf(messages.TerminalFindTruncatedFmt, find.active+1, len(find.matches))
	default:
		find.count = fmt.Sprintf(messages.TerminalFindCountFmt, find.active+1, len(find.matches))
	}
}

func (find *terminalFind) reveal(terminal *terminal) bool {
	if find.active < 0 || find.active >= len(find.matches) {
		return false
	}
	return terminal.revealRetained(find.matches[find.active].Start.Line)
}

// terminalFindStop names an end the active match stopped against without
// wrapping. None means the move either moved or wrapped.
type terminalFindStop uint8

const (
	terminalFindStopNone terminalFindStop = iota
	terminalFindStopFirst
	terminalFindStopLast
)

// move advances the active match by delta. With wrapping off, a step past
// either end keeps the active match and reports the end it reached, so new
// output can later extend the list under it.
func (find *terminalFind) move(terminal *terminal, messages i18n.Messages, delta int, wrap bool) (bool, terminalFindStop) {
	if len(find.matches) == 0 {
		return false, terminalFindStopNone
	}
	next := find.active + delta
	if !wrap && (next < 0 || next >= len(find.matches)) {
		moved := find.reveal(terminal)
		find.screenState = terminal.screen.Version()
		if next < 0 {
			return moved, terminalFindStopFirst
		}
		return moved, terminalFindStopLast
	}
	find.active = (next + len(find.matches)) % len(find.matches)
	moved := find.reveal(terminal)
	find.describe(messages)
	find.screenState = terminal.screen.Version()
	return moved, terminalFindStopNone
}

// stopHint is the message for a move that stopped at an end with wrapping off.
func (find *terminalFind) stopHint(messages i18n.Messages, stop terminalFindStop) string {
	if find.truncated {
		return messages.TerminalFindLimitHint
	}
	if stop == terminalFindStopFirst {
		return messages.TerminalFindFirstHint
	}
	return messages.TerminalFindLastHint
}

func (find *terminalFind) close() {
	find.open = false
	find.active = -1
	find.matches = find.matches[:0]
	find.paintRuns = nil
	if cap(find.matches) > terminalFindKeep {
		find.matches = nil
	}
	find.truncated = false
	find.query = ""
	find.count = ""
	find.filledSelection = false
}

func (state *State) activeTerminalFind() (*Session, bool) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return session, ok && state.activeSection == sectionTerminal && state.modal == modalNone && session.term != nil
}

// terminalFindQuery returns the terminal's selection as a find query, or ""
// when it is not one that can be searched. Search matches within a line, so a
// selection crossing a hard line break finds nothing and is left out, as
// Windows Terminal leaves out a multi-line selection. The result is bounded by
// the field's own limit, so a whole selected file costs no more than a selected
// word.
func terminalFindQuery(selected string) string {
	if strings.ContainsAny(selected, "\r\n") {
		return ""
	}
	var query strings.Builder
	query.Grow(min(len(selected), terminalFindMaxQuery*4))
	kept := 0
	for _, value := range selected {
		if kept == terminalFindMaxQuery {
			break
		}
		query.WriteRune(value)
		kept++
	}
	return strings.TrimRight(query.String(), " \t")
}

// setQuery replaces the field's text through the same restricted edit a paste
// takes, so terminalFindRune and terminalFindMaxQuery bound it either way.
func (find *terminalFind) setQuery(value string) {
	find.editor.SetSelection(text.Range{Start: 0, End: find.editor.RuneCount()})
	find.editor.Insert(value)
}

// selectQuery selects the whole field, so the next typed rune or paste
// replaces the query instead of appending to it.
func (find *terminalFind) selectQuery() {
	find.editor.SetSelection(text.Range{Start: 0, End: find.editor.RuneCount()})
}

// fillFromSelection puts a searchable one-line selection into the field. It
// takes the selection once: a selection already used as the query is left
// alone, so editing the query and pressing the shortcut again does not restore
// the old selection over the text. The mark is dropped when the bar closes, so
// reopening still takes a selection that is still on screen.
func (find *terminalFind) fillFromSelection(selection *terminalSelection, screen *term.Terminal) {
	if !selection.selected {
		return
	}
	if find.filledSelection && find.filledAnchor == selection.anchor &&
		find.filledFocus == selection.focus && find.filledBlock == selection.block {
		return
	}
	query := terminalFindQuery(selection.text(screen))
	if query == "" {
		return
	}
	find.setQuery(query)
	find.filledSelection = true
	find.filledAnchor = selection.anchor
	find.filledFocus = selection.focus
	find.filledBlock = selection.block
}

// openTerminalFind opens the search bar of a pane. The bar takes a strip above
// the grid, as a macOS terminal does, and leaves the shared rail its width, so
// only the row count changes and only the columns stay put. A terminal
// selection fills the field when it is one line, even if the bar is already
// open or still holds a previous query, and the field's text is selected in
// either case, so pasting a new query replaces what is there.
func (state *State) openTerminalFind(session *Session) gfx.EventResult {
	state.discardBlurredStartupText(hitTerminalFindField)
	find := &session.term.find
	opening := !find.open
	find.open = true
	find.fillFromSelection(&session.term.selection, session.term.screen)
	find.selectQuery()
	// The origin and the view are read before the bar takes its strip: the
	// resize scans the screen too, and that scan must already start where this
	// open will start, or the scan after it preserves a match from the old edge.
	if opening {
		find.start = state.terminalFindPrefs.Origin
		find.captureView(session.term)
	}
	state.fitWorkspaceTerminals(state.deck.ActiveWorkspace())
	find.refresh(session.term, state.messages, true)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitTerminalFindField, FocusVisible: true}
}

func (state *State) closeTerminalFind(session *Session) gfx.EventResult {
	state.findSettingsUI.close()
	state.findHistoryOpen = false
	state.recordFindHistory(session.term.find.editor.String())
	session.term.find.close()
	state.fitWorkspaceTerminals(state.deck.ActiveWorkspace())
	session.term.pageIdentity(session.ID)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: session.term.controlID}
}

// closePaneFind ends find mode on the session a pane shows. The find bar paints
// only for the active pane, so a find left open on a pane that lost focus would
// come back into view on a session the user is no longer searching.
func (state *State) closePaneFind(workspaceID layoutcore.WorkspaceID, paneID layoutcore.PaneID) {
	pane, ok := state.deck.Pane(workspaceID, paneID)
	if !ok {
		return
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok || session.term == nil || !session.term.find.open {
		return
	}
	session.term.find.close()
}

func (state *State) terminalFindEditor(hit gfx.ID) *text.Editor {
	if hit != hitTerminalFindField {
		return nil
	}
	session, ok := state.activeTerminalFind()
	if !ok || !session.term.find.open {
		return nil
	}
	return &session.term.find.editor
}

// TerminalFindInput resolves the native single-line editor used by the find
// bar. Its callback refreshes matches after the text service mutates the query.
func (state *State) TerminalFindInput(context app.TextInputContext) *app.TextInput {
	if _, local, ok := state.decodePaneHit(context.ID); ok {
		context.ID = local
	}
	if context.ID != hitTerminalFindField {
		return nil
	}
	session, ok := state.activeTerminalFind()
	if !ok || !session.term.find.open {
		return nil
	}
	find := &session.term.find
	find.input.Editor = nil
	find.input.State = app.TextStateOf(&find.editor)
	if find.input.OnEvent == nil {
		sessionID := session.ID
		find.input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
			return state.terminalFindText(sessionID, event), nil
		}
	}
	return &find.input
}

func (state *State) terminalFindText(sessionID uint32, event app.TextEvent) app.TextState {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.term == nil || !session.term.find.open {
		return app.TextState{}
	}
	find := &session.term.find
	event.Apply(&find.editor)
	if find.editor.String() != find.query {
		find.refresh(session.term, state.messages, true)
	}
	return app.TextStateOf(&find.editor)
}

func (state *State) terminalFindKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Target.Scope() != terminalFindHits {
		return gfx.EventResult{}, false
	}
	session, ok := state.activeTerminalFind()
	if !ok || !session.term.find.open {
		return gfx.EventResult{}, false
	}
	switch event.Key {
	case gfx.KeyEscape:
		return state.closeTerminalFind(session), true
	case gfx.KeyEnter:
		if event.Repeat {
			return gfx.EventResult{Handled: true}, true
		}
		delta := 1
		if event.Modifiers&gfx.ModifierShift != 0 {
			delta = -1
		}
		state.navigateTerminalFind(session, delta)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// Navigation confirms the query even if the bar stays open for another search.
func (state *State) navigateTerminalFind(session *Session, delta int) {
	find := &session.term.find
	state.recordFindHistory(find.editor.String())
	// Output that arrived since the last scan may extend the list under the
	// current match; scan it now so the move sees the new matches.
	find.refreshIfChanged(session.term, state.messages, 0)
	wrap := !state.terminalFindPrefs.NoWrap
	if _, stop := find.move(session.term, state.messages, delta, wrap); stop != terminalFindStopNone {
		state.showActionInfo(state.messages.TerminalFindLabel, find.stopHint(state.messages, stop))
	}
}

func (state *State) clickTerminalFind(id gfx.ID) bool {
	if id.Scope() != terminalFindHits {
		return false
	}
	session, ok := state.activeTerminalFind()
	if !ok || !session.term.find.open {
		return true
	}
	switch id {
	case hitTerminalFindSettings:
		if state.findSettingsUI.open {
			state.clickFindPreferences(hitFindSettingsDismiss)
		} else {
			state.findSettingsUI.open = true
			state.findSettingsUI.session = session.ID
		}
	case hitTerminalFindCase:
		find := &session.term.find
		find.options.MatchCase = !find.options.MatchCase
		find.refresh(session.term, state.messages, true)
	case hitTerminalFindWord:
		find := &session.term.find
		find.options.WholeWord = !find.options.WholeWord
		find.refresh(session.term, state.messages, true)
	case hitTerminalFindRegexp:
		find := &session.term.find
		find.options.Regexp = !find.options.Regexp
		find.refresh(session.term, state.messages, true)
	case hitTerminalFindHistory:
		state.findHistoryOpen = true
	case hitTerminalFindPrevious:
		state.navigateTerminalFind(session, -1)
	case hitTerminalFindNext:
		state.navigateTerminalFind(session, 1)
	case hitTerminalFindClose:
		state.closeTerminalFind(session)
	}
	return true
}

func (state *State) terminalFindPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Target != hitTerminalFindClose || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}, false
	}
	session, ok := state.activeTerminalFind()
	if !ok || !session.term.find.open {
		return gfx.EventResult{}, false
	}
	return state.closeTerminalFind(session), true
}

func (state *State) describeTerminalFinds() {
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil && t.find.open {
			t.find.describe(state.messages)
		}
	}
}

// cleanFindHistory keeps at most terminalFindHistoryMax loaded queries, dropping
// blank and duplicate entries, so a hand-edited state file cannot grow it.
func cleanFindHistory(saved []string) []string {
	if len(saved) == 0 {
		return nil
	}
	history := make([]string, 0, min(len(saved), terminalFindHistoryMax))
	for _, query := range saved {
		if strings.TrimSpace(query) == "" {
			continue
		}
		if slices.Contains(history, query) {
			continue
		}
		history = append(history, query)
		if len(history) == terminalFindHistoryMax {
			break
		}
	}
	if len(history) == 0 {
		return nil
	}
	return history
}

// recordFindHistory remembers a query the user searched with, most recent first
// and without duplicates, bounded by terminalFindHistoryMax, and saves it so the
// next session offers the same list.
func (state *State) recordFindHistory(query string) {
	if strings.TrimSpace(query) == "" || (len(state.terminalFindHistory) > 0 && state.terminalFindHistory[0] == query) {
		return
	}
	history := make([]string, 0, min(len(state.terminalFindHistory)+1, terminalFindHistoryMax))
	history = append(history, query)
	for _, previous := range state.terminalFindHistory {
		if previous == query {
			continue
		}
		if len(history) == terminalFindHistoryMax {
			break
		}
		history = append(history, previous)
	}
	state.terminalFindHistory = history
	state.save()
}

// applyFindHistory puts a remembered query in the open bar, selects it and
// searches it, as typing the query would.
func (state *State) applyFindHistory(query string) {
	session, ok := state.activeTerminalFind()
	if !ok || !session.term.find.open {
		return
	}
	find := &session.term.find
	find.setQuery(query)
	find.selectQuery()
	find.refresh(session.term, state.messages, true)
}
