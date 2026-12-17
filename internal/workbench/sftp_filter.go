package workbench

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitSFTPFilterToggle = tree.ID(sftpHits, "sftp-filter-toggle")
	hitSFTPFilter       = tree.ID(sftpHits, "sftp-filter")
	hitSFTPFilterClear  = tree.ID(sftpHits, "sftp-filter-clear")
	hitSFTPHiddenToggle = tree.ID(sftpHits, "sftp-hidden-toggle")
	hitSFTPHeaderMore   = tree.ID(sftpHits, "sftp-header-more")
	hitSFTPHeaderFilter = tree.ID(sftpHits, "sftp-header-filter")
	hitSFTPHeaderFollow = tree.ID(sftpHits, "sftp-header-follow")
	hitSFTPHeaderEditor = tree.ID(sftpHits, "sftp-header-editor")
	hitSFTPCoverage     = tree.ID(sftpHits, "sftp-local-coverage")
	hitSFTPErrorCopy    = tree.ID(sftpHits, "sftp-error-copy")

	hitSFTPFilterOptions      = tree.ID(sftpHits, "sftp-filter-options")
	hitSFTPFilterReset        = tree.ID(sftpHits, "sftp-filter-reset")
	hitSFTPFilterExt          = tree.ID(sftpHits, "sftp-filter-ext")
	hitSFTPFilterTodayPreset  = tree.ID(sftpHits, "sftp-filter-today")
	hitSFTPFilterPanelDismiss = tree.ID(sftpHits, "sftp-filter-panel-dismiss")
	hitSFTPFilterKind         = tree.Sub(sftpHits, tree.Name("sftp-filter-kind"))
	hitSFTPFilterType         = tree.Sub(sftpHits, tree.Name("sftp-filter-type"))
	hitSFTPFilterSizePreset   = tree.Sub(sftpHits, tree.Name("sftp-filter-size"))
	hitSFTPFilterAgePreset    = tree.Sub(sftpHits, tree.Name("sftp-filter-age"))
)

// sftpFilterPanelIDs names the controls inside one quick-filter popover.
type sftpFilterPanelIDs struct {
	options, reset, ext, today, dismiss gfx.ID
	kinds, types, sizes, ages           gfx.Scope
}

var dockedSFTPFilterPanelIDs = sftpFilterPanelIDs{
	options: hitSFTPFilterOptions, reset: hitSFTPFilterReset, ext: hitSFTPFilterExt,
	today: hitSFTPFilterTodayPreset, dismiss: hitSFTPFilterPanelDismiss,
	kinds: hitSFTPFilterKind, types: hitSFTPFilterType, sizes: hitSFTPFilterSizePreset, ages: hitSFTPFilterAgePreset,
}

// isSFTPFilterTextTarget reports whether a focus target is the main filter or
// its extension draft in either file presentation. Shortcut and history
// routing must leave these targets to text editing.
func isSFTPFilterTextTarget(target gfx.ID) bool {
	if target == hitSFTPFilter || target == hitSFTPFilterExt {
		return true
	}
	for side := range 2 {
		if target == sftpWindowFilter[side] || target == sftpWindowFilterExt[side] {
			return true
		}
	}
	return false
}

const sftpFilterMaxRunes = 256

func sftpFilterRune(value rune) bool { return value != '\r' && value != '\n' }

func (folder *sftpFolder) filterInputEditor() *text.Editor {
	if !folder.filterReady {
		folder.filterEditor.Restrict(sftpFilterRune, sftpFilterMaxRunes)
		folder.filterReady = true
	}
	return &folder.filterEditor
}

func (folder *sftpFolder) clearFilter() {
	folder.setFilter("")
	folder.filterPanelOpen = false
	folder.filterNotice = ""
}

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
	folder.filterPanelOpen = false
	folder.filterNotice = ""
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

