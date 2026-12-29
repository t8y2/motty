package workbench

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

var transferCenterHits = tree.Feature("transfer-center")

const (
	transferHoverOpenDelay  = 500 * time.Millisecond
	transferHoverCloseDelay = 250 * time.Millisecond
)

var (
	hitTransferCenter       = tree.ID(transferCenterHits, "toggle")
	hitTransfersHoverCard   = tree.ID(transferCenterHits, "hover-card")
	hitTransfersDismiss     = tree.ID(transferCenterHits, "dismiss")
	hitTransfersClose       = tree.ID(transferCenterHits, "close")
	hitTransfersExpand      = tree.ID(transferCenterHits, "expand")
	hitTransfersScope       = tree.ID(transferCenterHits, "scope")
	hitTransfersList        = tree.ID(transferCenterHits, "list")
	hitTransfersClear       = tree.ID(transferCenterHits, "clear")
	hitTransfersCancelAll   = tree.ID(transferCenterHits, "cancel-all")
	hitTransfersPauseAll    = tree.ID(transferCenterHits, "pause-all")
	hitTransfersSearch      = tree.ID(transferCenterHits, "search")
	hitTransfersFilter      = tree.Sub(transferCenterHits, tree.Name("filter"))
	hitTransfersWindowScope = tree.Sub(transferCenterHits, tree.Name("window-scope"))
	hitTransfersGroup       = tree.Sub(transferCenterHits, tree.Name("group"))
	hitTransfersPause       = tree.Sub(transferCenterHits, tree.Name("pause"))
	hitTransfersCancel      = tree.Sub(transferCenterHits, tree.Name("cancel"))
	hitTransfersReveal      = tree.Sub(transferCenterHits, tree.Name("show-location"))
	hitTransfersRemove      = tree.Sub(transferCenterHits, tree.Name("remove"))
	hitTransfersRetry       = tree.Sub(transferCenterHits, tree.Name("retry"))
	hitTransfersReplace     = tree.Sub(transferCenterHits, tree.Name("replace"))
	hitTransfersResume      = tree.Sub(transferCenterHits, tree.Name("resume"))
	hitTransfersSkip        = tree.Sub(transferCenterHits, tree.Name("skip"))
	hitTransfersStatus      = tree.Sub(transferCenterHits, tree.Name("status"))
)

var (
	hitTransfersCompactList  = tree.ID(transferCenterHits, "compact-list")
	hitTransfersCompactClear = tree.ID(transferCenterHits, "compact-clear")
	hitTransfersFolderFiles  = tree.Sub(transferCenterHits, tree.Name("folder-files"))
)

const maxTransferHistory = 500

const (
	compactTransferVisibleRows = 3
	compactTransferRowHeight   = float32(58)
	compactTransferScrollbar   = float32(8)
)

// Keep the saved indices of the original four filters. Waiting is displayed
// between Running and Ended, regardless of its persisted value.
const (
	transferFilterAll = iota
	transferFilterRunning
	transferFilterEnded
	transferFilterFailed
	transferFilterWaiting
	transferFilterPending
	transferFilterCount
)

var transferGroups = [...]int{transferFilterPending, transferFilterRunning, transferFilterWaiting, transferFilterEnded, transferFilterFailed}

type transferDirection int

const (
	transferAnyDirection transferDirection = iota
	transferUpload
	transferDownload
	transferRemoteCopy
	transferDirectionCount
)

// transferDirections are the choices of the direction picker, in its order.
var transferDirections = [...]transferDirection{transferAnyDirection, transferUpload, transferDownload, transferRemoteCopy}

type transferOrigin uint8

const (
	transferOriginMain transferOrigin = iota
	transferOriginSFTPWorkspace
)

// transferWindowScope selects whether a detached files window's transfer center
// focuses on transfers from that dual-pane workspace or shows all transfers.
type transferWindowScope int

const (
	transferScopeCurrentWindow transferWindowScope = iota
	transferScopeAll
	transferScopeCount
)

var transferWindowScopes = [...]transferWindowScope{transferScopeCurrentWindow, transferScopeAll}

type transferDownloadView struct {
	rowsRevision    uint64
	reportsRevision uint64
	scope           transferWindowScope
	reports         []*downloadReport
	selected        *downloadReport
	reviewing       bool
	rows            []int
	list            ui.ListState
}

// transferEntry keeps the identity independent of worker-local IDs and tabs.
// A closed connection releases its view; its finished snapshot remains readable.
type transferEntry struct {
	progressMotion                                                 transferMotion
	download                                                       downloadItem
	id                                                             int
	origin                                                         transferOrigin
	owner                                                          *sftpView
	host                                                           *transferHost
	snapshot                                                       sftpclient.TransferSnapshot
	server, address                                                string
	sourceServer, sourceAddress                                    string // the other end of a server-to-server copy
	rowHost, rowName, finishedText                                 string
	title, status, amount, speed                                   string
	searchTitle, size, percent, eta, etaDuration, elapsed, outcome string
	fileIcon                                                       *gfx.Icon
	typeIcon                                                       *fileIconSlot
	monoIcon                                                       bool
	removed                                                        bool
	conflict                                                       bool
	seen                                                           uint64
	// container marks a transfer that reads or writes a container's files, and
	// containerName is the container's, so the row never reads as the host's own
	// filesystem.
	container     bool
	containerName string
}

type transferKey struct {
	view *sftpView
	id   uint64
}

// transferCenterView holds one window's presentation, filtering, and transient
// overlay state over the shared application transfer store.
type transferCenterView struct {
	detached       *sftpWindow
	windowScope    transferWindowScope
	progressMotion transferMotion
	downloadView   transferDownloadView

	open         bool
	compact      bool // a newly queued transfer opens the small progress card first
	filter       int
	summary      string
	badge        string
	buttonLabel  string
	scopeActive  int
	scopeEnded   int
	scopeFailed  int
	scopePending int
	hasEntries   bool
	overview     transferOverview
	// Rows/sections are rebuilt when the transfer snapshots or filters change.
	// The List declares only rows near the viewport and gives them stable IDs.
	rows []transferRow
	// Child rows are virtual. firstFileRow is the list index after the expanded parent.
	expandedFolder, firstFileRow, fileRows int

	groups         [transferFilterCount]transferGroup
	direction      transferDirection
	search         ui.Field
	query          string
	details        transferDetails
	listState      ui.ListState
	listBox        ui.Box
	body           transferBody
	rowDecl        func(ui.ListRow)
	compactRowDecl func(ui.ListRow)
	bodyDraw       func(*ui.DrawContext)
	listWidth      float32
	anchor         gfx.Rect
	anchorZone     toolbarDockZone
	triggerBox     ui.Box
	scrollSynced   float32
	surface, list  gfx.Rect
	// scroll is the offset the application asked the List for; scrollSynced is
	// the offset the List reported after the last layout.
	scroll float32
	count  int

	// The hover preview is independent of the pinned center: it never takes
	// keyboard focus and never changes the full/compact presentation state.
	hoverOpen        bool
	hoverSuppressed  bool
	hoverCardHovered bool
	hoverLeftAt      time.Duration
	hoverTarget      gfx.ID
	hoverSince       time.Duration

	compactRows      []int
	compactListState ui.ListState

	host                        *transferHost
	hosts                       []*transferHost
	hostChoices                 []*transferHost // nil (all hosts) followed by hosts
	hostLabel, scopeLabel       string
	cancelLabel, clearLabel     string
	pauseLabel                  string
	retryLabel, conflictLabel   string
	visibleActive, visibleEnded int
	pausable, paused            int
	retryCount, conflictCount   int
	batch                       transferBatch
}

