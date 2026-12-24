package workbench

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitSFTPFilterToggle    = tree.ID(sftpHits, "sftp-filter-toggle")
	hitSFTPFilter          = tree.ID(sftpHits, "sftp-filter")
	hitSFTPFilterClear     = tree.ID(sftpHits, "sftp-filter-clear")
	hitSFTPFilterMatchCase = tree.ID(sftpHits, "sftp-filter-match-case")
	hitSFTPFilterWildcard  = tree.ID(sftpHits, "sftp-filter-wildcard")
	hitSFTPFilterRegexp    = tree.ID(sftpHits, "sftp-filter-regexp")
	hitSFTPFilterError     = tree.ID(sftpHits, "sftp-filter-error")
	hitSFTPHiddenToggle    = tree.ID(sftpHits, "sftp-hidden-toggle")
	hitSFTPHeaderMore      = tree.ID(sftpHits, "sftp-header-more")
	hitSFTPHeaderFilter    = tree.ID(sftpHits, "sftp-header-filter")
	hitSFTPHeaderFollow    = tree.ID(sftpHits, "sftp-header-follow")
	hitSFTPHeaderEditor    = tree.ID(sftpHits, "sftp-header-editor")
	hitSFTPCoverage        = tree.ID(sftpHits, "sftp-local-coverage")
	hitSFTPErrorCopy       = tree.ID(sftpHits, "sftp-error-copy")
)

const sftpFilterMaxRunes = 256

// sftpFilterMode is how the file panel's filter matches a name. Normal keeps
// the plain name containment it has always had; Wildcard matches the whole
// name, where "*" stands for any run of characters and "?" for one; Regexp
// matches the whole name against a Go regular expression the user writes.
type sftpFilterMode uint8

const (
	sftpFilterNormal sftpFilterMode = iota
	sftpFilterWildcard
	sftpFilterRegexp
)

type sftpFilterOptions struct {
	mode      sftpFilterMode
	matchCase bool
}

func (folder *sftpFolder) filterOptions() sftpFilterOptions {
	return sftpFilterOptions{mode: folder.filterMode, matchCase: folder.filterMatchCase}
}

// toggleFilterMode switches between normal matching and mode: pressing the
// active mode's toggle again returns to normal, as the find bar's toggles do.
func (folder *sftpFolder) toggleFilterMode(mode sftpFilterMode) {
	if folder.filterMode == mode {
		folder.filterMode = sftpFilterNormal
		return
	}
	folder.filterMode = mode
}

func sftpFilterRune(value rune) bool { return value != '\r' && value != '\n' }

func (folder *sftpFolder) filterInputEditor() *text.Editor {
	if !folder.filterReady {
		folder.filterEditor.Restrict(sftpFilterRune, sftpFilterMaxRunes)
		folder.filterReady = true
	}
	return &folder.filterEditor
}

func (folder *sftpFolder) clearFilter() { folder.setFilter("") }

// setFilter puts a query in the folder's filter.
func (folder *sftpFolder) setFilter(query string) {
	folder.filterEditor = *text.NewEditor(query)
	folder.filterEditor.Restrict(sftpFilterRune, sftpFilterMaxRunes)
	folder.filterReady = true
}

// leaveFilter drops the query when another folder is shown. A query narrows
// the folder it was typed in, so whichever way the next folder is reached (a
// double-click on a match, the path bar, back, up, or the paired side following
// along) it starts with all of its entries; a reread of the same folder keeps
// the query (#1827). The field stays where it was, empty.
func (folder *sftpFolder) leaveFilter() {
	if folder.filterInputEditor().String() != "" {
		folder.clearFilter()
	}
}

// selectFilterQuery selects the whole filter, so the Find shortcut's next
// typed rune or paste replaces it instead of appending to it.
func (folder *sftpFolder) selectFilterQuery() {
	editor := folder.filterInputEditor()
	editor.SetSelection(text.Range{Start: 0, End: editor.RuneCount()})
}