// SFTPInput resolves the sidebar's inline name and filter editors.
// The filter callback derives visible rows after each text-system mutation.
func (state *State) SFTPInput(context app.TextInputContext) *app.TextInput {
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
	if context.ID == hitSFTPInlineRename && view.rename != nil {
		return &view.rename.input
	}
	if context.ID == hitSFTPFilterExt {
		folder := view.active()
		if !folder.filterOpen || !folder.filterPanelOpen || folder.filterErr != nil || view.dialogOpen() || view.editPath != "" {
			return nil
		}
		folder.filterExtInput = app.TextInput{Editor: &folder.filterExtEditor}
		return &folder.filterExtInput
	}
	if context.ID != hitSFTPFilter {
		return nil
	}
	local := view.local
	folder := view.active()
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
		if !folder.filterOpen {
			folder.filterPanelOpen = false
			folder.filterNotice = ""
		}
		return true
	case hitSFTPFilterClear:
		folder.rememberSelection()
		folder.clearFilter()
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPHiddenToggle:
		folder.rememberSelection()
		folder.showHidden = !folder.showHidden
		state.rememberSFTPShowHidden(view.local, folder.showHidden)
		state.applySFTPFilter(view, folder, false)
		return true
	case hitSFTPSearchToggle:
		state.toggleSFTPSearch(view)
		return true
	}
	return state.clickSFTPFilterPanel(view, folder, id, dockedSFTPFilterPanelIDs)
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
	if !isSFTPFilterTextTarget(local) && !session.files.active().onListSurface(local) {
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

// sftpFilterErrorMessage is the user-facing explanation of a rejected query.
func (state *State) sftpFilterErrorMessage(err *sftpFilterError) string {
	if err == nil {
		return ""
	}
	token := []rune(err.Token)
	if len(token) > 40 {
		token = append(token[:39], '…')
	}
	return fmt.Sprintf(state.messages.Tools.FilesFilterErrorFmt, string(token))
}

func (state *State) applySFTPFilter(view *sftpView, folder *sftpFolder, clearSelection bool) {
	query := folder.filterInputEditor().String()
	now := time.Now()
	parsed, filterErr := parseSFTPFilterQuery(query)
	folder.filterErr = filterErr
	folder.filterQuery = parsed
	folder.filterNotice = ""
	highlight := parsed.nameHighlight()
	// While the list shows search results its place is a place among them, not
	// among the folder's rows below; it comes back after the rows are rebuilt.
	shownFirst, shownOffset := folder.first, folder.scrollOffset
	if folder.searchShown {
		folder.first, folder.anchor, folder.selected = 0, -1, -1
	}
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
	if clearSelection {
		for index := range folder.allRows {
			folder.allRows[index].selected = false
			folder.allRows[index].cells[0] = ""
		}
	}
	rows := folder.rows[:0]
	if cap(rows) < len(folder.allRows) {
		rows = make([]sftpRow, 0, len(folder.allRows))
	}
	shown := make([]bool, len(folder.allRows))
	folder.hiddenMatch = false
	for index := range folder.allRows {
		row := folder.allRows[index]
		row.matchStart, row.matchEnd = 0, 0
		if filterErr != nil {
			continue
		}
		if query == "" {
			if row.hidden && !folder.showHidden {
				continue
			}
		} else {
			label := row.filenameLabel()
			ok := parsed.match(row.entry, label, now)
			if row.hidden && !folder.showHidden {
				folder.hiddenMatch = folder.hiddenMatch || ok
				continue
			}
			if !ok {
				continue
			}
			if highlight != "" {
				if start, end, found := sftpFilterMatch(label, highlight); found {
					row.matchStart, row.matchEnd = start, end
				}
			}
		}
		shown[index] = true
		rows = append(rows, row)
	}
	if !clearSelection {
		// A filtered-out row cannot stay selected, or a later transfer would
		// act on something the list does not show; a row still in the list
		// keeps its checkmark.
		for index := range folder.allRows {
			if !shown[index] {
				folder.allRows[index].selected = false
				folder.allRows[index].cells[0] = ""
			}
		}
	}
	folder.rows = rows
	if clearSelection || len(rows) == 0 {
		folder.selected, folder.anchor, folder.first = -1, -1, 0
	} else {
		folder.first = sftpRowNameIndex(rows, topName)
		if folder.first < 0 {
			folder.first = min(oldFirst, max(0, len(rows)-max(folder.visibleRows, 1)))
		}
		folder.anchor = sftpRowNameIndex(rows, anchorName)
		if folder.anchor < 0 && oldAnchor >= 0 {
			folder.anchor = min(oldAnchor, len(rows)-1)
		}
		folder.selected = sftpRowNameIndex(rows, selectedName)
		if folder.selected < 0 && oldSelected >= 0 {
			folder.selected = min(oldSelected, len(rows)-1)
		}
	}
	view.sortFilteredFolder(folder == &view.lfolder)
	if clearSelection {
		folder.first = 0
	}
	state.refreshLocalCoverage(folder)
	if folder.searchShown {
		folder.first, folder.scrollOffset = shownFirst, shownOffset
	}
	folder.listNeedsSeed = true
	folder.listPendingFirst = folder.first
	state.syncSFTPSearch(view, folder, now)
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
	if folder.filterErr != nil {
		view.status = state.sftpFilterErrorMessage(folder.filterErr)
		return
	}
	if view.detached != nil {
		if folder == &view.sftpFolder && view.approximate {
			view.setItemCountStatus(state.messages.SCPItemsFmt, len(folder.rows))
		} else {
			view.setItemCountStatus(state.messages.SFTPItemsFmt, len(folder.rows))
		}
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
	if folder == &view.sftpFolder && view.approximate {
		view.status = fmt.Sprintf(state.messages.SCPItemsFmt, len(folder.rows))
		return
	}
	view.status = fmt.Sprintf(state.messages.SFTPItemsFmt, len(folder.rows))
}

func sftpVisibleRowCount(folder *sftpFolder) int {
	if folder.showHidden {
		return len(folder.allRows)
	}
	count := 0
	for index := range folder.allRows {
		if !folder.allRows[index].hidden {
			count++
		}
	}
	return count
}

func sftpFilterMatch(name, query string) (int, int, bool) {
	foldedName, foldedQuery := strings.ToLower(name), strings.ToLower(query)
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