type transferCenter struct {
	transferCenterView
	presentedConflict transferTarget // main page, including the docked workspace
	downloads         downloadHistory
	historyTrimmed    bool

	nextID        int
	entries       []transferEntry
	revision      uint64 // changes when SFTP queues need to refresh their sorted indices
	byTask        map[transferKey]int
	active, ended int
	failed        int
	pending       int
	completed     int
	canceled      int
	// interrupted counts rows a lost connection stopped, so a view that comes
	// back does not scan the history when there is nothing to continue.
	interrupted int
	// done and total are the bytes the running transfers have moved and the
	// bytes they announced, summed the way the summary bar draws them. They
	// cannot be added up as fractions across windows, and the icon the desktop
	// shows belongs to all of them. The panel overview describes only running
	// transfers through its own overview value.
	done, total int64
	copyNames   transferCopyNames
	// awake says this window already asked the process to stay awake for its
	// running transfers; see keepAwakeForTransfers.
	awake bool
}

type transferOverview struct {
	title, amount, rate, percent string
	fraction                     float32
}

type transferGroup struct {
	members      []int
	label, count string
	collapsed    bool
}

type transferRow struct {
	group int
	entry int // index in entries, or -1 for a group header
}

// transferBody keeps the page List that shows the rows.
type transferBody struct{ list ui.Box }

// handlers makes the page handlers the transfer center uses, once.
func (view *transferCenterView) handlers(state *State) {
	if view.rowDecl != nil {
		return
	}
	view.listState.Key = func(index int) int { return state.transferViewKeyOf(view, index) }
	view.listState.Name = func(index int) string { return state.transferRowNameFor(view, index) }
	view.compactListState.Key = func(index int) int { return state.transferCompactKeyOf(view, index) }
	view.compactListState.Label = func(index int) string { return state.transferCompactRowTitle(view, index) }
	view.rowDecl = func(row ui.ListRow) { state.declareTransferRowFor(view, row) }
	view.compactRowDecl = func(row ui.ListRow) { state.declareTransferCompactRowFor(view, row) }
	view.bodyDraw = func(d *ui.DrawContext) { state.paintTransferCenterBodyFor(view, d) }
}

// The low keys name section headers; all other keys follow the transfer.
func (state *State) transferViewKeyOf(view *transferCenterView, index int) int {
	row, file := view.rowAt(index)
	if file >= 0 {
		return (1 << 29) + file
	}
	if row.entry < 0 {
		return row.group
	}
	return state.transfers.entries[row.entry].id + transferFilterCount
}

// compactScrolls reports whether the compact card has more tasks than it shows.
func (view *transferCenterView) compactScrolls() bool {
	return len(view.compactRows) > compactTransferVisibleRows
}

func (state *State) transferCompactKeyOf(view *transferCenterView, index int) int {
	entry := state.transferCompactEntryAt(view, index)
	if entry == nil {
		return -1 - index
	}
	return entry.id
}

func (state *State) transferCompactRowTitle(view *transferCenterView, index int) string {
	if entry := state.transferCompactEntryAt(view, index); entry != nil {
		return entry.title
	}
	return ""
}

func (state *State) transferCompactEntryAt(view *transferCenterView, index int) *transferEntry {
	entries := state.transfers.entries
	if index < 0 || index >= len(view.compactRows) || view.compactRows[index] >= len(entries) {
		return nil
	}
	return &entries[view.compactRows[index]]
}

func transferOriginFor(source *sftpView) transferOrigin {
	if source != nil && source.detached != nil {
		return transferOriginSFTPWorkspace
	}
	return transferOriginMain
}

// Worker ownership may change when another connection resumes the task.
func (entry *transferEntry) matchesWindowScope(view *transferCenterView) bool {
	if view == nil || view.detached == nil || view.windowScope == transferScopeAll {
		return true
	}
	return entry.origin == transferOriginSFTPWorkspace
}

func (state *State) invalidateTransferViews() {
	state.invalidateWindow()
	state.invalidateDetachedSFTPWorkspace()
}

func transferActive(snapshot sftpclient.TransferSnapshot) bool {
	return snapshot.State == sftpclient.TransferQueued || snapshot.State == sftpclient.TransferRunning || snapshot.State == sftpclient.TransferPaused
}

func (entry *transferEntry) canRemoveFromCompact() bool {
	return !entry.removed && !entry.conflict && !transferActive(entry.snapshot)
}

// transferRetryPolicy is what "Retry" means for a failed transfer. An upload or
// download continues from the partial file it kept, so a network failure does
// not send the whole file again; anything else asks for the request again.
func transferRetryPolicy(snapshot sftpclient.TransferSnapshot) sftpclient.ExistingPolicy {
	switch snapshot.Operation {
	case sftpclient.OperationUpload, sftpclient.OperationDownload:
		return sftpclient.ExistingResume
	default:
		return sftpclient.ExistingFail
	}
}

func transferCanReveal(snapshot sftpclient.TransferSnapshot) bool {
	return snapshot.Operation == sftpclient.OperationDownload &&
		snapshot.State == sftpclient.TransferCompleted &&
		snapshot.Skipped.Files == 0 &&
		snapshot.Destination != ""
}

// revealResult is how a background reveal finished, with the text to report a
// failure in: the title the notice has, and what to say when the file manager
// does not start or the target is gone.
type revealResult struct {
	origin                 *sftpWindow
	err                    error
	title, failed, missing string
}

// revealLocalPath shows path in the system's file manager. A native reveal can
// wait for the file manager, so it runs away from the window thread and leaves
// its outcome for pumpRevealResults. One reveal is in flight at a time: a second
// request while one runs is dropped.
func (state *State) revealLocalPath(path, title, failed, missing string) {
	state.launchFileManager(path, title, failed, missing, state.options.RevealPath)
}

// launchFileManager 在后台启动文件管理器，并复用统一的结果提示。
func (state *State) launchFileManager(path, title, failed, missing string, reveal func(string) error) {
	state.launchFileManagerFor(nil, path, title, failed, missing, reveal)
}

func (state *State) launchFileManagerFor(origin *sftpWindow, path, title, failed, missing string, reveal func(string) error) {
	if state.revealBusy {
		return
	}
	state.revealBusy = true
	state.invalidateTransferViews()
	if state.revealResults == nil {
		state.revealResults = make(chan revealResult, 1)
	}
	go func() {
		var err error
		if reveal == nil {
			err = errors.New("reveal path: no file manager launcher is configured")
		} else {
			err = reveal(path)
		}
		state.revealResults <- revealResult{origin: origin, err: err, title: title, failed: failed, missing: missing}
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}()
}

func (state *State) revealTransferPath(path string) {
	state.revealTransferPathFor(&state.transfers.transferCenterView, path)
}

func (state *State) revealTransferPathFor(view *transferCenterView, path string) {
	m := state.messages.Transfers
	state.launchFileManagerFor(view.detached, path, m.ShowInFolder, m.ShowInFolderFailed, m.ShowInFolderMissing, state.options.RevealPath)
}

