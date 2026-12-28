package workbench

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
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
	hitTerminalFindField     = tree.ID(terminalFindHits, "terminal-find-field")
	hitTerminalFindCase      = tree.ID(terminalFindHits, "terminal-find-case")
	hitTerminalFindWord      = tree.ID(terminalFindHits, "terminal-find-word")
	hitTerminalFindRegexp    = tree.ID(terminalFindHits, "terminal-find-regexp")
	hitTerminalFindSelection = tree.ID(terminalFindHits, "terminal-find-selection")
	hitTerminalFindPrevious  = tree.ID(terminalFindHits, "terminal-find-previous")
	hitTerminalFindNext      = tree.ID(terminalFindHits, "terminal-find-next")
	hitTerminalFindClose     = tree.ID(terminalFindHits, "terminal-find-close")
)

const (
	terminalFindMaxQuery   = 256
	terminalFindMaxMatches = 1000
	terminalFindKeep       = 128
	// terminalFindHistoryMax bounds the recent queries a bar remembers, so the
	// drop-down stays a quick pick and the saved state stays small.
	terminalFindHistoryMax = 20
	// terminalFindRefreshInterval bounds how often a find bar open over moving
	// output rescans the retained buffer. Even a sliced scan can span frames, and
	// output can change the screen many times a second; 10 Hz keeps the count
	// close enough without spending the window thread on every chunk. A frame
	// requested by the find bar paint runs the next scan.
	terminalFindRefreshInterval = 100 * time.Millisecond
)

type terminalFind struct {
	editor         text.Editor
	input          app.TextInput
	open           bool
	matches        []term.SearchMatch
	preview        []term.SearchMatch
	previewVersion uint64
	previewReady   bool
	paintRuns      []gfx.TextRun
	active         int
	truncated      bool
	query          string
	count          string
	// options is how the query is read. It follows the bar's own toggles and
	// keeps its value across opens, as a find widget remembers them.
	options term.SearchOptions
	// inSelection limits the search to the terminal selection. It is cleared
	// when the selection it searched in goes away.
	inSelection bool
	// historyIndex is the remembered query being shown, most recent being 0;
	// -1 is the draft being typed. historyDraft keeps that draft for stepping
	// back down to it.
	historyIndex int
	historyDraft string
	scroll       base.InputScroll
	blink        components.CaretBlink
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
	scan                       term.SearchScan
	scanning, revealAfterScan  bool
	retainActive               bool
	previous                   term.SearchMatch
	scanVersion                uint64
	// filledSelection records the selection the bar already took as its query.
	// A split pane keeps its rows when the bar opens, so the selection survives
	// the open; without this mark, pressing the shortcut again after editing the
	// query would put the old selection back over the text just typed.
	filledSelection           bool
	filledAnchor, filledFocus term.Point
	filledBlock               bool
}

func newTerminalFind() terminalFind {
	find := terminalFind{active: -1, historyIndex: -1}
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
	if !find.scanning || query != find.query {
		find.retainActive = query == find.query && find.active >= 0 && find.active < len(find.matches)
		if find.retainActive {
			find.previous = find.matches[find.active]
		}
	}
	line, backward := find.startLine(terminal)
	options := find.options
	if find.inSelection {
		if searchRange, ok := terminalSelectionSearchRange(terminal); ok {
			options.Range = &searchRange
		} else {
			find.inSelection = false
		}
	}
	find.scan.Begin(screen, find.matches[:0], query, options, terminalFindMaxMatches, line, backward)
	find.active, find.matches, find.truncated = -1, nil, false
	find.query = query
	find.invalid = query != "" && term.ValidateSearch(query, options) != nil
	find.count = ""
	find.scanning, find.revealAfterScan = true, reveal
	find.scanVersion = screen.BufferVersion()
	find.previewReady = false
	find.advance(terminal, messages, false)
}