// SFTPInput resolves the terminal file panel's editors in either window.
// The filter callback derives visible rows after each text-system mutation.
func (state *State) SFTPInput(context app.TextInputContext) *app.TextInput {
	if input := state.panelContainerInput(context); input != nil {
		return input
	}
	session, localID, ok := state.decodePaneHit(context.ID)
	if ok {
		context.ID = localID
	} else {
		session, ok = state.sessionByIDPointer(state.activeSessionID)
	}
	if !ok || session.files == nil || state.activeSection != sectionTerminal || state.modalBlocksPanel() {
		return nil
	}
	view := session.files
	folder := view.active()
	if context.ID == hitSFTPInlineRename && view.rename != nil {
		return &view.rename.input
	}
	if context.ID != hitSFTPFilter {
		editor := view.editorForHit(context.ID, state.sftpPathVisible(folder))
		if editor == nil {
			return nil
		}
		view.textInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
		return &view.textInput
	}
	local := view.local
	if !folder.filterOpen || view.dialogOpen() || view.editPath != "" {
		return nil
	}
	input := &folder.filterInput
	input.Editor = nil
	input.State = app.TextStateOf(folder.filterInputEditor())
	input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
		return state.sftpFilterText(session.ID, local, event), nil
	}
	return input
}

func (state *State) sftpFilterText(sessionID uint32, local bool, event app.TextEvent) app.TextState {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.files == nil {
		return app.TextState{}
	}
	view := session.files
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	return state.applySFTPFilterText(view, folder, event)
}

// Both presentations use the owning folder, not the main window's active tab.
func (state *State) applySFTPFilterText(view *sftpView, folder *sftpFolder, event app.TextEvent) app.TextState {
	editor := folder.filterInputEditor()
	before := editor.String()
	event.Apply(editor)
	if editor.String() != before {
		folder.rememberSelection()
		state.applySFTPFilter(view, folder, false)
	}
	next := app.TextStateOf(folder.filterInputEditor())
	next.Redraw = true
	return next
}

// rememberSFTPShowHidden stores the visibility a pane was just left with, so
// the next pane of that side opens the same way. The server and this computer's
// panes keep their own choice: their defaults differ, and each pane's menu
// controls only that pane.
func (state *State) rememberSFTPShowHidden(local, show bool) {
	if local {
		if state.sftpLocalShowHidden == show {
			return
		}
		state.sftpLocalShowHidden = show
	} else {
		if state.sftpShowHidden == show {
			return
		}
		state.sftpShowHidden = show
	}
	state.save()
}

func (state *State) clickSFTPFilter(view *sftpView, id gfx.ID) bool {
	folder := view.active()
	switch id {
	case hitSFTPFilterToggle:
		folder.filterOpen = !folder.filterOpen
		return true
	case hitSFTPFilterClear:
		folder.rememberSelection()
		folder.clearFilter()
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPFilterMatchCase:
		folder.rememberSelection()
		folder.filterMatchCase = !folder.filterMatchCase
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPFilterWildcard:
		folder.rememberSelection()
		folder.toggleFilterMode(sftpFilterWildcard)
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPFilterRegexp:
		folder.rememberSelection()
		folder.toggleFilterMode(sftpFilterRegexp)
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPHiddenToggle:
		folder.rememberSelection()
		folder.showHidden = !folder.showHidden
		folder.revealedHidden = ""
		state.rememberSFTPShowHidden(view.local, folder.showHidden)
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPDisplaySettings:
		folder.headerMenuOpen = false
		view.bookmarksOpen = false
		folder.displaySettingsOpen = !folder.displaySettingsOpen
		return true
	case hitSFTPSearchToggle:
		state.toggleSFTPSearch(view)
		return true
	}
	return false
}

// sftpHeaderMenuRequest is the More menu a file panel asked for, waiting for the
// page to paint it. The menu dims the whole window, so it is painted over the
// page rather than inside the panel or the tab: a press on the window bar then
// reaches the menu's backdrop instead of a move region.
type sftpHeaderMenuRequest struct {
	queued bool
	// window is the file tab whose menu it is; nil is the docked panel's menu.
	window *sftpWindow
	side   int
	// anchor is the More button, in the canvas that painted the panel or tab.
	anchor gfx.Rect
	folder *sftpFolder
	view   *sftpView
	// owner is the dismiss identity of the menu as painted. Keeping it here is
	// what lets the keyboard and Escape find the menu again.
	owner gfx.ID
}

// sftpHeaderMenuMine reports whether id is the identity the file panel's More
// menu took.
func (state *State) sftpHeaderMenuMine(id gfx.ID) bool {
	return !id.IsZero() && id == state.sftpHeaderMenu.owner
}

