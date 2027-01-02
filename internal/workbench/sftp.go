package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"motty/internal/remotetools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/pkg/sftp"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

type sftpCrumb struct {
	label string
	path  string
}

type sftpRow struct {
	entry                sftpclient.Entry
	sortName             string
	sizeKnown            bool // directory size was calculated; ignored for non-directories
	selected             bool
	label                string                       // decoded name, when different from the entry
	columns              *[sftpColumnCount - 1]string // formatted metadata for displayed entries
	icon                 *gfx.Icon                    // the file-type glyph, chosen when the listing arrives
	mono                 bool                         // the glyph has no colors of its own and is tinted
	appIcon              *fileIconSlot                // the system's icon for a local application bundle, once it has answered
	typeIcon             *fileIconSlot                // the system's icon for this file type, shared by every row with the extension
	hidden               bool
	widths               sftpRowWidths // measured labels survive filtering and sorting
	matchStart, matchEnd int           // byte range highlighted by the current folder filter
	// where is the folder a search result is in, relative to where the search
	// began; "" for a row of the folder itself.
	where string
}

type sftpDialogKind uint8

const (
	sftpDialogNone sftpDialogKind = iota
	sftpDialogCreateDirectory
	sftpDialogCreateFile
	sftpDialogMove
	sftpDialogPickFolder
	sftpDialogDelete
	sftpDialogDeleteForce
	sftpDialogChmod
	sftpDialogChown
	sftpDialogSymlink
	sftpDialogExtract
	sftpDialogCompress
	sftpDialogBrowseCreateDirectory
	sftpDialogDownloadConflict
)

// sftpDialogShowsField reports whether the dialog edits a field: a folder, a
// name, a destination, an octal mode, an owner and a group, or a link.
func sftpDialogShowsField(kind sftpDialogKind) bool {
	switch kind {
	case sftpDialogCreateDirectory, sftpDialogCreateFile, sftpDialogMove, sftpDialogChmod,
		sftpDialogChown, sftpDialogSymlink, sftpDialogExtract, sftpDialogCompress:
		return true
	}
	return false
}

// sftpDeleteMethod is the choice the confirmation offers. Normal stops at the
// first failure; force is the panel's forced removal: it keeps going and treats
// an entry that is already gone as deleted.
type sftpDeleteMethod uint8

const (
	sftpDeleteNormal sftpDeleteMethod = iota
	sftpDeleteForce
)

var sftpDeleteMethods = [...]sftpDeleteMethod{sftpDeleteNormal, sftpDeleteForce}

// sftpFolder is a folder on show: where it is, its rows and the user's place in
// them. The panel has one for the server and one for this computer.
type sftpFolder struct {
	history          sftpHistory
	navigation       sftpNavigation
	path             string
	filenameEncoding string
	allRows          []sftpRow
	rowOrder         []int // indexes into allRows in display order
	orderedBy        sftpWindowSort
	visibleAt        []int      // display position by listing index, -1 when filtered out
	rows             []*sftpRow // visible permutation of allRows, never a copy
	columnFit        sftpColumnFit
	crumbs           []sftpCrumb
	selected         int
	anchor           int // where a Shift-click range starts: the row last chosen without Shift
	first            int
	visibleRows      int     // rows the last paint had room for
	wheel            float32 // wheel travel not yet worth a whole row
	scrollOffset     float32
	scrollX          float32
	// The row list is a Viva List: it keeps the scroll offset, the row the
	// keys are on and the multi-selection. selected/anchor/row.selected stay
	// the model the actions read; they are seeded into the List and mirrored
	// back out of it.
	list                ui.ListState
	selection           ui.Selection
	listRowsScope       gfx.Scope      // the identity scope of its row elements, for events
	listNeedsSeed       bool           // the model's selection changed without the List
	listPendingFirst    int            // a row the List should put at its top next paint, or -1
	listHeight          float32        // the list's height in the last paint
	crumbBoxes          []sftpCrumbBox // ancestor breadcrumb boxes in the last paint
	listScroll          *ui.ScrollState
	listReady           bool
	pathField           sftpPathField
	filterEditor        text.Editor
	filterInput         app.TextInput
	filterUI            ui.Field
	filterUIBound       bool
	filterReady         bool
	filterOpen          bool
	filterMode          sftpFilterMode
	filterMatchCase     bool
	filterError         string // why the regular expression could not be compiled
	showHidden          bool
	revealedHidden      string // one explicitly revealed hidden entry in this folder
	pathEditing         bool
	headerMenuOpen      bool
	displaySettingsOpen bool
	uploadMenu          bool
	// menuWindow is the window view a docked panel's More menu is declared
	// through: the page owns the menu, but its rows and actions are the
	// window's. Made when the menu first opens.
	menuWindow    *sftpWindow
	sortOrder     sftpWindowSort
	localCoverage localListingCoverage
	coverageLabel string // bounded scope, formatted when a listing/filter changes
	coverageText  string // full semantic warning, independent of ordinary feedback
	coverageEmpty string
	hiddenMatch   bool // the query matches rows this folder hides
	// deep widens the filter to the folders below this one; search is the
	// reading of them, and searchShown says the list shows its results rather
	// than rows (see sftp_search.go). reveal is the entry to select in the
	// folder the next navigation lands in.
	deep           bool
	search         *sftpSearch
	searchShown    bool
	reveal         sftpReveal
	cancelSize     context.CancelFunc
	pendingSizes   map[string]sftpSizeResult
	sizeOrderDirty bool
}

// A count records what the action reported, not what is selected or visible
// when the panel next paints. A composed summary keeps its counts in the same
// way, so the current catalog can format it on every paint. Plain feedback
// (including system errors) is literal.
type sftpStatus struct {
	text  string
	kind  sftpCountKind
	count int
	// total is the second count of a filter or search summary; shown, failed,
	// truncated and detail are the other search facts the summary reports.
	total     int
	shown     int
	failed    int
	truncated bool
	detail    string
}

type sftpCountKind uint8

const (
	sftpItems sftpCountKind = iota + 1
	sftpSCPItems
	sftpContainerItems
	sftpFilterCount
	sftpSearchMatches
	sftpSearchScanning
	sftpSearchUnavailable
)

type sftpView struct {
	conflictPrompt    transferBatch
	conflictAuto      map[uint64]transferAutoDecision
	autoDownloadHosts map[uint64]string
	uploadBatchSeq    uint64
	uploadBatches     map[uint64]uploadBatchRef

	detached  *sftpWindow  // optional dual-pane workspace owner; transport/navigation stay per view
	paneTab   *sftpPaneTab // owning sub-tab inside the dual-pane workspace
	worker    *sftpclient.Worker
	openFiles func() (sftpclient.Remote, error) // the server's files again, outside the worker's queue; nil when unavailable
	// shared is the one subsystem this panel's documents read through (see
	// sftpclient.Shared): a window with eight documents holds one SSH channel,
	// not eight, on servers that bound the sessions one connection may carry.
	shared *sftpclient.Shared
	// transport is the SSH connection this panel's worker opens files on: the
	// session's own or, when the server refused another channel there, the
	// panel's separate connection (see sftp_connection.go).
	transport *filesTransport
	// dedicated is the panel's separate connection while it is being made and
	// once it carries the files.
	dedicated                       *sftpDedicated
	sudo                            bool
	sudoPassword                    string // held only while sudo is on, for privileged archive commands
	transferScan                    uint64
	transferHost                    *transferHost
	transferServer, transferAddress string
	// sftpFolder is the server's folder; lfolder is this computer's, shown
	// instead of it while local is set.
	sftpFolder
	lfolder           sftpFolder
	container         bool // this view browses files inside a container, not its host
	local             bool
	localOnly         bool   // a local terminal's panel: no server, no worker, no other side to switch to
	startupLocal      string // the host's local startup folder, used when this view first lists its local side
	localSeq          uint64 // the latest local listing; an older answer is dropped
	remoteSeq         uint64 // the latest remote listing prepared; older work is dropped
	navigationID      uint64
	waitingID         uint64
	waitingNavigation sftpNavigation
	preparingID       uint64
	acceptedListID    uint64
	preparingPath     string // the large listing whose rows are being prepared
	// refreshAfterListing names the folder to read again once the foreground
	// listing that started before a save lands.
	refreshAfterListing string
	followUpPath        string // a follow-up that arrived before those rows were ready
	followUpEntries     []sftpclient.Entry
	followSeq           uint64 // the terminal folder report this panel last took
	followBaseSeq       uint64 // the report whose arrival set followBase
	followBase          string // the folder this panel showed when that report arrived
	followPending       string // the folder that report's panel was already heading for
	initialListDefault  bool
	initialListPath     string
	reverifyPending     bool
	busy                bool
	localBusy           bool // a local mutation or archive is using the disk
	approximate         bool // the listing came from `ls` over SCP
	operation           sftpclient.Operation
	editCopyEditor      fileEditor
	status              sftpStatus
	countCache          sftpCountCache
	// listingStatus is the listing message status still holds, so a completed
	// listing can retire it without dropping the feedback that replaced it.
	listingStatus      string
	localListingStatus bool // the shared listing message belongs to a pending local read
	errorText          string
	refreshStatus      sftpStatus
	dialog             sftpDialogKind
	rename             *sftpInlineRename
	dialogEditor       text.Editor
	dialogEditor2      text.Editor
	textInput          app.TextInput

	// rereadStatus is what refreshStatus is for a listing, for a re-read of the
	// shown folder: the message it leaves on the status line when it lands.
	// rereadStatusID names that re-read.
	rereadStatus   sftpStatus
	rereadStatusID uint64

	// dialogRows and dialogTexts are the dialog's page fields, the texts bound to the editors above.
	dialogRows  [2]ui.FormFieldState
	dialogTexts [2]ui.Field
	dialogBound bool
	// chownRows and chownTexts are the ownership dialog's two fields over the
	// editors its suggestions fill.
	chownRows  [2]ui.FormFieldState
	chownTexts [2]ui.Field
	chownBound [2]bool
	// dialogFieldLabel is the field title the open dialog's body declares. The
	// footer's labels are kept so the dialog can stand beside an application
	// modal without sharing the window's footer scratch. The boxes are where
	// that body laid out the first and second fields.
	dialogFieldLabel    string
	dialogCancelLabel   string
	dialogSubmitLabel   string
	dialogSubmitVariant components.ButtonVariant
	dialogFirst         ui.Box
	dialogSecond        ui.Box
	dialogChmod         [9]ui.Box
	picker              sftpFolderPicker
	// chownFieldWidth is the width the ownership dialog's fields were laid out
	// at, read after the layout that placed them, so its suggestion panel is as
	// wide as the field it hangs from. fieldWidthDraw is the hook that reads it.
	chownFieldWidth float32
	fieldWidthDraw  func(*ui.DrawContext)
	// dialogViewport is the room the owning window gives the open dialog.
	dialogViewport gfx.Rect
	ownership      sftpOwnershipUI
	bookmarksOpen  bool
	places         sftpPlaceMenu
	// bookmark is the favorite editor: the docked panel, a detached window and
	// a file tab all open it for the view's folders.
	bookmark sftpBookmarkEditor
	dropping bool // files are being dragged over the panel
	dropRow  int  // the folder row they are over, or -1
	// columnDragging and columnDrag are the divider of this panel the pointer
	// holds; columnFitPending asks the next paint to fit that divider's left
	// column to its content after a double click.
	columnDragging        bool
	columnDrag            int
	columnFitPending      bool
	columnFitDivider      int
	details               sftpDetails
	extracting            bool
	compression           *sftpCompression
	archiveSequence       uint64
	archiveDirectory      string
	archiveResults        chan archiveResult
	editorResults         chan editorResult
	cancelExtract         context.CancelFunc
	dialogEntry           sftpclient.Entry
	linkSourcePath        string
	dialogEntries         []sftpclient.Entry
	chmodRecursive        bool
	acl                   *nfsACLDialog
	extractIntoCurrent    bool
	compressFormat        string // the choice control mirrors the archive name
	deleteMethod          sftpDeleteMethod
	deleteRemaining       []sftpclient.Entry
	deleteCompleted       int
	deleteRemoved         []string // names the results confirmed removed, for the row drop
	deleteForce           bool
	deleteTotal           int
	deleteDone            int
	deleteRemovedItems    int
	deleteFailed          int
	deleteFailedItems     int
	deleteFirstFailure    string
	deleteDir             string             // the folder a remote deletion's entries were chosen in
	deleteStatus          string             // which of them it is deleting; the panel stays free meanwhile
	deleteCanceled        bool               // the user canceled the deletion: no further entry is queued
	settleAfterDelete     []sftpDeleteSettle // deletions that ended while the panel was busy
	dialogError           string
	dialogErrorSelection  ui.TextSelectionState // what the user selected of dialogError, to copy it
	moveAfterRename       bool
	keepRenameSelection   bool
	moveTargetDir         string
	panelDrag             sftpPanelDrag
	marquee               sftpMarquee
	deferredPanelListings [2]func()
	transfers             []sftpclient.TransferSnapshot
	refreshAfterTransfers bool
	transferTargetDirs    []string
	// remoteCopies names the source of each server-to-server copy this view
	// owns, so the transfer center can describe both ends.
	remoteCopies map[uint64]remoteCopyOrigin
	// outgoingCopies are the server-to-server copies reading from this view, by
	// the view that owns each task. They keep this connection open and are what
	// closing this view cancels.
	outgoingCopies []remoteCopyLink

	// listings remembers the folders already read, oldest first, so going back
	// up or into a folder seen before shows at once; prefetching holds folders
	// being read ahead of a click and waiting the one the user already asked for.
	listings     []sftpListing
	listingBytes int // approximate bytes held by listings
	// listingLimitBytes overrides maxSFTPListingBytes in tests.
	listingLimitBytes     int
	prefetching           map[string]uint64
	waiting               string
	pathRequest           string // the directory submitted through the path input, awaiting its listing
	abandonedPath         string // a path request the user canceled while it was in flight
	restorePath           string
	terminalPath          string // an explicit navigation, never a shell report or background refresh
	terminalPromptVersion uint64
	terminalScreenVersion uint64 // plain-shell locate must keep the same visible prompt during the read
	terminalSyncSkipped   bool
	terminalLocate        bool // one explicit toolbar request, independent of automatic following

	// downloadPending is the download the conflict dialog is asking about, and
	// the two fields describe the first destination already on disk.
	downloadPending       []sftpDownloadRequest
	downloadConflictName  string
	downloadConflictCount int

	// revealed is what the latest reveal came to, until settleReveal reads it.
	revealed sftpRevealed
}

// sftpListing is one folder as it was last read.
type sftpListing struct {
	path    string
	entries []sftpclient.Entry
	bytes   int
}

const (
	maxSFTPListings       = 16       // folders remembered per panel
	maxSFTPListingEntries = 20000    // a larger folder is not worth the memory
	maxSFTPListingBytes   = 32 << 20 // the whole cache, in approximate entry bytes
	// sftpPrepInlineEntries is where preparing a remote listing's rows moves off
	// the window thread. Each row formats a size, a local time and a file icon;
	// a few hundred rows are not worth a goroutine and a frame of latency.
	sftpPrepInlineEntries = 512
)

func (state *State) openSFTP(session *Session) {
	if session != nil && session.host.isWSL() && session.wslDistro() == "" {
		return // no distribution to browse until it resolves on launch
	}
	saved := savedHistoryFor(session)
	if session != nil && session.isLocal() {
		if session.files != nil {
			if session.files.container && session.files.worker == nil && session.filesContainer != nil && session.filesContainer.view == session.files {
				state.startSessionContainerWorker(session, session.filesContainer)
				if session.files.worker != nil {
					if session.files.path != "" {
						state.refreshSFTPDirectory(session.files, session.files.path)
					} else {
						state.listSFTP(session.files, "/")
					}
				}
			}
			return
		}
		// Start directly in the shell's container without listing the host.
		// Consume the target once so an explicit return to host files sticks.
		if target := session.initialContainer; target != nil {
			session.initialContainer = nil
			if target.engine.program != "" && remotetools.ValidContainerFileID(target.id) && !session.sudoCommands && state.sessionContainerSupported(session) {
				state.openSessionContainer(session, target)
				return
			}
		}
		view := &sftpView{local: true, localOnly: true}
		view.lfolder.showHidden = state.sftpLocalShowHidden
		view.adoptHistory(saved)
		view.selected, view.lfolder.selected = -1, -1
		session.files = view
		start := saved[0].path
		if start == "" || session.term != nil && session.term.followPath != "" {
			start = state.localPanelStart(session)
		}
		state.listLocal(view, start)
		return
	}
	if session != nil && session.host.Protocol == protocolADB && session.conn != nil && session.phase == sshconn.PhaseConnected {
		if session.files == nil {
			view := &sftpView{busy: true, operation: sftpclient.OperationList, approximate: true}
			view.adoptHistory(saved)
			view.startListingStatus(state.messages.SFTPLoading)
			view.sftpFolder.showHidden = state.sftpShowHidden
			view.lfolder.showHidden = state.sftpLocalShowHidden
			view.transferServer, view.transferAddress = session.Title, session.Address
			view.transferHost = transferHostFor(session)
			view.selected, view.lfolder.selected = -1, -1
			view.openFiles = session.conn.OpenSFTP
			view.worker = sftpclient.NewWorker(view.openFiles, state.notifyFor(session))
			session.files = view
			adbStart := state.adbSFTPStart(session, saved[1].path)
			if adbStart == "" {
				state.listSFTP(view, "")
			} else {
				state.listSFTP(view, adbStart)
			}
			return
		}
		if session.files.worker == nil {
			// The view keeps the file connection it settled on, which is one of its
			// own when the host refused files on the session's transport.
			session.files.resetSharedFiles()
			session.files.attachFilesTransport(session.files.fileConnection(session), session.host.Transfer, state.notifyFor(session))
			if session.files.path != "" {
				state.refreshSFTPDirectory(session.files, session.files.path)
			}
		}
		return
	}
	if session == nil || !session.hasServer() || session.conn == nil || session.phase != sshconn.PhaseConnected {
		return
	}
	if session.files != nil {
		adoptSessionDedicated(session, session.files)
		if session.files.container {
			if view := session.files; view.ownConnection() && view.dedicated.conn.Status().Phase != sshconn.PhaseConnected {
				// The connection the panel kept while hidden has ended. Reopen
				// the same container on a new dedicated connection: falling
				// through would list the host, because the first-open target
				// was already consumed.
				var target *sftpContainerTarget
				path := view.path
				if path == "" {
					path = view.sftpFolder.path
				}
				if location := session.filesContainer; location != nil {
					target = &sftpContainerTarget{id: location.id, name: location.name, engine: location.engine}
				} else if location := sessionContainerLocation(session, view); location != nil {
					target = &sftpContainerTarget{id: location.id, name: location.name, engine: location.engine}
				}
				state.closeSFTP(session)
				if target != nil && target.engine.program != "" && remotetools.ValidContainerFileID(target.id) && !session.sudoCommands && state.sessionContainerSupported(session) {
					state.openSessionContainer(session, target)
					if session.files != nil && path != "" {
						session.files.restorePath = path
						if session.files.worker != nil && session.files.sftpFolder.path != path {
							state.listSFTP(session.files, path)
						}
					}
					return
				}
			} else if session.files.worker == nil && session.filesContainer != nil && session.filesContainer.view == session.files {
				state.startSessionContainerWorker(session, session.filesContainer)
				if session.files.worker != nil {
					if session.files.path != "" {
						state.refreshSFTPDirectory(session.files, session.files.path)
					} else {
						state.listSFTP(session.files, "/")
					}
				}
				return
			} else {
				return
			}
		} else if view := session.files; view.ownConnection() && view.dedicated.conn.Status().Phase != sshconn.PhaseConnected {
			// The connection the panel kept while hidden has ended. Drop the
			// view and open the panel again below: the server refused the
			// session's transport, so the panel dials a new connection of its
			// own, as the first open did.
			state.closeSFTP(session)
		} else {
			if session.files.worker == nil {
				session.files.resetSharedFiles()
				session.files.attachFilesTransport(session.files.fileConnection(session), session.host.Transfer, state.notifyFor(session))
				session.files.adoptSFTPFilenameEncoding(session.host.Encoding)
				state.configureSFTPWorker(session.files)
				state.rebindSharedFiles(session.files)
				// The folders the panel listed while it was away are still on
				// screen; read the shown one again in the background so the rows
				// catch up without taking the listing off screen.
				if !session.files.local && session.files.path != "" {
					state.refreshSFTPDirectory(session.files, session.files.path)
				}
			}
			return
		}
	}
	// Start directly in the shell's container without listing the host.
	// Consume the target once so an explicit return to host files sticks.
	if target := session.initialContainer; target != nil {
		session.initialContainer = nil
		if target.engine.program != "" && remotetools.ValidContainerFileID(target.id) && !session.sudoCommands && state.sessionContainerSupported(session) {
			state.openSessionContainer(session, target)
			return
		}
	}
	if saved[1].unverifiedEndpoint != nil && saved[1].unverifiedEndpoint.NeedsReverify(true) {
		saved[1] = sftpSavedHistory{}
		session.fileHistory[1] = sftpSavedHistory{}
	}
	view := &sftpView{busy: true, operation: sftpclient.OperationList}
	view.adoptHistory(saved)
	view.startListingStatus(state.messages.SFTPLoading)
	view.sftpFolder.showHidden = state.sftpShowHidden
	view.lfolder.showHidden = state.sftpLocalShowHidden
	view.transferServer, view.transferAddress = session.Title, session.Address
	view.transferHost = transferHostFor(session)
	view.selected, view.lfolder.selected = -1, -1
	adoptSessionDedicated(session, view)
	connection := session.conn
	if view.ownConnection() {
		connection = view.dedicated.conn
	}
	view.attachFilesTransport(connection, session.host.Transfer, state.notifyFor(session))
	view.adoptSFTPFilenameEncoding(session.host.Encoding)
	state.configureSFTPWorker(view)
	session.files = view
	if session.term != nil {
		if cwd, ok := session.terminalFileDirectory(); ok {
			state.terminalDirectory(session.ID, cwd)
		}
	}
	view.restorePath = saved[1].path
	host := session.host
	view.startupLocal = localStartupFolder(host)
	if view.startupLocal == "" && saved[0].path == "" {
		view.startupLocal = state.lastSFTPLocalDir(host, session.Address)
	}
	_, remoteStart := hostStartupFolders(host)
	fallback := saved[1].path
	startPath := remoteStart
	useStartup := remoteStart != ""
	if !useStartup && fallback == "" {
		// Only override a host-wide restore. Without one, list the default
		// home first so a prompt reporting that same folder preserves
		// endpoint re-verification. Normal following handles a later cd.
		if lastRemote := state.lastSFTPRemoteDir(host, session.Address); lastRemote != "" {
			startPath = lastRemote
			if cwd, ok := state.followedTerminalDirectory(session); ok {
				startPath = cwd
			}
			useStartup = true
		}
	}
	if view.dedicated != nil && !view.dedicated.ready {
		view.busy, view.operation = true, sftpclient.OperationList
		view.status = sftpStatus{text: state.messages.SFTPDedicatedConnecting}
		return
	}
	if session.fileConnectionSeparate && !view.ownConnection() {
		// This server already refused a channel on the terminal transport:
		// opening the files the same way would fail the same way, so the panel
		// connects for itself from the start.
		path := fallback
		if useStartup {
			path = startPath
		}
		state.startFileConnection(session, view, path, useStartup, fallback)
		return
	}
	if useStartup {
		state.listSFTPStartup(view, startPath, fallback)
	} else {
		state.listSFTP(view, fallback)
	}
	if !view.busy {
		view.busy = false
		view.errorText = state.messages.SFTPUnavailable
	}
}