func (state *State) pumpRevealResults() {
	if state.revealResults == nil {
		return
	}
	for {
		select {
		case result := <-state.revealResults:
			state.revealBusy = false
			state.invalidateTransferViews()
			if result.err == nil {
				continue
			}
			detail := result.failed
			if errors.Is(result.err, fs.ErrNotExist) {
				detail = result.missing
			}
			if result.origin != nil && result.origin == state.sftpWorkspace && state.sftpWorkspaceDetached() {
				state.fileOpenNotice(result.origin, result.title, detail, components.ToastError)
			} else {
				state.showActionFailure(result.title, result.err, detail)
			}
		default:
			return
		}
	}
}

func (state *State) transferCenterAvailable() bool {
	return state.modal == modalNone && state.knownHosts.action == knownHostsActionNone &&
		!(state.aiSettingsVisible() && state.ai.cfg.dialog != aiDialogNone)
}

// Once it owns transfer history, a browser's worker belongs to the transfer
// center until the connection closes. Hiding it must preserve retries as well
// as running copies. A browser that never transferred can release its subsystem.
//
// A panel on its own connection keeps that connection while the session's
// connection lives: hiding the panel is not a reason to authenticate again,
// and a server that asks for a one-time or dynamic password at login would
// ask on every reopen. Its worker stays open with it too: a server that
// refused the panel a channel on the session's transport commonly binds a
// connection to the one session it serves, so closing the subsystem and
// opening another would be refused. The connection closes with the session
// (closeSFTP) or when the panel is released for good.
func (state *State) releaseIdleSFTP(session *Session) {
	if session == nil || session.files == nil {
		return
	}
	view := session.files
	if view.worker != nil {
		state.refreshSFTPTransfers(view)
		if len(view.transfers) > 0 {
			return
		}
	}
	// A copy reading from this view holds its connection without owning a task
	// on this worker; the last one releases it.
	if len(view.outgoingCopies) > 0 {
		return
	}
	if (view.ownConnection() || sessionOwnFileConnection(session)) && !view.sudo {
		return
	}
	state.closeSFTP(session)
	state.releaseKeptConnection(session)
}

// panelBusy reports whether the panel has work under way that a hide or a page
// switch must let finish before its worker can be suspended.
func (view *sftpView) panelBusy() bool {
	return view.busy || view.localBusy || view.extracting || len(view.prefetching) > 0 || view.deletingRemote()
}

// suspendIdleSFTP releases an idle panel's connections without dropping the
// view. A page switch only hides the panel: the workspace keeps it open, and
// coming back should redraw the folders it has listed, not list them again.
// A view with anything under way keeps its connections until it is idle. A
// panel that talks through sudo, or one still connecting on its own
// connection, is released instead: its worker cannot be reattached as it was.
func (state *State) suspendIdleSFTP(session *Session) {
	if session == nil || session.files == nil {
		return
	}
	if state.panelContainerMenu.open && state.panelContainerMenu.sessionID == session.ID {
		state.closePanelContainerMenu()
	}
	view := session.files
	if view.worker != nil {
		state.refreshSFTPTransfers(view)
		if len(view.transfers) > 0 {
			return
		}
	}
	// A copy reading from this view holds its connection without owning a task
	// on this worker; the last one releases it.
	if len(view.outgoingCopies) > 0 {
		return
	}
	if view.panelBusy() {
		return
	}
	if view.sudo || (view.dedicated != nil && !view.dedicated.ready) || sessionDedicatedConnecting(session) {
		state.releaseIdleSFTP(session)
		return
	}
	if view.ownConnection() || sessionOwnFileConnection(session) {
		// Same as hiding it (see releaseIdleSFTP): the panel's worker and
		// its connection stay while the workspace is away.
		return
	}
	state.suspendSFTPWorker(session)
}

// suspendSFTPWorker stops an idle panel's worker and keeps its view, so the
// next open reattaches to the connection it already has and shows the folders
// it listed.
func (state *State) suspendSFTPWorker(session *Session) {
	if session == nil || session.files == nil {
		return
	}
	view := session.files
	if view.worker != nil {
		view.worker.Interrupt()
		view.worker.Close()
		view.worker = nil
	}
	state.releaseKeptConnection(session)
}

func (state *State) syncTransfers(view *sftpView) {
	state.syncQueuedTransfers(view, nil, transferOriginFor(view))
}

// The worker stays on the source tab. A paste into a sibling window belongs
// to that window's transfer store, including its report and conflict prompt.
// Task IDs are local to this worker.
type downloadDestination struct {
	ids    map[uint64]bool
	prompt transferBatch
}

func (view *sftpView) bindDownloadDestination(id uint64, dst *State) {
	if view.downloadDestinations == nil {
		view.downloadDestinations = make(map[*State]*downloadDestination)
	}
	route := view.downloadDestinations[dst]
	if route == nil {
		route = &downloadDestination{ids: make(map[uint64]bool)}
		view.downloadDestinations[dst] = route
	}
	route.ids[id] = true
}

func (view *sftpView) downloadDestination(id uint64, source *State) *State {
	for dst, route := range view.downloadDestinations {
		if route.ids[id] && !dst.closed {
			return dst
		}
	}
	return source
}

func (state *State) syncQueuedTransfers(view *sftpView, items map[transferKey]downloadItem, queuedOrigin transferOrigin) {
	// Refreshes can also come from a retry or pause in the receiving window.
	source := state
	if view.downloadDestinations[state] != nil {
		source = state.sftpViewOwner(view)
	}
	view.transferScan++
	source.syncTransferEntries(view, source, items, queuedOrigin)
	for dst, route := range view.downloadDestinations {
		if dst.closed || dst == source {
			// The source tab may have moved into the receiving window.
			if dst == source && len(view.conflictPrompt.targets) == 0 {
				view.conflictPrompt = route.prompt
			}
			delete(view.downloadDestinations, dst)
			continue
		}
		dst.syncTransferEntries(view, source, items, queuedOrigin)
		for id := range route.ids {
			if _, live := dst.transfers.byTask[transferKey{view, id}]; !live {
				delete(route.ids, id)
			}
		}
		if len(route.ids) == 0 {
			delete(view.downloadDestinations, dst)
		}
	}
}