// Yield between logical lines, with one final pass over the writable grid.
// Navigation completes a pending search before stepping, so Enter cannot
// overlook an occurrence that just arrived.
func (find *terminalFind) advance(terminal *terminal, messages i18n.Messages, finish bool) {
	screen := terminal.screen
	started := time.Now()
	for !find.scan.Advance(screen, 128) {
		if !finish && time.Since(started) >= time.Millisecond {
			return
		}
	}
	find.scanning = false
	find.preview = nil
	matches, first, truncated := find.scan.Results()
	find.matches, find.active, find.truncated = matches, first, truncated
	base, _ := screen.RetainedFrom()
	generation := screen.BufferGeneration()
	if find.retainActive && first >= 0 && generation == find.matchGeneration {
		oldMatch := find.previous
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
	if find.revealAfterScan && find.active >= 0 {
		match := matches[find.active]
		if !terminal.presentedContainsRetained(match.Start.Line) {
			find.reveal(terminal)
		}
	}
	find.describe(messages)
	find.screenState = find.scanVersion
	find.pending = find.screenState != screen.BufferVersion()
}

// Preview matches are paint-only. Do not count them or navigate through
// them until the global scan has resolved order, range and truncation.
func (find *terminalFind) paintMatches(t *terminal) []term.SearchMatch {
	if !find.scanning {
		return find.matches
	}
	if version := t.screen.Version(); !find.previewReady || find.previewVersion != version {
		find.previewReady = true
		find.preview = find.scan.Preview(find.preview)
		find.previewVersion = version
	}
	return find.preview
}

// refreshIfChanged rescans when output changed the screen. now is the
// workbench clock; zero forces the scan (the configure and open paths, which
// must show the new screen at once). A change inside the interval marks the bar
// pending; paint asks for the frame that runs the trailing scan.
func (find *terminalFind) refreshIfChanged(terminal *terminal, messages i18n.Messages, now time.Duration) {
	screen := terminal.screen
	if !find.open {
		return
	}
	if find.scanning {
		find.advance(terminal, messages, false)
		return
	}
	if find.screenState == screen.BufferVersion() {
		return
	}
	if now > 0 && find.lastScan > 0 && now-find.lastScan < terminalFindRefreshInterval {
		find.pending = true
		return
	}
	find.refresh(terminal, messages, false)
	find.lastScan = now
}

func (find *terminalFind) describe(messages i18n.Messages) {
	switch {
	case find.query == "" || find.scanning:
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
		find.screenState = terminal.screen.BufferVersion()
		if next < 0 {
			return moved, terminalFindStopFirst
		}
		return moved, terminalFindStopLast
	}
	find.active = (next + len(find.matches)) % len(find.matches)
	moved := find.reveal(terminal)
	find.describe(messages)
	find.screenState = terminal.screen.BufferVersion()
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
	find.scan = term.SearchScan{}
	find.preview = nil
	find.scanning, find.pending = false, false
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
	find.inSelection = false
	find.historyIndex = -1
	find.historyDraft = ""
	find.scroll.Rest()
	find.blink.Rest()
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

// openTerminalFind opens the search bar of a pane. The bar floats over the
// terminal's upper-right corner without taking rows from the grid, so the PTY
// keeps its size and selection. A terminal selection fills the field when it
// is one line, even if the bar is already open or still holds a previous
// query, and the field's text is selected in either case, so pasting a new
// query replaces what is there.
func (state *State) openTerminalFind(session *Session) gfx.EventResult {
	state.discardBlurredStartupText(hitTerminalFindField)
	find := &session.term.find
	opening := !find.open
	find.open = true
	find.historyIndex = -1
	find.historyDraft = ""
	find.fillFromSelection(&session.term.selection, session.term.screen)
	find.selectQuery()
	if opening {
		find.start = state.terminalFindPrefs.Origin
		find.captureView(session.term)
	}
	find.refresh(session.term, state.messages, true)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitTerminalFindField, FocusVisible: true}
}

func (state *State) closeTerminalFind(session *Session) gfx.EventResult {
	state.findSettingsUI.close()
	state.recordFindHistory(session.term.find.editor.String())
	session.term.find.close()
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
	state.tabHover = windowTabHover{}
	find := &session.term.find
	event.Apply(&find.editor)
	if find.editor.String() != find.query {
		find.historyIndex = -1
		find.historyDraft = ""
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
	case gfx.KeyUp, gfx.KeyDown:
		if event.Target != hitTerminalFindField || event.Modifiers != 0 {
			break
		}
		state.stepTerminalFindHistory(session, event.Key == gfx.KeyUp)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Repeat || event.Modifiers != gfx.ModifierAlt {
		return gfx.EventResult{}, false
	}
	chord, ok := keymap.FromEvent(event)
	if !ok {
		return gfx.EventResult{}, false
	}
	switch chord.Char {
	case 'c', 'w', 'r':
		id := hitTerminalFindCase
		if chord.Char == 'w' {
			id = hitTerminalFindWord
		} else if chord.Char == 'r' {
			id = hitTerminalFindRegexp
		}
		state.toggleTerminalFindOption(session, id)
	case 'l':
		state.toggleTerminalFindInSelection(session)
	default:
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// stepTerminalFindHistory moves the query field through remembered queries.
// Up steps to older ones and Down back toward the draft typed before browsing,
// as the find widget of a code editor does. The chosen query is selected so
// typing replaces it.
func (state *State) stepTerminalFindHistory(session *Session, older bool) {
	find := &session.term.find
	history := state.terminalFindHistory
	if len(history) == 0 {
		return
	}
	if find.historyIndex < 0 {
		if !older {
			return
		}
		find.historyDraft = find.editor.String()
		find.historyIndex = 0
	} else {
		next := find.historyIndex + 1
		if !older {
			next = find.historyIndex - 1
		}
		if next < 0 {
			find.historyIndex = -1
			find.setQuery(find.historyDraft)
			find.historyDraft = ""
			find.selectQuery()
			find.refresh(session.term, state.messages, true)
			return
		}
		if next >= len(history) {
			return
		}
		find.historyIndex = next
	}
	find.setQuery(history[find.historyIndex])
	find.selectQuery()
	find.refresh(session.term, state.messages, true)
}

// Navigation confirms the query even if the bar stays open for another search.
func (state *State) navigateTerminalFind(session *Session, delta int) {
	find := &session.term.find
	state.recordFindHistory(find.editor.String())
	// Output that arrived since the last scan may extend the list under the
	// current match; scan it now so the move sees the new matches.
	if find.scanning && find.scanVersion != session.term.screen.BufferVersion() {
		find.refresh(session.term, state.messages, find.revealAfterScan)
	} else if !find.scanning {
		find.refreshIfChanged(session.term, state.messages, 0)
	}
	if find.scanning {
		find.advance(session.term, state.messages, true)
	}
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
	case hitTerminalFindCase, hitTerminalFindWord, hitTerminalFindRegexp:
		state.toggleTerminalFindOption(session, id)
	case hitTerminalFindSelection:
		state.toggleTerminalFindInSelection(session)
	case hitTerminalFindPrevious:
		state.navigateTerminalFind(session, -1)
	case hitTerminalFindNext:
		state.navigateTerminalFind(session, 1)
	case hitTerminalFindClose:
		session.term.pageIdentity(session.ID)
		state.clickTerminalFindFocus(session.ID, session.term.controlID)
		state.closeTerminalFind(session)
		return true
	default:
		return true
	}
	// A click on a bar control replaces the keyboard on the bar's own button;
	// the query field takes it back so typing continues, as in a code editor's
	// find widget.
	state.clickTerminalFindFocus(session.ID, hitTerminalFindField)
	return true
}

// clickTerminalFindFocus gives the keyboard to control on the paint that
// follows a click on the bar.
func (state *State) clickTerminalFindFocus(sessionID uint32, control gfx.ID) {
	if session, ok := state.sessionByIDPointer(sessionID); ok && control == hitTerminalFindField {
		control = state.paneIdentity(session, control)
	}
	state.pendingFocus = control
}

// toggleTerminalFindOption flips one option of the query and searches again.
func (state *State) toggleTerminalFindOption(session *Session, id gfx.ID) {
	find := &session.term.find
	switch id {
	case hitTerminalFindCase:
		find.options.MatchCase = !find.options.MatchCase
	case hitTerminalFindWord:
		find.options.WholeWord = !find.options.WholeWord
	case hitTerminalFindRegexp:
		find.options.Regexp = !find.options.Regexp
	default:
		return
	}
	find.refresh(session.term, state.messages, true)
}

// toggleTerminalFindInSelection flips whether the query searches only the
// terminal selection. Without a selection there is nothing to limit the search
// to, so the toggle stays off.
func (state *State) toggleTerminalFindInSelection(session *Session) bool {
	find := &session.term.find
	if !find.inSelection && !terminalFindSelectionAvailable(session.term) {
		return false
	}
	find.inSelection = !find.inSelection
	find.refresh(session.term, state.messages, true)
	return true
}

// terminalFindSelectionAvailable reports whether the terminal has a selection
// to search in.
func terminalFindSelectionAvailable(terminal *terminal) bool {
	_, ok := terminalSelectionSearchRange(terminal)
	return ok
}

// terminalSelectionSearchRange reads the terminal selection as the retained
// buffer range a search can be limited to.
func terminalSelectionSearchRange(terminal *terminal) (term.SearchRange, bool) {
	var none term.SearchRange
	if terminal == nil || terminal.screen == nil || !terminal.selection.selected {
		return none, false
	}
	base, ok := terminal.screen.RetainedFrom()
	if !ok {
		return none, false
	}
	count := terminal.screen.RetainedLines()
	cols, _ := terminal.screen.Size()
	if count <= 0 || cols <= 0 {
		return none, false
	}
	toPosition := func(point term.Point) term.BufferPosition {
		line := 0
		if point.Line >= base {
			line = min(int(point.Line-base), count-1)
		}
		column := min(max(point.Column, 0), cols-1)
		return term.BufferPosition{Line: line, Column: column}
	}
	selection := terminal.selection
	start, end := toPosition(selection.anchor), toPosition(selection.focus)
	if selection.block {
		if start.Line > end.Line {
			start.Line, end.Line = end.Line, start.Line
		}
		if start.Column > end.Column {
			start.Column, end.Column = end.Column, start.Column
		}
		return term.SearchRange{Start: start, End: end, Block: true}, true
	}
	if start.Line > end.Line || start.Line == end.Line && start.Column > end.Column {
		start, end = end, start
	}
	return term.SearchRange{Start: start, End: end}, true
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