// adbSFTPStart is the folder an ADB file panel opens in: the directory the
// device shell reported, else the panel's remembered path.
func (state *State) adbSFTPStart(session *Session, fallback string) string {
	if state.sftpFollowOff || session == nil || session.term == nil {
		return fallback
	}
	if validSyncDirectory(session.term.reportedDirectory.Path) {
		return session.term.reportedDirectory.Path
	}
	return fallback
}

func (state *State) closeSFTP(session *Session) {
	if session == nil {
		return
	}
	views := sessionSFTPViews(session)
	if len(views) == 0 {
		return
	}
	host := session.filesHost
	if host == nil && session.files != nil && !session.files.container {
		host = session.files
	}
	if host != nil {
		var endpoint sftpclient.EndpointVerifier
		if host.worker != nil {
			endpoint = host.worker.LastEndpoint()
		}
		for side, saved := range host.saveHistory() {
			if saved.path != "" {
				saved.endpoint = session.Address
				if side == 1 && host.initialListDefault && sameDirectoryTreePath(false, saved.path, host.initialListPath) {
					saved.unverifiedEndpoint = endpoint
				}
				session.fileHistory[side] = saved
			}
		}
	}
	if state.modal == modalFileProperties && session.ID == state.activeSessionID {
		state.clickFileProperties(hitFilePropertiesClose)
	}
	if state.panelContainerMenu.open && state.panelContainerMenu.sessionID == session.ID {
		state.closePanelContainerMenu()
	}
	for _, view := range views {
		view.localSeq++
		view.remoteSeq++
		view.navigation, view.lfolder.navigation = sftpNavigation{}, sftpNavigation{}
		stopSFTPSearch(&view.sftpFolder)
		stopSFTPSearch(&view.lfolder)
		view.sftpFolder.stopSizeCalculation()
		view.lfolder.stopSizeCalculation()
		state.cancelRemoteCopiesFrom(view)
		view.resetACL()
		if view.cancelExtract != nil {
			view.cancelExtract()
		}
		if view.worker != nil {
			// The connection is what is going away. An upload or download that was
			// under way keeps its partial file and its row, and a worker opened for
			// this host again continues it (ADR 0028); only a transfer the user
			// ended stays canceled.
			state.abandonSFTPDelete(view, false)
			view.worker.Interrupt()
			view.worker.Close()
			state.refreshSFTPTransfers(view)
			state.archiveTransfers(view)
		}
		if view.sudo {
			state.forgetSFTPDocumentAccess(view)
		}
		state.stopFileConnection(view)
		view.openFiles = nil
		view.setSudo("", false)
		state.forgetTerminalUploads(view)
	}
	session.files = nil
	session.filesHost = nil
	session.filesContainer = nil
	session.filesContainers = nil
}

// acquireFiles is the opener a document window's worker uses: a lease on the
// subsystem every document of this panel shares, opened on first use. The pool
// is created against openFiles at the moment the first document opens, so it
// follows the transport the panel is using then.
func (view *sftpView) acquireFiles() func() (sftpclient.Remote, error) {
	if view.shared == nil {
		view.shared = sftpclient.NewShared(view.worker, view.openFiles)
	}
	return view.shared.Acquire
}

// resetSharedFiles drops the subsystem the documents share. A caller that
// replaces openFiles with one on another transport or privilege calls it so the
// next document opens where the panel now reads, never on the connection it
// left.
func (view *sftpView) resetSharedFiles() {
	shared := view.shared
	view.shared = nil
	if shared != nil {
		_ = shared.Close()
	}
}

// filesPanelShown reports whether the file panel is open in the active
// workspace (or the currently active detached Files window).
func (state *State) filesPanelShown() bool {
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == sidePanelFiles && !w.closed {
		return true
	}
	context, _ := state.deck.Context(state.activePanelWorkspace())
	return context.Open && context.Kind == layoutcore.ContextSFTP
}

// showFilesPanel opens the file panel and its view. It does nothing when the
// view is already there, so callers that merely need the panel open can call it
// without toggling the panel shut.
func (state *State) showFilesPanel(session *Session) {
	workspace := state.deck.ActiveWorkspace()
	context, _ := state.deck.Context(workspace)
	if !context.Open && session != nil && session.files != nil && session.files.localOnly &&
		state.canRefreshShownLocalFiles(session, session.files) {
		_ = state.refreshLocalDirectory(session.files)
	}
	context.Kind = layoutcore.ContextSFTP
	context.Open = true
	if state.sftpPanelWidth > 0 && (context.Width <= 0 || context.Width == layoutcore.DefaultContextWidth) {
		context.Width = state.sftpPanelWidth
	}
	_ = state.deck.SetContext(workspace, context)
	state.openSFTP(session)
	sid := state.activeSessionID
	if session != nil {
		sid = session.ID
	}
	if state.sidePanelDetachedForSession(sidePanelFiles, sid) || state.moduleDefaultDetached(moduleFilesPanel) {
		state.detachSidePanelForSessionAt(sidePanelFiles, sid, nil)
	} else {
		// The files panel takes room from the same dock as the assistant and the
		// monitor; when the three no longer fit side by side, the assistant yields.
		state.reconcileWorkspacePanels(state.viewport, sidePanelFiles)
	}
	state.fitWorkspaceTerminals(workspace)
	state.save()
}

// hideFilesPanel closes the file panel and lets an idle connection go.
func (state *State) hideFilesPanel(session *Session) {
	state.closePanelContainerMenu()
	sid := state.activeSessionID
	if session != nil {
		sid = session.ID
	}
	state.closeDetachedSidePanelForSession(sidePanelFiles, sid)
	state.releaseIdleSFTP(session)
	state.collapseFilesPanel()
}

func (state *State) collapseFilesPanel() {
	state.closePanelContainerMenu()
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == sidePanelFiles {
		state.closeDetachedPanelWindow(w)
	} else {
		state.closeDetachedSidePanel(sidePanelFiles)
	}
	workspace := state.activePanelWorkspace()
	context, _ := state.deck.Context(workspace)
	context.Open = false
	_ = state.deck.SetContext(workspace, context)
	state.fitWorkspaceTerminals(workspace)
	state.save()
}

// cancelSFTPOperation cancels whatever the files view is doing, with the status
// the file list and the transfer center report.
func (state *State) cancelSFTPOperation(view *sftpView) {
	if !view.busy {
		// The panel itself is free; what is left to cancel is a remote
		// deletion running beside it.
		state.cancelSFTPDelete(view)
		return
	}
	if view.operation == sftpclient.OperationList && (!view.extracting || view.compression != nil) {
		state.cancelSFTPNavigation(view)
		view.status = sftpStatus{text: state.messages.SFTPCanceled}
		return
	}
	if view.extracting && view.compression == nil && view.cancelExtract != nil {
		view.cancelExtract()
	} else {
		clear(view.prefetching)
		// Cancel drops the subsystem and every request on it, a running
		// deletion's included; its remaining entries must not be queued
		// on the next one.
		if view.deletingRemote() {
			view.deleteCanceled = true
		}
		view.worker.Cancel()
	}
	view.status = sftpStatus{text: state.messages.SFTPCanceling}
}

// sidebarParentDirectory is navigation, not a synthetic file entry. In the
// sidebar it is offered for the folder on show whenever a folder sits above
// it: not inside search results, and not at the server's or a volume's root.
func (view *sftpView) sidebarParentDirectory() string {
	folder := view.active()
	if folder.searching() || folder.path == "" {
		return ""
	}
	if view.local {
		if !filepath.IsAbs(folder.path) {
			return ""
		}
		current := filepath.Clean(folder.path)
		if parent := filepath.Dir(current); parent != current {
			return parent
		}
		return ""
	}
	if !path.IsAbs(folder.path) {
		return ""
	}
	current := path.Clean(folder.path)
	if current == "/" {
		return ""
	}
	return path.Dir(current)
}

func (state *State) activateSFTPParentRow() bool {
	if state.activeSection != sectionTerminal || state.modalBlocksPanel() || (!state.moduleWindows.detachedInput && state.transfers.open) || !state.filesPanelShown() {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil || session.files.busy || session.files.dialogOpen() || session.files.bookmarksOpen {
		return false
	}
	view := session.files
	parent := view.sidebarParentDirectory()
	if parent == "" {
		return false
	}
	if view.local {
		_ = state.navigateLocalDirectory(view, parent)
	} else {
		state.navigateSFTPDirectory(view, parent)
	}
	return true
}

func (state *State) clickSFTP(id gfx.ID) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || state.activeSection != sectionTerminal || state.modalBlocksPanel() {
		return
	}
	if id == hitSFTPOpen {
		// A panel left open by another split or a previous connection must
		// wait for the user to request this gateway's subsystem.
		if session != nil && session.interactiveSFTP && session.files == nil && state.filesPanelShown() {
			state.openSFTP(session)
			return
		}
		if session != nil {
			if w := state.detachedSessionPanel(sidePanelFiles, session.ID); w != nil && w.window != nil && !w.window.Closed() {
				w.window.Show()
				w.window.Invalidate()
				return
			}
		}
		if state.filesPanelShown() {
			if state.workspacePanelHiddenByDrawer(sidePanelFiles, state.viewport) {
				state.preferredDrawerPanel = sidePanelFiles
				state.invalidateWindow()
				return
			}
			state.hideFilesPanel(session)
			return
		}
		state.showFilesPanel(session)
		return
	}
	// The rail and the panel's title row both open the manager; only the control
	// they paint differs.
	if id == hitSFTPDetach || id == hitSFTPDetachPanel {
		state.openSFTPWindow(session)
		return
	}
	if id == hitSFTPClose || id == hitSFTPDrawerClose {
		state.hideFilesPanel(session)
		return
	}
	view := session.files
	if view == nil {
		return
	}
	if id == hitSFTPContainerMenu {
		state.togglePanelContainerMenu(session)
		return
	}
	if state.panelContainerMenu.open && state.panelContainerMenu.sessionID == session.ID {
		if state.clickPanelContainerMenu(session, id) {
			return
		}
		state.closePanelContainerMenu()
	}
	if id == hitSFTPMenuSudo || id == hitSFTPHeaderSudo && !view.local {
		state.toggleSudoSFTP(session, view)
		return
	}
	if view.dialog != sftpDialogNone {
		state.clickSFTPDialog(view, id)
		return
	}
	// The favorite editor the panel's star opened shares the window's hit
	// identities, so the panel routes its buttons to the editor (issue #4302:
	// without this branch the detached panel window's buttons did nothing).
	if view.bookmark.open {
		sftpPlaceBrowser{owner: state, session: session, view: view}.clickBookmarkEditor(id)
		return
	}
	if view.bookmarksOpen {
		sftpPlaceBrowser{owner: state, session: session, view: view}.clickDirectoryPlace(id)
		return
	}
	if id == hitSFTPCopyName {
		if err := state.copySFTPNames(view.active()); err != nil {
			state.showActionError(state.messages.SFTPWindow.Title, err.Error())
		}
		return
	}
	if id == hitSFTPCopyPath {
		if err := state.copySFTPPaths(view.active(), view.local); err != nil {
			state.showActionError(state.messages.SFTPWindow.Title, err.Error())
		}
		return
	}
	if id == hitSFTPCopyCurrentPath {
		state.copySFTPCurrentPath(view)
		return
	}
	if id == hitSFTPMenuAskAI {
		state.aiAskAboutSFTP(session, view)
		return
	}
	if id == hitSFTPCopyFiles {
		if _, err := state.copySFTPSelection(view); err != nil {
			state.showActionError(state.messages.SFTPWindow.Title, err.Error())
		}
		return
	}
	if id == hitSFTPCutFiles {
		state.cutSFTPSelection(view)
		return
	}
	if id == hitSFTPPasteFiles {
		state.pasteSFTPClipboard(view)
		return
	}
	if id == hitSFTPProperties {
		if folder := view.active(); state.openSFTPProperties(folder, view.local) {
			state.calculateSFTPPropertiesSize(view, folder, &state.fileProperties)
		}
		return
	}
	if id == hitSFTPCalculateDirectorySize {
		view.active().headerMenuOpen = false
		state.calculateSFTPDirectorySize(view)
		return
	}
	folder := view.active()
	if folder.headerMenuOpen {
		folder.headerMenuOpen = false
		state.clickSFTPPanelHeaderAction(session, view, id)
		return
	}
	if column, ok := id.In(hitSFTPColumnList); ok && column < int(sftpColumnCount) && state.sftpPanelColumns().enabled(sftpColumnKey(column)) {
		state.toggleSFTPSidebarSort(folder, column)
		return
	}
	if id == hitSFTPHeaderMore || id == hitSFTPUploadMenu {
		folder.displaySettingsOpen = false
		folder.uploadMenu = id == hitSFTPUploadMenu
		folder.headerMenuOpen = true
		return
	}
	if state.clickSFTPFilter(view, id) {
		return
	}
	if view.local && state.clickSFTPLocal(session, view, id) {
		return
	}
	if state.clickSFTPExtra(session, view, id) {
		return
	}
	switch {
	case id == hitSFTPRefresh && !view.busy:
		view.forgetListings() // refresh means: trust nothing remembered
		stopSFTPSearch(&view.sftpFolder)
		target, _ := state.prepareSFTPReverify(view, view.path, true)
		state.listSFTP(view, target)
	case id == hitSFTPUp && !view.busy:
		state.navigateSFTPDirectory(view, path.Dir(view.path))
	case id == hitSFTPCompressedDownload && !view.local && !view.busy:
		if run := state.archiveTransferCommand(session, view); run != nil {
			state.downloadSFTPWith(view, run)
		} else {
			view.errorText = state.messages.SFTPUnavailable
		}
	case id == hitSFTPDownload && !view.busy:
		state.downloadSFTP(view)
	case id == hitSFTPDownloadTo && !view.busy:
		state.downloadSFTPTo(view)
	case (id == hitSFTPCompressedFile || id == hitSFTPCompressedFolder) && !view.local && !view.busy:
		state.pickCompressedUpload(session, view, id == hitSFTPCompressedFolder)
	case id == hitSFTPUpload && !view.busy:
		state.uploadSFTP(view)
	case id == hitSFTPUploadDirectory && !view.busy:
		state.uploadSFTPDirectory(view)
	case id == hitSFTPNewFile && !view.busy:
		state.openSFTPDialog(view, sftpDialogCreateFile)
	case id == hitSFTPNewDirectory && !view.busy:
		state.openSFTPDialog(view, sftpDialogCreateDirectory)
	case id == hitSFTPOpenEntry && !view.busy:
		state.openSelectedSFTP(view)
	case id == hitSFTPExecute && !view.busy:
		state.executeRemoteSFTP(session, view)
	case id == hitSFTPGoToLink && !view.busy:
		if entry, ok := state.selectedSFTPEntry(view); ok && sftpLinkJumpable(entry) {
			state.navigateSFTPDirectory(view, sftpLinkDestination(view.path, entry))
		}
	case id == hitSFTPEditExternal && !view.busy:
		state.startExternalEdit(session, view)
	case id == hitSFTPEditCopy && !view.busy:
		state.startSFTPEditCopy(view)
	case id == hitSFTPRename && !view.busy:
		state.beginSFTPRename(view)
	case id == hitSFTPMove && !view.busy:
		state.openSFTPDialog(view, sftpDialogMove)
	case id == hitSFTPDelete && !view.busy:
		state.openSFTPDialog(view, sftpDialogDelete)
	case id == hitSFTPChmod && !view.busy:
		state.openSFTPDialog(view, sftpDialogChmod)
	case id == hitSFTPChown && !view.busy:
		state.openSFTPDialog(view, sftpDialogChown)
	case id.Scope() == hitSFTPBreadcrumbList && !view.busy:
		index := item(id)
		if index < len(view.crumbs) {
			state.navigateSFTPDirectory(view, view.crumbs[index].path)
		}
	case id.Scope() == hitSFTPEntryList && view.searching():
		state.pressSFTPSearchResult(view, &view.sftpFolder, view.first+item(id), false)
	case id.Scope() == hitSFTPEntryList && !view.busy:
		index := view.first + item(id)
		if index < len(view.rows) {
			view.selected = index
			view.rows[index].selected = !view.rows[index].selected
			view.setItemCountStatus(sftpItems, selectedSFTPCount(view))
			if row := view.rows[index]; row.selected && row.entry.IsDir() {
				// The first click of a double-click: start reading the folder
				// now, so the second finds the work done or under way.
				state.prefetchSFTP(view, path.Join(view.path, row.entry.Name))
			}
			folder.listNeedsSeed = true
		}
	}
}

func (state *State) toggleSFTPSidebarSort(folder *sftpFolder, column int) {
	folder.sortOrder.toggle(column)
	folder.sortRows(folder.sortOrder)
	folder.resetSFTPListToTop()
}

func (state *State) sftpEditor(hit gfx.ID) *text.Editor {
	if state.activeSection != sectionTerminal {
		return nil
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		return nil
	}
	view := session.files
	return view.editorForHit(hit, state.sftpPathVisible(view.active()))
}

func (view *sftpView) editorForHit(hit gfx.ID, pathVisible bool) *text.Editor {
	if hit == hitSFTPInlineRename && view.rename != nil {
		return &view.rename.editor
	}
	if index, ok := view.bookmarkEditorField(hit); ok {
		return &view.bookmark.fields[index]
	}
	folder := view.active()
	if hit == hitSFTPFilter && !view.dialogOpen() && folder.filterOpen {
		return folder.filterInputEditor()
	}
	if hit == hitSFTPPath && pathVisible && !view.dialogOpen() && (view.local || !view.busy) {
		return folder.pathInput()
	}
	if view.acl != nil {
		if hit == hitSFTPDialogField2 && view.acl.edit != nil {
			return &view.dialogEditor2
		}
		return nil
	}
	if hit == hitSFTPDialogField2 && (view.dialog == sftpDialogSymlink || view.dialog == sftpDialogChown) {
		return &view.dialogEditor2
	}
	if hit != hitSFTPDialogField || view.dialog == sftpDialogNone || view.dialog == sftpDialogDelete || view.dialog == sftpDialogDeleteForce || view.dialog == sftpDialogBrowseCreateDirectory || (view.dialog == sftpDialogExtract && view.extractIntoCurrent) {
		return nil
	}
	return &view.dialogEditor
}

func (state *State) selectedSFTPEntry(view *sftpView) (sftpclient.Entry, bool) {
	if selectedSFTPCount(view) != 1 {
		return sftpclient.Entry{}, false
	}
	rows := view.active().rows
	for index := range rows {
		if rows[index].selected {
			return rows[index].entry, true
		}
	}
	return sftpclient.Entry{}, false
}

// active is the folder the panel shows: the server's, or this computer's.
func (view *sftpView) active() *sftpFolder {
	if view.local {
		return &view.lfolder
	}
	return &view.sftpFolder
}

// startListingStatus shows a listing message and remembers it, so the listing
// that replaces it can tell its own message from feedback written meanwhile.
func (view *sftpView) startListingStatus(message string) {
	view.status, view.listingStatus = sftpStatus{text: message}, message
	view.localListingStatus = false
}

// setItemCountStatus reports a folder's count in the embedded panel's status
// line. A detached window shows counts beneath each pane instead, so its shared
// line carries operation feedback and, when idle, the drag hint: a listing only
// retires the message it started with.
func (view *sftpView) setItemCountStatus(kind sftpCountKind, count int) {
	if view.detached == nil {
		view.status = sftpStatus{kind: kind, count: count}
		return
	}
	if view.listingStatus != "" && view.status.text == view.listingStatus {
		view.status = sftpStatus{}
	}
	view.listingStatus = ""
}

func (folder *sftpFolder) hasEntry(name string) bool {
	for _, row := range folder.allRows {
		if row.entry.Name == name {
			return true
		}
	}
	for _, row := range folder.rows {
		if row.entry.Name == name {
			return true
		}
	}
	return false
}

// selectRow applies a press on a row the way a file list does: a plain press
// selects that row alone, Command or Control toggles it among the others, and
// Shift selects every row from the one last chosen to it.
func (folder *sftpFolder) selectRow(index int, modifiers gfx.Modifiers) {
	if index < 0 || index >= len(folder.rows) {
		return
	}
	switch {
	case modifiers&gfx.ModifierShift != 0:
		anchor := min(max(folder.anchor, 0), len(folder.rows)-1)
		from, to := min(anchor, index), max(anchor, index)
		for row := range folder.rows {
			folder.rows[row].selected = row >= from && row <= to
		}
	case modifiers&(gfx.ModifierMeta|gfx.ModifierControl) != 0:
		folder.rows[index].selected = !folder.rows[index].selected
		folder.anchor = index
	default:
		for row := range folder.rows {
			folder.rows[row].selected = row == index
		}
		folder.anchor = index
	}
	folder.selected = index
	folder.listNeedsSeed = true
}

func (folder *sftpFolder) clearSelection() {
	for i := range folder.rows {
		if folder.rows[i].selected {
			folder.rows[i].selected = false
		}
	}
	folder.selected, folder.anchor = -1, -1
	folder.listNeedsSeed = true
}

