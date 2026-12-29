package workbench

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

const maxSFTPHistory, maxSFTPRecent = 50, 10

var (
	hitSFTPHistoryBack       = tree.ID(sftpHits, "history-back")
	hitSFTPHistoryForward    = tree.ID(sftpHits, "history-forward")
	sftpRecentHits           = tree.Sub(sftpHits, tree.Name("recent"))
	sftpWindowHistoryBack    = [2]gfx.ID{tree.ID(sftpWindowLocal, "history-back"), tree.ID(sftpWindowRemote, "history-back")}
	sftpWindowHistoryForward = [2]gfx.ID{tree.ID(sftpWindowLocal, "history-forward"), tree.ID(sftpWindowRemote, "history-forward")}
	sftpWindowRecentHits     = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("recent")), tree.Sub(sftpWindowRemote, tree.Name("recent"))}
)

type sftpPlace struct {
	top, current, anchor string
	first                int
	selected             []string
}

type sftpVisit struct {
	path  string
	place sftpPlace
}

type sftpHistory struct {
	entries []sftpVisit
	recent  []string
	cursor  int
}

type sftpSavedHistory struct {
	history sftpHistory
	path    string
	// endpoint is the session address the folders were browsed on. A host whose
	// address, user or port changed while its tab stayed open connects somewhere
	// else, and the old server's folders are not the new one's to restore.
	endpoint string
	// unverifiedEndpoint records the subsystem verifier captured when closing
	// a remote panel on its initial directory so reopening checks staleness
	// against that panel's own subsystem instead of a sibling window.
	unverifiedEndpoint sftpclient.EndpointVerifier
}

// savedHistoryFor returns the history that belongs to the endpoint this session
// is about to browse. A record made on another endpoint reads as empty.
func savedHistoryFor(session *Session) [2]sftpSavedHistory {
	if session == nil {
		return [2]sftpSavedHistory{}
	}
	saved := session.fileHistory
	for side := range saved {
		if saved[side].endpoint != session.Address {
			saved[side] = sftpSavedHistory{}
		}
	}
	return saved
}

func (view *sftpView) saveHistory() [2]sftpSavedHistory {
	var saved [2]sftpSavedHistory
	for side, folder := range []*sftpFolder{&view.lfolder, &view.sftpFolder} {
		if len(folder.history.entries) > 0 && folder.path == folder.history.entries[folder.history.cursor].path {
			folder.history.entries[folder.history.cursor].place = folder.place()
		}
		saved[side] = sftpSavedHistory{history: folder.history, path: folder.path}
	}
	return saved
}

func (view *sftpView) adoptHistory(saved [2]sftpSavedHistory) {
	view.lfolder.history, view.sftpFolder.history = saved[0].history, saved[1].history
}

type sftpNavigationKind uint8

const (
	sftpNavigationPassive sftpNavigationKind = iota
	sftpNavigationManual
	sftpNavigationHistory
	sftpNavigationRefresh
)

// A listing owns this value from request to accepted rows, including cache,
// background preparation and drag deferral. A later same-path request is distinct.
type sftpNavigation struct {
	id    uint64
	path  string
	kind  sftpNavigationKind
	index int
	// reveal is the entry to select when this navigation lands: it belongs to
	// the navigation that was started for it, not to the folder, so a reading
	// of another folder arriving first, or this one failing, neither spends
	// nor keeps it.
	reveal sftpReveal
	// parentEntry is the directory just left on manual navigation to its parent.
	parentEntry string
	// deleteFallback is the deletion's parent if a refreshed descendant vanished.
	deleteFallback string
}

func (state *State) beginSFTPNavigation(view *sftpView, local bool, directory string, kind sftpNavigationKind, index int) sftpNavigation {
	view.navigationID++
	nav := sftpNavigation{id: view.navigationID, path: directory, kind: kind, index: index}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	nav.reveal, folder.reveal = folder.reveal, sftpReveal{}
	if kind == sftpNavigationManual && nav.reveal.dir == "" && folder.path != "" {
		clean, dir, base := path.Clean, path.Dir, path.Base
		if local {
			// WSL's local pane uses Windows paths, including UNC paths.
			clean, dir, base = filepath.Clean, filepath.Dir, filepath.Base
		}
		current := clean(folder.path)
		if parent := dir(current); parent != current && parent == directory {
			nav.parentEntry = base(current)
		}
	}
	folder.navigation = nav
	if !local {
		view.rename = nil
		view.remoteSeq++
		view.preparingID = 0
		view.preparingPath, view.followUpPath, view.followUpEntries = "", "", nil
	}
	return nav
}