// sftpHeaderMenuOwns reports whether the popup owner is the page-painted More
// menu of a file panel that can still take a choice.
func (state *State) sftpHeaderMenuOwns(id gfx.ID) bool {
	if !state.sftpHeaderMenuMine(id) {
		return false
	}
	if w := state.activeSFTPWindow(); w != nil {
		tab := w.activeSideTab()
		return state.modal == modalNone && !state.transfers.open && tab != nil && tab.view != nil &&
			tab.view.dialog == sftpDialogNone && tab.view.editPath == ""
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && state.sftpHeaderMenuAvailable(session.files)
}

// paintQueuedSFTPHeaderMenu clears the request a file panel made for its More
// menu. The menu is a page control now, declared where the panel or the tab
// declares its view, so the page has already painted it.
func (state *State) paintQueuedSFTPHeaderMenu(canvas *gfx.Canvas) {
	state.sftpHeaderMenu = sftpHeaderMenuRequest{}
}

func (state *State) sftpFilterShortcut(target gfx.ID) (gfx.EventResult, bool) {
	session, local, ok := state.decodePaneHit(target)
	if !ok {
		if panelSession, panelOK := state.contextPanelSession(target); panelOK {
			session, local, ok = panelSession, target, true
		}
	}
	if !ok || session.files == nil || state.activeSection != sectionTerminal || state.modalBlocksPanel() || session.files.editPath != "" || session.files.dialogOpen() {
		return gfx.EventResult{}, false
	}
	if local != hitSFTPFilter && !session.files.active().onListSurface(local) {
		return gfx.EventResult{}, false
	}
	active := session.files.active()
	active.filterOpen = true
	active.selectFilterQuery()
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPFilter, FocusVisible: true}, true
}

// declareSFTPFilterField declares the folder filter as a page field over the
// folder's filter editor: the magnifier at its start and, once it has text, the
// clear action. onClear clears the query; the caller reads Changed to re-filter.
func (state *State) declareSFTPFilterField(folder *sftpFolder, id gfx.ID, onClear func()) ui.Box {
	if !folder.filterUIBound {
		folder.filterUI.Bind(folder.filterInputEditor())
		folder.filterUIBound = true
	}
	messages := state.messages.Tools
	placeholder := messages.FilesFilterPlaceholder
	if folder.deep {
		placeholder = messages.FilesSearchPlaceholder
	}
	folder.filterUI.Invalid = folder.filterError != ""
	folder.filterUI.Hint = state.sftpFilterErrorText(folder)
	field := ui.TextField(&folder.filterUI, messages.FilesFilterLabel, placeholder, ui.WithID(id)).
		Icon(lucideIcons[iconSearch])
	if folder.filterInputEditor().String() != "" {
		field = field.Action(lucideIcons[iconClose], messages.FilesFilterClear)
		if field.ActionClicked() && onClear != nil {
			state.after(onClear)
		}
	}
	return field
}

func (state *State) sftpFilterErrorText(folder *sftpFolder) string {
	if folder.filterError == "" {
		return ""
	}
	// The syntax package prefixes every error the same way; the reason that
	// follows is what the panel has room to show.
	reason := strings.TrimPrefix(folder.filterError, "error parsing regexp: ")
	return fmt.Sprintf(state.messages.Tools.FilesFilterInvalidRegexpFmt, reason)
}

// declareSFTPFilterError states why the regular expression beside the filter
// could not be used, directly under the field that holds it. The same text is
// the field's accessible hint, set by declareSFTPFilterField.
func (state *State) declareSFTPFilterError(folder *sftpFolder, id gfx.ID) ui.Box {
	message := state.sftpFilterErrorText(folder)
	if message == "" {
		return ui.Box{}
	}
	return ui.Row().Height(20).FillWidth().Shrink(0).PadSides(0, 8, 1, 0).
		HitWith(id, message, gfx.HitOptions{Role: gfx.RoleStatus, Hint: message, SkipFocus: true}).
		Children(func() {
			ui.Text(message).FontSize(metrics.FontSizeS).Color(state.pal.danger).Ellipsis().LineHeight(18)
		})
}