// prepareSFTPList gives the folder's List the row label and multi-selection it
// needs, once. Label names a row for typeahead and assistive technology.
func (folder *sftpFolder) prepareSFTPList() {
	if folder.listReady {
		return
	}
	folder.listReady = true
	folder.list.Selection = &folder.selection
	folder.list.Label = func(i int) string {
		rows := folder.shownRows()
		if i < 0 || i >= len(rows) {
			return ""
		}
		return rows[i].entry.Name
	}
}

// seedSFTPListChoice makes the List's choice the rows the model marks selected.
// It runs before the List declares its rows, so their Selected state is right
// in the paint that follows a model change.
func (folder *sftpFolder) seedSFTPListChoice() {
	if !folder.listNeedsSeed || folder.list.Selection == nil {
		return
	}
	folder.selection.Clear()
	rows := folder.shownRows()
	for i := range rows {
		if rows[i].selected {
			folder.selection.Add(i)
		}
	}
}

// seedSFTPListCurrent makes the row the keys are on the model's current row. It
// runs after the List has declared its rows, so the row number is current.
func (folder *sftpFolder) seedSFTPListCurrent() {
	if !folder.listNeedsSeed || folder.list.Selection == nil {
		return
	}
	if folder.searching() {
		folder.selected = -1
		if folder.search != nil {
			folder.list.Select(folder.search.selected)
		}
		folder.listNeedsSeed = false
		return
	}
	folder.list.Select(folder.selected)
	folder.listNeedsSeed = false
}

// takeSFTPListChoice mirrors the choice the List delivered into the model the
// actions, status line and transfers read.
func (folder *sftpFolder) takeSFTPListChoice() {
	if folder.list.Selection == nil {
		return
	}
	rows := folder.shownRows()
	for i := range rows {
		selected := folder.list.Selection.Has(i)
		if rows[i].selected != selected {
			rows[i].selected = selected
		}
	}
	index := folder.list.Selected()
	if folder.searching() {
		if folder.search != nil {
			folder.search.selected = index
			folder.selected = -1
		}
		return
	}
	folder.selected = index
}

// listRow is the row of the folder's List an identity names, if it names one.
func (folder *sftpFolder) listRow(id gfx.ID) (int, bool) {
	if folder.listRowsScope.IsZero() || id.Scope() != folder.listRowsScope {
		return 0, false
	}
	index, ok := id.Name().Index()
	if !ok || index < 0 || index >= len(folder.shownRows()) {
		return 0, false
	}
	return index, true
}

// onListRow reports whether id names one of the folder's List rows; unlike
// listRow it does not need the row to still be in the list.
func (folder *sftpFolder) onListRow(id gfx.ID) bool {
	return !folder.listRowsScope.IsZero() && id.Scope() == folder.listRowsScope
}

// onListSurface reports whether id is one of the folder's list as the keyboard
// sees it: a row (the List's own identity, or the scope the rows had before
// it was a List), or the list's background. A press on the background focuses
// it and a marquee drag leaves it there, so list keys accept it like a row.
func (folder *sftpFolder) onListSurface(id gfx.ID) bool {
	return folder.onListRow(id) || id.Scope() == hitSFTPEntryList || id == hitSFTPListBackground
}

// onSFTPListRow is onListRow for the active session's folder.
func (state *State) onSFTPListRow(id gfx.ID) bool {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.files != nil && session.files.active().onListRow(id)
}

func selectedSFTPCount(view *sftpView) int {
	rows := view.active().rows
	count := 0
	for index := range rows {
		if rows[index].selected {
			count++
		}
	}
	return count
}

// selectedSFTP counts the selected rows in one pass and gives the entry of the
// last one, which is the selection when the count is one.
func selectedSFTP(view *sftpView) (count int, entry sftpclient.Entry) {
	rows := view.active().rows
	for index := range rows {
		if rows[index].selected {
			count++
			entry = rows[index].entry
		}
	}
	return count, entry
}

func selectedSFTPRows(view *sftpView) []sftpRow {
	rows := view.active().rows
	selected := make([]sftpRow, 0, selectedSFTPCount(view))
	for index := range rows {
		if rows[index].selected {
			selected = append(selected, *rows[index])
		}
	}
	return selected
}

func (state *State) openSelectedSFTP(view *sftpView) {
	entry, ok := state.selectedSFTPEntry(view)
	if !ok {
		return
	}
	remotePath := path.Join(view.path, entry.Name)
	if entry.IsDir() {
		state.navigateSFTPDirectory(view, remotePath)
		return
	}
	state.openFileWindow(view, remotePath, false)
}

func (view *sftpView) listing(remotePath string) ([]sftpclient.Entry, bool) {
	for index := range view.listings {
		if view.listings[index].path == remotePath {
			return view.listings[index].entries, true
		}
	}
	return nil, false
}

// remember keeps a folder's entries, replacing an older reading of it and
// dropping the oldest folder when there are too many.
func (view *sftpView) remember(remotePath string, entries []sftpclient.Entry) {
	if len(entries) > maxSFTPListingEntries {
		return
	}
	view.forgetListing(remotePath)
	size := sftpListingSize(entries)
	limit := view.listingLimitBytes
	if limit <= 0 {
		limit = maxSFTPListingBytes
	}
	if size > limit {
		return // one folder larger than the whole budget is not cached
	}
	for len(view.listings) > 0 && (len(view.listings) >= maxSFTPListings || view.listingBytes+size > limit) {
		view.listingBytes -= view.listings[0].bytes
		view.listings = slices.Delete(view.listings, 0, 1)
	}
	view.listings = append(view.listings, sftpListing{path: remotePath, entries: entries, bytes: size})
	view.listingBytes += size
}

func (view *sftpView) forgetListing(remotePath string) {
	for index := range view.listings {
		if view.listings[index].path == remotePath {
			view.listingBytes -= view.listings[index].bytes
			view.listings = slices.Delete(view.listings, index, index+1)
			return
		}
	}
}

// sftpListingSize estimates what a listing costs, so the cache can be bounded
// by bytes as well as by folder count. The fixed part covers an Entry's fields
// and slice/string headers.
func sftpListingSize(entries []sftpclient.Entry) int {
	size := cap(entries) * int(unsafe.Sizeof(sftpclient.Entry{}))
	for _, entry := range entries {
		size += len(entry.Name) + len(entry.Owner) + len(entry.Group) + len(entry.LinkTarget)
	}
	return size
}

// forgetListings drops everything remembered: after the remote changed, no
// reading of it can be trusted to show.
func (view *sftpView) forgetListings() {
	clear(view.listings)
	view.listings = view.listings[:0]
	view.listingBytes = 0
	// A listing already being read ahead may have observed the state before the
	// remote change. Forget its token so its late result cannot repopulate the
	// cache.
	clear(view.prefetching)
	if view.detached != nil {
		view.detached.invalidateDirectoryTreeForView(view)
	}
}

// openSFTPDirectory goes into a folder. One already read is shown at once and
// read again behind the scenes; one being read ahead is joined rather than read
// twice; any other is listed.
func (state *State) openSFTPDirectory(view *sftpView, remotePath string) {
	key := path.Clean(remotePath)
	nav := state.beginSFTPNavigation(view, false, key, sftpNavigationPassive, 0)
	state.openSFTPDirectoryNavigation(view, remotePath, nav)
}

func (state *State) openSFTPDirectoryNavigation(view *sftpView, remotePath string, nav sftpNavigation) {
	if _, reverified := state.prepareSFTPReverify(view, remotePath, false); reverified {
		view.forgetListings()
	}
	key := path.Clean(remotePath)
	if entries, ok := view.listing(key); ok {
		state.showSFTPListingNavigation(view, key, entries, nav, 0)
		state.prefetchSFTPRefresh(view, key)
		return
	}
	if id, inFlight := view.prefetching[key]; inFlight {
		view.busy, view.operation, view.waiting = true, sftpclient.OperationList, key
		view.waitingID, view.waitingNavigation = id, nav
		view.startListingStatus(state.messages.SFTPLoading)
		view.errorText = ""
		return
	}
	state.queueSFTPListing(view, remotePath, nav)
}

func (view *sftpView) markPrefetching(key string, id uint64) {
	if view.prefetching == nil {
		view.prefetching = make(map[string]uint64, 4)
	}
	view.prefetching[key] = id
}

// prefetchSFTP reads a folder before it is opened, so that the click that opens
// it finds the work done or under way.
func (state *State) prefetchSFTP(view *sftpView, remotePath string) {
	key := path.Clean(remotePath)
	if _, ok := view.listing(key); ok {
		return
	}
	if _, inFlight := view.prefetching[key]; inFlight {
		return
	}
	state.prefetchSFTPRefresh(view, key)
}

func (state *State) prefetchSFTPRefresh(view *sftpView, key string) {
	if _, ok := view.prefetching[key]; ok || view.worker == nil {
		return
	}
	view.navigationID++
	id := view.navigationID
	if view.worker.PrefetchWithID(key, id) {
		view.markPrefetching(key, id)
	}
}

// refreshSFTPAfterRemoteSave refreshes the directory being shown after a
// successful remote save. If the saved file belongs to another remembered
// directory, drop the cached listings so that opening it cannot show stale
// metadata.
func (state *State) refreshSFTPAfterRemoteSave(view *sftpView, remotePath string) {
	if view == nil || view.worker == nil {
		return
	}
	directory := path.Dir(remotePath)
	if view.path == directory {
		if view.busy && view.navigation.id != 0 && view.navigation.path == directory {
			// A listing that started before the save is still in flight. Read
			// the folder again after it lands, or its older metadata would be
			// what stays on screen. The message the save left (view.status)
			// outlasts both readings, as an upload's does.
			view.refreshAfterListing = directory
			view.refreshStatus = view.status
			return
		}
		// Force a second read even when a prefetch was already in flight. That
		// read may have started before the save and must not be allowed to put
		// the old metadata back into the cache.
		state.refreshSFTPDirectoryKeeping(view, directory, view.status)
		return
	}
	view.forgetListings()
}

// refreshSFTPDirectoryKeeping is refreshSFTPDirectory for a re-read that must
// not replace status, the message on the status line, with the folder's count
// when it lands.
func (state *State) refreshSFTPDirectoryKeeping(view *sftpView, directory string, status sftpStatus) {
	state.refreshSFTPDirectory(view, directory)
	if id, ok := view.prefetching[directory]; ok && status != (sftpStatus{}) {
		view.rereadStatus, view.rereadStatusID = status, id
	}
}

// refreshSFTPDirectory reads a shown folder again without disturbing the view.
func (state *State) refreshSFTPDirectory(view *sftpView, directory string) {
	target, reverified := state.prepareSFTPReverify(view, directory, true)
	if reverified {
		view.forgetListings()
		if target == "" {
			state.listSFTP(view, "")
			return
		}
	}
	view.navigationID++
	id := view.navigationID
	if view.worker.PrefetchWithID(target, id) {
		view.markPrefetching(target, id)
	}
}

// hasBusyRemoteDocument reports whether any open remote document bound to view
// currently has an active read, save, or comparison operation in flight.
func (state *State) hasBusyRemoteDocument(view *sftpView) bool {
	if view == nil {
		return false
	}
	for _, document := range state.fileWindows.documents {
		if document.view == view && !document.local && !document.closed && document.worker != nil &&
			(document.busy || document.saveInFlight || document.comparison.loading || document.comparison.saving) {
			return true
		}
	}
	return false
}

// rebindSharedFiles resets view's shared file pool and recreates workers for
// any already-open remote documents bound to view so future saves or compares
// open a fresh subsystem instead of failing on the closed pool while keeping
// their unsaved editor contents intact.
func (state *State) rebindSharedFiles(view *sftpView) {
	if view == nil {
		return
	}
	view.resetSharedFiles()
	for _, document := range state.fileWindows.documents {
		if document.view == view && !document.local && !document.closed && document.worker != nil {
			document.worker.Close()
			document.openRemoteWorker(view.acquireFiles())
		}
	}
}

// reconcileDocumentsAfterReverify inspects open remote documents bound to view
// once the replacement subsystem finishes listing. A document is rebound to
// view's fresh shared pool ONLY when both its original subsystem and the newly
// opened subsystem carry a matching reliable host identity; otherwise (the
// endpoint changed, identity could not be verified reliably, or listing failed)
// the document is marked endpoint-stale so unsaved edits can never be written
// to a different machine.
func (state *State) reconcileDocumentsAfterReverify(view *sftpView, listingOK bool) {
	if view == nil || !view.reverifyPending {
		return
	}
	view.reverifyPending = false
	newID := ""
	if listingOK && view.worker != nil {
		newID = view.worker.LastEndpointIdentity()
	}
	for _, document := range state.fileWindows.documents {
		if document.view != view || document.local || document.closed || document.worker == nil {
			continue
		}
		if listingOK && document.endpointID != "" && newID != "" && document.endpointID == newID {
			document.worker.Close()
			document.openRemoteWorker(view.acquireFiles())
			continue
		}
		document.markEndpointStale()
	}
}

// prepareSFTPReverify drops an idle worker subsystem and closes the shared
// document pool when the shell received input while at the initial directory
// or when its dedicated transport changed, deferring document rebinding until
// the replacement listing confirms whether the endpoint identity still matches.
func (state *State) prepareSFTPReverify(view *sftpView, targetPath string, allowResetToHome bool) (string, bool) {
	if view == nil || view.worker == nil {
		return targetPath, false
	}
	atInitialHome := allowResetToHome &&
		view.initialListDefault &&
		sameDirectoryTreePath(false, targetPath, view.initialListPath)
	if !view.worker.NeedsReverify(atInitialHome) {
		return targetPath, false
	}
	if state.hasBusyRemoteDocument(view) {
		return targetPath, false
	}
	if !view.worker.DropIdleClient() {
		return targetPath, false
	}
	view.resetSharedFiles()
	view.reverifyPending = true
	if atInitialHome {
		return "", true
	}
	return targetPath, true
}

// showSFTPListing puts a folder on screen.
func (state *State) showSFTPListing(view *sftpView, remotePath string, entries []sftpclient.Entry) {
	state.showSFTPListingNavigation(view, remotePath, entries, sftpNavigation{}, 0)
}

func (state *State) showSFTPListingNavigation(view *sftpView, remotePath string, entries []sftpclient.Entry, nav sftpNavigation, listID uint64) {
	if view.deferDraggedListing(false, func() { state.showSFTPListingNavigation(view, remotePath, entries, nav, listID) }) {
		return
	}
	if nav.id != 0 && nav.id != view.navigation.id {
		return
	}
	state.applySFTPListingNavigation(view, remotePath, prepareRemoteSFTPRows(view.allRows, entries, view.filenameEncoding), nav, listID)
}

// applySFTPListing puts prepared rows on screen. It is separate from the row
// preparation so a large folder can prepare them on a goroutine.
func (state *State) applySFTPListing(view *sftpView, remotePath string, rows []sftpRow) {
	state.applySFTPListingNavigation(view, remotePath, rows, sftpNavigation{}, 0)
}

func (state *State) applySFTPListingNavigation(view *sftpView, remotePath string, rows []sftpRow, nav sftpNavigation, listID uint64) {
	defer view.invalidateDetached()
	if view.deferDraggedListing(false, func() { state.applySFTPListingNavigation(view, remotePath, rows, nav, listID) }) {
		return
	}
	if nav.id != 0 && nav.id != view.navigation.id {
		return
	}
	changed := !sameDirectoryTreePath(false, view.path, remotePath)
	defer state.settleReveal(view)
	hasEndpointTracker := view.worker != nil && view.worker.LastEndpoint() != nil
	if view.path == "" && nav.path == "" {
		if hasEndpointTracker {
			view.initialListDefault = true
			view.initialListPath = remotePath
		}
	} else if view.initialListDefault {
		sameInitial := sameDirectoryTreePath(false, view.initialListPath, remotePath)
		switch {
		case nav.path == "" && !sameInitial:
			view.sftpFolder.history = sftpHistory{}
			view.path = ""
			view.initialListPath = remotePath
		case !sameInitial:
			view.initialListDefault = false
			view.initialListPath = ""
		}
	}
	place, restore := view.sftpFolder.acceptNavigation(remotePath, nav)
	if changed {
		view.sftpFolder.leaveFilter()
	}
	view.acceptedListID = listID
	view.preparingID = 0
	view.remoteSeq++ // a shown listing invalidates an older one still being prepared
	view.busy = false
	view.path = remotePath
	if view.refreshAfterListing == remotePath {
		// A save landed while this listing was in flight; read the folder again
		// so the older metadata it brought back is not the last word.
		view.refreshAfterListing = ""
		state.refreshSFTPDirectoryKeeping(view, remotePath, view.refreshStatus)
	}
	view.setListingRows(rows)
	state.loadTypeIcons(view, rows)
	view.crumbs = prepareSFTPCrumbs(view.crumbs, remotePath)
	for index := range view.crumbs {
		view.crumbs[index].label = view.displayFilename(view.crumbs[index].label)
	}
	if view.detached != nil {
		entries := make([]sftpclient.Entry, len(rows))
		for index := range rows {
			entries[index] = rows[index].entry
		}
		view.detached.observeDirectoryTreeListingForView(view, remotePath, entries)
		// 切换位置会重置目录树；即使当前路径与上次相同，也要重新同步根节点。
		if view.paneTab != nil {
			view.detached.syncDirectoryTreeToPathForTab(view.paneTab, remotePath)
		}
	}
	state.applySFTPFilter(view, &view.sftpFolder, true)
	state.finishSFTPNavigation(view, false, place, restore, nav)
	view.errorText = ""
	if view.refreshStatus != (sftpStatus{}) {
		view.status = view.refreshStatus
		view.refreshStatus = sftpStatus{}
	} else if view.detached != nil {
		view.setItemCountStatus(sftpItems, len(view.rows))
	} else {
		state.refreshSFTPFilterStatus(view, &view.sftpFolder)
	}
	state.syncTerminalDirectory(view)
	if view.container {
		// A container's folder is not a host path to remember or show in a terminal.
	} else if view.detached != nil && view.paneTab != nil {
		state.rememberSFTPLastRemote(view.paneTab.session.host, view.paneTab.session.Address, remotePath)
	} else if session, ok := state.sftpSession(view); ok && session.hasServer() {
		state.rememberSFTPLastRemote(session.host, session.Address, remotePath)
	}
	if view.detached != nil {
		view.detached.browseListingCommittedForView(view, remotePath)
	}
}

// finishSFTPPrefetch takes in a folder read ahead of need: it is remembered, shown
// if the user has meanwhile asked for it, and, if it is the folder on screen,
// used to correct what the screen shows from an earlier reading.
func (state *State) finishSFTPPrefetch(view *sftpView, result sftpclient.Result) {
	if result.ListID != 0 && view.prefetching[result.Path] != result.ListID {
		return
	}
	waited := view.waiting != "" && view.waiting == result.Path && (result.ListID == 0 || result.ListID == view.waitingID)
	if result.Err == nil && result.LinksPending && !result.FollowUp && !waited {
		// Wait for the resolved follow-up before touching the cache, file list,
		// or directory tree. Applying an unresolved background listing drops
		// directory symlinks (such as /bin, /lib, /sbin) and then re-inserts
		// them milliseconds later.
		return
	}
	delete(view.prefetching, result.Path)
	var keep sftpStatus
	if result.ListID != 0 && result.ListID == view.rereadStatusID {
		keep = view.rereadStatus
		view.rereadStatus, view.rereadStatusID = sftpStatus{}, 0
	}
	nav := view.waitingNavigation
	if waited {
		view.waiting = ""
		view.waitingID, view.waitingNavigation = 0, sftpNavigation{}
		view.busy = false
	}
	if result.Err != nil {
		if !errors.Is(result.Err, sftpclient.ErrCanceled) {
			view.forgetListing(result.Path)
			if !waited && view.path == result.Path && !view.busy {
				state.updateSFTPRows(view, nil)
				view.errorText = state.formatSFTPError(result.Err)
			}
		}
		if waited {
			view.navigation = sftpNavigation{}
			view.terminalPath, view.terminalLocate = "", false
			if errors.Is(result.Err, sftpclient.ErrCanceled) {
				view.status = sftpStatus{text: state.messages.SFTPCanceled}
			} else {
				view.errorText = state.formatSFTPError(result.Err)
			}
		}
		return
	}
	entries := result.Entries
	if result.LinksPending {
		entries = seedKnownSFTPLinks(view, result.Path, entries)
	}
	view.remember(result.Path, entries)
	switch {
	case waited:
		state.showSFTPListingNavigation(view, result.Path, entries, nav, result.ListID)
	case view.path == result.Path && !view.busy:
		view.acceptedListID = result.ListID
		if !sameResolvedSFTPListing(view.allRows, entries) {
			shown := view.status
			state.updateSFTPRows(view, entries)
			if keep != (sftpStatus{}) && shown == keep {
				// Rebuilding the rows writes the count; the message the
				// re-read was asked to keep stays, unless something replaced it.
				view.status = keep
			}
		} else if view.detached != nil {
			view.detached.observeDirectoryTreeListingForView(view, result.Path, entries)
		}
	default:
		if view.detached != nil {
			view.detached.observeDirectoryTreeListingForView(view, result.Path, entries)
		}
	}
}

// updateSFTPRows swaps in a newer reading of the folder on screen without
// losing the user's place: the same names stay selected and the list keeps its
// scroll position as far as it still reaches.
func (state *State) updateSFTPRows(view *sftpView, entries []sftpclient.Entry) {
	defer view.invalidateDetached()
	if view.deferDraggedListing(false, func() { state.updateSFTPRows(view, entries) }) {
		return
	}
	var selected map[string]struct{}
	for index := range view.rows {
		if view.rows[index].selected {
			if selected == nil {
				selected = make(map[string]struct{})
			}
			selected[view.rows[index].entry.Name] = struct{}{}
		}
	}
	place := view.filterPlace()
	view.setListingRows(prepareRemoteSFTPRows(view.allRows, entries, view.filenameEncoding))
	state.loadTypeIcons(view, view.allRows)
	if view.detached != nil {
		view.detached.observeDirectoryTreeListingForView(view, view.path, entries)
	}
	for index := range view.allRows {
		if _, ok := selected[view.allRows[index].entry.Name]; ok {
			view.allRows[index].selected = true
		}
	}
	state.applySFTPFilterAt(view, &view.sftpFolder, false, place)
	if view.detached != nil {
		view.setItemCountStatus(sftpItems, len(view.rows))
	}
}