func (state *State) syncTransferEntries(view *sftpView, source *State, items map[transferKey]downloadItem, queuedOrigin transferOrigin) {
	center := &state.transfers
	if len(view.transfers) > 0 && center.byTask == nil {
		center.byTask = make(map[transferKey]int)
	}
	changed := false
	route := view.downloadDestinations[state]
	for _, snapshot := range view.transfers {
		if state == source && len(view.downloadDestinations) > 0 && view.downloadDestination(snapshot.ID, source) != state {
			continue
		}
		if state != source && !route.ids[snapshot.ID] {
			continue
		}
		if snapshot.ArchiveStage != 0 {
			snapshot.Error = state.sftpErrorText(snapshot.Error)
		}
		if snapshot.Operation == sftpclient.OperationDownload {
			switch snapshot.Error {
			case sftpclient.ErrDownloadDirectory.Error():
				snapshot.Error = state.messages.SFTPErrDownloadDirectory
			case sftpclient.ErrDownloadSymlink.Error():
				snapshot.Error = state.messages.SFTPErrDownloadSymlink
			}
		}
		key := transferKey{view, snapshot.ID}
		index, exists := center.byTask[key]
		if !exists {
			if view.transferHost == nil {
				view.transferHost = newTransferHost(view.transferServer, view.transferAddress)
			}
			center.nextID++
			origin := transferOriginFor(view)
			item, queued := items[key]
			if queued {
				// Clipboard downloads run on the source worker, even when the
				// user initiated the paste in another window.
				origin = queuedOrigin
			}
			entry := transferEntry{download: item, id: center.nextID, origin: origin, owner: view, host: view.transferHost, server: view.transferServer, address: view.transferAddress}
			if view.container {
				entry.container, entry.containerName = true, view.transferServer
			}
			if origin, ok := view.remoteCopies[snapshot.ID]; ok {
				entry.sourceServer, entry.sourceAddress = origin.server, origin.address
				if !entry.container && origin.source != nil && origin.source.container {
					entry.container, entry.containerName = true, origin.source.transferServer
				}
			}
			center.entries = append(center.entries, entry)
			index = len(center.entries) - 1
			center.byTask[key] = index
		}
		entry := &center.entries[index]
		entry.seen = view.transferScan
		if entry.removed {
			if view.worker.ForgetTransfer(snapshot.ID) {
				center.drop(index)
				changed = true
			}
			continue
		}
		if entry.snapshot != snapshot {
			entry.snapshot = snapshot
			state.describeTransfer(entry)
			changed = true
		}
		if !transferActive(snapshot) {
			state.settleDirectCopy(view, snapshot)
			state.releaseRemoteCopySource(view, snapshot.ID)
		}
	}
	// The worker bounds its own history independently of the global history.
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.owner == view && entry.seen != view.transferScan {
			delete(center.byTask, transferKey{view, entry.snapshot.ID})
			entry.owner = nil
			entry.snapshot.Retryable = false
			state.describeTransfer(entry)
			state.releaseRemoteCopySource(view, entry.snapshot.ID)
			changed = true
		}
	}
	if state == source {
		state.settleTerminalUploads(view)
	}
	if state.sftpClearCompleted {
		for index := len(center.entries) - 1; index >= 0; index-- {
			entry := &center.entries[index]
			if !entry.removed && entry.owner == view && entry.snapshot.State == sftpclient.TransferCompleted &&
				(entry.snapshot.Operation == sftpclient.OperationUpload || entry.snapshot.Operation == sftpclient.OperationDownload) {
				state.removeTransfer(index)
				changed = true
			}
		}
	}
	if changed {
		state.trimTransferHistory()
		state.describeTransferSummary()
		if state != source {
			state.invalidateWindow()
		}
	}
}

func (state *State) archiveTransfers(view *sftpView) {
	for dst := range view.downloadDestinations {
		if dst != state && !dst.closed {
			dst.archiveTransferEntries(view)
			dst.invalidateWindow()
		}
	}
	view.downloadDestinations = nil
	state.archiveTransferEntries(view)
}

func (state *State) archiveTransferEntries(view *sftpView) {
	for index := range state.transfers.entries {
		entry := &state.transfers.entries[index]
		if entry.owner == view {
			delete(state.transfers.byTask, transferKey{view, entry.snapshot.ID})
			entry.owner = nil
			entry.snapshot.Retryable = false
			entry.conflict = false
			state.releaseRemoteCopySource(view, entry.snapshot.ID)
			state.describeTransfer(entry)
		}
	}
	state.describeTransferSummary()
}

// resumeInterruptedTransfers continues the uploads and downloads a lost
// connection stopped. A view for the same host is the connection they were
// waiting for: the partial files stayed, so the new worker verifies them and
// goes on from their end. The row keeps its identity and moves to the new
// worker's task; server-to-server copies are not continued.
func (state *State) resumeInterruptedTransfers(view *sftpView) {
	if view == nil || view.worker == nil || view.transferHost == nil {
		return
	}
	state.resumeInterruptedTransfersInto(view, state)
	for _, dst := range state.dropStates() {
		if dst != nil && dst != state && !dst.closed {
			state.resumeInterruptedTransfersInto(view, dst)
		}
	}
}

func (state *State) resumeInterruptedTransfersInto(view *sftpView, target *State) {
	center := &target.transfers
	if center.interrupted == 0 {
		return
	}
	resumed := false
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.removed || entry.owner != nil || entry.snapshot.State != sftpclient.TransferInterrupted {
			continue
		}
		if !sameTransferHost(entry.host, view.transferHost) {
			continue
		}
		if target != state && entry.snapshot.Operation != sftpclient.OperationDownload {
			continue
		}
		snapshot := entry.snapshot
		var id uint64
		var queued bool
		switch snapshot.Operation {
		case sftpclient.OperationUpload:
			if snapshot.ArchiveStage != 0 {
				if session, ok := state.sftpSession(view); ok {
					id, queued = view.worker.ContinueCompressedUpload(snapshot, state.archiveTransferCommand(session, view))
				}
			} else {
				id, queued = view.worker.ContinueUpload(snapshot)
			}
		case sftpclient.OperationDownload:
			if snapshot.ArchiveStage != 0 {
				if session, ok := state.sftpSession(view); ok {
					id, queued = view.worker.ContinueCompressedDownload(snapshot, state.archiveTransferCommand(session, view))
				}
			} else {
				id, queued = view.worker.ContinueDownload(snapshot)
			}
		default:
			continue
		}
		if !queued {
			continue
		}
		if target != state {
			view.bindDownloadDestination(id, target)
		}
		if center.byTask == nil {
			center.byTask = make(map[transferKey]int)
		}
		center.byTask[transferKey{view, id}] = index
		entry.owner = view
		entry.seen = view.transferScan
		resumed = true
	}
	if resumed {
		target.describeTransferSummary()
		if target != state {
			target.invalidateTransferViews()
			target.invalidateWindow()
		}
	}
}

func (state *State) trimTransferHistory() {
	center := &state.transfers
	if len(center.entries) <= maxTransferHistory {
		return
	}
	// Live work and decisions awaiting the user do not consume the history
	// budget. Keep failures actionable in preference to ordinary history.
	eligible := func(e *transferEntry) bool {
		return !transferActive(e.snapshot) && e.snapshot.State != sftpclient.TransferInterrupted && !e.conflict
	}
	history, failures := 0, 0
	for i := range center.entries {
		e := &center.entries[i]
		if eligible(e) {
			history++
			if e.snapshot.State == sftpclient.TransferFailed {
				failures++
			}
		}
	}
	excess := history - maxTransferHistory
	if excess <= 0 {
		return
	}
	// Reserve half the history for failures, letting either group use any
	// spare capacity. Old failures cannot crowd out every new success.
	dropFailed := min(excess, max(0, failures-maxTransferHistory/2))
	dropOther := excess - dropFailed
	before := len(center.entries)
	center.entries = slices.DeleteFunc(center.entries, func(e transferEntry) bool {
		if !eligible(&e) {
			return false
		}
		budget := &dropOther
		if e.snapshot.State == sftpclient.TransferFailed {
			budget = &dropFailed
		}
		if *budget == 0 {
			return false
		}
		if e.owner != nil {
			if !e.owner.worker.ForgetTransfer(e.snapshot.ID) {
				return false
			}
			delete(center.byTask, transferKey{e.owner, e.snapshot.ID})
		}
		*budget--
		return true
	})
	if before == len(center.entries) {
		return
	}
	center.historyTrimmed = true
	for i := range center.entries {
		e := &center.entries[i]
		if e.owner != nil {
			center.byTask[transferKey{e.owner, e.snapshot.ID}] = i
		}
	}
}