func (folder *sftpFolder) place() sftpPlace {
	p := sftpPlace{first: folder.first}
	name := func(index int) string {
		if index >= 0 && index < len(folder.rows) {
			return folder.rows[index].entry.Name
		}
		return ""
	}
	p.top, p.current, p.anchor = name(folder.first), name(folder.selected), name(folder.anchor)
	for _, row := range folder.rows {
		if row.selected {
			p.selected = append(p.selected, row.entry.Name)
		}
	}
	return p
}

func (history *sftpHistory) touch(directory string) {
	if i := slices.Index(history.recent, directory); i >= 0 {
		history.recent = slices.Delete(history.recent, i, i+1)
	}
	history.recent = append(history.recent, "")
	copy(history.recent[1:], history.recent[:len(history.recent)-1])
	history.recent[0] = directory
	if len(history.recent) > maxSFTPRecent {
		history.recent = history.recent[:maxSFTPRecent]
	}
}

// Called only after acceptance guards, before replacing the outgoing rows.
func (folder *sftpFolder) acceptNavigation(directory string, nav sftpNavigation) (sftpPlace, bool) {
	folder.stopSizeCalculation()
	revealing := nav.reveal.dir == directory && nav.reveal.name != ""
	if directory != folder.path || revealing {
		folder.revealedHidden = ""
	}
	if revealing && !folder.showHidden && strings.HasPrefix(nav.reveal.name, ".") {
		folder.revealedHidden = nav.reveal.name
	}
	h := &folder.history
	if folder.path == "" && len(h.entries) > 0 && h.entries[h.cursor].path == directory && nav.kind == sftpNavigationPassive {
		folder.navigation = sftpNavigation{}
		return h.entries[h.cursor].place, true
	}
	if len(h.entries) > 0 && h.entries[h.cursor].path == folder.path {
		h.entries[h.cursor].place = folder.place()
	}
	folder.navigation = sftpNavigation{}
	if nav.kind == sftpNavigationRefresh && folder.path == directory {
		return folder.place(), true
	}
	if len(h.entries) == 0 {
		h.entries = append(h.entries, sftpVisit{path: directory})
		h.touch(directory)
		return sftpPlace{}, false
	}
	if nav.kind == sftpNavigationHistory && nav.index >= 0 && nav.index < len(h.entries) && h.entries[nav.index].path == directory {
		h.cursor = nav.index
		h.touch(directory)
		return h.entries[h.cursor].place, true
	}
	if nav.kind != sftpNavigationManual || folder.path == directory {
		return sftpPlace{}, false
	}
	clear(h.entries[h.cursor+1:])
	h.entries = append(h.entries[:h.cursor+1], sftpVisit{path: directory})
	if len(h.entries) > maxSFTPHistory {
		h.entries = slices.Delete(h.entries, 0, len(h.entries)-maxSFTPHistory)
	}
	h.cursor = len(h.entries) - 1
	h.touch(directory)
	return sftpPlace{}, false
}

func (folder *sftpFolder) restorePlace(place sftpPlace) {
	folder.first = sftpRowNameIndex(folder.rows, place.top)
	if folder.first < 0 {
		folder.first = place.first
	}
	folder.first = max(0, min(folder.first, max(0, len(folder.rows)-max(folder.visibleRows, 1))))
	folder.selected = sftpRowNameIndex(folder.rows, place.current)
	folder.anchor = sftpRowNameIndex(folder.rows, place.anchor)
	selected := make(map[string]struct{}, len(place.selected))
	for _, name := range place.selected {
		selected[name] = struct{}{}
	}
	for i := range folder.rows {
		_, folder.rows[i].selected = selected[folder.rows[i].entry.Name]
	}
	folder.listNeedsSeed = true
	folder.listPendingFirst = folder.first
}

func (state *State) finishSFTPNavigation(view *sftpView, local bool, place sftpPlace, restore bool, nav sftpNavigation) {
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	if restore {
		folder.restorePlace(place)
	}
	landed, found := folder.applyReveal(nav.reveal)
	if landed {
		view.revealed = sftpRevealed{sftpReveal: nav.reveal, found: found, local: local}
	} else if nav.parentEntry != "" {
		// A removed or hidden directory is normal here; leave it unselected.
		folder.applyReveal(sftpReveal{dir: nav.path, name: nav.parentEntry})
	}
	if w := view.detached; w != nil && view.paneTab != nil {
		tab := view.paneTab
		if found || restore || tab.shownPath != folder.path {
			tab.offset = float32(folder.first) * sftpRowHeight
			if side, ok := w.sideOfTab(tab); ok && w.activeTabOn(side) == tab {
				w.ui.offset[side] = tab.offset
			}
		}
		tab.shownPath = folder.path
	}
}