func sameSFTPListing(rows []sftpRow, entries []sftpclient.Entry) bool {
	if len(rows) != len(entries) {
		return false
	}
	same := true
	for index := range rows {
		if !sameSFTPEntry(rows[index].entry, entries[index]) {
			same = false
			break
		}
	}
	if same {
		return true
	}
	// A follow-up orders the same entries again once it knows which links point
	// at folders, and a prefetch lists them before that. Compare by name so an
	// unresolved reading does not replace the resolved rows on screen.
	byName := make(map[string]sftpclient.Entry, len(entries))
	for _, entry := range entries {
		byName[entry.Name] = entry
	}
	for index := range rows {
		right, ok := byName[rows[index].entry.Name]
		if !ok || !sameSFTPEntry(rows[index].entry, right) {
			return false
		}
	}
	return true
}

func sameSFTPEntry(left, right sftpclient.Entry) bool {
	return left.Name == right.Name && left.Size == right.Size && left.Mode == right.Mode && left.ModTime.Equal(right.ModTime)
}

func sameResolvedSFTPListing(rows []sftpRow, entries []sftpclient.Entry) bool {
	if len(rows) != len(entries) {
		return false
	}
	for index := range rows {
		if !sameResolvedSFTPEntry(rows[index].entry, entries[index]) {
			return false
		}
	}
	return true
}

func sameResolvedSFTPEntry(left, right sftpclient.Entry) bool {
	return sameSFTPEntry(left, right) &&
		left.HasOwner == right.HasOwner &&
		left.UID == right.UID &&
		left.GID == right.GID &&
		left.Owner == right.Owner &&
		left.Group == right.Group &&
		left.LinkTarget == right.LinkTarget &&
		left.LinkDir == right.LinkDir &&
		left.LinkBroken == right.LinkBroken &&
		left.LinkMode == right.LinkMode
}

// seedKnownSFTPLinks carries forward previously resolved symlink metadata onto
// a fresh listing whose links are still resolving in the background. Known
// folder links (such as /bin, /lib, /sbin on Linux root) keep their resolved
// position and directory tree nodes while the follow-up confirms their targets.
func seedKnownSFTPLinks(view *sftpView, directory string, entries []sftpclient.Entry) []sftpclient.Entry {
	if view == nil || len(entries) == 0 {
		return entries
	}
	var known map[string]sftpclient.Entry
	collect := func(entry sftpclient.Entry) {
		if !entry.IsLink() || (entry.LinkTarget == "" && !entry.LinkDir && !entry.LinkBroken && entry.LinkMode == 0) {
			return
		}
		if known == nil {
			known = make(map[string]sftpclient.Entry)
		}
		known[entry.Name] = entry
	}
	if cached, ok := view.listing(directory); ok {
		for _, entry := range cached {
			collect(entry)
		}
	}
	if sameDirectoryTreePath(false, view.path, directory) {
		for index := range view.allRows {
			collect(view.allRows[index].entry)
		}
	}
	var treeDirs map[string]struct{}
	if view.paneTab != nil && view.paneTab.directoryTree.enabled {
		if node := directoryTreeResolveNode(&view.paneTab.directoryTree, false, directory); node != nil && len(node.children) > 0 {
			treeDirs = make(map[string]struct{}, len(node.children))
			for _, child := range node.children {
				treeDirs[child.name] = struct{}{}
			}
		}
	}
	if len(known) == 0 && len(treeDirs) == 0 {
		return entries
	}
	var seeded []sftpclient.Entry
	dirChanged := false
	for index, entry := range entries {
		if !entry.IsLink() || entry.LinkTarget != "" || entry.LinkDir || entry.LinkBroken || entry.LinkMode != 0 {
			continue
		}
		if prev, ok := known[entry.Name]; ok {
			if prev.Mode == entry.Mode && prev.ModTime.Equal(entry.ModTime) {
				if seeded == nil {
					seeded = slices.Clone(entries)
				}
				seeded[index].LinkTarget = prev.LinkTarget
				seeded[index].LinkDir = prev.LinkDir
				seeded[index].LinkBroken = prev.LinkBroken
				seeded[index].LinkMode = prev.LinkMode
				if prev.LinkDir {
					dirChanged = true
				}
			}
			continue
		}
		if _, ok := treeDirs[entry.Name]; ok {
			if seeded == nil {
				seeded = slices.Clone(entries)
			}
			seeded[index].LinkDir = true
			dirChanged = true
		}
	}
	if seeded == nil {
		return entries
	}
	if dirChanged {
		sftpclient.SortEntries(seeded)
	}
	return seeded
}

func (state *State) listSFTP(view *sftpView, remotePath string) {
	nav := state.beginSFTPNavigation(view, false, remotePath, sftpNavigationPassive, 0)
	state.queueSFTPListing(view, remotePath, nav)
}

// listSFTPStartup lists the host's configured startup folder, falling back to
// fallback when that folder cannot be read.
func (state *State) listSFTPStartup(view *sftpView, directory, fallback string) {
	nav := state.beginSFTPNavigation(view, false, directory, sftpNavigationPassive, 0)
	state.sftpListingQueued(view, view.worker.ListStartupFolder(directory, fallback, nav.id))
}

func (state *State) queueSFTPListing(view *sftpView, remotePath string, nav sftpNavigation) {
	state.sftpListingQueued(view, view.worker != nil && view.worker.ListWithID(remotePath, nav.id))
}

func (state *State) sftpListingQueued(view *sftpView, queued bool) {
	if queued {
		view.busy = true
		view.operation = sftpclient.OperationList
		view.startListingStatus(state.messages.SFTPLoading)
		view.errorText = ""
	} else {
		view.navigation = sftpNavigation{}
		view.busy = false
	}
}

func (state *State) downloadSFTP(view *sftpView) {
	state.downloadSFTPWith(view, nil)
}

// downloadSFTPTo asks for a folder on this computer and saves the selection
// there for this download only, without changing the download settings.
func (state *State) downloadSFTPTo(view *sftpView) {
	selected := selectedSFTPRows(view)
	if len(selected) == 0 {
		return
	}
	if state.options.SaveTo != nil {
		state.downloadSFTPToPage(view, selected)
		return
	}
	options := app.OpenDirectoryOptions{Title: state.messages.SFTPDownloadDirectoryTitle}
	if initial := state.sftpDownloadLocalDirectory(view); initial != "" {
		options.InitialDirectory = initial
	}
	directory, err := state.options.OpenDirectory(options)
	if state.handleSFTPPickerError(view, err, state.messages.SFTPSaveCanceled) {
		return
	}
	state.downloadSFTPInto(view, selected, directory, nil)
}

// sftpDownloadLocalDirectory is the folder on this computer the panel has
// open: the local side of the panel, or the local pane beside a server pane
// in a file window.
func (state *State) sftpDownloadLocalDirectory(view *sftpView) string {
	if view == nil {
		return ""
	}
	if view.detached != nil && view.paneTab != nil {
		if side, ok := view.detached.sideOfTab(view.paneTab); ok {
			if other := view.detached.visibleTabOn(1 - side); other != nil && other.ready() && other.isLocal() && other.folder() != nil {
				if directory := existingLocalDirectory(other.folder().path); directory != "" {
					return directory
				}
			}
		}
	}
	return existingLocalDirectory(view.lfolder.path)
}

// sftpDefaultLocalDownloadDirectory is the folder on this computer a plain
// download goes into: none while every download asks where to save.
func (state *State) sftpDefaultLocalDownloadDirectory(view *sftpView) string {
	if state.sftpDownloadDirectory == "" {
		return ""
	}
	return state.sftpDownloadLocalDirectory(view)
}

// existingLocalDirectory returns directory when it is a local folder that is
// on disk now.
func existingLocalDirectory(directory string) string {
	if !validLocalDirectory(directory) {
		return ""
	}
	directory = filepath.Clean(directory)
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return ""
	}
	return directory
}

func (state *State) downloadSFTPWith(view *sftpView, run sftpclient.ArchiveCommand) {
	selected := selectedSFTPRows(view)
	if len(selected) == 0 {
		return
	}
	if state.options.SaveTo != nil {
		state.downloadSFTPToPage(view, selected)
		return
	}
	// A download defaults to the folder on this computer the panel has open.
	// Ask-every-time still asks, and a folder that cannot be reached falls
	// back to the configured download folder.
	if directory := state.sftpDefaultLocalDownloadDirectory(view); directory != "" {
		state.downloadSFTPInto(view, selected, directory, run)
		return
	}
	configuredDirectory := state.sftpDownloadDirectory
	directory, configured := state.ensureSFTPDownloadDirectory(view)
	if !configured && len(selected) == 1 && !selected[0].entry.IsDir() {
		entry := selected[0].entry
		name := selected[0].filenameLabel()
		extension := strings.TrimPrefix(path.Ext(name), ".")
		options := app.SaveFileOptions{
			Title: state.messages.SFTPSaveTitle, SuggestedName: name, DefaultExtension: extension,
			// The download prompt also offers a numbered copy.
			ApplicationHandlesOverwrite: runtime.GOOS == "windows",
		}
		localPath, err := state.options.SaveFile(options)
		if state.handleSFTPPickerError(view, err, state.messages.SFTPSaveCanceled) {
			return
		}
		if configuredDirectory != "" {
			state.rememberSFTPDownloadDirectory(filepath.Dir(localPath))
		}
		request := sftpDownloadRequest{view: view, remoteDir: view.path, entry: entry, localPath: localPath, archiveCommand: run}
		if options.ApplicationHandlesOverwrite {
			request.target = &sftpclient.DownloadTarget{}
		}
		state.queueSFTPDownloads(view, []sftpDownloadRequest{request})
		return
	}
	if !configured {
		picker := app.OpenDirectoryOptions{Title: state.messages.SFTPDownloadDirectoryTitle}
		if initial := state.sftpDownloadLocalDirectory(view); initial != "" {
			picker.InitialDirectory = initial
		}
		var err error
		directory, err = state.options.OpenDirectory(picker)
		if state.handleSFTPPickerError(view, err, state.messages.SFTPSaveCanceled) {
			return
		}
		if configuredDirectory != "" {
			state.rememberSFTPDownloadDirectory(directory)
		}
	}
	state.downloadSFTPInto(view, selected, directory, run)
}

// downloadSFTPInto queues the selected entries into directory, applying the
// server and date layout when that setting is on.
func (state *State) downloadSFTPInto(view *sftpView, selected []sftpRow, directory string, run sftpclient.ArchiveCommand) {
	var autoHostDir string
	if state.sftpDownloadByHostDate {
		var err error
		directory, autoHostDir, err = state.datedSFTPDownloadDirectory(view, directory)
		if err != nil {
			view.errorText = fmt.Sprintf(state.messages.Tools.FilesDownloadOrganizeFailedFmt, directory, err)
			return
		}
	}
	requests := make([]sftpDownloadRequest, 0, len(selected))
	for index := range selected {
		requests = append(requests, sftpDownloadRequest{
			view: view, remoteDir: view.path, entry: selected[index].entry, archiveCommand: run,
			localPath:   filepath.Join(directory, safeLocalName(selected[index].filenameLabel())),
			autoHostDir: autoHostDir,
		})
	}
	state.queueSFTPDownloads(view, requests)
}

// datedSFTPDownloadDirectory uses the server this browser is connected to. A
// saved host may already have been edited for its next connection.
func (state *State) datedSFTPDownloadDirectory(view *sftpView, directory string) (string, string, error) {
	session, _ := state.sftpSession(view)
	if view.dedicated != nil && view.dedicated.ready {
		session = &view.dedicated.session
	}
	if session == nil || session.endpoint.Host == "" {
		return directory, "", errors.New(state.messages.SFTPUnavailable)
	}
	hostDir := sftpclient.SafeLocalComponent(session.endpoint.Host)
	relative := filepath.Join(hostDir, state.wallNow().Local().Format(time.DateOnly))
	target := filepath.Join(directory, relative)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return target, hostDir, err
	}
	defer root.Close()
	return target, hostDir, root.MkdirAll(relative, 0o755)
}

func (state *State) ensureSFTPDownloadDirectory(view *sftpView) (string, bool) {
	directory := state.sftpDownloadDirectory
	if directory == "" {
		return "", false
	}
	if !validSFTPDownloadDirectory(directory) || prepareDownloadDirectory(directory) != nil {
		state.fileOpenNotice(
			view.detached,
			state.messages.Tools.FilesDownloadDirectory,
			fmt.Sprintf(state.messages.Tools.FilesDownloadDirectoryUnavailableFmt, directory),
			components.ToastWarning,
		)
		return "", false
	}
	return directory, true
}

func (state *State) rememberSFTPDownloadDirectory(directory string) {
	directory = filepath.Clean(directory)
	if !validSFTPDownloadDirectory(directory) || state.sftpDownloadDirectory == directory {
		return
	}
	state.sftpDownloadDirectory = directory
	state.save()
}

func (state *State) handleSFTPPickerError(view *sftpView, err error, canceled string) bool {
	if errors.Is(err, app.ErrCanceled) {
		view.status = sftpStatus{text: canceled}
		return true
	}
	if err != nil {
		view.errorText = fmt.Sprintf(state.messages.SFTPErrorFmt, err)
		return true
	}
	return false
}

type sftpDownloadRequest struct {
	archiveCommand sftpclient.ArchiveCommand
	rejection      string // selected but not eligible for download, e.g. a broken link
	view           *sftpView
	remoteDir      string
	entry          sftpclient.Entry
	localPath      string
	autoHostDir    string
	policy         sftpclient.ExistingPolicy
	target         *sftpclient.DownloadTarget
	localLink      bool // A picked link permits a numbered copy only.
}

// queueSFTPDownloads asks about every destination already on disk before it
// queues anything. It returns how many transfers started now; a conflict opens
// the dialog and starts none until the user chooses.
func (state *State) queueSFTPDownloads(view *sftpView, requests []sftpDownloadRequest) int {
	if len(requests) == 0 {
		return 0
	}
	if view.dialog != sftpDialogNone {
		return 0
	}
	conflicts := 0
	first := ""
	for index := range requests {
		request := &requests[index]
		if request.rejection != "" || request.view == nil || request.view.worker == nil {
			continue
		}
		info, err := os.Lstat(request.localPath)
		if request.target != nil && !os.IsNotExist(err) {
			if err == nil {
				target, captureErr := sftpclient.CaptureDownloadTarget(request.localPath, info)
				if errors.Is(captureErr, sftpclient.ErrDownloadSymlink) {
					request.localLink = true
				} else {
					request.target, err = target, captureErr
				}
			}
			if err != nil {
				view.errorText = state.formatSFTPError(err)
				return 0
			}
		}
		if err == nil {
			conflicts++
			if first == "" {
				first = filepath.Base(request.localPath)
			}
		}
	}
	if conflicts > 0 {
		view.downloadPending = requests
		view.downloadConflictName = first
		view.downloadConflictCount = conflicts
		view.dialogError = ""
		view.dialog = sftpDialogDownloadConflict
		return 0
	}
	return state.startSFTPDownloads(view, requests)
}

// Clipboard paste may originate in a sibling window. As with cross-window
// drops, the source worker's window owns the queue and all future refreshes.
// The destination view keeps its own conflict dialog and status line.
func (state *State) downloadOwner(source *sftpView) *State {
	if source != nil {
		if source.detached != nil && source.detached.owner != nil {
			return source.detached.owner
		}
		for _, member := range state.dropStates() {
			if _, ok := member.sftpSession(source); ok {
				return member
			}
		}
	}
	return state
}

func (state *State) startSFTPDownloads(view *sftpView, requests []sftpDownloadRequest) int {
	owner := state
	if len(requests) > 0 && requests[0].view != view {
		owner = state.downloadOwner(requests[0].view)
	}
	queued := 0
	var firstError string
	refresh := make(map[*sftpView]bool)
	originTasks := make(map[transferKey]struct{}, len(requests))
	report := owner.transfers.downloads.start(requests)
	var items map[transferKey]downloadItem
	if report != nil {
		items = make(map[transferKey]downloadItem, len(requests))
	}
	for index, request := range requests {
		source := path.Join(request.remoteDir, request.entry.Name)
		var id uint64
		var ok bool
		if request.rejection == "" && request.view != nil && request.view.worker != nil {
			if request.archiveCommand != nil {
				id, ok = request.view.worker.QueueCompressedDownload(source, request.localPath, request.entry.IsDir(), request.policy, request.target, request.archiveCommand)
			} else if request.target != nil {
				id, ok = request.view.worker.QueuePickedDownload(source, request.localPath, request.policy, request.target)
			} else {
				id, ok = request.view.worker.QueueDownload(source, request.localPath, request.entry.IsDir(), request.policy)
			}
		}
		if !ok {
			reason := request.rejection
			if reason == "" {
				reason = state.messages.SFTPUnavailable
			}
			if firstError == "" {
				firstError = reason
			}
			if report != nil {
				report.rejected++
				report.recordFailure(index, downloadFailure{
					source: source, destination: request.localPath, reason: reason, autoHostDir: request.autoHostDir,
				})
			}
			continue
		}
		if report != nil {
			items[transferKey{request.view, id}] = downloadItem{report: report, index: index, autoHostDir: request.autoHostDir}
		}
		if request.autoHostDir != "" {
			if request.view.autoDownloadHosts == nil {
				request.view.autoDownloadHosts = make(map[uint64]string)
			}
			request.view.autoDownloadHosts[id] = request.autoHostDir
		}
		originTasks[transferKey{request.view, id}] = struct{}{}
		queued++
		refresh[request.view] = true
	}
	if queued > 0 {
		if len(requests) == 1 {
			view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPQueuedFmt, requests[0].view.displayFilename(requests[0].entry.Name))}
		} else {
			view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPQueuedFmt, fmt.Sprintf("%d → %s", queued, filepath.Dir(requests[0].localPath)))}
		}
		view.errorText = ""
		origin := detachedOriginForView(view)
		owner.notifyTransferQueuedFrom(origin)
		for source := range refresh {
			// Bind the selection on the first scan. Fast downloads may already
			// be finished and disappear during this very refresh.
			source.transfers = source.worker.Transfers(source.transfers)
			owner.syncQueuedTransfersWithOrigin(source, items, origin, originTasks)
		}
	}
	if owner != state {
		owner.invalidateWindow()
	}
	if queued == 0 && report != nil {
		owner.transfers.trimDownloadReports()
	}
	if firstError != "" {
		view.errorText = firstError
	}
	return queued
}

// resolveSFTPDownloadConflict applies the user's choice to the pending
// download. Keeping both numbers the copies that are taken; replacing hands
// every destination to the worker's overwrite policy.
func (state *State) resolveSFTPDownloadConflict(view *sftpView, replace bool) {
	requests := slices.Clone(view.downloadPending)
	if len(requests) == 0 {
		state.closeSFTPDialog(view)
		return
	}
	state.closeSFTPDialog(view)
	taken := make(map[string]bool, len(requests))
	for index := range requests {
		request := &requests[index]
		if request.rejection != "" || request.view == nil || request.view.worker == nil {
			continue
		}
		if replace {
			if request.localLink {
				view.errorText = state.formatSFTPError(sftpclient.ErrDownloadSymlink)
				return
			}
			request.policy = sftpclient.ExistingReplace
			continue
		}
		request.policy = sftpclient.ExistingFail
		request.localPath = numberedDownloadPath(request.localPath, request.entry.IsDir(), taken)
		if request.target != nil {
			request.target = &sftpclient.DownloadTarget{}
		}
	}
	state.startSFTPDownloads(view, requests)
}

// numberedDownloadPath returns target when it is free, otherwise the first
// "name (n).ext" beside it that neither the disk nor this batch holds.
func numberedDownloadPath(target string, directory bool, taken map[string]bool) string {
	free := func(candidate string) bool {
		key := strings.ToLower(filepath.Clean(candidate))
		if taken[key] {
			return false
		}
		_, err := os.Lstat(candidate)
		return os.IsNotExist(err)
	}
	if free(target) {
		taken[strings.ToLower(filepath.Clean(target))] = true
		return target
	}
	directoryPath, name := filepath.Split(target)
	for attempt := 1; attempt <= 1000; attempt++ {
		var copyName string
		if directory {
			copyName = fmt.Sprintf("%s (%d)", name, attempt)
		} else {
			copyName = sftpclient.NumberedCopyName(name, attempt)
		}
		candidate := filepath.Join(directoryPath, copyName)
		if free(candidate) {
			taken[strings.ToLower(filepath.Clean(candidate))] = true
			return candidate
		}
	}
	taken[strings.ToLower(filepath.Clean(target))] = true
	return target
}

func (state *State) uploadSFTP(view *sftpView) {
	if state.options.PickFiles != nil {
		state.pickSFTPUpload(view)
		return
	}
	state.pickNativeUpload(view, false, nil)
}

func (state *State) uploadSFTPDirectory(view *sftpView) {
	if state.options.PickDirectoryFiles != nil {
		state.pickSFTPUploadDirectory(view)
		return
	}
	state.pickNativeUpload(view, true, nil)
}

func (state *State) pickNativeUpload(view *sftpView, recursive bool, run sftpclient.ArchiveCommand) {
	session, hasSession := state.sftpSession(view)
	var initialDirectory string
	if hasSession {
		initialDirectory = state.lastSFTPUploadDir(session.host, session.Address)
	}
	var localPaths []string
	var err error
	if recursive {
		localPaths, err = state.options.OpenDirectories(app.OpenDirectoryOptions{
			Title: state.messages.SFTPUploadDirectoryTitle, InitialDirectory: initialDirectory,
		})
	} else {
		localPaths, err = state.options.OpenFiles(app.OpenFileOptions{
			Title: state.messages.SFTPUploadTitle, InitialDirectory: initialDirectory, AllowMultiple: true,
		})
	}
	if state.handleSFTPPickerError(view, err, state.messages.SFTPUploadCanceled) {
		return
	}
	if len(localPaths) == 0 {
		view.status = sftpStatus{text: state.messages.SFTPUploadCanceled}
		return
	}
	if hasSession {
		state.rememberSFTPLastUpload(session.host, session.Address, filepath.Dir(localPaths[0]))
	}
	var firstError string
	var batch []uint64
	if run != nil && len(localPaths) > 1 {
		var bundle, singles []string
		anyDir := recursive
		for _, localPath := range localPaths {
			info, statErr := os.Lstat(localPath)
			if statErr != nil || info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
				singles = append(singles, localPath)
				continue
			}
			bundle = append(bundle, localPath)
			if info.IsDir() {
				anyDir = true
			}
		}
		if len(bundle) > 1 {
			if id := state.queueCompressedUploadBundle(view, bundle, anyDir, view.path, run); id != 0 {
				batch = append(batch, id)
			} else if firstError == "" {
				firstError = view.errorText
			}
		} else {
			singles = append(singles, bundle...)
		}
		for _, localPath := range singles {
			if id := state.queueUploadPath(view, localPath, recursive, view.path, run); id == 0 && firstError == "" {
				firstError = view.errorText
			} else if id != 0 {
				batch = append(batch, id)
			}
		}
	} else {
		for _, localPath := range localPaths {
			if id := state.queueUploadPath(view, localPath, recursive, view.path, run); id == 0 && firstError == "" {
				firstError = view.errorText
			} else if id != 0 {
				batch = append(batch, id)
			}
		}
	}
	view.recordUploadBatch(batch)
	view.errorText = firstError
}