// Transfer ownership follows a tab between windows, just like its worker and
// notify relay. Keeping a live entry in the old window would leave a stale badge
// and controls that operate on another window's connection.
func (state *State) detachTransfers(view *sftpView, dst []transferEntry) []transferEntry {
	if view == nil {
		return dst
	}
	moved := make(map[*downloadReport]bool)
	for index := 0; index < len(state.transfers.entries); {
		entry := &state.transfers.entries[index]
		if entry.owner != view {
			index++
			continue
		}
		if entry.download.report != nil {
			moved[entry.download.report] = true
		}
		dst = append(dst, *entry)
		state.transfers.drop(index)
	}
	if len(moved) > 0 {
		state.transfers.dropReports(func(r *downloadReport) bool { return moved[r] })
	}
	state.describeTransferSummary()
	return dst
}

func (state *State) adoptTransfers(entries []transferEntry) {
	center := &state.transfers
	if len(entries) == 0 {
		return
	}
	if center.byTask == nil {
		center.byTask = make(map[transferKey]int)
	}
	for _, entry := range entries {
		center.nextID++
		entry.id = center.nextID
		center.downloads.add(entry.download.report)
		state.describeTransfer(&entry)
		if entry.owner != nil {
			center.byTask[transferKey{entry.owner, entry.snapshot.ID}] = len(center.entries)
		}
		center.entries = append(center.entries, entry)
	}
	state.trimTransferHistory()
	state.describeTransferSummary()
}

func (state *State) uploadSkipStatus(files int, skipped sftpclient.UploadSkips) string {
	m := &state.messages.Transfers
	if files == skipped.Files {
		return m.Skipped
	}
	return fmt.Sprintf(m.UploadMixedFmt, files-skipped.Files, skipped.Files)
}

// A copy can use short names until two different endpoints share one.
// An empty value marks a name that needs its address in the list.
type transferCopyNames map[string]string

func (names transferCopyNames) add(name, address string) {
	if name == "" || address == "" {
		return
	}
	if previous, ok := names[name]; ok && previous != address {
		names[name] = ""
	} else {
		names[name] = address
	}
}

func (names transferCopyNames) label(name, address string) string {
	if endpoint, ok := names[name]; ok && endpoint == "" {
		return transferDetailHost(name, address)
	}
	return cmp.Or(name, address)
}

// An unnamed host or quick connection takes its title from the endpoint.
// Compare with the archived session address (login@host:port), since the
// original session and even its catalog entry can be gone by now.
func transferAddressTitle(title, address string) bool {
	endpoint := address[strings.LastIndexByte(address, '@')+1:]
	host := endpoint
	if colon := strings.LastIndexByte(endpoint, ':'); colon >= 0 {
		host = endpoint[:colon]
	}
	matches := func(name string) bool {
		return name == host || name == endpoint || name == address
	}
	if matches(title) {
		return true
	}
	// autoSessionTitle numbers duplicate tabs from "-2" onwards.
	if i := strings.LastIndexByte(title, '-'); i > 0 {
		n, err := strconv.Atoi(title[i+1:])
		return err == nil && n >= 2 && matches(title[:i])
	}
	return false
}

func (state *State) transferRowEndpoint(name, address string) (string, string) {
	if (state.hostPrivacy.addressHidden() || state.hostPrivacy.userHidden()) && address != "" && transferAddressTitle(name, address) {
		return state.messages.Tools.HostPrivacyHiddenHost, ""
	}
	if state.hostPrivacy.addressHidden() || state.hostPrivacy.userHidden() {
		return name, ""
	}
	return name, address
}

func (state *State) transferRowHost(entry *transferEntry) string {
	if state.hostPrivacy.nameHidden() {
		return state.messages.Tools.HostPrivacyHiddenHost
	}
	server, address := state.transferRowEndpoint(entry.server, entry.address)
	if transferDirectionOf(entry.snapshot.Operation) == transferRemoteCopy {
		source, sourceAddress := state.transferRowEndpoint(entry.sourceServer, entry.sourceAddress)
		if source == server && sourceAddress != "" && address != "" {
			return sourceAddress + " → " + address
		}
		from := state.transfers.copyNames.label(source, sourceAddress)
		to := state.transfers.copyNames.label(server, address)
		if from != "" && to != "" {
			return from + " → " + to
		}
	}
	return transferDetailHost(server, address)
}

func (state *State) describeTransferName(entry *transferEntry) {
	entry.rowHost = state.transferRowHost(entry)
	entry.rowName = entry.title
	if entry.rowHost != "" {
		entry.rowName += ", " + entry.rowHost
	}
}

func (state *State) describeTransfer(entry *transferEntry) {
	snapshot, m := entry.snapshot, state.messages.Transfers
	entry.title = filepath.Base(snapshot.Source)
	if snapshot.Archive != nil {
		entry.title = fmt.Sprintf(state.messages.SFTPItemsFmt, len(snapshot.Archive.Sources))
	}
	if snapshot.Operation == sftpclient.OperationDownload || snapshot.Operation == sftpclient.OperationRemoteCopy || snapshot.Operation == sftpclient.OperationDirectCopy {
		entry.title = path.Base(snapshot.Source)
	}
	mode := fs.FileMode(0)
	if snapshot.Recursive || snapshot.Archive != nil {
		mode = fs.ModeDir
	}
	entry.fileIcon, entry.monoIcon = sftpFileIcon(sftpclient.Entry{Name: entry.title, Mode: mode})
	entry.typeIcon = state.attachTypeIcon(entry.title, mode.IsDir())
	entry.searchTitle = strings.ToLower(entry.title)
	state.describeTransferName(entry)
	entry.status = state.transferStateLabel(snapshot.State)
	if snapshot.State == sftpclient.TransferRunning && snapshot.BytesTotal > 0 && snapshot.BytesDone >= snapshot.BytesTotal {
		entry.status = m.Finalizing
	}
	if snapshot.State == sftpclient.TransferRunning {
		switch snapshot.ArchiveStage {
		case sftpclient.ArchivePacking:
			entry.status = state.messages.SFTPPacking
		case sftpclient.ArchiveDownloading:
			entry.status = state.messages.SFTPDownloading
		case sftpclient.ArchiveUploading:
			entry.status = state.messages.SFTPUploading
		case sftpclient.ArchiveExtracting:
			entry.status = state.messages.SFTPExtracting
		}
	}
	unknownDirectFolderSize := snapshot.Operation == sftpclient.OperationDirectCopy &&
		snapshot.Recursive && snapshot.BytesTotal == 0 && snapshot.BytesDone == 0
	total := "—"
	if !unknownDirectFolderSize && (snapshot.BytesTotal > 0 || snapshot.State == sftpclient.TransferCompleted) {
		total = formatBytes(snapshot.BytesTotal)
	}
	doneText := formatBytes(snapshot.BytesDone)
	if unknownDirectFolderSize {
		doneText = "—"
	}
	entry.amount = fmt.Sprintf(m.ProgressFmt, doneText, total)
	entry.size = total
	if snapshot.State == sftpclient.TransferCompleted && snapshot.Skipped.Files > 0 {
		entry.status = state.uploadSkipStatus(snapshot.FilesDone, snapshot.Skipped)
		entry.size = formatBytes(snapshot.BytesDone - snapshot.Skipped.Bytes)
		entry.amount = entry.size
	}
	entry.speed = fmt.Sprintf(state.messages.Tools.TransferSpeedFmt, formatBytes(snapshot.BytesPerSecond))
	entry.percent, entry.eta, entry.etaDuration = "—", "", ""
	if snapshot.State == sftpclient.TransferRunning && snapshot.BytesTotal > 0 {
		entry.percent = transferPercent(transferFraction(snapshot))
		remaining := snapshot.BytesTotal - max(0, snapshot.BytesDone)
		if remaining > 0 && snapshot.BytesPerSecond > 0 {
			seconds := (remaining-1)/snapshot.BytesPerSecond + 1
			if seconds <= int64(math.MaxInt64)/int64(time.Second) {
				duration := (time.Duration(seconds) * time.Second).String()
				entry.etaDuration = duration
				entry.eta = fmt.Sprintf(m.RemainingFmt, duration)
			}
		}
	}
	entry.conflict = entry.owner != nil && snapshot.Retryable && transferSnapshotConflict(snapshot)
	entry.download.update(snapshot, entry.conflict)
	if entry.conflict {
		entry.status = m.Pending
	}
	started := snapshot.StartedAt
	if started.IsZero() {
		started = snapshot.QueuedAt
	}
	ended := snapshot.FinishedAt
	entry.finishedText = ""
	if ended.IsZero() {
		ended = time.Now()
	} else if !transferActive(snapshot) && !entry.conflict {
		entry.finishedText = ended.Local().Format("01-02 15:04:05")
	}
	entry.elapsed = "—"
	if !started.IsZero() {
		elapsed := max(ended.Sub(started), 0)
		if elapsed >= time.Millisecond {
			elapsed = elapsed.Round(time.Millisecond)
		}
		entry.elapsed = elapsed.String()
	}
	entry.outcome = entry.status
	switch {
	case snapshot.State == sftpclient.TransferCompleted && entry.elapsed != "—":
		entry.outcome += " · " + fmt.Sprintf(m.DurationFmt, entry.elapsed)
	case entry.conflict:
		reason := m.Conflict
		switch snapshot.Conflict {
		case sftpclient.DestinationChanged:
			reason = m.DestinationChanged
		case sftpclient.DestinationRemoved:
			reason = m.DestinationRemoved
		}
		entry.outcome += " · " + reason
	case snapshot.State == sftpclient.TransferFailed && snapshot.Error != "":
		entry.outcome += " · " + snapshot.Error
	}
}