func (state *State) applySFTPFilter(view *sftpView, folder *sftpFolder, clearSelection bool) {
	// While the list shows search results its place is a place among them, not
	// among the folder's rows below; it comes back after the rows are rebuilt.
	shownFirst, shownOffset := folder.first, folder.scrollOffset
	pendingFirst := folder.listPendingFirst
	if folder.searchShown {
		folder.first, folder.anchor, folder.selected = 0, -1, -1
	}
	order := folder.sortOrder
	if view.detached != nil && view.paneTab != nil {
		order = view.paneTab.sort
		view.detached.markTabSelectionChanged(view.paneTab)
	}
	folder.filterRows(order, clearSelection)
	folder.filterUI.Invalid = folder.filterError != ""
	folder.filterUI.Hint = state.sftpFilterErrorText(folder)
	state.refreshLocalCoverage(folder)
	if folder.searchShown {
		folder.first, folder.scrollOffset = shownFirst, shownOffset
	}
	folder.listNeedsSeed = true
	folder.listPendingFirst = folder.first
	// A reread that leaves the top row in place must not snap a partial
	// row to its start or override a navigation still waiting for paint.
	if !clearSelection && folder.first == shownFirst {
		folder.listPendingFirst = pendingFirst
	}
	state.syncSFTPSearch(view, folder)
}

func (folder *sftpFolder) filterRows(order sftpWindowSort, clearSelection bool) {
	filter := newSFTPFilterMatcher(folder.filterInputEditor().String(), folder.filterOptions())
	folder.filterError = filter.invalid
	oldFirst, oldAnchor, oldSelected := folder.first, folder.anchor, folder.selected
	topName, anchorName, selectedName := "", "", ""
	if !clearSelection {
		if oldFirst >= 0 && oldFirst < len(folder.rows) {
			topName = folder.rows[oldFirst].entry.Name
		}
		if oldAnchor >= 0 && oldAnchor < len(folder.rows) {
			anchorName = folder.rows[oldAnchor].entry.Name
		}
		if oldSelected >= 0 && oldSelected < len(folder.rows) {
			selectedName = folder.rows[oldSelected].entry.Name
		}
	}
	rows := folder.rows[:0]
	if cap(rows) < len(folder.allRows) {
		rows = make([]sftpRow, 0, len(folder.allRows))
	}
	folder.hiddenMatch = false
	for _, index := range folder.orderedIndexes(order) {
		row := &folder.allRows[index]
		start, end, match := 0, 0, true
		if filter.active() {
			start, end, match = filter.match(row.filenameLabel(), row.sortName)
		}
		hidden := folder.hidesRow(row)
		if hidden && filter.active() && match {
			folder.hiddenMatch = true
		}
		// Hidden checks must not be resurrected when the filter is cleared.
		if clearSelection || hidden || !match {
			row.selected, row.cells[0] = false, ""
		}
		if hidden || !match {
			folder.visibleAt[index] = -1
			continue
		}
		folder.visibleAt[index] = len(rows)
		rows = append(rows, *row)
		rows[len(rows)-1].matchStart, rows[len(rows)-1].matchEnd = start, end
	}
	folder.rows = rows
	if clearSelection || len(rows) == 0 {
		folder.selected, folder.anchor, folder.first = -1, -1, 0
		return
	}
	folder.first = folder.filteredPosition(topName, min(oldFirst, max(0, len(rows)-max(folder.visibleRows, 1))))
	folder.anchor = folder.filteredPosition(anchorName, min(oldAnchor, len(rows)-1))
	folder.selected = folder.filteredPosition(selectedName, min(oldSelected, len(rows)-1))
}

// If the old row disappeared, the previous filter picked the fallback row
// in listing order before sorting. Keep that same row in the sorted view.
func (folder *sftpFolder) filteredPosition(name string, fallback int) int {
	if i := sftpRowNameIndex(folder.rows, name); i >= 0 || fallback < 0 {
		return i
	}
	for _, position := range folder.visibleAt {
		if position >= 0 {
			if fallback == 0 {
				return position
			}
			fallback--
		}
	}
	return -1
}