// queueSFTPUploadTo queues an ordinary upload into the server's folder.
func (state *State) queueSFTPUploadTo(view *sftpView, localPath string, recursive bool, remoteDir string) uint64 {
	return state.queueUploadPath(view, localPath, recursive, remoteDir, nil)
}

func (state *State) queueUploadPath(view *sftpView, localPath string, recursive bool, remoteDir string, run sftpclient.ArchiveCommand) uint64 {
	fallback := false
	if run == nil {
		if automatic, ok := state.automaticArchiveUploadForView(view, recursive); ok {
			run, fallback = automatic, true
		}
	}
	base := filepath.Base(filepath.Clean(localPath))
	name, err := view.remoteFilename(base)
	if err != nil {
		view.errorText = state.sftpNameEncodingError(view, base)
		return 0
	}
	remotePath := path.Join(remoteDir, name)
	id, queued := view.enqueueUploadWithFallback(localPath, remotePath, recursive, run, fallback)
	if !queued {
		view.errorText = state.messages.SFTPUnavailable
		return 0
	}
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPQueuedFmt, base)}
	view.errorText = ""
	state.notifyTransferQueued(view)
	state.refreshSFTPTransfers(view)
	return id
}

func (state *State) refreshSFTPTransfers(view *sftpView) {
	view.transfers = view.worker.Transfers(view.transfers)
	state.syncTransfers(view)
}

func (view *sftpView) recordTransferTargetDir(dir string) {
	clean := path.Clean(dir)
	if clean == "" || clean == "." {
		return
	}
	if !slices.Contains(view.transferTargetDirs, clean) {
		view.transferTargetDirs = append(view.transferTargetDirs, clean)
	}
}

// transferDir is the folder a finished transfer wrote into. A path that is the
// shown folder itself, or has no folder part, belongs to the shown folder.
func (view *sftpView) transferDir(resultPath string) string {
	dir := path.Dir(resultPath)
	if view.path == resultPath || dir == "." || dir == "" {
		return view.path
	}
	return dir
}

func (state *State) sftpViewsForSession(view *sftpView) []*sftpView {
	if view == nil {
		return nil
	}
	session, _ := state.sftpSession(view)
	var views []*sftpView
	if session != nil {
		if mainSession, ok := state.sessionByIDPointer(session.ID); ok && mainSession.files != nil {
			views = append(views, mainSession.files)
		}
		if w := state.sftpWorkspace; w != nil && !w.closed {
			for _, tab := range w.allTabs() {
				if !tab.isLocal() && tab.view != nil && (tab.session.ID == session.ID || (session.HostID != 0 && tab.hostID == session.HostID)) {
					if !slices.Contains(views, tab.view) {
						views = append(views, tab.view)
					}
				}
			}
		}
	}
	if !slices.Contains(views, view) {
		views = append(views, view)
	}
	return views
}

func (state *State) refreshSFTPViewsForDirectory(view *sftpView, targetDir string) {
	if view == nil || targetDir == "" {
		return
	}
	for _, v := range state.sftpViewsForSession(view) {
		if v.worker != nil {
			if v.path == targetDir {
				if v.busy && v.navigation.id != 0 && v.navigation.path == targetDir {
					v.refreshAfterListing = targetDir
				} else {
					state.refreshSFTPDirectory(v, targetDir)
				}
			} else {
				state.refreshSFTPDirectory(v, targetDir)
			}
		}
	}
}

func (state *State) refreshSFTPViewsAfterTransfers(view *sftpView) {
	view.refreshAfterTransfers = false
	targetDirs := view.transferTargetDirs
	view.transferTargetDirs = nil

	views := state.sftpViewsForSession(view)

	for _, v := range views {
		v.forgetListings()
		if v.worker != nil {
			if !v.busy && v.path != "" {
				state.listSFTP(v, v.path)
			} else if v.busy {
				v.refreshAfterListing = v.path
			}
			for _, dir := range targetDirs {
				if dir != v.path && dir != "" {
					state.refreshSFTPDirectory(v, dir)
				}
			}
		}
		if v.detached != nil && v.paneTab != nil {
			v.detached.invalidateDirectoryTreeForView(v)
			v.detached.loadExpandedDirectoryTreeForTab(v.paneTab)
			v.detached.invalidate()
		}
	}
}

// remoteCopyOrigin is where one server-to-server copy reads from. source is
// cleared when the copy settles; the labels stay for the transfer history.
type remoteCopyOrigin struct {
	server, address string
	source          *sftpView
}

// remoteCopyLink is one outgoing server-to-server copy: the view whose worker
// owns it, and that worker's transfer id.
type remoteCopyLink struct {
	state *State
	dest  *sftpView
	id    uint64
}

// safeSFTPName is a name a listing entry may contribute to a source path: one
// component, never the folder itself or its parent.
func safeSFTPName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsRune(name, '/') && !strings.ContainsRune(name, '\x00')
}

// queueRemoteCopies copies entries from source's folder sourceDir into dest's
// folder targetDir without routing them through this computer's disk. The batch
// is one transfer: one source subsystem and one card in the transfer center.
// When the two servers can reach each other with the user's own agent, the
// copy is handed to them entirely (see queueDirectCopies) and this computer
// only watches; a copy that cannot run that way streams through it instead.
func (state *State) queueRemoteCopies(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry) (queued, rejected int) {
	return state.queueRemoteCopiesNow(dest, source, sourceDir, targetDir, entries)
}

func (state *State) queueRemoteCopiesNow(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry) (queued, rejected int) {
	if state.queueDirectCopies(dest, source, sourceDir, targetDir, entries) {
		return len(entries), 0
	}
	return state.queueStreamedCopies(dest, source, sourceDir, targetDir, entries)
}

// queueStreamedCopies is the relayed route: this computer reads from one
// server and writes to the other, in memory, without touching either disk. A
// failed server-run copy falls back straight into it, never into the direct
// attempt again.
func (state *State) queueStreamedCopies(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry) (queued, rejected int) {
	return state.queueStreamedCopiesWithOrigin(dest, source, sourceDir, targetDir, entries, detachedOriginForView(dest), false)
}

func (state *State) queueStreamedCopiesWithOrigin(dest *sftpView, source remoteCopySource, sourceDir, targetDir string, entries []sftpclient.Entry, explicitOrigin *sftpWindow, isFallback bool) (queued, rejected int) {
	if dest == nil || dest.worker == nil || source.open == nil ||
		sourceDir == "" || targetDir == "" || dest.busy {
		return 0, len(entries)
	}
	sources := make([]string, 0, len(entries))
	recursive := false
	for _, entry := range entries {
		if entry.LinkBroken || !safeSFTPName(entry.Name) {
			rejected++
			continue
		}
		sources = append(sources, path.Join(sourceDir, entry.Name))
		recursive = recursive || entry.IsDir()
	}
	if len(sources) == 0 {
		return 0, rejected
	}
	// One file is described by its own name; a batch by the folder it came from.
	sourceRoot := sourceDir
	if len(sources) == 1 {
		sourceRoot = sources[0]
	}
	id, ok := dest.worker.QueueRemoteCopy(sftpclient.RemoteCopyRequest{
		Source:      source.open,
		SourceRoot:  sourceRoot,
		Sources:     sources,
		Destination: targetDir,
		Recursive:   recursive,
		Policy:      sftpclient.ExistingFail,
	})
	if !ok {
		return 0, len(entries)
	}
	if dest.remoteCopies == nil {
		dest.remoteCopies = make(map[uint64]remoteCopyOrigin)
	}
	dest.remoteCopies[id] = remoteCopyOrigin{server: source.server, address: source.address, source: source.view}
	link := remoteCopyLink{state: state, dest: dest, id: id}
	if source.view != nil {
		source.view.outgoingCopies = append(source.view.outgoingCopies, link)
	}
	dest.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPQueuedFmt, targetDir)}
	dest.errorText = ""
	if isFallback {
		dest.transfers = dest.worker.Transfers(dest.transfers)
		state.syncQueuedTransfersWithOrigin(dest, nil, explicitOrigin, map[transferKey]struct{}{{dest, id}: {}})
		if w := detachedOriginForWindow(explicitOrigin); w != nil {
			w.invalidate()
		}
		state.invalidateWindow()
	} else {
		state.notifyTransferQueuedFrom(explicitOrigin)
		state.refreshSFTPTransfers(dest)
	}
	return len(entries) - rejected, rejected
}

// releaseRemoteCopySource lets go of the source view of a copy that settled.
// A source window closed while the copy ran releases its connection now.
func (state *State) releaseRemoteCopySource(dest *sftpView, id uint64) {
	delete(state.directCopies, directCopyKey{dest, id})
	origin, ok := dest.remoteCopies[id]
	if !ok || origin.source == nil {
		return
	}
	src := origin.source
	for index := range src.outgoingCopies {
		if link := src.outgoingCopies[index]; link.dest == dest && link.id == id {
			src.outgoingCopies = append(src.outgoingCopies[:index], src.outgoingCopies[index+1:]...)
			break
		}
	}
	origin.source = nil
	dest.remoteCopies[id] = origin
	if len(src.outgoingCopies) == 0 && src.paneTab != nil && src.paneTab.closed {
		src.paneTab.releaseConnection()
	}
}

// cancelRemoteCopiesFrom cancels every copy still reading from view, for a
// window that its user agreed to close.
func (state *State) cancelRemoteCopiesFrom(view *sftpView) {
	links := append([]remoteCopyLink(nil), view.outgoingCopies...)
	for _, link := range links {
		if link.dest == nil || link.dest.worker == nil {
			continue
		}
		link.dest.worker.CancelTransfer(link.id)
		if link.state != nil {
			link.state.refreshSFTPTransfers(link.dest)
		}
		link.dest.invalidateDetached()
	}
}

func (state *State) openSFTPDialog(view *sftpView, dialog sftpDialogKind) {
	state.openSFTPDialogNow(view, dialog)
}

func (state *State) openSFTPDialogNow(view *sftpView, dialog sftpDialogKind) {
	switch dialog {
	case sftpDialogDelete, sftpDialogMove, sftpDialogChmod, sftpDialogChown:
		if view.compressionProtectsSelection(view.local) {
			return
		}
	}
	if dialog == sftpDialogDelete && !view.local && view.deletingRemote() {
		// A remote deletion is still running; the next one waits for it.
		return
	}
	view.rename = nil
	view.cancelPanelDrag()
	view.dialogEditor = text.Editor{}
	view.dialogEntry = sftpclient.Entry{}
	view.dialogEntries = nil
	view.resetACL()
	view.chmodRecursive = false
	view.extractIntoCurrent = false
	view.dialogError = ""
	view.deleteMethod = sftpDeleteNormal
	if dialog != sftpDialogCreateDirectory && dialog != sftpDialogCreateFile {
		if dialog == sftpDialogDelete || dialog == sftpDialogMove || dialog == sftpDialogChmod {
			for _, row := range selectedSFTPRows(view) {
				view.dialogEntries = append(view.dialogEntries, row.entry)
			}
		}
		entry, ok := state.selectedSFTPEntry(view)
		if !ok && len(view.dialogEntries) == 0 {
			return
		}
		if len(view.dialogEntries) > 0 {
			view.dialogEntry = view.dialogEntries[0]
		} else {
			view.dialogEntry = entry
		}
	}
	switch dialog {
	case sftpDialogMove:
		view.dialogEditor.Insert(view.displayFilename(view.path))
	case sftpDialogChmod:
		view.dialogEditor.Restrict(func(value rune) bool { return value >= '0' && value <= '7' }, 3)
		// A single mode is safe to prefill. With mixed modes the field stays
		// empty and the grid stands down until the user enters what they mean.
		if mode, ok := commonSFTPChmodMode(view.dialogEntries); ok {
			view.dialogEditor.Insert(fmt.Sprintf("%03o", mode))
		}
	case sftpDialogChown:
		// A name is what the listing shows; the number stands in when the
		// server's account files did not name the owner. Typing is not filtered
		// here: submit validates it, so a rejected character is explained
		// instead of quietly disappearing.
		view.dialogEditor.Restrict(acceptSFTPOwnershipRune, sftpOwnershipMaxRunes)
		view.dialogEditor2.Restrict(acceptSFTPOwnershipRune, sftpOwnershipMaxRunes)
		ids := sftpclient.IDNames{}
		if view.worker != nil {
			ids = view.worker.Accounts()
		}
		view.ownership.load(ids)
		owner := sftpOwnershipValue(view.dialogEntry.Owner, view.dialogEntry.UID, view.dialogEntry.HasOwner)
		group := sftpOwnershipValue(view.dialogEntry.Group, view.dialogEntry.GID, view.dialogEntry.HasOwner)
		view.dialogEditor.Insert(owner)
		view.dialogEditor2.Insert(group)
		view.ownership.lastQuery = [2]string{owner, group}
	}
	view.dialog = dialog
}

// openSFTPDeleteForce asks once more before the forced removal: the first
// confirmation already named what goes, and this one says what "force" changes.
// The selected entries stay in the view; no editor is involved.
func (state *State) openSFTPDeleteForce(view *sftpView) {
	if len(view.dialogEntries) == 0 {
		return
	}
	view.dialogError = ""
	view.dialog = sftpDialogDeleteForce
}

func (state *State) closeSFTPDialog(view *sftpView) {
	if view.dialog == sftpDialogBrowseCreateDirectory && view.detached != nil {
		view.detached.cancelBrowseDirectoryPrompt()
	}
	view.ownership.reset()
	view.dialog = sftpDialogNone
	view.linkSourcePath = ""
	view.dialogEditor, view.dialogEditor2 = text.Editor{}, text.Editor{}
	view.dialogEntry = sftpclient.Entry{}
	view.dialogEntries = nil
	view.resetACL()
	view.chmodRecursive = false
	view.extractIntoCurrent = false
	view.deleteMethod = sftpDeleteNormal
	view.downloadPending = nil
	view.downloadConflictName = ""
	view.downloadConflictCount = 0
	view.dialogError = ""
	state.closeSFTPFolderPicker(view)
}

// startSFTPDelete starts the removal the confirmation named. A local removal
// walks the disk on a goroutine; a remote one runs on the worker beside the
// panel's other requests, so the panel stays usable while a large folder goes
// (#2293) and the deletion can still be canceled on its own.
func (state *State) startSFTPDelete(view *sftpView, force bool) {
	entries := slices.Clone(view.dialogEntries)
	if len(entries) == 0 {
		return
	}
	if view.local {
		state.submitLocalDelete(view, force)
		return
	}
	if view.deletingRemote() {
		// One remote deletion at a time: its counters and its summary are
		// the view's own.
		view.dialogError = state.messages.SFTPUnavailable
		return
	}
	view.deleteForce = force
	view.deleteTotal = len(entries)
	view.deleteDone = 0
	view.deleteCompleted = 0
	view.deleteRemoved = nil
	view.deleteRemovedItems = 0
	view.deleteFailed = 0
	view.deleteFailedItems = 0
	view.deleteFirstFailure = ""
	view.deleteDir = view.path
	view.deleteRemaining = entries
	if !state.queueNextSFTPDelete(view) {
		state.resetSFTPDelete(view)
		view.dialogError = state.messages.SFTPUnavailable
		return
	}
	state.closeSFTPDialog(view)
	view.errorText = ""
}

// deletingRemote reports whether a remote deletion is under way. It is not
// view.busy: the deletion does not hold the panel.
func (view *sftpView) deletingRemote() bool {
	return view.deleteTotal > 0
}

// sftpDeleteStatus says which entry a remote deletion is on and, once it has
// removed anything, how many entries are gone.
func (state *State) sftpDeleteStatus(view *sftpView) string {
	removed := view.deleteRemovedItems
	if view.worker != nil {
		removed += view.worker.RemovalProgress()
	}
	if removed == 0 {
		return view.deleteStatus
	}
	return fmt.Sprintf(state.messages.SFTPDeletingProgressFmt, view.deleteStatus, removed)
}

// cancelSFTPDelete stops the remote deletion and nothing else: transfers and
// listings that share the connection go on. The cancel holds for the whole
// selection: an entry already on the wire may still finish, but no further
// entry is queued after it.
func (state *State) cancelSFTPDelete(view *sftpView) {
	if !view.deletingRemote() || view.worker == nil {
		return
	}
	view.deleteCanceled = true
	view.worker.CancelRemovals()
	view.deleteStatus = state.messages.SFTPCanceling
}

// abandonSFTPDelete ends a remote deletion whose worker is being closed or
// replaced, as a sudo switch or a reconnect does. The old worker's result will
// never be read, so the deletion is settled here: what it removed may be
// partial, the cached readings are stale, and the panel must accept a new
// deletion. notify says whether the view stays on screen to tell the user.
func (state *State) abandonSFTPDelete(view *sftpView, notify bool) {
	view.settleAfterDelete = nil
	if !view.deletingRemote() {
		return
	}
	if view.worker != nil {
		view.worker.CancelRemovals()
	}
	dir, removed := view.deleteDir, view.deleteRemoved
	state.resetSFTPDelete(view)
	view.forgetListings()
	if !notify {
		return
	}
	if view.path == dir && !view.busy {
		state.dropSFTPDeletedRows(view, &view.sftpFolder, removed)
	}
	state.fileOpenNotice(view.detached, state.messages.SFTPDeleteSelectionTitle, state.messages.SFTPDeleteSelectionPartial, components.ToastWarning)
}

// resetSFTPDelete forgets the bookkeeping of one removal. The confirmation's
// entries are already gone by the time this runs.
func (state *State) resetSFTPDelete(view *sftpView) {
	view.deleteRemaining = nil
	view.deleteCompleted = 0
	view.deleteRemoved = nil
	view.deleteForce = false
	view.deleteTotal = 0
	view.deleteDone = 0
	view.deleteRemovedItems = 0
	view.deleteFailed = 0
	view.deleteFailedItems = 0
	view.deleteFirstFailure = ""
	view.deleteDir = ""
	view.deleteStatus = ""
	view.deleteCanceled = false
}

func (state *State) queueNextSFTPDelete(view *sftpView) bool {
	entry := view.deleteRemaining[0]
	remotePath := path.Join(view.deleteDir, entry.Name)
	var queued bool
	if entry.IsDir() && !entry.IsLink() {
		if view.deleteForce {
			queued = view.worker.RemoveDirectoryForce(remotePath)
		} else {
			queued = view.worker.RemoveDirectory(remotePath)
		}
	} else {
		if view.deleteForce {
			queued = view.worker.RemoveFileForce(remotePath)
		} else {
			queued = view.worker.RemoveFile(remotePath)
		}
	}
	if queued {
		view.deleteRemaining = view.deleteRemaining[1:]
		if view.deleteTotal > 1 {
			view.deleteStatus = fmt.Sprintf(state.messages.SFTPDeletingCountFmt, view.deleteDone+1, view.deleteTotal)
		} else {
			view.deleteStatus = fmt.Sprintf(state.messages.SFTPDeletingFmt, view.displayFilename(entry.Name))
		}
	}
	return queued
}

func (state *State) finishSFTPDelete(view *sftpView, result sftpclient.Result) {
	if !view.deletingRemote() {
		// No deletion of this view is waiting for it.
		return
	}
	view.deleteDone++
	if result.Err == nil {
		view.deleteCompleted++
		view.deleteRemoved = append(view.deleteRemoved, path.Base(result.Path))
		view.deleteRemovedItems += max(result.Removed, 1)
	} else {
		view.deleteFailed++
		view.deleteFailedItems += max(result.Failures, 1)
		// A forced folder walk deletes as it goes and then reports a partial
		// failure: what the result says it removed still counts even though
		// the entry it was asked to delete stayed.
		view.deleteRemovedItems += result.Removed
		if view.deleteFirstFailure == "" {
			view.deleteFirstFailure = fmt.Sprintf("%s: %s", result.Path, fmt.Sprintf(state.messages.SFTPErrorFmt, result.Err))
		}
	}
	dir := view.deleteDir
	if view.deleteCanceled || errors.Is(result.Err, sftpclient.ErrCanceled) {
		// A cancellation is the user's decision, not a failure, and it holds
		// for the whole selection even when the entry that was on the wire
		// still finished. What the results confirmed is gone, a folder walk
		// may have deleted part of its tree, and neither the rows nor a cached
		// reading can be trusted: drop what left, say it was canceled, and
		// read the folder again.
		removed := view.deleteRemoved
		state.resetSFTPDelete(view)
		state.settleSFTPDelete(view, dir, removed, true, state.messages.SFTPCanceled)
		return
	}
	if view.deleteForce {
		if len(view.deleteRemaining) > 0 && !sftpclient.IsFatalRemoveError(result.Err) && state.queueNextSFTPDelete(view) {
			return
		}
		if len(view.deleteRemaining) > 0 {
			// The worker refused the next entry: those entries were not
			// attempted, and the forced summary must not call the removal done.
			view.deleteFailed++
			view.deleteFailedItems += len(view.deleteRemaining)
			if view.deleteFirstFailure == "" {
				view.deleteFirstFailure = state.messages.SFTPUnavailable
			}
		}
		state.finishSFTPForceDelete(view, result)
		return
	}
	if result.Err == nil && len(view.deleteRemaining) > 0 && state.queueNextSFTPDelete(view) {
		return
	}
	remaining := len(view.deleteRemaining)
	completed := view.deleteCompleted
	removed := view.deleteRemoved
	failedPath := result.Path
	if result.Err == nil && remaining > 0 {
		failedPath = path.Join(dir, view.deleteRemaining[0].Name)
	}
	state.resetSFTPDelete(view)
	if result.Err != nil || remaining > 0 {
		// A removal that stopped part-way may have emptied a folder without
		// removing it, and no result describes what it left; only reading the
		// folder again can say what is there now.
		detail := state.messages.SFTPDeleteSelectionPartial
		if result.Err != nil {
			detail = fmt.Sprintf("%s: %s %s", failedPath, fmt.Sprintf(state.messages.SFTPErrorFmt, result.Err), detail)
		} else {
			detail = fmt.Sprintf("%s: %s %s", failedPath, state.messages.SFTPUnavailable, detail)
		}
		state.fileOpenNotice(view.detached, state.messages.SFTPDeleteSelectionTitle, detail, components.ToastError)
		state.settleSFTPDelete(view, dir, removed, true, "")
		return
	}
	// Every removal succeeded, so the answer already describes the folder: the
	// rows go without reading it again.
	state.settleSFTPDelete(view, dir, removed, false, sftpDeletedStatus(state, completed, result.Path))
}