func transferPercent(fraction float32) string {
	return strconv.Itoa(int(fraction*100+0.001)) + "%"
}

func (state *State) rebuildTransferCenter() {
	for index := range state.transfers.entries {
		state.describeTransfer(&state.transfers.entries[index])
	}
	state.describeTransferSummary()
}

func (state *State) describeTransferSummary() {
	center := &state.transfers
	center.revision++
	var protected *downloadReport
	if w := state.sftpWorkspace; w != nil && w.detached && w.transfers.downloadView.reviewing {
		protected = w.transfers.downloadView.selected
	}
	center.trimDownloadReportsExcept(protected)
	center.active, center.ended, center.failed, center.completed, center.canceled, center.interrupted = 0, 0, 0, 0, 0, 0
	center.pending = 0
	var done, total int64
	var copyNames transferCopyNames
	running := 0
	for i := range center.entries {
		entry := &center.entries[i]
		if entry.removed {
			continue
		}
		if transferDirectionOf(entry.snapshot.Operation) == transferRemoteCopy {
			if copyNames == nil {
				copyNames = make(transferCopyNames)
			}
			copyNames.add(entry.sourceServer, entry.sourceAddress)
			copyNames.add(entry.server, entry.address)
		}
		if entry.snapshot.State == sftpclient.TransferInterrupted {
			center.interrupted++
		}
		if transferActive(entry.snapshot) {
			center.active++
			if entry.snapshot.State == sftpclient.TransferRunning {
				running++
			}
			done += entry.snapshot.BytesDone
			total += entry.snapshot.BytesTotal
		} else if entry.conflict {
			center.pending++
		} else {
			center.ended++
			if entry.snapshot.State == sftpclient.TransferFailed {
				center.failed++
			}
			if entry.snapshot.State == sftpclient.TransferCompleted {
				center.completed++
			}
			if entry.snapshot.State == sftpclient.TransferCanceled {
				center.canceled++
			}
		}
	}
	// Adding or removing a copy can also change how earlier rows are named.
	if !maps.Equal(copyNames, center.copyNames) {
		center.copyNames = copyNames
		for i := range center.entries {
			entry := &center.entries[i]
			if transferDirectionOf(entry.snapshot.Operation) == transferRemoteCopy {
				state.describeTransferName(entry)
			}
		}
	}
	// A transfer that moves bytes keeps the machine out of idle sleep; one that
	// is queued or paused does not.
	state.keepAwakeForTransfers(running > 0)
	center.done, center.total = done, total
	state.describeTransferView(&center.transferCenterView)
	if state.sftpWorkspaceDetached() {
		state.describeTransferView(&state.sftpWorkspace.transfers)
		state.invalidateDetachedSFTPWorkspace()
	}
	// Every change to a transfer ends here, so this is where the desktop hears
	// about it: the icon it draws stands for the window and for its siblings.
	state.reportTransferProgress()
}

// Sort once per window. Full-panel groups keep the order within each
// compact section, even when filters remove some rows.
func (view *transferCenterView) sortCompactRows(entries []transferEntry) {
	slices.SortFunc(view.compactRows, func(a, b int) int {
		left, right := &entries[a], &entries[b]
		leftGroup, rightGroup := transferEntryGroup(left), transferEntryGroup(right)
		if leftGroup != rightGroup {
			return compactTransferGroupRank(leftGroup) - compactTransferGroupRank(rightGroup)
		}
		return compareTransferOrder(leftGroup, left, right)
	})
}

func compactTransferGroupRank(group int) int {
	switch group {
	case transferFilterRunning:
		return 0
	case transferFilterWaiting:
		return 1
	case transferFilterPending:
		return 2
	case transferFilterFailed:
		return 3
	default:
		return 4
	}
}

// User removal discards the failure details. Automatic history cleanup
// must instead leave the independent report intact.
func (state *State) dismissTransfer(index int) {
	e := &state.transfers.entries[index]
	if transferActive(e.snapshot) {
		return
	}
	if e.conflict {
		e.download.update(sftpclient.TransferSnapshot{State: sftpclient.TransferCanceled}, false)
	}
	e.download.report.forget(e.download.index)
	state.removeTransfer(index)
}

func (state *State) removeTransfer(index int) {
	center := &state.transfers
	entry := &center.entries[index]
	if transferActive(entry.snapshot) {
		return
	}
	center.revision++
	if entry.owner != nil {
		entry.owner.invalidateDetached()
	}
	if entry.owner != nil && !entry.owner.worker.ForgetTransfer(entry.snapshot.ID) {
		entry.removed = true
	} else {
		center.drop(index)
	}
}