func (state *State) refreshLocalCoverage(folder *sftpFolder) {
	folder.coverageLabel, folder.coverageText, folder.coverageEmpty = "", "", ""
	coverage := folder.localCoverage
	if !coverage.incomplete() {
		return
	}
	m := state.messages.Tools
	folder.coverageLabel = fmt.Sprintf(m.FilesLoadedIncompleteFmt, len(folder.allRows))
	folder.coverageText = folder.coverageLabel + ". " + m.FilesLoadedFilterOnly
	if coverage.truncated {
		folder.coverageText += " " + fmt.Sprintf(m.FilesLoadedLimitFmt, maxLocalEntries)
	}
	if coverage.skipped > 0 {
		folder.coverageText += " " + fmt.Sprintf(m.FilesLoadedSkippedFmt, coverage.skipped)
	}
	if coverage.readError != "" {
		folder.coverageText += " " + fmt.Sprintf(m.FilesLoadedReadErrorFmt, coverage.readError)
	}
	folder.coverageEmpty = m.FilesLoadedEmpty
	if len(folder.allRows) > 0 && len(folder.rows) == 0 {
		folder.coverageEmpty = m.FilesLoadedNoneVisible
	}
	if folder.filterInputEditor().String() != "" {
		folder.coverageEmpty = m.FilesLoadedNoMatches
		if folder.hiddenMatch {
			folder.coverageEmpty = m.FilesLoadedMatchesHidden
		}
	}
}

func (state *State) declareLocalCoverage(folder *sftpFolder, id gfx.ID) {
	if folder.coverageText == "" {
		return
	}
	ui.Column().Height(38).Shrink(0).HitWith(id, folder.coverageText, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: folder.coverageText}).Children(func() {
		ui.Text(folder.coverageLabel).FontSize(metrics.FontSizeS).Color(state.pal.warning).Ellipsis().Height(18).LineHeight(18).Shrink(0)
		ui.Text(state.messages.Tools.FilesLoadedFilterOnly).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis().Height(18).LineHeight(18).Shrink(0)
	})
}

func sftpRowNameIndex(rows []sftpRow, name string) int {
	if name == "" {
		return -1
	}
	for index := range rows {
		if rows[index].entry.Name == name {
			return index
		}
	}
	return -1
}

func (state *State) refreshSFTPFilterStatus(view *sftpView, folder *sftpFolder) {
	if view.detached != nil {
		view.setItemCountStatus(state.sftpItemsFormat(view), len(folder.rows))
		return
	}
	if folder.searching() {
		// The reading's progress, and what it could not read, stay on show
		// whatever else asks for the status to be written again.
		state.refreshSFTPSearchStatus(view, folder)
		return
	}
	if folder.filterInputEditor().String() != "" {
		view.status = fmt.Sprintf(state.messages.Tools.FilesFilterCountFmt, len(folder.rows), sftpVisibleRowCount(folder))
		return
	}
	view.status = fmt.Sprintf(state.sftpItemsFormat(view), len(folder.rows))
}

func (folder *sftpFolder) hidesRow(row *sftpRow) bool {
	return row.hidden && !folder.showHidden && row.entry.Name != folder.revealedHidden
}

func sftpVisibleRowCount(folder *sftpFolder) int {
	if folder.showHidden {
		return len(folder.allRows)
	}
	count := 0
	for index := range folder.allRows {
		if !folder.hidesRow(&folder.allRows[index]) {
			count++
		}
	}
	return count
}

// sftpFilterMatcher is one compiled query: what the filter editor holds and
// the options beside it. It is made once per filter pass so a pass over a
// large folder compiles a regular expression or wildcard once, not per row.
type sftpFilterMatcher struct {
	query           string
	options         sftpFilterOptions
	foldedQuery     string
	re              *regexp.Regexp
	highlight       string // the longest literal run a wildcard matched
	foldedHighlight string
	invalid         string // why a regular expression could not compile
}

func newSFTPFilterMatcher(query string, options sftpFilterOptions) sftpFilterMatcher {
	matcher := sftpFilterMatcher{query: query, options: options}
	if query == "" {
		return matcher
	}
	switch options.mode {
	case sftpFilterWildcard:
		re, highlight, err := compileSFTPWildcard(query, options.matchCase)
		if err != nil {
			matcher.invalid = err.Error()
			return matcher
		}
		matcher.re, matcher.highlight = re, highlight
		if !options.matchCase {
			matcher.foldedHighlight = strings.ToLower(highlight)
		}
	case sftpFilterRegexp:
		pattern := query
		if !options.matchCase {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			matcher.invalid = err.Error()
			return matcher
		}
		matcher.re = re
	default:
		if !options.matchCase {
			matcher.foldedQuery = strings.ToLower(query)
		}
	}
	return matcher
}