func sftpDeletedStatus(state *State, completed int, last string) string {
	if completed > 1 {
		return fmt.Sprintf(state.messages.SFTPDeletedCountFmt, completed)
	}
	return fmt.Sprintf(state.messages.SFTPDeletedFmt, last)
}

// finishSFTPForceDelete ends a forced removal. It keeps what it deleted, says
// how many entries were left behind, and reads the folder again because a
// partly emptied folder's remaining rows are not described by any result.
func (state *State) finishSFTPForceDelete(view *sftpView, result sftpclient.Result) {
	completed := view.deleteCompleted
	failed := view.deleteFailed
	removedItems := view.deleteRemovedItems
	failedItems := view.deleteFailedItems
	removed := view.deleteRemoved
	firstFailure := view.deleteFirstFailure
	dir := view.deleteDir
	state.resetSFTPDelete(view)
	if failed > 0 {
		detail := fmt.Sprintf(state.messages.SFTPDeleteForcePartialFmt, removedItems, failedItems)
		if firstFailure != "" {
			detail = firstFailure + " " + detail
		}
		state.fileOpenNotice(view.detached, state.messages.SFTPDeleteSelectionTitle, detail, components.ToastWarning)
		state.settleSFTPDelete(view, dir, removed, true, "")
		return
	}
	state.settleSFTPDelete(view, dir, removed, false, sftpDeletedStatus(state, completed, result.Path))
}

// settleSFTPDelete brings what the panel shows up to date once a remote
// deletion has ended. removed names the entries of dir the results confirmed
// gone; reread says the results do not describe dir, so it is read again.
//
// The deletion ran beside the panel's other work, so the panel may have moved
// on: it may show another folder, or a listing may be on its way that was read
// before the deletion ended. Only what the panel shows now is touched.
func (state *State) settleSFTPDelete(view *sftpView, dir string, removed []string, reread bool, status string) {
	gone := make([]string, len(removed))
	for index, name := range removed {
		gone[index] = path.Join(dir, name)
	}
	if view.busy {
		// A request holds the panel and may answer with what the folder held
		// before the deletion ended. Everything shown is read again once the
		// panel is free.
		view.settleAfterDelete = append(view.settleAfterDelete, sftpDeleteSettle{dir: dir, gone: gone, status: status})
		return
	}
	if view.path != dir {
		// Another folder is shown. A reading of dir or of a folder in it is
		// stale, and a folder the user opened inside a removed one is gone.
		view.forgetListings()
		if sftpPathInside(view.path, gone) {
			view.refreshStatus = sftpStatus{text: status}
			state.listSFTP(view, dir)
		} else if reread && sftpPathInside(view.path, []string{dir}) {
			view.forgetRemovedSFTPEntries()
			state.refreshSFTPDeleteDescendant(view, dir, status)
		} else if status != "" {
			view.status = sftpStatus{text: status}
		}
		return
	}
	if reread {
		view.forgetRemovedSFTPEntries()
		state.dropSFTPDeletedRows(view, &view.sftpFolder, removed)
		if status != "" {
			view.status = sftpStatus{text: status}
			view.refreshStatus = sftpStatus{text: status}
		}
		state.listSFTP(view, view.path)
		return
	}
	view.forgetRemovedSFTPEntries()
	state.dropSFTPDeletedRows(view, &view.sftpFolder, removed)
	if status != "" {
		view.status = sftpStatus{text: status}
	}
}

// sftpDeleteSettle is a remote deletion that ended while the panel was busy:
// the folder its entries were in, and the paths it removed.
type sftpDeleteSettle struct {
	dir    string
	gone   []string
	status string
}

// A partially removed tree may still contain the current directory. Refresh it
// in place, falling back only if that directory itself no longer exists.
func (state *State) refreshSFTPDeleteDescendant(view *sftpView, fallback, status string) {
	if status != "" {
		view.refreshStatus = sftpStatus{text: status}
	}
	nav := state.beginSFTPNavigation(view, false, view.path, sftpNavigationPassive, 0)
	nav.deleteFallback = fallback
	view.navigation = nav
	state.queueSFTPListing(view, view.path, nav)
}

// settleSFTPDeleteWhenIdle reads again what the panel shows once a deletion
// that ended while it was busy can no longer race a listing.
func (state *State) settleSFTPDeleteWhenIdle(view *sftpView) {
	if len(view.settleAfterDelete) == 0 || view.busy {
		return
	}
	pending := view.settleAfterDelete
	view.settleAfterDelete = nil
	view.forgetListings()
	target := view.path
	status := ""
	for _, settle := range pending {
		if settle.status != "" {
			status = settle.status
		}
		if sftpPathInside(target, settle.gone) {
			target = settle.dir
		}
	}
	affected := target != view.path
	fallback := ""
	for _, settle := range pending {
		affected = affected || target == settle.dir || sftpPathInside(target, []string{settle.dir})
		if target != settle.dir && sftpPathInside(target, []string{settle.dir}) {
			fallback = settle.dir
		}
	}
	if affected && target != "" {
		if target == view.path && fallback != "" {
			state.refreshSFTPDeleteDescendant(view, fallback, status)
		} else {
			view.refreshStatus = sftpStatus{text: status}
			state.listSFTP(view, target)
		}
	} else if status != "" {
		view.status = sftpStatus{text: status}
	}
}

// sftpPathInside reports whether remotePath is one of roots or inside one.
func sftpPathInside(remotePath string, roots []string) bool {
	clean := path.Clean(remotePath)
	for _, root := range roots {
		root = path.Clean(root)
		if clean == root || strings.HasPrefix(clean, strings.TrimSuffix(root, "/")+"/") {
			return true
		}
	}
	return false
}

// forgetRemovedSFTPEntries makes what was remembered about the server unusable
// after entries left it: a cached reading still holds them, and a listing read
// before the delete may still arrive. Dropping the cache costs a round trip to
// the next folder opened; keeping any of it could put a deleted row back.
func (view *sftpView) forgetRemovedSFTPEntries() {
	view.forgetListings()
	// A listing read before the delete may still arrive. A follow-up is
	// dropped because it would belong to no accepted listing, and a large
	// listing still being prepared is dropped by the sequence bump; its slot
	// goes too, so no later result thinks it is still being prepared.
	view.acceptedListID = 0
	view.remoteSeq++
	view.preparingID, view.preparingPath = 0, ""
	view.followUpPath, view.followUpEntries = "", nil
}

// dropSFTPDeletedRows takes names a confirmed delete removed out of a folder's
// rows and rebuilds the list in place, so the place, the scroll position and
// the checked rows that stayed keep the state they had.
func (state *State) dropSFTPDeletedRows(view *sftpView, folder *sftpFolder, names []string) {
	if len(names) == 0 {
		return
	}
	gone := make(map[string]struct{}, len(names))
	for _, name := range names {
		gone[name] = struct{}{}
	}
	place := folder.filterPlace()
	folder.setListingRows(slices.DeleteFunc(folder.allRows, func(row sftpRow) bool {
		_, deleted := gone[row.entry.Name]
		return deleted
	}))
	state.applySFTPFilterAt(view, folder, false, place)
	if view.detached != nil {
		entries := make([]sftpclient.Entry, len(folder.allRows))
		for index := range folder.allRows {
			entries[index] = folder.allRows[index].entry
		}
		view.detached.observeDirectoryTreeListingForView(view, folder.path, entries)
	}
	view.invalidateDetached()
}

func (state *State) clickSFTPDialog(view *sftpView, id gfx.ID) {
	if view.acl != nil {
		state.clickACL(view, id)
		return
	}
	if id == hitSFTPACL && state.canOpenACL(view) {
		view.acl = &nfsACLDialog{target: path.Join(view.path, view.dialogEntry.Name), directory: view.dialogEntry.IsDir()}
		state.runACL(view, false)
		return
	}
	if view.dialog == sftpDialogPickFolder {
		switch {
		case id == hitSFTPDialogClose || id == hitSFTPDialogCancel:
			state.cancelSFTPFolder(view)
		case id == hitSFTPDialogSubmit:
			state.chooseSFTPFolder(view)
		case id == hitSFTPPickerUp:
			state.navigateSFTPFolderPicker(view, path.Dir(view.picker.path))
		default:
			if index, ok := id.In(hitSFTPPickerCrumbs); ok && index < len(view.picker.crumbs) {
				state.navigateSFTPFolderPicker(view, view.picker.crumbs[index].path)
			}
		}
		return
	}
	if id == hitSFTPFolderBrowse && view.dialog == sftpDialogMove {
		state.openSFTPFolderPicker(view)
		return
	}
	if view.dialog == sftpDialogExtract && id == hitSFTPExtractDirect {
		view.extractIntoCurrent = !view.extractIntoCurrent
		view.dialogError = ""
		return
	}
	if view.dialog == sftpDialogChown {
		if state.clickSFTPOwnership(view, id) {
			return
		}
	}
	if view.dialog == sftpDialogChmod {
		if id == hitSFTPChmodRecursive {
			view.chmodRecursive = !view.chmodRecursive
			return
		}
		if id.Scope() == hitSFTPChmodBits {
			// A permission checkbox flips one bit of the octal field, so the typed
			// value and the checkboxes always agree (issue #392).
			index := item(id)
			if index < 0 || index > 8 {
				return
			}
			mode, ok := sftpChmodFromDialog(view)
			if !ok {
				return
			}
			mask := uint32(1) << uint(8-index)
			state.setSFTPChmodDialog(view, mode^mask)
		}
	}
	switch id {
	case hitSFTPDialogClose, hitSFTPDialogCancel:
		state.closeSFTPDialog(view)
	case hitSFTPDialogSubmit:
		state.submitSFTPDialog(view)
	case hitSFTPDialogReplace:
		state.resolveSFTPDownloadConflict(view, true)
	}
}

// clickSFTPOwnership handles the ownership dialog's fields and suggestion
// lists. It reports whether it took the click.
func (state *State) clickSFTPOwnership(view *sftpView, id gfx.ID) bool {
	switch {
	case id == hitSFTPChownDismiss:
		view.ownership.closePopups()
		return true
	case id == hitSFTPDialogField || id == hitSFTPDialogField2:
		field := 0
		if id == hitSFTPDialogField2 {
			field = 1
		}
		state.openSFTPOwnershipList(view, field)
		return true
	}
	for field := range 2 {
		if index, ok := id.In(ownershipItemScope(field)); ok {
			state.chooseSFTPOwnership(view, field, index)
			return true
		}
	}
	return false
}

// openSFTPOwnershipList opens one field's suggestions and closes the other's.
func (state *State) openSFTPOwnershipList(view *sftpView, field int) {
	view.ownership.open = [2]bool{}
	view.ownership.open[field] = true
	view.ownership.highlighted[field] = 0
	view.ownership.lastQuery[field] = view.ownershipEditor(field).String()
}

// chooseSFTPOwnership puts one suggested account in the field. The list closes;
// the text stays editable, so an account the server did not list can still be
// typed.
func (state *State) chooseSFTPOwnership(view *sftpView, field, index int) {
	matches := view.ownership.matches(field, view.ownershipEditor(field).String())
	if index < 0 || index >= len(matches) {
		return
	}
	account := matches[index]
	editor := view.ownershipEditor(field)
	editor.SetSelection(text.Range{Start: 0, End: editor.RuneCount()})
	editor.Insert(account.name)
	editor.SetSelection(text.Range{Start: editor.RuneCount(), End: editor.RuneCount()})
	view.ownership.open[field] = false
	view.ownership.lastQuery[field] = account.name
}

