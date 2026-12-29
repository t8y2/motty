package workbench

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
	"motty/internal/sftpclient"
)

// The file panel can show this computer's files in place of the server's, to
// choose what to send and where things come to. Both are the same list: the
// panel swaps which one it shows and the toolbar changes with it.

var (
	hitSFTPPaneToggle = tree.ID(sftpHits, "sftp-pane-toggle")
	hitSFTPSend       = tree.ID(sftpHits, "sftp-send")
	hitSFTPDownloadTo = tree.ID(sftpHits, "sftp-download-to")
	hitSFTPInsertPath = tree.ID(sftpHits, "sftp-insert-path")
	hitSFTPReveal     = tree.ID(sftpHits, "sftp-reveal")
	hitSFTPOpenFolder = tree.ID(sftpHits, "sftp-open-folder")
)

// localChmodEnabled is localChmodAvailable, and is what the panel asks before
// it offers to change this computer's permissions: the menu, the buttons and
// the window's action bar read it in one place, so a platform without a mode
// shows none of them. A test stands in for such a platform here.
var localChmodEnabled = localChmodAvailable

// maxLocalEntries bounds a local listing; a bigger folder shows its first part.
const maxLocalEntries = 20000

// localListingInlineEntries is where reading a local folder moves off the
// window thread. A few hundred entries are cheap enough to list in place, and
// keeping them synchronous keeps the small-folder paths simple; a large folder
// pays tens of milliseconds in stat calls, sorting and row preparation.
const localListingInlineEntries = 512

// localSideStart is where the local side opens: the download folder the
// settings name, when it is set and on disk, so the folder holding received
// files is the one on show. Without a usable setting it is the system Downloads
// folder, then home.
func (state *State) localSideStart() string {
	if directory := state.sftpDownloadDirectory; validSFTPDownloadDirectory(directory) {
		if info, err := os.Stat(directory); err == nil && info.IsDir() {
			return filepath.Clean(directory)
		}
	}
	return localDefaultStart()
}

// localDefaultStart is where a local side opens when no configured download
// folder applies: Downloads if there is one, else home.
func localDefaultStart() string {
	if dir := downloadsDirectory(); dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	if dir, err := os.Getwd(); err == nil {
		return dir
	}
	return string(filepath.Separator)
}

// localHome is where a local terminal's panel opens: the user's home folder.
func localHome() string {
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return localDefaultStart()
}

// localPanelStart is the folder a local terminal's panel opens in: the one its
// shell last reported, if that is still a folder, else the shell's own home
// folder. A WSL shell's home is the distribution's root, not this computer's
// home: the panel then shows the files the terminal is working on, and the
// shell's reported folder takes over once it arrives.
func (state *State) localPanelStart(session *Session) string {
	home := localHome()
	if distro := session.wslDistro(); distro != "" {
		if root, ok := localshell.WSLWindowsPath("/", distro); ok {
			home = root
		}
	}
	t := session.term
	if t == nil {
		return home
	}
	if cwd, ok := t.screen.WorkingDirectory(); ok {
		state.terminalDirectory(session.ID, cwd)
	}
	directory := t.followPath
	t.followPath = ""
	if info, err := os.Stat(directory); directory == "" || err != nil || !info.IsDir() {
		return home
	}
	return directory
}

// toggleSFTPPane switches the panel between the server's files and this
// computer's.
func (state *State) toggleSFTPPane(view *sftpView) {
	if view.container {
		return
	}
	view.cancelPanelDrag()
	view.local = !view.local
	view.bookmarksOpen = false
	view.errorText = ""
	if !view.local {
		if view.detached != nil {
			view.setItemCountStatus(sftpItems, len(view.rows))
		} else {
			state.refreshSFTPFilterStatus(view, &view.sftpFolder)
		}
		return
	}
	dir := view.lfolder.path
	if dir == "" && view.startupLocal != "" {
		startup := view.startupLocal
		view.startupLocal = ""
		if state.listLocal(view, startup) == nil {
			return
		}
		view.lfolder.path = ""
		view.errorText = ""
	}
	if dir == "" {
		if session, ok := state.sftpSession(view); ok {
			dir = session.fileHistory[0].path
		}
	}
	if dir == "" {
		dir = state.localSideStart()
	}
	state.listLocal(view, dir)
}

// listLocal reads a local folder onto the panel. Small folders are read in
// place; a large one is scanned, sorted and prepared on a goroutine and applied
// on the window thread when it arrives. localSeq drops an answer that a newer
// listing has overtaken.
func (state *State) listLocal(view *sftpView, dir string) error {
	state.invalidateLocalDirectoryTree(view, dir)
	return state.listLocalNavigation(view, dir, sftpNavigationPassive, 0, false, false)
}

// refreshLocalDirectory rereads the folder on show without losing the user's
// place, the local counterpart of refreshSFTPDirectory: a window activation
// refreshes what is there, it does not navigate.
func (state *State) refreshLocalDirectory(view *sftpView) error {
	dir := view.lfolder.path
	state.invalidateLocalDirectoryTree(view, dir)
	return state.listLocalNavigation(view, dir, sftpNavigationPassive, 0, true, false)
}