func (matcher sftpFilterMatcher) active() bool { return matcher.query != "" }

// compileSFTPWildcard turns the whole-name wildcard pattern into an anchored
// regular expression: "*" is any run of characters, "?" one character, and
// everything else is literal. It also returns the longest literal run, which
// the list marks in a matched name instead of tinting the whole name.
func compileSFTPWildcard(pattern string, matchCase bool) (*regexp.Regexp, string, error) {
	var expression strings.Builder
	if matchCase {
		expression.WriteString("(?s)^")
	} else {
		expression.WriteString("(?is)^")
	}
	var literal strings.Builder
	longest := ""
	flush := func() {
		if literal.Len() == 0 {
			return
		}
		run := literal.String()
		if utf8.RuneCountInString(run) > utf8.RuneCountInString(longest) {
			longest = run
		}
		expression.WriteString(regexp.QuoteMeta(run))
		literal.Reset()
	}
	for _, value := range pattern {
		switch value {
		case '*':
			flush()
			expression.WriteString(".*")
		case '?':
			flush()
			expression.WriteString(".")
		default:
			literal.WriteRune(value)
		}
	}
	flush()
	expression.WriteString("$")
	re, err := regexp.Compile(expression.String())
	return re, longest, err
}

// match reports whether name passes the query, and the byte range of name the
// list marks as the hit. foldedName is name folded when the case-insensitive
// normal filter needs it; the other modes match name directly.
func (matcher sftpFilterMatcher) match(name, foldedName string) (int, int, bool) {
	if !matcher.active() {
		return 0, 0, true
	}
	if matcher.invalid != "" {
		return 0, 0, false
	}
	switch matcher.options.mode {
	case sftpFilterNormal:
		if matcher.options.matchCase {
			index := strings.Index(name, matcher.query)
			if index < 0 {
				return 0, 0, false
			}
			return index, index + len(matcher.query), true
		}
		return sftpFilterMatch(name, foldedName, matcher.foldedQuery)
	case sftpFilterWildcard:
		loc := matcher.re.FindStringIndex(name)
		if loc == nil {
			return 0, 0, false
		}
		if matcher.highlight == "" {
			return 0, 0, true
		}
		if matcher.options.matchCase {
			if index := strings.Index(name, matcher.highlight); index >= 0 {
				return index, index + len(matcher.highlight), true
			}
		} else if start, end, ok := sftpFilterMatch(name, foldedName, matcher.foldedHighlight); ok {
			return start, end, true
		}
		return 0, 0, true
	default:
		loc := matcher.re.FindStringIndex(name)
		if loc == nil {
			return 0, 0, false
		}
		if loc[1] <= loc[0] {
			return 0, 0, true
		}
		return loc[0], loc[1], true
	}
}

func sftpFilterMatch(name, foldedName, foldedQuery string) (int, int, bool) {
	index := strings.Index(foldedName, foldedQuery)
	if index < 0 {
		return 0, 0, false
	}
	startRunes := utf8.RuneCountInString(foldedName[:index])
	matchRunes := utf8.RuneCountInString(foldedQuery)
	start := sftpRuneByteOffset(name, startRunes)
	end := sftpRuneByteOffset(name, startRunes+matchRunes)
	if end < start {
		return 0, 0, false
	}
	return start, end, true
}

func sftpRuneByteOffset(value string, runes int) int {
	if runes <= 0 {
		return 0
	}
	count := 0
	for offset := range value {
		if count == runes {
			return offset
		}
		count++
	}
	return len(value)
}

// The visible copy owns user selection; retain it when rebuilding from the
// complete listing, and never resurrect a checkmark hidden by an earlier query.
func (folder *sftpFolder) rememberSelection() {
	var selected map[string]struct{}
	for _, row := range folder.rows {
		if row.selected {
			if selected == nil {
				selected = make(map[string]struct{})
			}
			selected[row.entry.Name] = struct{}{}
		}
	}
	for index := range folder.allRows {
		_, folder.allRows[index].selected = selected[folder.allRows[index].entry.Name]
		folder.allRows[index].cells[0] = sftpSelectionCell(folder.allRows[index].selected)
	}
}