// sftpOwnershipKey drives an ownership field's suggestion list before the
// dialog's own Enter and Escape. handled is false when the key belongs to the
// dialog.
func (state *State) sftpOwnershipKey(view *sftpView, event gfx.KeyEvent) (gfx.EventResult, bool) {
	if view.dialog != sftpDialogChown {
		return gfx.EventResult{}, false
	}
	field := -1
	switch event.Target {
	case hitSFTPDialogField:
		field = 0
	case hitSFTPDialogField2:
		field = 1
	}
	if field < 0 {
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	text := view.ownershipEditor(field).String()
	matches := view.ownership.matches(field, text)
	switch event.Key {
	case gfx.KeyUp, gfx.KeyDown:
		if !view.ownership.open[field] {
			state.openSFTPOwnershipList(view, field)
			view.ownership.highlighted[field] = 0
			if event.Key == gfx.KeyUp && len(matches) > 0 {
				view.ownership.highlighted[field] = len(matches) - 1
			}
			return handled, true
		}
		if len(matches) == 0 {
			view.ownership.highlighted[field] = -1
			return handled, true
		}
		index := view.ownership.highlighted[field]
		if event.Key == gfx.KeyDown {
			index = min(max(index+1, 0), len(matches)-1)
		} else {
			index = min(max(index-1, 0), len(matches)-1)
		}
		view.ownership.highlighted[field] = index
		return handled, true
	case gfx.KeyEnter:
		if !view.ownership.open[field] {
			return gfx.EventResult{}, false
		}
		if len(matches) > 0 {
			index := min(max(view.ownership.highlighted[field], 0), len(matches)-1)
			state.chooseSFTPOwnership(view, field, index)
			return handled, true
		}
		view.ownership.open[field] = false
		return handled, true
	case gfx.KeyEscape:
		if view.ownership.open[field] {
			view.ownership.open[field] = false
			return handled, true
		}
	case gfx.KeyTab:
		view.ownership.closePopups()
	}
	return gfx.EventResult{}, false
}

// sftpOwnershipAvailable reports whether the panel can change an owner and a
// group: a remote SFTP listing that carries POSIX ids. An SCP listing carries
// none, and a Windows host has none to carry.
func sftpOwnershipAvailable(session *Session, view *sftpView) bool {
	return !view.local && !view.approximate &&
		session.host.System != sshconn.SystemWindows && session.host.Transfer != transferSCP
}

// sftpOwnershipValue is what the ownership dialog starts a field with: the name
// the listing showed, or the number when the account files had no name.
func sftpOwnershipValue(name string, id uint32, hasOwner bool) string {
	if !hasOwner {
		return ""
	}
	if name != "" {
		return name
	}
	return strconv.FormatUint(uint64(id), 10)
}

// sftpOwnershipRune keeps an account field to what can name a user or group.
func sftpOwnershipRune(value rune) bool {
	return value > ' ' && value != ':' && value != '\x7f'
}

const sftpOwnershipMaxRunes = 64

// acceptSFTPOwnershipRune only bounds the field's length. submit checks the
// characters, so a rejected one is explained instead of quietly dropped.
func acceptSFTPOwnershipRune(rune) bool { return true }

func validSFTPOwnershipValue(value string) bool {
	if value == "" || utf8.RuneCountInString(value) > sftpOwnershipMaxRunes {
		return false
	}
	for _, character := range value {
		if !sftpOwnershipRune(character) {
			return false
		}
	}
	return true
}

// sftpAccountOption is one user or group the server's account files name.
type sftpAccountOption struct {
	name string
	id   uint32
}

// sftpOwnershipMatches is how many suggestions a field shows at once. The
// query narrows the list; a longer menu would cover the dialog.
const sftpOwnershipMatches = 8

// sftpOwnershipUI is the ownership dialog's suggestion state: the account
// files' names, sorted once, and which field's list is open.
type sftpOwnershipUI struct {
	users, groups []sftpAccountOption
	open          [2]bool
	highlighted   [2]int
	lastQuery     [2]string
}

// load replaces the suggestions with the names the worker's listing read.
func (ui *sftpOwnershipUI) load(ids sftpclient.IDNames) {
	ui.users = sortedSFTPAccounts(ids.Users)
	ui.groups = sortedSFTPAccounts(ids.Groups)
	ui.open = [2]bool{}
	ui.highlighted = [2]int{}
	ui.lastQuery = [2]string{}
}

// reset forgets the suggestions: a closed dialog keeps no account names.
func (ui *sftpOwnershipUI) reset() {
	*ui = sftpOwnershipUI{}
}

func (ui *sftpOwnershipUI) closePopups() {
	ui.open = [2]bool{}
}

// matches returns the accounts a field offers for query. Exact names come
// first, then names that start with the query, then names that contain it;
// each group keeps name order. A numeric query matches ids the same way. The
// caller still accepts text that is not in the list.
func (ui *sftpOwnershipUI) matches(field int, query string) []sftpAccountOption {
	accounts := ui.users
	if field == 1 {
		accounts = ui.groups
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return accounts[:min(len(accounts), sftpOwnershipMatches)]
	}
	var tiers [3][]sftpAccountOption
	for _, account := range accounts {
		name := strings.ToLower(account.name)
		id := strconv.FormatUint(uint64(account.id), 10)
		tier := -1
		switch {
		case name == query || id == query:
			tier = 0
		case strings.HasPrefix(name, query) || strings.HasPrefix(id, query):
			tier = 1
		case strings.Contains(name, query) || strings.Contains(id, query):
			tier = 2
		}
		if tier >= 0 && len(tiers[tier]) < sftpOwnershipMatches {
			tiers[tier] = append(tiers[tier], account)
		}
	}
	matches := make([]sftpAccountOption, 0, sftpOwnershipMatches)
	for _, tier := range tiers {
		matches = append(matches, tier...)
		if len(matches) >= sftpOwnershipMatches {
			return matches[:sftpOwnershipMatches]
		}
	}
	return matches
}

func sortedSFTPAccounts(names map[uint32]string) []sftpAccountOption {
	accounts := make([]sftpAccountOption, 0, len(names))
	for id, name := range names {
		accounts = append(accounts, sftpAccountOption{name: name, id: id})
	}
	slices.SortFunc(accounts, func(left, right sftpAccountOption) int {
		if order := strings.Compare(left.name, right.name); order != 0 {
			return order
		}
		if left.id < right.id {
			return -1
		}
		if left.id > right.id {
			return 1
		}
		return 0
	})
	return accounts
}

func (view *sftpView) ownershipEditor(field int) *text.Editor {
	if field == 0 {
		return &view.dialogEditor
	}
	return &view.dialogEditor2
}

func ownershipItemScope(field int) gfx.Scope {
	if field == 0 {
		return hitSFTPChownUserItem
	}
	return hitSFTPChownGroupItem
}

func commonSFTPChmodMode(entries []sftpclient.Entry) (uint32, bool) {
	if len(entries) == 0 {
		return 0, false
	}
	mode := entries[0].Mode.Perm()
	for _, entry := range entries[1:] {
		if entry.Mode.Perm() != mode {
			return 0, false
		}
	}
	return uint32(mode), true
}

func sftpChmodRecursiveAvailable(view *sftpView) bool {
	for _, entry := range view.dialogEntries {
		if entry.IsDir() && !entry.IsLink() {
			return true
		}
	}
	return false
}

// sftpChmodFromDialog reads the dialog's octal field; ok is false while the
// text is not a usable mode.
func sftpChmodFromDialog(view *sftpView) (uint32, bool) {
	mode, err := strconv.ParseUint(strings.TrimSpace(view.dialogEditor.String()), 8, 12)
	if err != nil || mode > 0o777 {
		return 0, false
	}
	return uint32(mode), true
}

// setSFTPChmodDialog replaces the octal field with mode, under the same
// restrictions the dialog opened with.
func (state *State) setSFTPChmodDialog(view *sftpView, mode uint32) {
	view.dialogEditor = text.Editor{}
	view.dialogEditor.Restrict(func(value rune) bool { return value >= '0' && value <= '7' }, 3)
	view.dialogEditor.Insert(fmt.Sprintf("%03o", mode))
}

func (state *State) submitSFTPDialog(view *sftpView) {
	if view.acl != nil {
		state.clickACL(view, hitSFTPDialogSubmit)
		return
	}
	state.submitSFTPDialogNow(view)
}

func (state *State) submitSFTPDialogNow(view *sftpView) {
	value := strings.TrimSpace(view.dialogEditor.String())
	queued := false
	operation := sftpclient.Operation(0)
	status := ""
	switch view.dialog {
	case sftpDialogPickFolder:
		state.chooseSFTPFolder(view)
		return
	case sftpDialogBrowseCreateDirectory:
		if view.detached != nil {
			view.detached.createBrowseDirectory()
		}
		return
	case sftpDialogDownloadConflict:
		state.resolveSFTPDownloadConflict(view, false)
		return
	}
	view.moveAfterRename = false
	switch view.dialog {
	case sftpDialogSymlink:
		state.submitSFTPLink(view)
		return
	case sftpDialogExtract:
		state.submitSFTPExtract(view)
		return
	case sftpDialogCompress:
		state.submitSFTPCompress(view)
		return
	case sftpDialogCreateFile:
		if view.local {
			state.submitLocalFile(view, value)
			return
		}
		if value == "" {
			view.dialogError = state.messages.SFTPErrFileRequired
			return
		}
		if !validRemoteBaseName(value) {
			view.dialogError = state.messages.SFTPErrRenameInvalid
			return
		}
		name, err := view.remoteFilename(value)
		if err != nil {
			view.dialogError = state.sftpNameEncodingError(view, value)
			return
		}
		remotePath := sftpRemotePath(view.path, name)
		queued = view.worker.CreateFile(remotePath)
		operation = sftpclient.OperationCreateFile
		status = fmt.Sprintf(state.messages.SFTPCreatingFileFmt, view.displayFilename(remotePath))
	case sftpDialogCreateDirectory:
		if view.local {
			state.submitLocalDirectory(view, value)
			return
		}
		if value == "" {
			view.dialogError = state.messages.SFTPErrDirectoryRequired
			return
		}
		if !validRemoteBaseName(value) {
			view.dialogError = state.messages.SFTPErrRenameInvalid
			return
		}
		name, err := view.remoteFilename(value)
		if err != nil {
			view.dialogError = state.sftpNameEncodingError(view, value)
			return
		}
		remotePath := sftpRemotePath(view.path, name)
		queued = view.worker.CreateDirectory(remotePath)
		operation = sftpclient.OperationCreateDirectory
		status = fmt.Sprintf(state.messages.SFTPCreatingDirectoryFmt, view.displayFilename(remotePath))
	case sftpDialogMove:
		if value == "" {
			view.dialogError = state.messages.SFTPErrMoveRequired
			return
		}
		if strings.ContainsRune(value, '\x00') {
			view.dialogError = state.messages.SFTPErrMoveInvalid
			return
		}
		typed, err := view.remotePathFromInput(value)
		if err != nil {
			view.dialogError = state.sftpNameEncodingError(view, value)
			return
		}
		folder := sftpRemotePath(view.path, typed)
		if path.Clean(folder) == path.Clean(view.path) {
			view.dialogError = state.messages.SFTPErrMoveSame
			return
		}
		if view.compression.blocksMove(false, view.path, view.dialogEntries, folder) {
			view.dialogError = state.messages.Tools.CompressReserved
			return
		}
		sources := make([]string, 0, len(view.dialogEntries))
		for _, entry := range view.dialogEntries {
			source := path.Join(view.path, entry.Name)
			if entry.IsDir() && !entry.IsLink() && (folder == source || strings.HasPrefix(folder, source+"/")) {
				view.dialogError = state.messages.SFTPErrMoveInside
				return
			}
			sources = append(sources, source)
		}
		if len(sources) > 1 {
			queued = view.worker.MoveSelection(sources, folder)
			operation = sftpclient.OperationMoveSelection
			status = fmt.Sprintf(state.messages.SFTPMovingCountFmt, len(sources))
			break
		}
		source := path.Join(view.path, view.dialogEntry.Name)
		destination := path.Join(folder, view.dialogEntry.Name)
		queued = view.worker.Rename(source, destination)
		operation = sftpclient.OperationRename
		status = fmt.Sprintf(state.messages.SFTPMovingFmt, view.displayFilename(view.dialogEntry.Name))
		view.moveAfterRename = queued
	case sftpDialogDelete:
		if view.deleteMethod == sftpDeleteForce {
			state.openSFTPDeleteForce(view)
			return
		}
		state.startSFTPDelete(view, false)
		return
	case sftpDialogDeleteForce:
		state.startSFTPDelete(view, true)
		return
	case sftpDialogChmod:
		mode, err := strconv.ParseUint(value, 8, 12)
		if err != nil || mode > 0o777 {
			view.dialogError = state.messages.SFTPErrModeInvalid
			return
		}
		entries := view.dialogEntries
		if len(entries) == 0 && view.dialogEntry.Name != "" {
			entries = []sftpclient.Entry{view.dialogEntry}
		}
		if len(entries) == 0 {
			view.dialogError = state.messages.SFTPUnavailable
			return
		}
		recursive := view.chmodRecursive && sftpChmodRecursiveAvailable(view)
		if view.local {
			// This computer's entries take the mode from os.Chmod; the dialog
			// and its recursive option are the server's dialog unchanged.
			state.submitLocalChmod(view, uint32(mode), entries, recursive)
			return
		}
		sources := make([]string, 0, len(entries))
		for _, entry := range entries {
			sources = append(sources, path.Join(view.path, entry.Name))
		}
		if len(sources) > 1 || recursive {
			queued = view.worker.ChmodSelection(sources, os.FileMode(mode), recursive)
			operation = sftpclient.OperationChmodSelection
			status = fmt.Sprintf(state.messages.SFTPChangingPermissionsCountFmt, len(sources))
		} else {
			queued = view.worker.Chmod(sources[0], os.FileMode(mode))
			operation = sftpclient.OperationChmod
			status = fmt.Sprintf(state.messages.SFTPChangingPermissionsFmt, view.displayFilename(view.dialogEntry.Name))
		}
	case sftpDialogChown:
		owner := value
		group := strings.TrimSpace(view.dialogEditor2.String())
		if owner == "" || group == "" {
			view.dialogError = state.messages.SFTPErrOwnershipRequired
			return
		}
		if !validSFTPOwnershipValue(owner) || !validSFTPOwnershipValue(group) {
			view.dialogError = state.messages.SFTPErrOwnershipInvalid
			return
		}
		remotePath := path.Join(view.path, view.dialogEntry.Name)
		queued = view.worker.Chown(remotePath, owner, group)
		operation = sftpclient.OperationChown
		status = fmt.Sprintf(state.messages.SFTPChangingOwnershipFmt, view.displayFilename(view.dialogEntry.Name))
	}
	if !queued {
		view.dialogError = state.messages.SFTPUnavailable
		return
	}
	state.closeSFTPDialog(view)
	view.busy = true
	view.operation = operation
	view.status = sftpStatus{text: status}
	view.errorText = ""
}

func sftpRemotePath(current, value string) string {
	if path.IsAbs(value) {
		return path.Clean(value)
	}
	return path.Join(current, value)
}

func validRemoteBaseName(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, `/\`+"\x00")
}

func (state *State) sftpUploadStatus(result sftpclient.Result) string {
	if result.Skipped.Files == 0 {
		return fmt.Sprintf(state.messages.SFTPUploadedFmt, formatBytes(result.Bytes), result.Path)
	}
	status := state.uploadSkipStatus(result.Files, result.Skipped)
	if result.Files > result.Skipped.Files {
		status += " · " + formatBytes(result.Bytes-result.Skipped.Bytes)
	}
	return status + "  " + result.Path
}

func (state *State) pumpSFTP(session *Session) {
	if session.files == nil {
		return
	}
	view := session.files
	state.pumpFileConnection(session, view)
	// A panel showing a container still has the host view behind it, and that
	// view's own file connection goes on connecting or waiting for a prompt.
	if host := session.filesHost; host != nil && host != view {
		state.pumpFileConnection(session, host)
	}
	for _, other := range sessionSFTPViews(session) {
		if other != nil && other != view && other != session.filesHost {
			state.pumpFileConnection(session, other)
		}
	}
	state.pumpACL(view)
	state.pumpSFTPArchive(session, view)
	state.pumpSFTPEditor(session, view)
	defer func() {
		// Extraction still owns the panel. Compression runs beside navigation.
		if view.extracting && view.compression == nil {
			view.busy = true
		}
	}()
	if view.worker == nil {
		if view.dialog == sftpDialogPickFolder && view.picker.loading {
			view.picker.loading = false
			view.picker.err = state.messages.SFTPUnavailable
		}
		return
	}
	if !view.busy {
		// A view that is ready again is what an interrupted upload or download
		// was waiting for; its partial file is verified before it continues.
		state.resumeInterruptedTransfers(view)
	}
	state.refreshSFTPTransfers(view)
	// Folders that received a finished transfer in this pass. They are read
	// again once the pass has drained its results, while other transfers may
	// still be running.
	var batchTargetDirs []string
	noteBatchDir := func(dir string) {
		clean := path.Clean(dir)
		if clean != "" && clean != "." && !slices.Contains(batchTargetDirs, clean) {
			batchTargetDirs = append(batchTargetDirs, clean)
		}
	}
	for {
		select {
		case result, ok := <-view.worker.Results():
			if !ok {
				return
			}
			if state.acceptSFTPFolderPickerResult(view, result) {
				continue
			}
			if result.Operation == sftpclient.OperationList && !result.Background && !result.FollowUp && result.ListID != 0 && result.ListID != view.navigation.id {
				if result.Path == view.abandonedPath {
					view.abandonedPath = ""
					if view.navigation.id == 0 {
						view.busy = false
					}
				}
				continue
			}
			if result.Operation == sftpclient.OperationList && !result.FollowUp && view.reverifyPending {
				state.reconcileDocumentsAfterReverify(view, result.Err == nil)
			}
			if result.Operation == sftpclient.OperationList && result.Err == nil {
				view.approximate = result.Approximate
				view.adoptSFTPFilenameEncoding(session.host.Encoding)
			}
			if result.Operation == sftpclient.OperationList && result.Background && view.detached != nil && view.detached.acceptDirectoryTreeResultForView(view, result) {
				continue
			}
			if result.Background && result.FollowUp {
				if id, pending := view.prefetching[result.Path]; pending && (result.ListID == 0 || id == result.ListID) {
					state.finishSFTPPrefetch(view, result)
					continue
				}
			}
			if result.FollowUp {
				if result.Err != nil {
					continue // the listing on show stands, with its links unresolved
				}
				if result.ListID != 0 {
					shown := result.ListID == view.acceptedListID && result.Path == view.path && !view.busy
					preparing := result.ListID == view.preparingID && result.Path == view.preparingPath
					if !shown && !preparing {
						continue
					}
				}
				// The links of a listing resolved after it was shown. Refresh the
				// rows without touching the selection or the scroll position; a
				// listing already in flight supersedes this one.
				view.remember(result.Path, result.Entries)
				if view.path == result.Path && !view.busy {
					if !sameResolvedSFTPListing(view.allRows, result.Entries) {
						state.updateSFTPRows(view, result.Entries)
					}
				} else if view.preparingPath == result.Path && (result.ListID == 0 || result.ListID == view.preparingID) {
					// The first rows are still being prepared; the follow-up has the
					// targets and must win over the initial entries.
					view.followUpPath, view.followUpEntries = result.Path, result.Entries
				}
				continue
			}
			if result.Background {
				state.finishSFTPPrefetch(view, result)
				continue
			}
			if state.externalEditResult(session, view, result) {
				continue
			}
			if result.TransferID != 0 {
				if result.Err != nil {
					if errors.Is(result.Err, sftpclient.ErrCanceled) {
						view.status = sftpStatus{text: state.messages.SFTPCanceled}
					} else if sftpclient.DestinationConflictOf(result.Err) != sftpclient.NoConflict {
						state.refreshSFTPTransfers(view)
						if !state.applyPendingTransferConflicts(view, result.TransferID) {
							state.showTransferConflict(view)
						}
					} else {
						view.errorText = state.formatSFTPError(result.Err)
					}
				} else if result.Operation == sftpclient.OperationUpload {
					view.refreshAfterTransfers = true
					view.refreshStatus = sftpStatus{text: state.sftpUploadStatus(result)}
					view.status = view.refreshStatus
					if result.Path != "" {
						dir := view.transferDir(result.Path)
						view.recordTransferTargetDir(dir)
						noteBatchDir(dir)
					}
				} else if result.Operation == sftpclient.OperationRemoteCopy || result.Operation == sftpclient.OperationDirectCopy {
					view.refreshAfterTransfers = true
					if result.Operation == sftpclient.OperationDirectCopy && result.Recursive && result.Bytes == 0 {
						view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPCopiedUnknownSizeFmt, result.Path)}
					} else {
						view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPCopiedFmt, formatBytes(result.Bytes), result.Path)}
					}
					view.status = view.refreshStatus
					if result.Path != "" {
						dir := view.transferDir(result.Path)
						view.recordTransferTargetDir(dir)
						noteBatchDir(dir)
					}
				} else if result.Skipped.Files > 0 {
					view.status = sftpStatus{text: state.messages.Transfers.Skipped}
				} else {
					view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPDownloadedFmt, formatBytes(result.Bytes), result.LocalPath)}
				}
				state.refreshSFTPTransfers(view)
				if result.Operation == sftpclient.OperationDownload && result.Err == nil && result.Skipped.Files == 0 {
					state.refreshLocalViewsForDownload(result.LocalPath)
				}
				state.applyPendingTransferConflicts(view, 0)
				continue
			}
			if result.Operation == sftpclient.OperationRemoveFile || result.Operation == sftpclient.OperationRemoveDirectory {
				// Every removal the confirmation started comes back here, not
				// only the ones with entries left in a queue: each completion
				// must also forget the method and counters it ran with.
				state.finishSFTPDelete(view, result)
				continue
			}
			if view.detached != nil && view.detached.browseDirectoryCreatedForView(view, result) {
				continue
			}
			view.busy = false
			if result.Operation == sftpclient.OperationList && view.restorePath != "" {
				restoring := result.Path == view.restorePath
				view.restorePath = ""
				var status *sftp.StatusError
				if restoring && (sftpclient.IsPathNotFound(result.Err) || errors.Is(result.Err, os.ErrPermission) ||
					errors.As(result.Err, &status) && status.FxCode() == sftp.ErrSSHFxPermissionDenied) {
					state.showSFTPPathErrorAt(view, result.Path, result.Err)
					view.sftpFolder.history = sftpHistory{}
					state.listSFTP(view, "")
					continue
				}
			}
			if result.Operation == sftpclient.OperationChmodSelection {
				if result.Err != nil {
					detail := fmt.Sprintf(state.messages.SFTPErrorFmt, result.Err)
					if errors.Is(result.Err, sftpclient.ErrCanceled) {
						detail = state.messages.SFTPCanceled
					}
					state.fileOpenNotice(view.detached, state.messages.SFTPPermissionsTitle, detail, components.ToastError)
				}
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPPermissionsChangedCountFmt, result.Files, result.Mode.Perm())}
				state.listSFTP(view, view.path)
				continue
			}
			if result.Operation == sftpclient.OperationMoveSelection {
				if result.Err != nil {
					detail := fmt.Sprintf(state.messages.SFTPErrorFmt, result.Err)
					if errors.Is(result.Err, sftpclient.ErrCanceled) {
						detail = state.messages.SFTPCanceled
					}
					state.fileOpenNotice(view.detached, state.messages.SFTPMoveTitle, detail, components.ToastError)
				}
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPMovedCountFmt, result.Files, result.Destination)}
				targetDir := view.moveTargetDir
				view.moveTargetDir = ""
				state.listSFTP(view, view.path)
				if view.detached != nil {
					view.detached.refreshDirectoryTreeNodeForView(view, view.path)
					view.detached.refreshDirectoryTreeNodeForView(view, targetDir)
				}
				continue
			}
			if result.Operation == sftpclient.OperationRename && result.Err != nil {
				if !view.moveAfterRename && !errors.Is(result.Err, sftpclient.ErrCanceled) {
					state.fileOpenNotice(view.detached, state.messages.SFTPRename, state.formatSFTPError(result.Err), components.ToastError)
				}
				view.moveAfterRename = false
				view.keepRenameSelection = false
			}
			if result.Operation == sftpclient.OperationList && result.ListID == 0 && view.abandonedPath != "" && result.Path == view.abandonedPath {
				// The user canceled this navigation: keep the listing they are
				// looking at, whatever the late result says.
				view.abandonedPath = ""
				continue
			}
			locateMissing := false
			if result.Operation == sftpclient.OperationList && result.Err != nil && result.Path == view.terminalPath {
				locateMissing = view.terminalLocate && sftpclient.IsPathNotFound(result.Err)
				view.terminalPath, view.terminalLocate = "", false
			}
			if result.Operation == sftpclient.OperationList && result.ListID == view.navigation.id &&
				view.navigation.deleteFallback != "" && sftpclient.IsPathNotFound(result.Err) {
				state.listSFTP(view, view.navigation.deleteFallback)
				continue
			}
			if result.Operation == sftpclient.OperationList && result.Err != nil && view.detached != nil && view.detached.browseListingFailedForView(view, result.Path, result.Err) {
				continue
			}
			if result.Operation == sftpclient.OperationList && view.pathRequest != "" && result.Path == view.pathRequest {
				view.pathRequest = ""
				if result.Err != nil && !errors.Is(result.Err, sftpclient.ErrCanceled) {
					view.navigation = sftpNavigation{}
					state.showSFTPPathErrorAt(view, result.Path, result.Err)
					view.errorText = ""
					view.setItemCountStatus(sftpItems, len(view.active().rows))
					continue
				}
				if result.Err == nil && !state.sftpPathInput {
					// The accepted path replaces the editor with breadcrumbs; hand
					// the keyboard to the control that takes its place.
					if view.sftpFolder.pathEditing && view.detached != nil && view.paneTab != nil {
						if side, ok := view.detached.sideOfTab(view.paneTab); ok {
							view.detached.pendingFocus = sftpWindowPathEdit[side]
						}
					}
					view.sftpFolder.pathEditing = false
				}
			}
			if result.Err != nil {
				if state.separateFileConnection(session, view, result) {
					continue
				}
				if result.Operation == sftpclient.OperationList {
					view.navigation = sftpNavigation{}
				}
				view.refreshStatus = sftpStatus{}
				if errors.Is(result.Err, sftpclient.ErrCanceled) {
					view.status = sftpStatus{text: state.messages.SFTPCanceled}
				} else if locateMissing {
					// The folder the explicit locate was about to validate has gone.
					// Say so, leave the panel on the server side, and send no cd.
					view.errorText = state.messages.Tools.FilesLocateTerminalMissing
					if view.status == (sftpStatus{text: view.listingStatus}) {
						view.status = sftpStatus{}
					}
					view.listingStatus = ""
				} else {
					view.errorText = state.formatSFTPError(result.Err)
				}
				continue
			}
			switch result.Operation {
			case sftpclient.OperationList:
				nav := view.navigation
				entries := result.Entries
				if result.LinksPending {
					entries = seedKnownSFTPLinks(view, result.Path, entries)
				}
				view.remember(result.Path, entries)
				view.remoteSeq++
				view.preparingPath, view.followUpPath, view.followUpEntries = "", "", nil
				if len(entries) > sftpPrepInlineEntries {
					view.busy = true // navigation completes only when its prepared rows are published
					seq := view.remoteSeq
					view.preparingPath = result.Path
					view.preparingID = result.ListID
					view.startListingStatus(state.messages.SFTPLoading)
					encoding := view.filenameEncoding
					go func() {
						rows := prepareRemoteSFTPRows(nil, entries, encoding)
						state.aiPost(func(*State) {
							if seq != view.remoteSeq {
								return
							}
							if view.followUpPath == result.Path && view.followUpEntries != nil {
								rows = prepareRemoteSFTPRows(nil, view.followUpEntries, encoding)
							}
							view.preparingPath, view.followUpPath, view.followUpEntries = "", "", nil
							state.applySFTPListingNavigation(view, result.Path, rows, nav, result.ListID)
						})
					}()
					continue
				}
				state.showSFTPListingNavigation(view, result.Path, entries, nav, result.ListID)
			case sftpclient.OperationDownload:
				view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPDownloadedFmt, formatBytes(result.Bytes), result.LocalPath)}
				state.refreshLocalViewsForDownload(result.LocalPath)
			case sftpclient.OperationUpload:
				view.refreshStatus = sftpStatus{text: state.sftpUploadStatus(result)}
				if result.Path != "" {
					view.recordTransferTargetDir(view.transferDir(result.Path))
				}
				state.refreshSFTPViewsAfterTransfers(view)
			case sftpclient.OperationCreateFile:
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPFileCreatedFmt, result.Path)}
				state.listSFTP(view, view.path)
			case sftpclient.OperationCreateDirectory:
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPDirectoryCreatedFmt, result.Path)}
				state.prepareSFTPReveal(view, &view.sftpFolder, sftpReveal{dir: view.path, name: path.Base(result.Path)})
				state.listSFTP(view, view.path)
			case sftpclient.OperationRename:
				view.forgetListings()
				wasMove := view.moveAfterRename
				targetDir := view.moveTargetDir
				if wasMove {
					view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPMovedFmt, result.Path, result.Destination)}
				} else {
					if !view.keepRenameSelection && path.Dir(result.Destination) == view.path {
						view.reveal = sftpReveal{dir: view.path, name: path.Base(result.Destination)}
					}
					state.fileOpenNotice(view.detached, state.messages.SFTPRename,
						fmt.Sprintf(state.messages.SFTPRenamedFmt, view.displayFilename(path.Base(result.Path)), view.displayFilename(path.Base(result.Destination))), components.ToastSuccess)
				}
				view.moveAfterRename = false
				view.moveTargetDir = ""
				if view.keepRenameSelection {
					nav := state.beginSFTPNavigation(view, false, view.path, sftpNavigationRefresh, 0)
					state.queueSFTPListing(view, view.path, nav)
				} else {
					state.listSFTP(view, view.path)
				}
				view.keepRenameSelection = false
				if wasMove && view.detached != nil {
					view.detached.refreshDirectoryTreeNodeForView(view, view.path)
					view.detached.refreshDirectoryTreeNodeForView(view, targetDir)
				}
			case sftpclient.OperationReadLink:
				state.showSFTPSaveLinkAs(view, result)
			case sftpclient.OperationSaveLinkAs:
				view.forgetListings()
				view.status = sftpStatus{text: fmt.Sprintf(state.messages.Tools.LinkCreatedFmt, view.displayFilename(path.Base(result.Path)), view.displayFilename(result.Destination))}
				if path.Dir(result.Path) == view.path {
					view.reveal = sftpReveal{dir: view.path, name: path.Base(result.Path)}
					view.refreshStatus = view.status
					state.listSFTP(view, view.path)
				}
			case sftpclient.OperationSymlink:
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.Tools.LinkCreatedFmt, path.Base(result.Path), result.Destination)}
				state.listSFTP(view, view.path)
			case sftpclient.OperationChmod:
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPPermissionsChangedFmt, result.Path, result.Mode.Perm())}
				state.listSFTP(view, view.path)
			case sftpclient.OperationChown:
				view.forgetListings()
				view.refreshStatus = sftpStatus{text: fmt.Sprintf(state.messages.SFTPOwnershipChangedFmt, result.Owner, result.Group, result.Path)}
				state.listSFTP(view, view.path)
			case sftpclient.OperationOpenDocument:
				state.saveSFTPEditCopy(view, result.Path, result.Data)
			}
		default:
			for _, dir := range batchTargetDirs {
				state.refreshSFTPViewsForDirectory(view, dir)
			}
			state.refreshSFTPTransfers(view)
			if view.refreshAfterTransfers && !view.busy && !sftpTransfersActive(view.transfers) {
				state.refreshSFTPViewsAfterTransfers(view)
			}
			state.settleSFTPDeleteWhenIdle(view)
			return
		}
	}
}

func sftpTransfersActive(transfers []sftpclient.TransferSnapshot) bool {
	for index := range transfers {
		if state := transfers[index].State; state == sftpclient.TransferQueued || state == sftpclient.TransferRunning || state == sftpclient.TransferPaused {
			return true
		}
	}
	return false
}

// sftpModifiedLayout is the modification time both file lists show.
const sftpModifiedLayout = "2006/01/02 15:04"

func prepareSFTPRows(rows []sftpRow, entries []sftpclient.Entry) []sftpRow {
	if cap(rows) < len(entries) || cap(rows) > 2*len(entries) {
		rows = make([]sftpRow, len(entries))
	} else {
		if len(entries) < len(rows) {
			clear(rows[len(entries):])
		}
		rows = rows[:len(entries)]
	}
	for i, entry := range entries {
		icon, mono := sftpFileIcon(entry)
		rows[i] = sftpRow{entry: entry, icon: icon, mono: mono, hidden: strings.HasPrefix(entry.Name, ".")}
	}
	return rows
}

// sftpPermissionBits includes the special POSIX bits above the nine rwx bits.
func sftpPermissionBits(mode os.FileMode) uint32 {
	bits := uint32(mode.Perm())
	if mode&os.ModeSetuid != 0 {
		bits |= 0o4000
	}
	if mode&os.ModeSetgid != 0 {
		bits |= 0o2000
	}
	if mode&os.ModeSticky != 0 {
		bits |= 0o1000
	}
	return bits
}

// sftpPermissionText uses the same ten characters as ls -l. Go's FileMode
// prints special bits as prefixes instead of sharing the execute positions.
func sftpPermissionText(mode os.FileMode) string {
	text := []byte(mode.Perm().String())
	switch {
	case mode&os.ModeSymlink != 0:
		text[0] = 'l'
	case mode.IsDir():
		text[0] = 'd'
	case mode&os.ModeNamedPipe != 0:
		text[0] = 'p'
	case mode&os.ModeSocket != 0:
		text[0] = 's'
	case mode&os.ModeDevice != 0:
		if mode&os.ModeCharDevice != 0 {
			text[0] = 'c'
		} else {
			text[0] = 'b'
		}
	case mode&os.ModeIrregular != 0:
		text[0] = '?'
	}
	special := func(pos int, on, off byte) {
		if text[pos] == 'x' {
			text[pos] = on
		} else {
			text[pos] = off
		}
	}
	if mode&os.ModeSetuid != 0 {
		special(3, 's', 'S')
	}
	if mode&os.ModeSetgid != 0 {
		special(6, 's', 'S')
	}
	if mode&os.ModeSticky != 0 {
		special(9, 't', 'T')
	}
	return string(text)
}

func (row *sftpRow) columnText(key sftpColumnKey) string {
	if key == sftpColumnName {
		return row.filenameLabel()
	}
	return row.metadata()[key-1]
}

// The width pass reads just these labels without populating the metadata
// cache for every file in a large directory. A calculated folder size lives
// in the cache and takes precedence over the directory placeholder.
func (row *sftpRow) sizeText() string {
	if row.columns != nil {
		return row.columns[sftpColumnSize-1]
	}
	if row.entry.IsDir() {
		return "—"
	}
	return formatBytes(row.entry.Size)
}

// Retain the complete metadata only for entries that actually paint.
func (row *sftpRow) metadata() *[sftpColumnCount - 1]string {
	if row.columns == nil {
		entry := row.entry
		row.columns = &[sftpColumnCount - 1]string{
			sftpColumnSize - 1:        row.sizeText(),
			sftpColumnModified - 1:    entry.ModTime.Local().Format(sftpModifiedLayout),
			sftpColumnOwner - 1:       sftpOwnershipValue(entry.Owner, entry.UID, entry.HasOwner),
			sftpColumnGroup - 1:       sftpOwnershipValue(entry.Group, entry.GID, entry.HasOwner),
			sftpColumnPermissions - 1: sftpPermissionText(entry.Mode),
		}
	}
	return row.columns
}

func prepareSFTPCrumbs(crumbs []sftpCrumb, remotePath string) []sftpCrumb {
	crumbs = crumbs[:0]
	cleaned := path.Clean(remotePath)
	if strings.HasPrefix(cleaned, "/") {
		crumbs = append(crumbs, sftpCrumb{label: "/", path: "/"})
	}
	current := ""
	for _, part := range strings.Split(strings.Trim(cleaned, "/"), "/") {
		if part == "" || part == "." {
			continue
		}
		current = path.Join(current, part)
		if strings.HasPrefix(cleaned, "/") {
			current = "/" + strings.TrimPrefix(current, "/")
		}
		crumbs = append(crumbs, sftpCrumb{label: part, path: current})
	}
	return crumbs
}

func formatBytes(size int64) string {
	if size < 1024 {
		return strconv.FormatInt(size, 10) + " B"
	}
	units := [...]string{"KB", "MB", "GB", "TB"}
	value := float64(size)
	unit := units[0]
	for index := 0; index < len(units); index++ {
		value /= 1024
		unit = units[index]
		if value < 1024 || index == len(units)-1 {
			break
		}
	}
	return strconv.FormatFloat(value, 'f', 1, 64) + " " + unit
}

// scrollSFTP moves the file list. As everywhere in Viva a positive delta reveals
// rows below; trackpad travel smaller than a row is kept until it adds up.
func (state *State) scrollSFTP(view *sftpView, event gfx.ScrollEvent) gfx.EventResult {
	if view == nil {
		return gfx.EventResult{Handled: true}
	}
	if view.bookmarksOpen {
		// The places menu is a page menu; the page owns its wheel.
		return gfx.EventResult{Handled: true}
	}
	folder := view.active()
	// The List owns the offset and is part of the workbench page: WindowConfig's
	// wheel routing finds it under the pointer with the event's own coordinates.
	// One over the panel's other chrome still scrolls the List, as it did before
	// the List existed.
	if scroll := folder.listScroll; scroll != nil && (len(folder.shownRows()) > folder.visibleRows || scroll.MaxX() > 0) {
		result := scroll.Wheel(event)
		state.syncSFTPListOffset(folder)
		return result
	}
	if folder.visibleRows <= 0 || len(folder.shownRows()) <= folder.visibleRows {
		return gfx.EventResult{Handled: true}
	}
	return scrollFolder(folder, event)
}

// syncSFTPListOffset copies the List's offset back into the fields the drop
// target, the legacy row identities and the tests read between paints.
func (state *State) syncSFTPListOffset(folder *sftpFolder) {
	if folder.listScroll == nil {
		return
	}
	folder.scrollOffset = folder.listScroll.Offset
	folder.scrollX = folder.listScroll.OffsetX
	folder.first = max(0, int(folder.scrollOffset/sftpRowHeight))
}

// sftpListActivateKey opens the row Enter is pressed on. The List's key route
// would take Enter as its own submission first, so this runs before it.
func (state *State) sftpListActivateKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Key != gfx.KeyEnter || event.Repeat || event.Modifiers != 0 ||
		state.activeSection != sectionTerminal || state.modalBlocksPanel() {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	if view.dialog != sftpDialogNone {
		return gfx.EventResult{}, false
	}
	folder := view.active()
	index, ok := folder.listRow(event.Target)
	if !ok || view.busy && !view.local {
		return gfx.EventResult{}, false
	}
	if folder.searching() {
		state.pressSFTPSearchResult(view, folder, index, true)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if index >= len(folder.rows) {
		return gfx.EventResult{}, false
	}
	folder.selected = index
	if view.local {
		state.openLocalSelected(view)
	} else {
		state.openSelectedSFTP(view)
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// fitSFTP keeps every list's first row inside its rows after the layout moved.
func (state *State) fitSFTP(size gfx.Size) {
	for index := range state.sessions {
		if view := state.sessions[index].files; view != nil {
			view.first = min(view.first, max(0, len(view.shownRows())-view.visibleRows))
			view.lfolder.first = min(view.lfolder.first, max(0, len(view.lfolder.shownRows())-view.lfolder.visibleRows))
		}
	}
}

func (state *State) formatSFTPError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, sftpclient.ErrDownloadSymlink) {
		return fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrDownloadSymlink)
	}
	if errors.Is(err, sftpclient.ErrDownloadDirectory) {
		return fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrDownloadDirectory)
	}
	if errors.Is(err, sftpclient.ErrDestinationExists) || errors.Is(err, os.ErrExist) {
		return fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrDirectoryExists)
	}
	if errors.Is(err, sshconn.ErrInteractiveOnly) {
		return fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrInteractiveOnly)
	}
	if errors.Is(err, os.ErrPermission) {
		return fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrPermissionDenied)
	}
	var status *sftp.StatusError
	if errors.As(err, &status) {
		switch status.FxCode() {
		case sftp.ErrSSHFxPermissionDenied:
			return fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrPermissionDenied)
		}
	}
	return fmt.Sprintf(state.messages.SFTPErrorFmt, state.sftpErrorText(err.Error()))
}

// Transfer snapshots keep only the error text. Some servers also return
// SSH_FX_FAILURE with a permission message instead of SSH_FX_PERMISSION_DENIED.
func (state *State) sftpErrorText(reason string) string {
	switch {
	case reason == sftpclient.ErrArchivePacking.Error():
		return state.messages.SFTPArchivePackingUnavailable
	case reason == sftpclient.ErrArchiveMismatch.Error():
		return state.messages.SFTPArchiveMismatch
	case reason == sftpclient.ErrArchiveUnavailable.Error():
		return state.messages.SFTPArchiveUnavailable
	case strings.EqualFold(reason, "permission denied"),
		strings.HasSuffix(reason, ": permission denied"),
		strings.HasSuffix(reason, " (SSH_FX_PERMISSION_DENIED)"),
		strings.EqualFold(reason, `sftp: "permission denied" (SSH_FX_FAILURE)`):
		return state.messages.SFTPErrPermissionDenied
	}
	return reason
}

func (state *State) sftpKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.panelContainerMenu.open && !event.Release && !event.Repeat && event.Modifiers == 0 && event.Key == gfx.KeyEscape {
		state.closePanelContainerMenu()
		state.invalidateWindow()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Target == hitSFTPParentRow && !event.Release && !event.Repeat && event.Modifiers == 0 &&
		(event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && state.activateSFTPParentRow() {
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil && !state.modalBlocksPanel() {
		view := session.files
		if result := state.sftpRenameKey(view, event); result.Handled {
			return result, true
		}
		if !event.Repeat && sftpParentChord(event) && (view.active().onListSurface(event.Target) || event.Target == hitSFTPParentRow) &&
			!state.sftpMenu.open && view.rename == nil && view.panelRowsReady(view.active()) && state.activateSFTPParentRow() {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPListBackground}, true
		}
		if state.activeSection == sectionTerminal && !event.Release && !event.Repeat && event.Modifiers == 0 &&
			event.Key == gfx.KeyF2 && !state.panelContainerMenu.open &&
			state.terminalSession(event.Target) == nil && state.terminalPageSession(event.Target) == nil &&
			state.beginSFTPRename(view) {
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		if result, handled := state.sftpOwnershipKey(session.files, event); handled {
			return result, true
		}
	}
	if result, handled := state.sftpListActivateKey(event); handled {
		return result, true
	}
	if result, handled := state.sftpHistoryKey(event); handled {
		return result, true
	}
	if result, handled := state.sftpPathKey(event); handled {
		return result, true
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil || state.modalBlocksPanel() || event.Repeat {
		return gfx.EventResult{}, false
	}
	// The transfer center is an overlay above the file panel: while it is open
	// the keys, Escape included, are the center's.
	if !state.moduleWindows.detachedInput && state.transfers.open {
		return gfx.EventResult{}, false
	}
	view := session.files
	if view.dialog != sftpDialogNone {
		if result, handled := state.sftpFolderPickerKey(view, event); handled {
			return result, true
		}
		switch event.Key {
		case gfx.KeyEscape:
			state.clickSFTPDialog(view, hitSFTPDialogCancel)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case gfx.KeyEnter:
			if event.Target == hitSFTPDialogField || event.Target == hitSFTPDialogField2 || event.Target == hitSFTPDialogSubmit || (view.dialog == sftpDialogExtract && event.Target == hitSFTPExtractDirect && event.Modifiers == 0) {
				if view.dialog == sftpDialogCompress || view.dialog == sftpDialogExtract {
					if editor := state.sftpEditor(event.Target); editor != nil {
						if _, composing := editor.Composition(); composing {
							return gfx.EventResult{Handled: true}, true
						}
					}
				}
				state.submitSFTPDialog(view)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		return gfx.EventResult{}, false
	}
	// A terminal keeps its own keys: an open file panel is no reason to take
	// Escape away from the shell the user is typing into.
	if state.terminalSession(event.Target) != nil || state.terminalPageSession(event.Target) != nil {
		return gfx.EventResult{}, false
	}
	switch event.Key {
	case gfx.KeyEscape:
		if folder := view.active(); folder.displaySettingsOpen {
			folder.displaySettingsOpen = false
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		if folder := view.active(); folder.filterOpen && event.Target == hitSFTPFilter {
			// Escape leaves the filter, not the file panel: the first press drops
			// the query, the next closes the row, as a find bar does.
			if folder.filterInputEditor().String() != "" {
				folder.clearFilter()
				state.applySFTPFilter(view, folder, false)
				return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPFilter, FocusVisible: true}, true
			}
			folder.filterOpen = false
			result := gfx.EventResult{Handled: true, Repaint: true}
			if len(folder.rows) > 0 && !folder.listRowsScope.IsZero() {
				result.Focus, result.FocusVisible = folder.listRowsScope.At(0), true
			}
			return result, true
		}
		if view.bookmarksOpen {
			view.bookmarksOpen = false
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		state.clickSFTP(hitSFTPClose)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.KeyEnter:
		if event.Target.Scope() == hitSFTPEntryList {
			folder := view.active()
			index := folder.first + item(event.Target)
			if folder.searching() {
				// Enter on a result is a double click on it.
				state.pressSFTPSearchResult(view, folder, index, true)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
			if index < len(folder.rows) {
				folder.selected = index
				if view.local {
					state.openLocalSelected(view)
				} else {
					state.openSelectedSFTP(view)
				}
			}
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	case gfx.KeyF5:
		if event.Release || event.Modifiers != 0 || state.activeSection != sectionTerminal || !state.filesPanelShown() {
			break
		}
		folder := view.active()
		if (!folder.onListSurface(event.Target) && event.Target != hitSFTPParentRow) ||
			state.sftpMenu.open || view.rename != nil || view.bookmark.open || !view.panelRowsReady(folder) || folder.searching() {
			break
		}
		state.clickSFTP(hitSFTPRefresh)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.KeyDelete:
		// The detached file window already offers Delete on a selected row;
		// the docked panel should not make the user reach for the toolbar.
		// Only a plain press on the active side's list counts, so the
		// key keeps its meaning in the path field, the filter and the editor.
		if event.Release || event.Repeat || event.Modifiers != 0 || !view.active().onListSurface(event.Target) {
			break
		}
		folder := view.active()
		if folder.searching() || view.busy && !view.local || view.local && view.localBusy {
			break
		}
		state.openSFTPDialog(view, sftpDialogDelete)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) sftpPathPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary || event.Target != hitSFTPPathEdit {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil || state.activeSection != sectionTerminal || state.modalBlocksPanel() || session.files.dialogOpen() || !session.files.local && session.files.busy {
		return gfx.EventResult{}, false
	}
	result := state.startSFTPPathEditing(session.files)
	if !result.Handled {
		return gfx.EventResult{}, false
	}
	return result, true
}

// A middle click types just the pointed row's path, keeping the selection.
func (state *State) insertSFTPRowPath(session *Session, folder *sftpFolder, row *sftpRow) bool {
	view := session.files
	if !state.filesPanelShown() || (!state.moduleWindows.detachedInput && state.transfers.open) || view.bookmark.open || view.rename != nil ||
		!view.panelRowsReady(folder) || !sftpPathDropAllowed(view.local, session) || session.term.ended {
		return false
	}
	dir := folder.path
	if folder.searching() {
		dir = joinSFTPPath(view.local, folder.search.root, row.where)
	}
	displayDir := folder.displayFilename(dir)
	entry := row.entry
	entry.Name = folder.displayFilename(entry.Name)
	if !safePathName(entry.Name) || !utf8.ValidString(displayDir) || pathHasControl(displayDir) {
		return false
	}
	if !view.local && (folder.filenameEncoding != "" || session.term.encoding != "" || session.term.injection.holding()) {
		// A host may mix encodings, and the terminal encoding can change
		// while input is queued. Keep the bytes the server listed.
		raw := path.Join(dir, row.entry.Name)
		text := path.Join(displayDir, entry.Name)
		word := shellEscapePath(text)
		if raw == text {
			raw = word
		} else if word != text || strings.ContainsAny(raw, "\\|`[]{}^~") {
			// Quote the whole word without interpreting legacy bytes as runes.
			raw, word = shellQuote(raw), shellQuote(text)
		}
		if !session.term.sendEncodedText([]byte(raw+" "), []byte(word+" ")) {
			return false
		}
		state.focusTerminalAfterPathDrop(session)
		return true
	}
	return state.insertSFTPPaths(session, view.local, displayDir, []sftpclient.Entry{entry})
}