func (folder *sftpFolder) historyTarget(delta int) (int, bool) {
	h := &folder.history
	if len(h.entries) == 0 {
		return 0, false
	}
	index := h.cursor + delta
	if delta < 0 && folder.path != h.entries[h.cursor].path {
		index = h.cursor
	}
	return index, index >= 0 && index < len(h.entries)
}

func (state *State) sftpNavigationReady(view *sftpView, local bool) bool {
	if view == nil || view.dialog != sftpDialogNone {
		return false
	}
	if w := view.detached; w != nil {
		if w.closed || w.closeConfirm || w.sudoSFTPOpen || view.bookmark.open || w.browse.pending != nil || w.externalConflict != 0 {
			return false
		}
		if tab := view.paneTab; tab != nil {
			if tab.closed || (local && tab.pendingLocal != "") || (!local && !tab.connected()) {
				return false
			}
		}
	}
	if local {
		return view.lfolder.navigation.id == 0
	}
	if view.detached == nil {
		session, ok := state.sftpSession(view)
		if !ok || session.phase != sshconn.PhaseConnected || session.conn == nil || session.conn.Status().Phase != sshconn.PhaseConnected {
			return false
		}
	}
	return view.worker != nil && !view.busy
}

func (state *State) navigateSFTPHistory(view *sftpView, local bool, delta int) bool {
	if !state.sftpNavigationReady(view, local) {
		return false
	}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	index, ok := folder.historyTarget(delta)
	if !ok {
		return false
	}
	state.navigateSFTPFolder(view, local, folder.history.entries[index].path, sftpNavigationHistory, index)
	return true
}

func (state *State) navigateSFTPRecent(view *sftpView, local bool, index int) bool {
	if !state.sftpNavigationReady(view, local) {
		return false
	}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	if index < 0 || index >= len(folder.history.recent) {
		return false
	}
	state.navigateSFTPFolder(view, local, folder.history.recent[index], sftpNavigationManual, 0)
	return true
}

func (state *State) navigateSFTPFolder(view *sftpView, local bool, directory string, kind sftpNavigationKind, index int) {
	if w := view.detached; w != nil && view.paneTab != nil {
		w.cancelDrag()
		if side, ok := w.sideOfTab(view.paneTab); ok {
			w.setActiveSide(side)
		}
		w.startBrowseNavigationForTab(view.paneTab, directory, kind, index)
		return
	}
	if local {
		_ = state.navigateLocalDirectoryNavigation(view, directory, kind, index)
	} else {
		state.navigateSFTPDirectoryNavigation(view, directory, kind, index)
	}
}

func (state *State) navigateLocalDirectory(view *sftpView, directory string) error {
	return state.navigateLocalDirectoryNavigation(view, directory, sftpNavigationManual, 0)
}

func (state *State) navigateLocalDirectoryNavigation(view *sftpView, directory string, kind sftpNavigationKind, index int) error {
	return state.listLocalNavigation(view, directory, kind, index, false, true)
}

func (state *State) cancelSFTPNavigation(view *sftpView) {
	if view.worker != nil {
		// The server may never answer; what is asked for next must not wait
		// behind it. The navigation may have joined a listing made in advance.
		view.worker.CancelListing(view.waitingID)
		view.worker.CancelListing(view.navigation.id)
	}
	if view.detached != nil {
		view.detached.cancelBrowseNavigationForView(view, view.navigation.path)
	}
	view.navigation = sftpNavigation{}
	view.remoteSeq++
	view.preparingPath, view.followUpPath, view.followUpEntries = "", "", nil
	if view.waiting != "" {
		delete(view.prefetching, view.waiting)
	}
	view.waiting, view.pathRequest = "", ""
	view.waitingID, view.preparingID = 0, 0
	view.terminalPath, view.terminalLocate = "", false
	if view.operation == sftpclient.OperationList {
		view.busy = false
	}
}

func (state *State) cancelSFTPLocalNavigation(view *sftpView) {
	if view.detached != nil {
		view.detached.cancelBrowseNavigationForView(view, view.lfolder.navigation.path)
	}
	view.localSeq++
	view.lfolder.navigation = sftpNavigation{}
	if view.paneTab != nil {
		view.paneTab.pendingLocal = ""
	}
	if view.localOnly {
		view.terminalPath, view.terminalSyncSkipped, view.terminalLocate = "", false, false
	}
	state.retireLocalListingStatus(view)
}