func (state *State) invalidateLocalDirectoryTree(view *sftpView, dir string) {
	if view.detached != nil && sameDirectoryTreeLocation(true, view.lfolder.path, dir) {
		view.detached.invalidateDirectoryTreeForView(view)
	}
}

func (state *State) listLocalNavigation(view *sftpView, dir string, kind sftpNavigationKind, index int, preservePlace, syncTerminal bool) error {
	dir = filepath.Clean(dir)
	nav := state.beginSFTPNavigation(view, true, dir, kind, index)
	if view.localOnly {
		if syncTerminal {
			// A reveal that began at the terminal's own text must not type into it.
			state.prepareTerminalDirectory(view, dir, false, nav.reveal.shellStays)
		} else {
			view.terminalPath, view.terminalSyncSkipped, view.terminalLocate = "", false, false
		}
	}
	return state.readLocalNavigation(view, nav, preservePlace)
}

// A manual locate has already captured the prompt. It shares the same fresh
// read and cancellation rules as navigation without preparing a second request.
func (state *State) readLocalNavigation(view *sftpView, nav sftpNavigation, preservePlace bool) error {
	dir := nav.path
	if view.paneTab != nil {
		view.paneTab.pendingLocal = dir
	}
	succeeded := false
	defer func() {
		if !succeeded {
			if view.localOnly {
				view.terminalPath, view.terminalSyncSkipped, view.terminalLocate = "", false, false
			}
			if view.lfolder.navigation.id == nav.id {
				view.lfolder.navigation = sftpNavigation{}
				if view.paneTab != nil {
					view.paneTab.pendingLocal = ""
				}
			}
		}
	}()
	// Even a failed newer request retires older background/deferred answers.
	view.localSeq++
	seq := view.localSeq
	state.retireLocalListingStatus(view)
	folder := &view.lfolder
	file, err := os.Open(dir)
	if err != nil {
		view.errorText = fmt.Sprintf(state.messages.SFTPErrorFmt, err)
		if folder.path == "" {
			folder.path = dir // an empty list is better than none on a first visit
		}
		return err
	}
	// Read just past the inline limit on this thread. A folder that ends before
	// it is small enough to finish now; a larger one continues on a goroutine,
	// so even the directory enumeration leaves the window thread. os.File keeps
	// the read position across that goroutine.
	first, readErr := file.ReadDir(localListingInlineEntries + 1)
	// ReadDir reports io.EOF when a directory has no more entries. That is a
	// successful empty listing when the first read returns no rows, not a
	// filesystem failure.
	if readErr != nil && len(first) == 0 && !errors.Is(readErr, io.EOF) {
		file.Close()
		view.errorText = fmt.Sprintf(state.messages.SFTPErrorFmt, readErr)
		if folder.path == "" {
			folder.path = dir
		}
		return readErr
	}
	if len(first) <= localListingInlineEntries {
		listing := readLocalListing(dir, file, first, readErr)
		file.Close()
		listing.navigation, listing.preservePlace = nav, preservePlace
		succeeded = true
		state.applyLocalListing(view, listing, seq)
		return nil
	}
	view.errorText = ""
	view.startListingStatus(state.messages.SFTPLoading)
	view.localListingStatus = true
	succeeded = true
	go func() {
		defer file.Close()
		listing := readLocalListing(dir, file, first, readErr)
		listing.navigation, listing.preservePlace = nav, preservePlace
		state.aiPost(func(*State) {
			if seq != view.localSeq {
				return
			}
			state.applyLocalListing(view, listing, seq)
		})
	}()
	return nil
}

// A superseded local read has no reply left to retire its loading message.
// Remote listings share the same wording but retain their own ownership.
func (state *State) retireLocalListingStatus(view *sftpView) {
	if !view.localListingStatus {
		return
	}
	if view.listingStatus != "" && view.status.text == view.listingStatus {
		state.refreshSFTPFilterStatus(view, view.active())
	}
	view.listingStatus = ""
	view.localListingStatus = false
}

// localListing is a local folder scanned away from the window thread.
type localListing struct {
	navigation    sftpNavigation
	preservePlace bool
	dir           string
	entries       []sftpclient.Entry
	rows          []sftpRow
	coverage      localListingCoverage
}

type localListingCoverage struct {
	truncated bool
	skipped   int
	readError string
}

func (coverage localListingCoverage) incomplete() bool {
	return coverage.truncated || coverage.skipped > 0 || coverage.readError != ""
}

// One lookahead distinguishes a complete, exactly capped directory from one
// with more entries. Only the first maxLocalEntries raw entries are statted.
func readLocalListing(dir string, file *os.File, items []os.DirEntry, readErr error) localListing {
	for len(items) > localListingInlineEntries && len(items) <= maxLocalEntries && readErr == nil {
		more, err := file.ReadDir(min(4096, maxLocalEntries+1-len(items)))
		items = append(items, more...)
		readErr = err
		if len(more) == 0 {
			break
		}
	}
	listing := scanLocalListing(dir, items)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		listing.coverage.readError = readErr.Error()
	}
	return listing
}