// sftpRowPointer opens the row that was double-clicked: a folder is entered, a
// file is opened for editing. The first click of the pair has already selected
// the row, so what opens is what was pointed at. The press after a double click
// is a new single click, so a triple click enters the folder and then selects the
// row that is now under the pointer.
func (state *State) sftpRowPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	middle := event.Button == gfx.PointerButtonMiddle
	if event.Kind != gfx.PointerDown || event.Button == gfx.PointerButtonSecondary || !middle && event.ClickCount < 1 {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || state.activeSection != sectionTerminal || state.modalBlocksPanel() || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	if event.Target == hitSFTPParentRow {
		if event.Button != gfx.PointerButtonPrimary || !state.filesPanelShown() || (!state.moduleWindows.detachedInput && state.transfers.open) ||
			view.busy && !view.local || view.dialogOpen() || view.bookmarksOpen || view.sidebarParentDirectory() == "" {
			return gfx.EventResult{}, false
		}
		if event.DoubleClick() {
			state.activateSFTPParentRow()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		if event.Modifiers == 0 {
			view.active().clearSelection()
			view.setItemCountStatus(sftpItems, 0)
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPParentRow}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	folder := view.active()
	index, listRow := folder.listRow(event.Target)
	if !listRow {
		if event.Target.Scope() != hitSFTPEntryList {
			return gfx.EventResult{}, false
		}
		index = folder.first + item(event.Target)
	}
	rows := folder.shownRows()
	if view.dialog != sftpDialogNone || index >= len(rows) || view.busy && !view.local {
		return gfx.EventResult{Handled: true}, true
	}
	if middle {
		sent := state.insertSFTPRowPath(session, folder, rows[index])
		// Release the drawer's focus trap without abandoning work in the panel.
		if sent && state.contextDrawerOpen {
			state.sftpDrawerMiddleClick = true
			state.suspendIdleSFTP(session)
			state.collapseFilesPanel()
		}
		return gfx.EventResult{Handled: true, Repaint: sent}, true
	}
	var preSelect []int
	if event.Button == gfx.PointerButtonPrimary && !event.DoubleClick() && !folder.searching() &&
		folder.rows[index].selected && event.Modifiers == 0 && selectedSFTPCount(view) > 1 {
		for i := range folder.rows {
			if folder.rows[i].selected {
				preSelect = append(preSelect, i)
			}
		}
	}
	if listRow && !event.DoubleClick() {
		// The List's embedded canvas does not receive ClickInfo, so the panel
		// keeps applying the click modifiers itself, as before the List.
		if folder.searching() {
			state.pressSFTPSearchResult(view, folder, index, false)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		folder.selectRow(index, event.Modifiers)
		view.setItemCountStatus(sftpItems, selectedSFTPCount(view))
		if row := folder.rows[index]; row.selected && row.entry.IsDir() && !view.local && selectedSFTPCount(view) == 1 {
			state.prefetchSFTP(view, path.Join(view.path, row.entry.Name))
		}
		if event.Button == gfx.PointerButtonPrimary {
			view.panelDrag.local = view.local
			view.panelDrag.sourceDir = folder.path
			view.panelDrag.preSelect = preSelect
			view.panelDrag.restoredFor = gfx.ID{}
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if folder.searching() {
		state.pressSFTPSearchResult(view, folder, index, true)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if !event.DoubleClick() {
		// A press, not yet half of a double click. Handling it here keeps the
		// runtime from also sending a click that would toggle the row again.
		folder.selectRow(index, event.Modifiers)
		view.setItemCountStatus(sftpItems, selectedSFTPCount(view))
		if row := folder.rows[index]; row.selected && row.entry.IsDir() && !view.local && selectedSFTPCount(view) == 1 {
			// The first click of a double-click: start reading the folder now, so
			// the second finds the work done or under way.
			state.prefetchSFTP(view, path.Join(view.path, row.entry.Name))
		}
		if event.Button == gfx.PointerButtonPrimary {
			view.panelDrag.local = view.local
			view.panelDrag.sourceDir = folder.path
			view.panelDrag.preSelect = preSelect
			view.panelDrag.restoredFor = gfx.ID{}
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	view.cancelPanelDrag()
	folder.selectRow(index, 0)
	if view.local {
		state.activateLocalEntry(view, folder.rows[index].entry, true)
	} else if state.remoteDoubleClickOpensExternally() && !folder.rows[index].entry.IsDir() {
		state.startExternalEdit(session, view)
	} else {
		state.openSelectedSFTP(view)
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// clickSFTPPanelHeaderAction handles a choice of the panel's More menu. The page
// menu has already closed it, so the action is taken by identity alone.
func (state *State) clickSFTPPanelHeaderAction(session *Session, view *sftpView, id gfx.ID) {
	if state.clickSFTPHistory(view, view.local, id, hitSFTPHistoryBack, hitSFTPHistoryForward, sftpRecentHits) {
		return
	}
	switch id {
	case hitSFTPUpload, hitSFTPUploadDirectory, hitSFTPCompressedFile, hitSFTPCompressedFolder:
		state.clickSFTP(id)
	case hitSFTPHeaderFilter:
		state.clickSFTPFilter(view, hitSFTPFilterToggle)
	case hitSFTPHeaderEditor:
		state.openSFTPInEditor(view)
	case hitSFTPHeaderFollow:
		state.toggleSFTPFollow(session)
	case hitSFTPCalculateDirectorySize:
		state.calculateSFTPDirectorySize(view)
	default:
		for _, tool := range state.chrome.sftpPanel.overflowTools {
			if tool.id == id && !tool.disabled {
				state.clickSFTP(id)
				break
			}
		}
	}
}
