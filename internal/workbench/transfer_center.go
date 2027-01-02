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
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

var transferCenterHits = tree.Feature("transfer-center")

func (state *State) nextTransferEntryID() int {
	if state.options.Group != nil {
		for {
			id := state.options.Group.nextTransferEntryID()
			if id > state.transfers.nextID {
				state.transfers.nextID = id
			}
			if !slices.ContainsFunc(state.transfers.entries, func(existing transferEntry) bool { return existing.id == id }) {
				return id
			}
		}
	}
	for {
		state.transfers.nextID++
		id := state.transfers.nextID
		if !slices.ContainsFunc(state.transfers.entries, func(existing transferEntry) bool { return existing.id == id }) {
			return id
		}
	}
}

const (
	transferHoverOpenDelay  = 500 * time.Millisecond
	transferHoverCloseDelay = 250 * time.Millisecond
)

var (
	hitTransferCenter     = tree.ID(transferCenterHits, "toggle")
	hitTransfersHoverCard = tree.ID(transferCenterHits, "hover-card")
	hitTransfersDismiss   = tree.ID(transferCenterHits, "dismiss")
	hitTransfersClose     = tree.ID(transferCenterHits, "close")
	hitTransfersExpand    = tree.ID(transferCenterHits, "expand")
	hitTransfersScope     = tree.ID(transferCenterHits, "scope")
	hitTransfersList      = tree.ID(transferCenterHits, "list")
	hitTransfersClear     = tree.ID(transferCenterHits, "clear")
	hitTransfersCancelAll = tree.ID(transferCenterHits, "cancel-all")
	hitTransfersPauseAll  = tree.ID(transferCenterHits, "pause-all")
	hitTransfersSearch    = tree.ID(transferCenterHits, "search")
	hitTransfersFilter    = tree.Sub(transferCenterHits, tree.Name("filter"))
	hitTransfersGroup     = tree.Sub(transferCenterHits, tree.Name("group"))
	hitTransfersPause     = tree.Sub(transferCenterHits, tree.Name("pause"))
	hitTransfersCancel    = tree.Sub(transferCenterHits, tree.Name("cancel"))
	hitTransfersReveal    = tree.Sub(transferCenterHits, tree.Name("show-location"))
	hitTransfersRemove    = tree.Sub(transferCenterHits, tree.Name("remove"))
	hitTransfersRetry     = tree.Sub(transferCenterHits, tree.Name("retry"))
	hitTransfersReplace   = tree.Sub(transferCenterHits, tree.Name("replace"))
	hitTransfersResume    = tree.Sub(transferCenterHits, tree.Name("resume"))
	hitTransfersSkip      = tree.Sub(transferCenterHits, tree.Name("skip"))
	hitTransfersStatus    = tree.Sub(transferCenterHits, tree.Name("status"))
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

// transferEntry keeps the identity independent of worker-local IDs and tabs.
// A closed connection releases its view; its finished snapshot remains readable.
type transferEntry struct {
	progressMotion                                                 transferMotion
	download                                                       downloadItem
	id                                                             int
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
	// originWindow binds a transfer to the detached dual-pane SFTP workspace
	// that initiated it (nil for main-window side panel, terminal, or docked
	// workspace transfers). Reconnection takeover updates only owner/worker
	// while preserving this originating window pointer.
	originWindow *sftpWindow
	// autoHostDir records the host directory segment generated by
	// sftpDownloadByHostDate so host privacy can mask it in UI display paths
	// without mutating the actual filesystem path.
	autoHostDir string
	// container marks a transfer that reads or writes a container's files, and
	// containerName is the container's, so the row never reads as the host's own
	// filesystem.
	container              bool
	containerName          string
	filenameEncoding       string
	sourceFilenameEncoding string
}

func (entry *transferEntry) displayRemotePath(raw string) string {
	return charset.DecodeFilename(raw, entry.filenameEncoding)
}

func (entry *transferEntry) displaySourcePath(raw string) string {
	switch entry.snapshot.Operation {
	case sftpclient.OperationDownload:
		return entry.displayRemotePath(raw)
	case sftpclient.OperationRemoteCopy, sftpclient.OperationDirectCopy:
		return charset.DecodeFilename(raw, entry.sourceFilenameEncoding)
	default:
		return raw
	}
}

func (entry *transferEntry) displayDestinationPath(raw string) string {
	if entry.snapshot.Operation == sftpclient.OperationDownload {
		return raw
	}
	return entry.displayRemotePath(raw)
}

type transferKey struct {
	view *sftpView
	id   uint64
}

type transferCenter struct {
	progressMotion transferMotion
	downloads      downloadHistory
	historyTrimmed bool

	open          bool
	filter        int
	entries       []transferEntry
	nextID        int
	revision      uint64 // changes when SFTP queues need to refresh their sorted indices
	byTask        map[transferKey]int
	summary       string
	badge         string
	buttonLabel   string
	active, ended int
	failed        int
	pending       int
	completed     int
	canceled      int
	// interrupted counts rows a lost connection stopped, so a view that comes
	// back does not scan the history when there is nothing to continue.
	interrupted int
	hasEntries  bool
	// done and total are the bytes the running transfers have moved and the
	// bytes they announced, summed the way the summary bar draws them. They
	// cannot be added up as fractions across windows, and the icon the desktop
	// shows belongs to all of them. The panel overview describes only running
	// transfers through its own overview value.
	done, total int64
	overview    transferOverview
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
	bodyDraw       func(*ui.DrawContext)
	listWidth      float32
	directionWidth float32
	actionsWidth   float32
	anchor         gfx.Rect
	anchorZone     toolbarDockZone
	scrollSynced   float32
	surface, list  gfx.Rect
	// scroll is the offset the application asked the List for; scrollSynced is
	// the offset the List reported after the last layout.
	scroll float32
	count  int

	compact bool // a newly queued transfer opens the small progress card first

	// The hover preview is independent of the pinned center: it never takes
	// keyboard focus and never changes the full/compact presentation state.
	hoverOpen        bool
	hoverCardHovered bool
	hoverLeftAt      time.Duration
	hoverTarget      gfx.ID
	hoverSince       time.Duration

	compactRows      []int
	compactListState ui.ListState

	host                        *transferHost
	hosts                       []*transferHost
	copyNames                   transferCopyNames
	hostChoices                 []*transferHost // nil (all hosts) followed by hosts
	hostLabel, scopeLabel       string
	cancelLabel, clearLabel     string
	pauseLabel                  string
	retryLabel, conflictLabel   string
	visibleActive, visibleEnded int
	pausable, paused            int
	retryCount, conflictCount   int
	batch                       transferBatch
	// awake says this window already asked the process to stay awake for its
	// running transfers; see keepAwakeForTransfers.
	awake bool
}

type transferOverview struct {
	title, amount, rate, percent string
	fraction                     float32
	paused                       bool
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
func (center *transferCenter) handlers(state *State) {
	if center.rowDecl != nil {
		return
	}
	center.listState.Key = center.keyOf
	center.listState.Name = state.transferRowName
	center.compactListState.Key = center.compactKeyOf
	center.compactListState.Label = center.compactRowTitle
	center.rowDecl = state.declareTransferRow
	center.bodyDraw = state.paintTransferCenterBody
}

// The low keys name section headers; all other keys follow the transfer.
func (center *transferCenter) keyOf(index int) int {
	row, file := center.rowAt(index)
	if file >= 0 {
		return (1 << 29) + file
	}
	if row.entry < 0 {
		return row.group
	}
	return center.entries[row.entry].id + transferFilterCount
}

// compactScrolls reports whether the compact card has more tasks than it shows.
func (center *transferCenter) compactScrolls() bool {
	return len(center.compactRows) > compactTransferVisibleRows
}

func (center *transferCenter) compactKeyOf(index int) int {
	entry := center.compactEntryAt(index)
	if entry == nil {
		return -1 - index
	}
	return entry.id
}

func (center *transferCenter) compactRowTitle(index int) string {
	if entry := center.compactEntryAt(index); entry != nil {
		return entry.title
	}
	return ""
}

func (center *transferCenter) compactEntryAt(index int) *transferEntry {
	if index < 0 || index >= len(center.compactRows) || center.compactRows[index] >= len(center.entries) {
		return nil
	}
	return &center.entries[center.compactRows[index]]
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
	err                    error
	title, failed, missing string
	targetWindow           *sftpWindow
}

// revealLocalPath shows path in the system's file manager. A native reveal can
// wait for the file manager, so it runs away from the window thread and leaves
// its outcome for pumpRevealResults. One reveal is in flight at a time: a second
// request while one runs is dropped.
func (state *State) revealLocalPath(path, title, failed, missing string) {
	state.launchFileManagerForWindow(nil, path, title, failed, missing, state.options.RevealPath)
}

// launchFileManager 在后台启动文件管理器，并复用统一的结果提示。
func (state *State) launchFileManager(path, title, failed, missing string, reveal func(string) error) {
	state.launchFileManagerForWindow(nil, path, title, failed, missing, reveal)
}

func (state *State) launchFileManagerForWindow(target *sftpWindow, path, title, failed, missing string, reveal func(string) error) {
	if state.revealBusy {
		return
	}
	state.revealBusy = true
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
		state.revealResults <- revealResult{err: err, title: title, failed: failed, missing: missing, targetWindow: target}
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
		if target != nil {
			if win := target.detachedWindow.Load(); win != nil && !win.Closed() {
				win.Invalidate()
			}
		}
	}()
}

func (state *State) revealTransferPath(path string) {
	m := state.messages.Transfers
	state.revealLocalPath(path, m.ShowInFolder, m.ShowInFolderFailed, m.ShowInFolderMissing)
}

func (state *State) revealTransferPathForWindow(target *sftpWindow, path string) {
	m := state.messages.Transfers
	state.launchFileManagerForWindow(target, path, m.ShowInFolder, m.ShowInFolderFailed, m.ShowInFolderMissing, state.options.RevealPath)
}

func (state *State) pumpRevealResults() {
	if state.revealResults == nil {
		return
	}
	for {
		select {
		case result := <-state.revealResults:
			state.revealBusy = false
			state.invalidateDetachedSFTPWorkspace()
			if target := result.targetWindow; target != nil && !target.closed && target.detached {
				if result.err != nil {
					detail := result.failed
					if errors.Is(result.err, fs.ErrNotExist) {
						detail = result.missing
					}
					target.notices.show(result.title, detail, components.ToastError)
				}
				target.invalidate()
				continue
			}
			if result.err == nil {
				continue
			}
			detail := result.failed
			if errors.Is(result.err, fs.ErrNotExist) {
				detail = result.missing
			}
			state.showActionFailure(result.title, result.err, detail)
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
	if (view.ownConnection() || sessionOwnFileConnection(session)) && !view.sudo && !session.usesAuxiliaryConnection() {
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
	state.syncQueuedTransfers(view, nil)
}

func (state *State) syncQueuedTransfers(view *sftpView, items map[transferKey]downloadItem) {
	state.syncQueuedTransfersWithOrigin(view, items, nil, nil)
}

func (state *State) syncQueuedTransfersWithOrigin(view *sftpView, items map[transferKey]downloadItem, explicitOrigin *sftpWindow, originTasks map[transferKey]struct{}) {
	center := &state.transfers
	view.transferScan++
	if len(view.transfers) > 0 && center.byTask == nil {
		center.byTask = make(map[transferKey]int)
	}
	changed := false
	var affectedDetached map[*sftpWindow]struct{}
	markDetached := func(w *sftpWindow) {
		if w == nil || w.closed || !w.detached {
			return
		}
		if affectedDetached == nil {
			affectedDetached = make(map[*sftpWindow]struct{}, 1)
		}
		affectedDetached[w] = struct{}{}
	}
	for _, snapshot := range view.transfers {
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
			origin := detachedOriginForView(view)
			if _, ok := originTasks[key]; ok {
				origin = explicitOrigin
			}
			var autoHostDir string
			if view.autoDownloadHosts != nil {
				autoHostDir = view.autoDownloadHosts[snapshot.ID]
				delete(view.autoDownloadHosts, snapshot.ID)
			}
			entry := transferEntry{download: items[key], id: state.nextTransferEntryID(), owner: view, host: view.transferHost, server: view.transferServer, address: view.transferAddress, originWindow: origin, autoHostDir: autoHostDir, filenameEncoding: view.filenameEncoding}
			if view.container {
				entry.container, entry.containerName = true, view.transferServer
			}
			if originCopy, ok := view.remoteCopies[snapshot.ID]; ok {
				entry.sourceServer, entry.sourceAddress = originCopy.server, originCopy.address
				if originCopy.source != nil {
					entry.sourceFilenameEncoding = originCopy.source.filenameEncoding
				}
				if !entry.container && originCopy.source != nil && originCopy.source.container {
					entry.container, entry.containerName = true, originCopy.source.transferServer
				}
			}
			center.entries = append(center.entries, entry)
			index = len(center.entries) - 1
			center.byTask[key] = index
			markDetached(entry.originWindow)
		}
		entry := &center.entries[index]
		entry.seen = view.transferScan
		if entry.removed {
			if view.worker.ForgetTransfer(snapshot.ID) {
				markDetached(entry.originWindow)
				center.drop(index)
				changed = true
			}
			continue
		}
		if entry.snapshot != snapshot {
			entry.snapshot = snapshot
			state.describeTransfer(entry)
			markDetached(entry.originWindow)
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
			markDetached(entry.originWindow)
			changed = true
		}
	}
	state.settleTerminalUploads(view)
	if state.sftpClearCompleted {
		for index := len(center.entries) - 1; index >= 0; index-- {
			entry := &center.entries[index]
			if !entry.removed && entry.owner == view && entry.snapshot.State == sftpclient.TransferCompleted &&
				(entry.snapshot.Operation == sftpclient.OperationUpload || entry.snapshot.Operation == sftpclient.OperationDownload) {
				markDetached(entry.originWindow)
				state.removeTransfer(index)
				changed = true
			}
		}
	}
	if changed {
		state.trimTransferHistory()
		state.describeTransferSummary()
		for w := range affectedDetached {
			w.invalidate()
		}
	}
}

func (state *State) archiveTransfers(view *sftpView) {
	var affectedDetached map[*sftpWindow]struct{}
	for index := range state.transfers.entries {
		entry := &state.transfers.entries[index]
		if entry.owner == view {
			delete(state.transfers.byTask, transferKey{view, entry.snapshot.ID})
			entry.owner = nil
			entry.snapshot.Retryable = false
			entry.conflict = false
			state.releaseRemoteCopySource(view, entry.snapshot.ID)
			state.describeTransfer(entry)
			if w := entry.originWindow; w != nil && !w.closed && w.detached {
				if affectedDetached == nil {
					affectedDetached = make(map[*sftpWindow]struct{}, 1)
				}
				affectedDetached[w] = struct{}{}
			}
		}
	}
	state.describeTransferSummary()
	for w := range affectedDetached {
		w.invalidate()
	}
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
	center := &state.transfers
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
		if center.byTask == nil {
			center.byTask = make(map[transferKey]int)
		}
		center.byTask[transferKey{view, id}] = index
		entry.owner = view
		entry.seen = view.transferScan
		resumed = true
	}
	if resumed {
		state.describeTransferSummary()
		state.invalidateDetachedSFTPWorkspace()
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
	state.invalidateTransferDocks()
}

// Transfer ownership follows a tab between windows, just like its worker and
// notify relay. Keeping a live entry in the old window would leave a stale badge
// and controls that operate on another window's connection.
func (state *State) detachTransfers(view *sftpView, dst []transferEntry) []transferEntry {
	if view == nil {
		return dst
	}
	before := len(dst)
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
	if len(dst) > before {
		state.invalidateTransferDocks()
	}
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
		if entry.id <= 0 || slices.ContainsFunc(center.entries, func(existing transferEntry) bool { return existing.id == entry.id }) {
			entry.id = state.nextTransferEntryID()
		} else if entry.id > center.nextID {
			center.nextID = entry.id
		}
		center.downloads.add(entry.download.report)
		state.describeTransfer(&entry)
		if entry.owner != nil {
			center.byTask[transferKey{entry.owner, entry.snapshot.ID}] = len(center.entries)
		}
		center.entries = append(center.entries, entry)
	}
	state.trimTransferHistory()
	state.describeTransferSummary()
	state.invalidateTransferDocks()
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
	if state.hostPrivacy.addressHidden() && address != "" && transferAddressTitle(name, address) {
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

func (state *State) transferErrorText(entry *transferEntry) string {
	return state.maskAutoHostPath(entry.snapshot.Error, entry.autoHostDir)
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
		entry.title = path.Base(entry.displaySourcePath(snapshot.Source))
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
		entry.outcome += " " + reason
	case snapshot.State == sftpclient.TransferFailed && snapshot.Error != "":
		entry.outcome += " " + state.transferErrorText(entry)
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
	center.trimDownloadReports()
	center.active, center.ended, center.failed, center.completed, center.canceled, center.interrupted = 0, 0, 0, 0, 0, 0
	center.pending = 0
	var rate, done, total, runningDone, runningTotal, pausedDone, pausedTotal int64
	var copyNames transferCopyNames
	running, paused := 0, 0
	knownSize, pausedKnown := true, true
	for _, entry := range center.entries {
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
			switch entry.snapshot.State {
			case sftpclient.TransferRunning:
				running++
				rate += entry.snapshot.BytesPerSecond
				runningDone += entry.snapshot.BytesDone
				runningTotal += entry.snapshot.BytesTotal
				knownSize = knownSize && entry.snapshot.BytesTotal > 0
			case sftpclient.TransferPaused:
				paused++
				// Pause all also pauses queued tasks before they start.
				// Only started tasks contribute to the paused progress.
				if !entry.snapshot.StartedAt.IsZero() {
					pausedDone += entry.snapshot.BytesDone
					pausedTotal += entry.snapshot.BytesTotal
					pausedKnown = pausedKnown && entry.snapshot.BytesTotal > 0
				}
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
	m := state.messages.Transfers
	center.summary = m.Idle
	center.badge = ""
	if center.active > 0 {
		center.badge = strconv.Itoa(center.active)
		if center.active > 99 {
			center.badge = "99+"
		}
		center.summary = fmt.Sprintf(m.SummaryFmt, center.active, formatBytes(rate))
	}
	center.buttonLabel = m.Title
	if center.active > 0 {
		center.buttonLabel += " · " + center.summary
	}
	center.done, center.total = done, total
	overview := transferOverview{title: m.Idle, percent: "—"}
	switch {
	case running > 0:
		overview.title = fmt.Sprintf(m.RunningCountFmt, running)
		overview.rate = fmt.Sprintf(state.messages.Tools.TransferSpeedFmt, formatBytes(rate))
		totalText := "—"
		if knownSize && runningTotal > 0 {
			totalText = formatBytes(runningTotal)
			overview.fraction = min(0.99, max(0, float32(runningDone)/float32(runningTotal)))
			overview.percent = transferPercent(overview.fraction)
		}
		overview.amount = fmt.Sprintf(m.ProgressFmt, formatBytes(runningDone), totalText)
	case paused > 0 && paused == center.active:
		// Every active task is paused: keep the progress on show, mark it in
		// the warning color and say so where the speed would be.
		overview.paused = true
		overview.title = fmt.Sprintf(m.PausedCountFmt, paused)
		overview.rate = m.PausedNow
		totalText := "—"
		if pausedKnown && pausedTotal > 0 {
			totalText = formatBytes(pausedTotal)
			overview.fraction = min(0.99, max(0, float32(pausedDone)/float32(pausedTotal)))
			overview.percent = transferPercent(overview.fraction)
		}
		overview.amount = fmt.Sprintf(m.ProgressFmt, formatBytes(pausedDone), totalText)
	case center.active > 0:
		overview.title = fmt.Sprintf(m.WaitingCountFmt, center.active)
	}
	center.overview = overview
	center.rebuildCompactRows()
	state.describeTransferScope()
	// Every change to a transfer ends here, so this is where the desktop hears
	// about it: the icon it draws stands for the window and for its siblings.
	state.reportTransferProgress()
}

// rebuildCompactRows keeps the corner notice independent of the full center's
// saved filters. Every live record is present; running work leads, then waiting
// and conflicted work, followed by failures and completed history.
func (center *transferCenter) rebuildCompactRows() {
	center.compactRows = center.compactRows[:0]
	for index := range center.entries {
		if !center.entries[index].removed {
			center.compactRows = append(center.compactRows, index)
		}
	}
	slices.SortFunc(center.compactRows, func(a, b int) int {
		left, right := &center.entries[a], &center.entries[b]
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
	if w := entry.originWindow; w != nil && !w.closed && w.detached {
		w.invalidate()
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
	center := &state.transfers
	if view := state.transferConflictView(); view != nil && state.clickTransferConflict(view, id) {
		return true
	}
	if !state.transferCenterAvailable() {
		return false
	}
	if state.clickTransferBulk(id) {
		return true
	}
	switch id {
	case hitTransferCenter:
		wasHover := center.hoverOpen
		center.closeHover()
		center.open = !center.open || wasHover
		if center.open {
			center.compact = false
			state.rebuildTransferCenter()
		} else {
			center.close()
		}
		return true
	case hitTransfersExpand:
		center.closeHover()
		center.open, center.compact = true, false
		state.rebuildTransferCenter()
		return true
	case hitTransfersDismiss, hitTransfersClose:
		if center.open {
			center.close()
		} else {
			center.closeHover()
		}
		return true
	case hitTransfersDetailDismiss:
		center.details.dismiss()
		return true
	case hitDownloadFailures:
		if center.downloads.selected != nil {
			center.details.dismiss()
			center.downloads.review()
		}
		return true
	case hitDownloadBack:
		center.downloads.reviewing = false
		return true
	case hitTransfersClear, hitTransfersCompactClear:
		compact := id == hitTransfersCompactClear
		if compact && center.ended == 0 {
			return true
		}
		for index := len(center.entries) - 1; index >= 0; index-- {
			entry := &center.entries[index]
			if compact && entry.canRemoveFromCompact() || !compact && center.shows(entry) {
				state.dismissTransfer(index)
			}
		}
		if compact || center.unfiltered() {
			center.historyTrimmed = false
			center.dropReports(func(r *downloadReport) bool { return r.unfinished() == 0 })
		}
		state.describeTransferSummary()
		return true
	case hitTransfersCancelAll:
		state.changeTransferQueue(true)
		return true
	case hitTransfersPauseAll:
		state.changeTransferQueue(false)
		return true
	}
	if filter, ok := id.In(hitTransfersFilter); ok {
		if filter >= transferFilterAll && filter < transferFilterCount && filter != center.filter {
			center.filter, center.scroll = filter, 0
			center.details.dismiss()
			state.describeTransferScope()
			state.save()
		}
		return true
	}
	if group, ok := id.In(hitTransfersGroup); ok {
		if group > transferFilterAll && group < transferFilterCount {
			section := &center.groups[group]
			section.collapsed = !section.collapsed
			center.details.dismiss()
			center.rebuildRows()
		}
		return true
	}
	if entry, ok := id.In(hitTransfersFolderFiles); ok {
		if center.expandedFolder == entry {
			center.expandedFolder = 0
		} else {
			center.expandedFolder = entry
		}
		center.locateFolder()
		center.details.dismiss()
		return true
	}
	if entry, ok := id.In(hitTransfersDetails); ok {
		if center.details.pinned == entry {
			center.details.dismiss()
		} else {
			center.details.pinned = entry
		}
		return true
	}
	return state.clickTransferTask(id, nil)
}

func (center *transferCenter) close() {
	center.open, center.compact = false, false
	center.downloads.reviewing = false
	center.closeHover()
	center.batch = transferBatch{}
	center.details.dismiss()
}

// closeHover forgets both a pending open and a visible preview. It is separate
// from close so the preview's close button never closes an unrelated pinned
// center, and opening the full center cannot leave a hover timer behind.
func (center *transferCenter) closeHover() {
	center.hoverOpen, center.hoverCardHovered, center.hoverLeftAt = false, false, 0
	center.hoverTarget, center.hoverSince = gfx.ID{}, 0
}

// updateTransferHover is paint-driven: the runtime asks for another frame at
// the open or close deadline, so a resting pointer needs no worker or goroutine.
func (state *State) updateTransferHover(canvas *gfx.Canvas) {
	center := &state.transfers
	if center.open || state.transferConflictView() != nil || !state.transferCenterAvailable() || !state.toolbarVisible(toolbarWindow, hitTransferCenter) || center.anchor.Width <= 0 {
		center.closeHover()
		return
	}
	hovered := canvas.Hovered()
	over := hovered == hitTransferCenter || center.pointerOnHoverCard()
	if over {
		center.hoverLeftAt = 0
		if center.hoverOpen {
			center.hoverTarget, center.hoverSince = gfx.ID{}, 0
			return
		}
		if !canvas.Pressed().IsZero() {
			center.hoverTarget, center.hoverSince = gfx.ID{}, 0
			return
		}
		now := canvas.Now()
		if center.hoverTarget != hitTransferCenter {
			center.hoverTarget, center.hoverSince = hitTransferCenter, now
		}
		if wait := transferHoverOpenDelay - (now - center.hoverSince); wait > 0 {
			canvas.RequestFrameIn(wait)
			return
		}
		center.hoverOpen = true
		center.hoverTarget, center.hoverSince = gfx.ID{}, 0
		return
	}
	center.hoverTarget, center.hoverSince = gfx.ID{}, 0
	if !center.hoverOpen {
		return
	}
	now := canvas.Now()
	if !canvas.Pressed().IsZero() {
		center.closeHover()
		return
	}
	if center.hoverLeftAt == 0 {
		center.hoverLeftAt = now + transferHoverCloseDelay
	}
	if wait := center.hoverLeftAt - now; wait > 0 {
		canvas.RequestFrameIn(wait)
		return
	}
	center.closeHover()
}

// pointerOnHoverCard reads the previous paint's front-most hit. Hits are rebuilt
// during Paint, so the hover declaration itself cannot inspect the new card.
func (center *transferCenter) pointerOnHoverCard() bool {
	return center.hoverOpen && center.hoverCardHovered
}

// recordHoverPointer remembers whether the pointer is on the preview's padding
// or any interactive child. The Popover gives all of them its focus scope; the
// next paint uses this before its own hit list has been rebuilt.
func (center *transferCenter) recordHoverPointer(canvas *gfx.Canvas) {
	center.hoverCardHovered = false
	if !center.hoverOpen || canvas.Hovered().IsZero() {
		return
	}
	for _, hit := range canvas.Hits() {
		if hit.ID == canvas.Hovered() && !hit.Block && hit.Scope == hitTransfersScope {
			center.hoverCardHovered = true
			return
		}
	}
}

// Bulk controls apply to the current filters, including tasks in collapsed
// groups. Refresh each affected worker only after walking the current entries.
func (state *State) changeTransferQueue(cancel bool) {
	center := &state.transfers
	resume := !cancel && center.pausable == 0
	var changed map[*sftpView]struct{}
	apply := func(index int) {
		entry := &center.entries[index]
		if !center.shows(entry) || !transferActive(entry.snapshot) || entry.owner == nil || entry.owner.worker == nil {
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
		for _, index := range center.groups[transferFilterWaiting].members {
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
}

func (state *State) clickTransferTask(id gfx.ID, view *sftpView) bool {
	center := &state.transfers
	for index := range center.entries {
		entry := &center.entries[index]
		if item(id) != entry.id || (view != nil && entry.owner != view) {
			continue
		}
		if id.Scope() == hitTransfersReveal {
			if transferCanReveal(entry.snapshot) {
				state.revealTransferPath(entry.snapshot.Destination)
			}
			return true
		}
		if id.Scope() == hitTransfersRemove {
			if transferActive(entry.snapshot) || (center.compact || center.hoverOpen) && !entry.canRemoveFromCompact() {
				return true
			}
			state.dismissTransfer(index)
			state.describeTransferSummary()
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
			if !center.downloads.reviewing && center.filter == transferFilterPending {
				center.filter, center.scroll = transferFilterAll, 0
			}
			if owner.detached != nil && snapshot.Operation == sftpclient.OperationDownload {
				for _, tab := range owner.detached.allTabs() {
					if tab.isLocal() {
						tab.localRefresh = true
					}
				}
			}
		}
		state.refreshSFTPTransfers(owner)
		owner.invalidateDetached()
		return true
	}
	return id.Scope() == transferCenterHits
}

func (center *transferCenter) shows(entry *transferEntry) bool {
	return center.matches(entry) && (center.filter == transferFilterAll || center.filter == transferEntryGroup(entry))
}

func (center *transferCenter) matches(entry *transferEntry) bool {
	return !entry.removed && (center.host == nil || sameTransferHost(center.host, entry.host)) &&
		(center.direction == transferAnyDirection || center.direction == transferDirectionOf(entry.snapshot.Operation)) &&
		(center.query == "" || strings.Contains(entry.searchTitle, center.query))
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