// scanLocalListing scans, sorts and prepares one local folder. It touches no State
// so a goroutine may run it while the window keeps painting.
func scanLocalListing(dir string, items []os.DirEntry) localListing {
	coverage := localListingCoverage{truncated: len(items) > maxLocalEntries}
	entries := make([]sftpclient.Entry, 0, min(len(items), maxLocalEntries))
	hidden := make([]bool, 0, min(len(items), maxLocalEntries))
	var ownership localOwnershipResolver
	for _, item := range items[:min(len(items), maxLocalEntries)] {
		info, err := item.Info()
		if err != nil {
			coverage.skipped++
			continue
		}
		entry := sftpclient.Entry{Name: item.Name(), Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime()}
		entry.CreatedTime = localCreationTime(dir, info)
		ownership.fill(&entry, info)
		if target, isLink, err := sftpclient.ReadLocalLink(filepath.Join(dir, item.Name()), info); isLink {
			entry.Mode |= os.ModeSymlink
			if err == nil {
				entry.LinkTarget = target
			}
			if resolved, err := os.Stat(filepath.Join(dir, item.Name())); err == nil {
				entry.LinkDir = resolved.IsDir()
			} else {
				entry.LinkBroken = true
			}
		}
		entries = append(entries, entry)
		hidden = append(hidden, localFileHidden(item.Name(), info))
	}
	order := sftpclient.SortOrder(entries)
	sorted := make([]sftpclient.Entry, len(entries))
	sortedHidden := make([]bool, len(entries))
	for index, source := range order {
		sorted[index] = entries[source]
		sortedHidden[index] = hidden[source]
	}
	rows := prepareSFTPRows(nil, sorted)
	for index := range rows {
		rows[index].hidden = sortedHidden[index]
	}
	attachAppIconSlots(dir, rows)
	return localListing{dir: dir, entries: sorted, rows: rows, coverage: coverage}
}

// applyLocalListing puts a finished local listing on screen. seq must still be
// the view's current one.
func (state *State) applyLocalListing(view *sftpView, listing localListing, seq uint64) {
	defer view.invalidateDetached()
	if seq != view.localSeq {
		return
	}
	if view.deferDraggedListing(true, func() { state.applyLocalListing(view, listing, seq) }) {
		return
	}
	if listing.navigation.id != 0 && listing.navigation.id != view.lfolder.navigation.id {
		return
	}
	defer state.settleReveal(view)
	if view.paneTab != nil {
		view.paneTab.pendingLocal = ""
	}
	folder := &view.lfolder
	changed := !sameDirectoryTreeLocation(true, folder.path, listing.dir)
	place, restore := folder.acceptNavigation(listing.dir, listing.navigation)
	if changed {
		folder.leaveFilter()
	}
	folder.path = listing.dir
	if view.detached != nil && listing.navigation.kind == sftpNavigationManual && !state.sftpPathInput {
		if folder.pathEditing && view.paneTab != nil {
			if side, ok := view.detached.sideOfTab(view.paneTab); ok {
				view.detached.pendingFocus = sftpWindowPathEdit[side]
			}
		}
		folder.pathEditing = false
	}
	previousRows := folder.allRows
	// The remote refresh keeps the user's checks and offset when the listing
	// is a reread of the folder on show, and so must this one.
	keepPlace := listing.preservePlace && !changed
	var selected map[string]struct{}
	if keepPlace {
		for index := range folder.rows {
			if !folder.rows[index].selected {
				continue
			}
			if selected == nil {
				selected = make(map[string]struct{})
			}
			selected[folder.rows[index].entry.Name] = struct{}{}
		}
	}
	folder.setListingRows(listing.rows)
	for index := range folder.allRows {
		if _, ok := selected[folder.allRows[index].entry.Name]; ok {
			folder.allRows[index].selected = true
		}
	}
	state.loadAppIcons(view, previousRows, listing.rows)
	state.loadTypeIcons(view, listing.rows)
	folder.localCoverage = listing.coverage
	folder.crumbs = prepareLocalCrumbs(folder.crumbs, listing.dir)
	if view.detached != nil {
		view.detached.observeDirectoryTreeListingForView(view, listing.dir, listing.entries)
		if changed && view.paneTab != nil {
			view.detached.syncDirectoryTreeToPathForTab(view.paneTab, listing.dir)
		}
	}
	state.applySFTPFilter(view, folder, !keepPlace)
	state.finishSFTPNavigation(view, true, place, restore, listing.navigation)
	state.retireLocalListingStatus(view)
	view.errorText = ""
	if view.detached != nil {
		view.setItemCountStatus(sftpItems, len(folder.rows))
		if view.paneTab != nil {
			if side, ok := view.detached.sideOfTab(view.paneTab); ok {
				if other := view.detached.visibleTabOn(1 - side); other != nil && !other.isLocal() {
					state.rememberSFTPLastLocal(other.session.host, other.session.Address, listing.dir)
				}
			}
		}
		view.detached.browseListingCommittedForView(view, listing.dir)
	} else {
		if view.localOnly {
			state.syncTerminalDirectory(view)
		}
		if session, ok := state.sftpSession(view); ok && session.hasServer() {
			state.rememberSFTPLastLocal(session.host, session.Address, listing.dir)
		}
	}
}