func (center *transferCenter) drop(index int) {
	entry := &center.entries[index]
	if entry.owner != nil {
		delete(center.byTask, transferKey{entry.owner, entry.snapshot.ID})
	}
	center.entries = slices.Delete(center.entries, index, index+1)
	for next := index; next < len(center.entries); next++ {
		entry := &center.entries[next]
		if entry.owner != nil && center.byTask != nil {
			center.byTask[transferKey{entry.owner, entry.snapshot.ID}] = next
		}
	}
}

func (state *State) clickTransferCenter(id gfx.ID) bool {
	return state.clickTransferCenterFor(&state.transfers.transferCenterView, id)
}

func (state *State) clickTransferCenterFor(view *transferCenterView, id gfx.ID) bool {
	center := &state.transfers
	if view.detached == nil {
		if conflict := state.presentedTransferConflict(); conflict != nil && state.clickTransferConflict(conflict, id) {
			return true
		}
	} else if conflict := view.detached.presentedTransferConflict(); conflict != nil {
		return state.clickTransferConflict(conflict, id)
	}
	if !state.transferCenterAvailableFor(view) {
		return false
	}
	if state.clickTransferBulkFor(view, id) {
		return true
	}
	switch id {
	case hitTransferCenter:
		if view.detached != nil {
			return false
		}
		wasHover := view.hoverOpen
		view.closeHover()
		view.open = !view.open || wasHover
		if view.open {
			view.compact = false
			state.rebuildTransferCenter()
		} else {
			state.closeTransferView(view)
		}
		return true
	case hitSFTPDetachedTransfers:
		if view.detached == nil {
			return false
		}
		wasHover := view.hoverOpen
		view.closeHover()
		view.open = !view.open || wasHover
		if view.open {
			view.compact = false
			state.rebuildTransferCenter()
		} else {
			state.closeTransferView(view)
		}
		return true
	case hitTransfersExpand:
		view.closeHover()
		view.open, view.compact = true, false
		state.rebuildTransferCenter()
		return true
	case hitTransfersDismiss, hitTransfersClose:
		if view.open {
			state.closeTransferView(view)
		} else {
			view.closeHover()
		}
		return true
	case hitTransfersDetailDismiss:
		view.details.dismiss()
		return true
	case hitDownloadFailures:
		state.reviewTransferDownloadFailures(view)
		return true
	case hitDownloadBack:
		state.stopTransferDownloadReview(view)
		return true
	case hitTransfersClear, hitTransfersCompactClear:
		compact := id == hitTransfersCompactClear
		if compact && view.scopeEnded == 0 {
			return true
		}
		for index := len(center.entries) - 1; index >= 0; index-- {
			entry := &center.entries[index]
			if compact && entry.matchesWindowScope(view) && entry.canRemoveFromCompact() || !compact && view.shows(entry) {
				state.dismissTransfer(index)
			}
		}
		if view.unfiltered() || compact && (view.detached == nil || view.windowScope == transferScopeAll) {
			center.historyTrimmed = false
			center.dropReports(func(r *downloadReport) bool { return r.unfinished() == 0 })
		} else if compact || (view.host == nil && view.direction == transferAnyDirection && view.filter == transferFilterAll && view.query == "") {
			center.dropReports(func(r *downloadReport) bool { return r.unfinished() == 0 && r.matchesWindowScope(view) })
		}
		state.describeTransferSummary()
		state.invalidateTransferViews()
		return true
	case hitTransfersCancelAll:
		state.changeTransferQueueFor(view, true)
		return true
	case hitTransfersPauseAll:
		state.changeTransferQueueFor(view, false)
		return true
	}
	if scope, ok := id.In(hitTransfersWindowScope); ok {
		if view.detached != nil && scope >= 0 && scope < int(transferScopeCount) {
			next := transferWindowScope(scope)
			if next != view.windowScope {
				view.windowScope = next
				view.expandedFolder = 0
				view.scroll = 0
				view.details.dismiss()
				if view.host != nil && !slices.ContainsFunc(center.entries, func(e transferEntry) bool {
					return !e.removed && e.matchesWindowScope(view) && sameTransferHost(e.host, view.host)
				}) {
					view.host = nil
				}
				state.describeTransferView(view)
			}
		}
		return true
	}
	if filter, ok := id.In(hitTransfersFilter); ok {
		if filter >= transferFilterAll && filter < transferFilterCount && filter != view.filter {
			view.filter, view.scroll = filter, 0
			view.details.dismiss()
			state.describeTransferView(view)
			if view.detached == nil {
				state.save()
			}
		}
		return true
	}
	if group, ok := id.In(hitTransfersGroup); ok {
		if group > transferFilterAll && group < transferFilterCount {
			section := &view.groups[group]
			section.collapsed = !section.collapsed
			view.details.dismiss()
			view.rebuildRows(center.entries)
		}
		return true
	}
	if entry, ok := id.In(hitTransfersFolderFiles); ok {
		if view.expandedFolder == entry {
			view.expandedFolder = 0
		} else {
			view.expandedFolder = entry
		}
		view.locateFolder(center.entries)
		view.details.dismiss()
		return true
	}
	if entry, ok := id.In(hitTransfersDetails); ok {
		if view.details.pinned == entry {
			view.details.dismiss()
		} else {
			view.details.pinned = entry
		}
		return true
	}
	return state.clickTransferTaskFor(view, id, nil)
}

func (state *State) closeTransferView(view *transferCenterView) {
	state.downloadViewFor(view).reviewing = false
	view.close()
}

func (view *transferCenterView) close() {
	view.open, view.compact = false, false
	view.downloadView.reviewing = false
	view.closeHover()
	view.batch = transferBatch{}
	view.details.dismiss()
}

func (center *transferCenter) close() {
	center.transferCenterView.close()
	center.downloads.reviewing = false
}

// closeHover forgets both a pending open and a visible preview. It is separate
// from close so the preview's close button never closes an unrelated pinned
// center, and opening the full center cannot leave a hover timer behind.
func (view *transferCenterView) closeHover() {
	view.hoverOpen, view.hoverCardHovered, view.hoverLeftAt = false, false, 0
	view.hoverTarget, view.hoverSince = gfx.ID{}, 0
}

// updateTransferHover is paint-driven: the runtime asks for another frame at
// the open or close deadline, so a resting pointer needs no worker or goroutine.
func (state *State) updateTransferHover(canvas *gfx.Canvas) {
	state.updateTransferHoverFor(&state.transfers.transferCenterView, canvas, hitTransferCenter, state.toolbarVisible(toolbarWindow, hitTransferCenter))
}

func (state *State) updateTransferHoverFor(view *transferCenterView, canvas *gfx.Canvas, trigger gfx.ID, visible bool) {
	hovered := canvas.Hovered()
	if hovered != trigger {
		view.hoverSuppressed = false
	}
	if view.open || view.hoverSuppressed || !visible || view.anchor.Width <= 0 || !state.transferCenterAvailableFor(view) ||
		view.detached != nil && (view.detached.detachedInactive || view.detached.transferConflictOpen()) ||
		view.detached == nil && state.transferConflictView() != nil {
		view.closeHover()
		return
	}
	over := hovered == trigger || view.pointerOnHoverCard()
	if over {
		view.hoverLeftAt = 0
		if view.hoverOpen {
			view.hoverTarget, view.hoverSince = gfx.ID{}, 0
			return
		}
		if !canvas.Pressed().IsZero() {
			view.hoverTarget, view.hoverSince = gfx.ID{}, 0
			return
		}
		now := canvas.Now()
		if view.hoverTarget != trigger {
			view.hoverTarget, view.hoverSince = trigger, now
		}
		if wait := transferHoverOpenDelay - (now - view.hoverSince); wait > 0 {
			canvas.RequestFrameIn(wait)
			return
		}
		view.hoverOpen = true
		view.hoverTarget, view.hoverSince = gfx.ID{}, 0
		return
	}
	view.hoverTarget, view.hoverSince = gfx.ID{}, 0
	if !view.hoverOpen {
		return
	}
	now := canvas.Now()
	if !canvas.Pressed().IsZero() {
		view.closeHover()
		return
	}
	if view.hoverLeftAt == 0 {
		view.hoverLeftAt = now + transferHoverCloseDelay
	}
	if wait := view.hoverLeftAt - now; wait > 0 {
		canvas.RequestFrameIn(wait)
		return
	}
	view.closeHover()
}