// Up follows the directory hierarchy. Back and Forward follow visit history.
func sftpParentChord(event gfx.KeyEvent) bool {
	return !event.Release && (event.Key == gfx.KeyBackspace && event.Modifiers == 0 ||
		event.Key == gfx.KeyUp && event.Modifiers == gfx.ModifierAlt)
}

func sftpHistoryChord(event gfx.KeyEvent) (int, bool) {
	if event.Release || event.Repeat || event.Modifiers != gfx.ModifierAlt {
		return 0, false
	}
	switch event.Key {
	case gfx.KeyLeft:
		return -1, true
	case gfx.KeyRight:
		return 1, true
	}
	return 0, false
}

// sftpHistoryButton is sftpHistoryChord for the mouse's side buttons: the Back
// and Forward of the same history, pressed once.
func sftpHistoryButton(event gfx.PointerEvent) (int, bool) {
	if event.Kind != gfx.PointerDown {
		return 0, false
	}
	switch event.Button {
	case gfx.PointerButtonBack:
		return -1, true
	case gfx.PointerButtonForward:
		return 1, true
	}
	return 0, false
}

func (state *State) sftpHistoryKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	delta, chord := sftpHistoryChord(event)
	if !chord || state.activeSection != sectionTerminal || state.modalBlocksPanel() || (!state.moduleWindows.detachedInput && state.transfers.open) || !state.filesPanelShown() {
		return gfx.EventResult{}, false
	}
	target := event.Target
	if target == hitSFTPPath || target == hitSFTPFilter {
		return gfx.EventResult{}, false
	}
	if !state.contextPanelHit(target) && !state.onSFTPListRow(target) && target.Scope() != hitSFTPEntryList {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil || session.files.dialogOpen() {
		return gfx.EventResult{}, false
	}
	state.navigateSFTPHistory(session.files, session.files.local, delta)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// sftpHistoryPointer navigates the docked file panel with a mouse's side
// buttons, the same Back and Forward its menu and Alt+Left and Alt+Right ask
// for. The press belongs to the panel the pointer is over: it does not fall
// through to the row under it, and a folder with nothing to navigate to leaves
// the row alone as well.
func (state *State) sftpHistoryPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	delta, ok := sftpHistoryButton(event)
	if !ok || state.activeSection != sectionTerminal || state.modalBlocksPanel() || (!state.moduleWindows.detachedInput && state.transfers.open) ||
		!state.filesPanelShown() || !state.contextPanelHit(event.Target) {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		return gfx.EventResult{}, false
	}
	state.navigateSFTPHistory(session.files, session.files.local, delta)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (state *State) sftpHeaderMenuAvailable(view *sftpView) bool {
	if view != nil && view.detached != nil && view.detached.detached {
		return !view.detached.transfers.open && view.dialog == sftpDialogNone
	}
	return !state.modalBlocksPanel() && (state.moduleWindows.detachedInput || !state.transfers.open) && view != nil && view.dialog == sftpDialogNone
}

func (state *State) paintSFTPHistoryMenu(menu *components.DropdownMenu, view *sftpView, local bool, back, forward gfx.ID, recent gfx.Scope) {
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	ready := state.sftpNavigationReady(view, local)
	_, canBack := folder.historyTarget(-1)
	_, canForward := folder.historyTarget(1)
	m := state.messages.Tools
	menu.AddItem(components.DropdownMenuItem{ID: back, Label: m.FilesBack, Shortcut: "Alt+Left", Disabled: !ready || !canBack})
	menu.AddItem(components.DropdownMenuItem{ID: forward, Label: m.FilesForward, Shortcut: "Alt+Right", Disabled: !ready || !canForward})
	if len(folder.history.recent) > 0 {
		menu.AddLabel(m.FilesRecent, false)
		for i, directory := range folder.history.recent {
			menu.AddItem(components.DropdownMenuItem{ID: recent.At(i), Label: directory, Hint: directory, Disabled: !ready, Selected: directory == folder.path})
		}
	}
	menu.AddSeparator()
}

func (state *State) clickSFTPHistory(view *sftpView, local bool, id, back, forward gfx.ID, recent gfx.Scope) bool {
	switch id {
	case back:
		state.navigateSFTPHistory(view, local, -1)
		return true
	case forward:
		state.navigateSFTPHistory(view, local, 1)
		return true
	}
	if index, ok := id.In(recent); ok {
		state.navigateSFTPRecent(view, local, index)
		return true
	}
	return false
}