// prepareLocalCrumbs splits a local path into the links of a breadcrumb.
func prepareLocalCrumbs(crumbs []sftpCrumb, dir string) []sftpCrumb {
	crumbs = crumbs[:0]
	volume := filepath.VolumeName(dir)
	rest := strings.TrimPrefix(dir, volume)
	root := volume + string(filepath.Separator)
	label := string(filepath.Separator)
	if volume != "" {
		label = volume + label
	}
	crumbs = append(crumbs, sftpCrumb{label: label, path: root})
	current := root
	for _, part := range strings.Split(strings.Trim(rest, `/\`), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		crumbs = append(crumbs, sftpCrumb{label: part, path: current})
	}
	return crumbs
}

// clickSFTPLocal handles the presses of the panel while it shows local files. It
// reports whether the press was one of its own.
func (state *State) clickSFTPLocal(session *Session, view *sftpView, id gfx.ID) bool {
	folder := &view.lfolder
	switch {
	case id == hitSFTPPaneToggle:
		state.toggleSFTPPane(view)
	case id == hitSFTPRefresh:
		stopSFTPSearch(folder)
		state.listLocal(view, folder.path)
	case id == hitSFTPUp:
		if parent := filepath.Dir(folder.path); parent != folder.path {
			state.navigateLocalDirectory(view, parent)
		}
	case id == hitSFTPNewFile:
		state.openSFTPDialog(view, sftpDialogCreateFile)
	case id == hitSFTPNewDirectory:
		state.openSFTPDialog(view, sftpDialogCreateDirectory)
	case id == hitSFTPOpenEntry:
		state.openLocalSelected(view)
	case id == hitSFTPEditExternal:
		state.openLocalExternal(view)
	case id == hitSFTPReveal:
		state.revealLocalSelected(view)
	case id == hitSFTPOpenFolder:
		if validLocalDirectory(folder.path) {
			state.openLocalFolder(folder.path)
		}
	case id == hitSFTPRename:
		// The press belongs to the local side whatever its state: falling
		// through would rename on the server instead of here.
		if !view.localBusy {
			state.beginSFTPRename(view)
		}
	case id == hitSFTPChmod:
		if !view.localBusy && localChmodEnabled() {
			state.openSFTPDialog(view, sftpDialogChmod)
		}
	case id == hitSFTPDelete:
		// The press belongs to the local side whatever its state: falling
		// through would run the server's delete on this computer's panel.
		if !view.localBusy {
			state.openSFTPDialog(view, sftpDialogDelete)
		}
	case id == hitSFTPCompress:
		// The press belongs to the local side whatever its state: falling
		// through would open the dialog from the server's handler, over a local
		// delete or a pack already running.
		if !view.localBusy && !view.extracting {
			state.openSFTPCompressDialog(view)
		}
	case id == hitSFTPCompressedSend && !view.localOnly:
		if run := state.archiveTransferCommand(session, view); !view.localBusy && run != nil {
			state.sendLocalSelectionWith(view, run)
		}
	case id == hitSFTPSend && !view.localOnly:
		if !view.localBusy {
			state.sendLocalSelection(view)
		}
	case id == hitSFTPInsertPath && view.localOnly:
		state.insertLocalPaths(session, view)
	case id.Scope() == hitSFTPBreadcrumbList:
		if index := item(id); index < len(folder.crumbs) {
			state.navigateLocalDirectory(view, folder.crumbs[index].path)
		}
	case id.Scope() == hitSFTPEntryList && folder.searching():
		state.pressSFTPSearchResult(view, folder, folder.first+item(id), false)
	case id.Scope() == hitSFTPEntryList:
		index := folder.first + item(id)
		if index < len(folder.rows) {
			folder.selected = index
			folder.rows[index].selected = !folder.rows[index].selected
			view.setItemCountStatus(sftpItems, selectedSFTPCount(view))
			folder.listNeedsSeed = true
		}
	default:
		return false
	}
	return true
}

func (state *State) openLocalSelected(view *sftpView) {
	entry, ok := state.selectedSFTPEntry(view)
	if ok {
		state.activateLocalEntry(view, entry, false)
	}
}

// Only an open action may follow a folder shortcut. Keep the original row
// and path for file operations, including a double-click set to upload.
func (state *State) activateLocalEntry(view *sftpView, entry sftpclient.Entry, doubleClick bool) {
	location := filepath.Join(view.lfolder.path, entry.Name)
	directory := entry.IsDir()
	if entry.Mode.IsRegular() && (!doubleClick || state.sftpLocalDoubleClick != localDoubleClickUpload) {
		if target, ok := state.options.LocalFolderShortcut(location); ok {
			location, directory = target, true
		}
	}
	if !directory {
		if !doubleClick || !state.doubleClickLocalFile(view, entry) {
			state.openFileWindow(view, location, true)
		}
		return
	}
	if view.paneTab != nil {
		view.detached.navigateTab(view.paneTab, location)
	} else {
		state.navigateLocalDirectory(view, location)
	}
}

const (
	localDoubleClickSystem = "system"
	localDoubleClickUpload = "upload"
)

// doubleClickLocalFile handles the settings' explicit file actions after the
// pointer selected just the clicked row. The default ("", open in Motty) has no
// action here: the caller previews the file, whether or not the preview can show
// it, so a video, an archive or a file over the preview limit still fails here
// with the closable notice rather than reaching the server. Opening in the
// system's application hands the file to the system and never transfers it;
// only "upload to the server" queues a transfer from a double click. Enter, Open
// and folders keep their behavior.
func (state *State) doubleClickLocalFile(view *sftpView, entry sftpclient.Entry) bool {
	if entry.IsDir() || entry.LinkBroken {
		return false
	}
	switch state.sftpLocalDoubleClick {
	case localDoubleClickSystem:
		state.openLocalWith(view, state.options.OpenPath)
	case localDoubleClickUpload:
		if w := view.detached; w != nil && view.paneTab != nil {
			if side, ok := w.sideOfTab(view.paneTab); ok {
				if !w.canTransferFrom(side) {
					view.errorText = state.messages.SFTPUnavailable
					return true
				}
				w.queueSelectionFromSide(side)
				return true
			}
		}
		if view.localOnly {
			return false
		}
		if view.worker == nil || view.localBusy || view.path == "" || view.lfolder.path == "" {
			view.errorText = state.messages.SFTPUnavailable
			return true
		}
		state.sendLocalSelection(view)
	default:
		return false
	}
	return true
}

// Local files already live at their final path. Opening one in the system's
// application must not download a copy or start remote edit synchronization.
func (state *State) openLocalExternal(view *sftpView) {
	state.openLocalWith(view, func(path string) error {
		return state.openWithEditor(state.configuredFileEditor(), path, view.detached)
	})
}

func (state *State) openLocalWith(view *sftpView, open func(string) error) {
	count, entry := selectedSFTP(view)
	if !view.local || count != 1 || entry.IsDir() || view.lfolder.path == "" {
		return
	}
	location := filepath.Join(view.lfolder.path, entry.Name)
	info, err := os.Lstat(location)
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New(state.messages.SFTPWindow.LocalEditNotFile)
	}
	if err == nil {
		err = open(location)
	}
	if err != nil {
		if isExecutablePathError(err) {
			state.fileOpenNotice(view.detached, state.messages.Tools.ExtEditButton, state.messages.Tools.ExtEditRefused, components.ToastError)
		} else {
			state.fileOpenPathReason(view.detached, state.messages.Tools.ExtEditButton, state.messages.Tools.ExtEditOpenFailedFmt, location, err.Error(), components.ToastError)
		}
	}
}

// revealLocalSelected shows the selected local file or folder in the system's
// file manager.
func (state *State) revealLocalSelected(view *sftpView) {
	count, entry := selectedSFTP(view)
	if !view.local || count != 1 || !validLocalDirectory(view.lfolder.path) {
		return
	}
	m := state.messages.Tools
	state.revealLocalPath(filepath.Join(view.lfolder.path, entry.Name), m.ActionReveal, m.ActionRevealFailed, m.ActionRevealMissing)
}

// insertLocalPaths types the selected items' paths into the local shell, quoted
// for it, the way dropping the files on the terminal does.
func (state *State) insertLocalPaths(session *Session, view *sftpView) {
	rows := selectedSFTPRows(view)
	entries := make([]sftpclient.Entry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, row.entry)
	}
	state.insertSFTPPaths(session, true, view.lfolder.path, entries)
}

// sendLocalSelection uploads the selected local items into the server's folder.
func (state *State) sendLocalSelection(view *sftpView) {
	state.sendLocalSelectionWith(view, nil)
}

func (state *State) sendLocalSelectionWith(view *sftpView, run sftpclient.ArchiveCommand) {
	remoteDir := view.path
	if remoteDir == "" {
		return
	}
	selected := selectedSFTPRows(view)
	var batch []uint64
	if run != nil && len(selected) > 1 {
		type localEntry struct {
			path      string
			recursive bool
		}
		var bundle []localEntry
		var single []localEntry
		anyDir := false
		for _, row := range selected {
			entry := localEntry{path: filepath.Join(view.lfolder.path, row.entry.Name), recursive: row.entry.IsDir() && !row.entry.IsLink()}
			if row.entry.LinkBroken || row.entry.IsLink() {
				single = append(single, entry)
				continue
			}
			bundle = append(bundle, entry)
			if entry.recursive {
				anyDir = true
			}
		}
		if len(bundle) > 1 {
			locals := make([]string, len(bundle))
			for index := range bundle {
				locals[index] = bundle[index].path
			}
			if id := state.queueCompressedUploadBundle(view, locals, anyDir, remoteDir, run); id != 0 {
				batch = append(batch, id)
			}
		} else {
			single = append(single, bundle...)
		}
		for _, entry := range single {
			if id := state.queueUploadPath(view, entry.path, entry.recursive, remoteDir, run); id != 0 {
				batch = append(batch, id)
			}
		}
		view.recordUploadBatch(batch)
		return
	}
	for _, row := range selected {
		if id := state.queueUploadPath(view, filepath.Join(view.lfolder.path, row.entry.Name), row.entry.IsDir() && !row.entry.IsLink(), remoteDir, run); id != 0 {
			batch = append(batch, id)
		}
	}
	view.recordUploadBatch(batch)
}

// submitLocalFile makes a file in the local folder on show.
func (state *State) submitLocalFile(view *sftpView, name string) bool {
	return state.submitLocalEntry(view, name, state.messages.SFTPErrFileRequired, state.messages.SFTPErrRenameInvalid,
		state.messages.SFTPFileCreatedFmt, false, func(target string) error {
			file, err := os.OpenFile(target, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			return file.Close()
		})
}

// submitLocalDirectory makes a folder in the local folder on show.
func (state *State) submitLocalDirectory(view *sftpView, name string) bool {
	return state.submitLocalEntry(view, name, state.messages.SFTPErrDirectoryRequired, state.messages.Tools.ExtractErrorFolder,
		state.messages.SFTPDirectoryCreatedFmt, true, func(target string) error { return os.Mkdir(target, 0o755) })
}

// submitLocalEntry checks the name typed in a create dialog, makes the entry
// with create, and shows the folder again; a failure stays in the dialog.
func (state *State) submitLocalEntry(view *sftpView, name, required, invalid, createdFmt string, reveal bool, create func(target string) error) bool {
	if name == "" {
		view.dialogError = required
		return false
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		view.dialogError = invalid
		return false
	}
	if view.lfolder.hasEntry(name) {
		view.dialogError = state.messages.SFTPErrDirectoryExists
		return false
	}
	target := filepath.Join(view.lfolder.path, name)
	if err := create(target); err != nil {
		switch {
		case errors.Is(err, os.ErrExist):
			view.dialogError = state.messages.SFTPErrDirectoryExists
		case errors.Is(err, os.ErrPermission):
			view.dialogError = state.messages.SFTPErrPermissionDenied
		default:
			view.dialogError = err.Error()
		}
		return false
	}
	state.closeSFTPDialog(view)
	status := fmt.Sprintf(createdFmt, target)
	if reveal {
		state.prepareSFTPReveal(view, &view.lfolder, sftpReveal{dir: view.lfolder.path, name: name, status: status})
	}
	state.listLocal(view, view.lfolder.path)
	view.status = sftpStatus{text: status}
	return true
}

// submitLocalRename renames one entry in the folder the draft was opened in.
// The destination is that same folder, so the entry keeps its place; the local
// filesystem is asked once and the panel is shown again on the new name. fail
// keeps the draft open with the reason, as a failed remote rename does.
func (state *State) submitLocalRename(view *sftpView, edit *sftpInlineRename, name string, fail func(detail string) bool) bool {
	// Local paths are the platform's: filepath joins them with its own
	// separator, where the server's own paths take the POSIX one.
	source := filepath.Join(edit.directory, edit.original)
	target := filepath.Join(edit.directory, name)
	// os.Rename replaces a file that is already there where the server's
	// rename refuses one, so the destination is looked at first. A case-only
	// rename on a case-insensitive filesystem finds the source itself.
	if info, err := os.Lstat(target); err == nil {
		if from, fromErr := os.Lstat(source); fromErr != nil || !os.SameFile(info, from) {
			return fail(state.messages.SFTPErrDirectoryExists)
		}
	}
	if err := os.Rename(source, target); err != nil {
		return fail(state.localFileError(err))
	}
	if edit.keepSelection {
		state.refreshLocalDirectory(view)
	} else {
		view.lfolder.reveal = sftpReveal{dir: edit.directory, name: name}
		state.listLocal(view, edit.directory)
	}
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPRenamedFmt, edit.original, name)}
	state.fileOpenNotice(view.detached, state.messages.SFTPRename, view.status.text, components.ToastSuccess)
	return true
}

// localFileError says what a failed change to this computer's files means in
// the panel's words. What has no wording of its own keeps the system's.
func (state *State) localFileError(err error) string {
	switch {
	case errors.Is(err, errLocalCopyInside):
		return state.messages.SFTPErrCopyInside
	case errors.Is(err, sftpclient.ErrSymbolicLink):
		return state.messages.SFTPErrCopySymlink
	case errors.Is(err, sftpclient.ErrNotRegularFile):
		return state.messages.SFTPErrCopySpecialFile
	case errors.Is(err, os.ErrExist), errors.Is(err, sftpclient.ErrDestinationExists):
		return state.messages.SFTPErrDirectoryExists
	case errors.Is(err, os.ErrPermission):
		return state.messages.SFTPErrPermissionDenied
	case localFileSystemReadOnly(err):
		return state.messages.SFTPErrReadOnlyLocation
	}
	return err.Error()
}

// submitLocalDelete removes the local entries the confirmation named. A folder
// may hold a whole tree, so the walk runs on a goroutine; force keeps going
// after an entry fails and treats an entry that is already gone as removed.
func (state *State) submitLocalDelete(view *sftpView, force bool) {
	entries := slices.Clone(view.dialogEntries)
	if len(entries) == 0 || view.localBusy {
		return
	}
	dir := view.lfolder.path
	state.closeSFTPDialog(view)
	view.errorText = ""
	view.localBusy = true
	total := len(entries)
	if total > 1 {
		view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPDeletingCountFmt, 1, total)}
	} else {
		view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPDeletingFmt, entries[0].Name)}
	}
	// The walk reports each entry it finished, so the count advances the way the
	// remote queue's does instead of staying on the first item until the end.
	var progress func(done int)
	if total > 1 {
		progress = func(done int) {
			if done >= total {
				return
			}
			state.aiPost(func(*State) {
				session, ok := state.sftpSession(view)
				if !ok || session.files != view || !view.localBusy {
					return
				}
				view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPDeletingCountFmt, done+1, total)}
			})
		}
	}
	go func() {
		result := removeLocalEntries(dir, entries, force, progress)
		state.aiPost(func(*State) { state.finishLocalDelete(view, result) })
	}()
}

// localDeleteResult is what removing a set of local entries did. A normal walk
// stops at the first failure; a forced one keeps going and records every path
// that could not be removed.
type localDeleteResult struct {
	dir         string
	total       int
	removed     []string
	failed      []string
	firstFailed string // the first path that failed
	err         error  // why it failed
	force       bool
}

// removeLocalEntries removes entries of dir in the order the list showed them.
// It touches no State, so a goroutine may run it while the window keeps painting.
// progress, when set, is called with the number of entries handled so far.
func removeLocalEntries(dir string, entries []sftpclient.Entry, force bool, progress func(done int)) localDeleteResult {
	result := localDeleteResult{dir: dir, total: len(entries), force: force}
	for _, entry := range entries {
		location := filepath.Join(dir, entry.Name)
		removed, err := removeLocalEntry(location, force)
		if removed {
			result.removed = append(result.removed, location)
		} else {
			result.failed = append(result.failed, location)
			if result.err == nil {
				result.firstFailed, result.err = location, err
			}
		}
		if progress != nil {
			progress(len(result.removed) + len(result.failed))
		}
		if !removed && !force {
			return result
		}
	}
	return result
}

// removeLocalEntry removes one entry, looking at the disk again rather than at
// the listing it came from. A link is only the link: what it points at is not
// ours to empty. A forced removal treats an entry that is already gone as
// removed, because there is nothing left for the row to show.
func removeLocalEntry(location string, force bool) (bool, error) {
	info, err := os.Lstat(location)
	if err != nil {
		if force && errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		err = os.RemoveAll(location)
	} else {
		err = os.Remove(location)
	}
	if err == nil || force && errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// submitLocalChmod applies one mode to the local entries the permissions
// dialog named. A recursive selection can hold a whole tree, so the walk runs
// on a goroutine the way a local deletion does; the panel stays usable while
// it does, and the mode reaches every entry even when one of them refuses.
func (state *State) submitLocalChmod(view *sftpView, mode uint32, entries []sftpclient.Entry, recursive bool) {
	if len(entries) == 0 || view.localBusy {
		return
	}
	dir := view.lfolder.path
	state.closeSFTPDialog(view)
	view.errorText = ""
	view.localBusy = true
	if len(entries) > 1 {
		view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPChangingPermissionsCountFmt, len(entries))}
	} else {
		view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPChangingPermissionsFmt, entries[0].Name)}
	}
	go func() {
		result := chmodLocalEntries(dir, entries, os.FileMode(mode), recursive)
		state.aiPost(func(*State) { state.finishLocalChmod(view, result) })
	}()
}

// localChmodResult is what changing permissions of local entries did. changed
// counts every entry that took the mode, a recursive walk's included; the first
// failure names the path that refused and why, so the panel can say both.
type localChmodResult struct {
	dir          string
	mode         os.FileMode
	changed      int
	changedFirst string
	failed       int
	firstFailed  string
	firstErr     error
}

func (result *localChmodResult) record(location string, err error) {
	result.failed++
	if result.firstErr == nil {
		result.firstFailed, result.firstErr = location, err
	}
}

func (result *localChmodResult) changedAt(location string) {
	if result.changed == 0 {
		result.changedFirst = location
	}
	result.changed++
}

// chmodLocalEntries applies mode to entries of dir in the order the list showed
// them. It touches no State, so a goroutine may run it while the window keeps
// painting.
func chmodLocalEntries(dir string, entries []sftpclient.Entry, mode os.FileMode, recursive bool) localChmodResult {
	result := localChmodResult{dir: dir, mode: mode}
	for _, entry := range entries {
		location := filepath.Join(dir, entry.Name)
		if recursive {
			chmodLocalTree(location, mode, &result)
			continue
		}
		// A plain change is the one os.Chmod makes: it follows a link, as a
		// single change on the server does.
		if err := os.Chmod(location, mode); err != nil {
			result.record(location, err)
			continue
		}
		result.changedAt(location)
	}
	return result
}

// chmodLocalTree changes location and everything below it, the way a recursive
// server-side change does: a link is neither changed nor followed, and an entry
// that refuses does not stop the rest of the tree.
func chmodLocalTree(location string, mode os.FileMode, result *localChmodResult) {
	info, err := os.Lstat(location)
	switch {
	case err != nil:
		result.record(location, err)
		return
	case info.Mode()&os.ModeSymlink != 0:
		return
	case !info.IsDir():
		if err := os.Chmod(location, mode); err != nil {
			result.record(location, err)
			return
		}
		result.changedAt(location)
		return
	}
	// WalkDir reads the tree without following links, so what it visits below a
	// folder is that folder's own entries.
	if err := filepath.WalkDir(location, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			result.record(current, err)
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if err := os.Chmod(current, mode); err != nil {
			result.record(current, err)
			return nil
		}
		result.changedAt(current)
		return nil
	}); err != nil {
		result.record(location, err)
	}
}

// finishLocalChmod puts a finished permission change on screen. The folder is
// read again because a name takes its color from its mode, and a failure says
// which path refused and why while the entries that took the mode keep it.
func (state *State) finishLocalChmod(view *sftpView, result localChmodResult) {
	session, ok := state.sftpSession(view)
	if !ok || session.files != view || !view.localBusy {
		return
	}
	view.localBusy = false
	messages := state.messages
	if (view.local || view.detached != nil) && filepath.Clean(view.lfolder.path) == filepath.Clean(result.dir) {
		view.localSeq++
		state.retireLocalListingStatus(view)
		state.listLocal(view, result.dir)
	}
	if result.firstErr != nil {
		detail := state.localFileError(result.firstErr)
		view.status = sftpStatus{text: detail}
		state.fileOpenNotice(view.detached, messages.SFTPPermissionsTitle,
			fmt.Sprintf("%s: %s", result.firstFailed, detail), components.ToastError)
		view.invalidateDetached()
		return
	}
	switch {
	case result.changed > 1:
		view.status = sftpStatus{text: fmt.Sprintf(messages.SFTPPermissionsChangedCountFmt, result.changed, result.mode.Perm())}
	case result.changed == 1:
		view.status = sftpStatus{text: fmt.Sprintf(messages.SFTPPermissionsChangedFmt, result.changedFirst, result.mode.Perm())}
	default:
		view.status = sftpStatus{}
	}
	view.invalidateDetached()
}

// finishLocalDelete puts a finished local deletion on screen: the rows that
// left go out of the folder on show without reading it again, while a failure
// says that what was removed is gone for good and re-reads what is left.
func (state *State) finishLocalDelete(view *sftpView, result localDeleteResult) {
	session, ok := state.sftpSession(view)
	if !ok || session.files != view || !view.localBusy {
		return
	}
	view.localBusy = false
	messages := state.messages
	if result.err != nil {
		// A walk that stopped part-way may have emptied a folder without
		// removing it, and no result describes what it left.
		view.status = sftpStatus{text: fmt.Sprintf(messages.SFTPErrorFmt, result.err)}
		if result.force {
			view.status = sftpStatus{text: fmt.Sprintf(messages.SFTPDeleteForcePartialFmt, len(result.removed), len(result.failed))}
		}
		detail := fmt.Sprintf("%s: %s %s", result.firstFailed, fmt.Sprintf(messages.SFTPErrorFmt, result.err), messages.SFTPDeleteSelectionPartial)
		if result.force {
			detail = fmt.Sprintf("%s: %s %s", result.firstFailed, fmt.Sprintf(messages.SFTPErrorFmt, result.err),
				fmt.Sprintf(messages.SFTPDeleteForcePartialFmt, len(result.removed), len(result.failed)))
		}
		title, kind := messages.SFTPDeleteSelectionTitle, components.ToastError
		if result.force {
			title, kind = messages.SFTPDeleteForceTitle, components.ToastWarning
		}
		state.fileOpenNotice(view.detached, title, detail, kind)
		if (view.local || view.detached != nil) && filepath.Clean(view.lfolder.path) == filepath.Clean(result.dir) {
			view.localSeq++
			state.retireLocalListingStatus(view)
			state.listLocal(view, result.dir)
		}
		view.invalidateDetached()
		return
	}
	// The window shows both sides, so its local pane needs the new rows
	// whatever side is active; the panel only shows the local side when it is.
	if (view.local || view.detached != nil) && filepath.Clean(view.lfolder.path) == filepath.Clean(result.dir) {
		// A reading of the folder that started before the delete would put the
		// removed names back; it is older than the answer the disk gave, and its
		// loading message has no reply left to retire it.
		view.localSeq++
		state.retireLocalListingStatus(view)
		names := make([]string, len(result.removed))
		for index, location := range result.removed {
			names[index] = filepath.Base(location)
		}
		state.dropSFTPDeletedRows(view, &view.lfolder, names)
	}
	if len(result.removed) == 0 {
		view.status = sftpStatus{}
	} else if result.total > 1 {
		view.status = sftpStatus{text: fmt.Sprintf(messages.SFTPDeletedCountFmt, len(result.removed))}
	} else {
		view.status = sftpStatus{text: fmt.Sprintf(messages.SFTPDeletedFmt, result.removed[0])}
	}
	view.invalidateDetached()
}

// scrollFolder is scrollSFTP for whichever folder is on show.
func scrollFolder(folder *sftpFolder, event gfx.ScrollEvent) gfx.EventResult {
	rows := len(folder.shownRows())
	if folder.visibleRows <= 0 || rows <= folder.visibleRows {
		return gfx.EventResult{Handled: true}
	}
	folder.wheel += event.StepYIn(sftpRowHeight, float32(folder.visibleRows)*sftpRowHeight) / sftpRowHeight
	lines := int(folder.wheel)
	if lines == 0 {
		return gfx.EventResult{Handled: true}
	}
	folder.wheel -= float32(lines)
	before := folder.first
	folder.first = min(max(0, folder.first+lines), rows-folder.visibleRows)
	if folder.first == before {
		folder.wheel = 0
	}
	return gfx.EventResult{Handled: true, Repaint: folder.first != before}
}