// pointerOnHoverCard reads the previous paint's front-most hit. Hits are rebuilt
// during Paint, so the hover declaration itself cannot inspect the new card.
func (view *transferCenterView) pointerOnHoverCard() bool {
	return view.hoverOpen && view.hoverCardHovered
}

// recordHoverPointer remembers whether the pointer is on the preview's padding
// or any interactive child. The Popover gives all of them its focus scope; the
// next paint uses this before its own hit list has been rebuilt.
func (view *transferCenterView) recordHoverPointer(canvas *gfx.Canvas) {
	wasOver := view.hoverCardHovered
	view.hoverCardHovered = false
	defer func() {
		if wasOver && !view.hoverCardHovered && view.hoverOpen {
			// The hover decision precedes layout. Recheck once when the
			// pointer leaves so a stationary pointer starts the close timer.
			canvas.RequestFrame()
		}
	}()
	if !view.hoverOpen || canvas.Hovered().IsZero() {
		return
	}
	for _, hit := range canvas.Hits() {
		if hit.ID == canvas.Hovered() && !hit.Block && hit.Scope == hitTransfersScope {
			view.hoverCardHovered = true
			return
		}
	}
}

// Bulk controls apply to the current filters, including tasks in collapsed
// groups. Refresh each affected worker only after walking the current entries.
func (state *State) changeTransferQueue(cancel bool) {
	state.changeTransferQueueFor(&state.transfers.transferCenterView, cancel)
}

func (state *State) changeTransferQueueFor(view *transferCenterView, cancel bool) {
	center := &state.transfers
	resume := !cancel && view.pausable == 0
	var changed map[*sftpView]struct{}
	apply := func(index int) {
		entry := &center.entries[index]
		if !view.shows(entry) || !transferActive(entry.snapshot) || entry.owner == nil || entry.owner.worker == nil {
			return
		}
		worker, id := entry.owner.worker, entry.snapshot.ID
		var ok bool
		switch {
		case cancel:
			ok = worker.CancelTransfer(id)
		case resume:
			ok = worker.Resume(id)
		default:
			ok = worker.Pause(id)
		}
		if ok {
			if changed == nil {
				changed = make(map[*sftpView]struct{})
			}
			changed[entry.owner] = struct{}{}
		}
	}
	if resume {
		// Resume can immediately start a job. Give the older waiting jobs
		// the first chance even when a retry has reused an early record ID.
		for _, index := range view.groups[transferFilterWaiting].members {
			apply(index)
		}
	} else {
		for index := range center.entries {
			apply(index)
		}
	}
	for owner := range changed {
		if owner.worker == nil {
			continue
		}
		state.refreshSFTPTransfers(owner)
		owner.invalidateDetached()
	}
	if len(changed) > 0 {
		state.invalidateTransferViews()
	}
}

func (state *State) clickTransferTask(id gfx.ID, ownerFilter *sftpView) bool {
	return state.clickTransferTaskFor(&state.transfers.transferCenterView, id, ownerFilter)
}

func (state *State) clickTransferTaskFor(view *transferCenterView, id gfx.ID, ownerFilter *sftpView) bool {
	center := &state.transfers
	for index := range center.entries {
		entry := &center.entries[index]
		if item(id) != entry.id || entry.removed || !entry.matchesWindowScope(view) || (ownerFilter != nil && entry.owner != ownerFilter) {
			continue
		}
		if id.Scope() == hitTransfersReveal {
			if transferCanReveal(entry.snapshot) {
				state.revealTransferPathFor(view, entry.snapshot.Destination)
			}
			return true
		}
		if id.Scope() == hitTransfersRemove {
			if transferActive(entry.snapshot) || (view.compact || view.hoverOpen) && !entry.canRemoveFromCompact() {
				return true
			}
			state.dismissTransfer(index)
			state.describeTransferSummary()
			state.invalidateTransferViews()
			return true
		}
		if entry.owner == nil || entry.owner.worker == nil {
			continue
		}
		owner := entry.owner
		worker, snapshot := owner.worker, entry.snapshot
		retrying := false
		switch id.Scope() {
		case hitTransfersCancel:
			worker.CancelTransfer(snapshot.ID)
		case hitTransfersPause:
			if snapshot.State == sftpclient.TransferPaused {
				worker.Resume(snapshot.ID)
			} else {
				worker.Pause(snapshot.ID)
			}
		case hitTransfersRetry:
			retrying = worker.Retry(snapshot.ID, transferRetryPolicy(snapshot))
		case hitTransfersReplace:
			retrying = worker.Retry(snapshot.ID, sftpclient.ExistingReplace)
		case hitTransfersResume:
			retrying = worker.Retry(snapshot.ID, sftpclient.ExistingResume)
		case hitTransfersSkip:
			retrying = worker.Retry(snapshot.ID, sftpclient.ExistingSkip)
		default:
			continue
		}
		if retrying {
			owner.errorText = ""
			if !state.transferDownloadReviewing(view) && view.filter == transferFilterPending {
				view.filter, view.scroll = transferFilterAll, 0
			}
			state.refreshTransferLocalTabs(entry)
		}
		state.refreshSFTPTransfers(owner)
		owner.invalidateDetached()
		state.invalidateTransferViews()
		return true
	}
	return false
}

func (view *transferCenterView) shows(entry *transferEntry) bool {
	return view.matches(entry) && (view.filter == transferFilterAll || view.filter == transferEntryGroup(entry))
}

func (view *transferCenterView) matches(entry *transferEntry) bool {
	return !entry.removed && entry.matchesWindowScope(view) &&
		(view.host == nil || sameTransferHost(view.host, entry.host)) &&
		(view.direction == transferAnyDirection || view.direction == transferDirectionOf(entry.snapshot.Operation)) &&
		(view.query == "" || strings.Contains(entry.searchTitle, view.query))
}

func (state *State) transferCenterAvailableFor(view *transferCenterView) bool {
	if view != nil && view.detached != nil {
		w := view.detached
		return !w.closed && w.detached && !w.closeConfirm && !w.sudoSFTPOpen && w.externalConflict == 0 && !w.fileProperties.open && w.openDialogTab() == nil && w.openBookmarkTab() == nil
	}
	return state.transferCenterAvailable()
}

func transferDirectionOf(operation sftpclient.Operation) transferDirection {
	switch operation {
	case sftpclient.OperationUpload:
		return transferUpload
	case sftpclient.OperationRemoteCopy, sftpclient.OperationDirectCopy:
		return transferRemoteCopy
	default:
		return transferDownload
	}
}
