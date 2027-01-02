package workbench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotetools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// sftpContainerEngine is the container CLI a host answered with, resolved once
// when its container list was read.
type sftpContainerEngine struct {
	program       string
	dockerContext string
	runtime       remotetools.Runtime
}

// sftpContainerLocation is one container's cached file view on a host tab. Its
// worker runs only while the location is shown; its folder state stays for when
// the user comes back.
type sftpContainerLocation struct {
	id     string
	name   string
	engine sftpContainerEngine
	view   *sftpView
}

// sftpContainerTarget is what the menu asks the tab to show: nil means the
// host's own filesystem.
type sftpContainerTarget struct {
	id     string
	name   string
	engine sftpContainerEngine
}

// sftpContainerMenu holds the Docker button's open menu and its last reading.
type sftpContainerMenu struct {
	open       bool
	side       int
	tabID      uint64
	sessionID  uint32
	loading    bool
	loaded     bool
	failed     bool
	errorText  string
	containers []remotetools.Container
	engine     sftpContainerEngine
	seq        uint64

	searchEditor text.Editor
	searchInput  app.TextInput
	searchField  ui.Field
	searchBound  bool
	menuRect     gfx.Rect
	detail       sftpContainerDetailPreview
}

func (tab *sftpPaneTab) locationViews() []*sftpView {
	if tab == nil {
		return nil
	}
	views := make([]*sftpView, 0, 2+len(tab.containers))
	add := func(view *sftpView) {
		if view == nil {
			return
		}
		for _, existing := range views {
			if existing == view {
				return
			}
		}
		views = append(views, view)
	}
	add(tab.view)
	add(tab.hostView)
	for _, location := range tab.containers {
		if location != nil {
			add(location.view)
		}
	}
	return views
}

func (tab *sftpPaneTab) hasOutgoingCopies() bool {
	for _, view := range tab.locationViews() {
		if len(view.outgoingCopies) > 0 {
			return true
		}
	}
	return false
}

func (view *sftpView) listingCountKind() sftpCountKind {
	if view != nil && view.approximate {
		if view.container {
			return sftpContainerItems
		}
		return sftpSCPItems
	}
	return sftpItems
}

func (state *State) sftpItemsFormat(kind sftpCountKind) string {
	switch kind {
	case sftpContainerItems:
		return state.messages.SFTPWindow.ContainerItemsFmt
	case sftpSCPItems:
		return state.messages.SCPItemsFmt
	default:
		return state.messages.SFTPItemsFmt
	}
}

func (w *sftpWindow) containerSystem(tab *sftpPaneTab) sshconn.RemoteSystem {
	if tab != nil && !tab.ownsConnection && w != nil && w.owner != nil {
		if source, ok := w.owner.sessionByIDPointer(tab.sourceSessionID); ok {
			return commandSystem(source)
		}
	}
	return commandSystem(&tab.session)
}

func (w *sftpWindow) containerFilesSupported(tab *sftpPaneTab) bool {
	if tab == nil || tab.isLocal() || tab.pendingConnect || tab.view == nil {
		return false
	}
	if !tab.session.hasServer() {
		return false
	}
	return w.containerSystem(tab) != sshconn.SystemWindows
}

func (w *sftpWindow) newContainerView(tab *sftpPaneTab, location *sftpContainerLocation) *sftpView {
	state := w.owner
	view := &sftpView{
		detached:  w,
		paneTab:   tab,
		container: true,
		local:     false,
	}
	view.sftpFolder.showHidden = state.sftpShowHidden
	view.lfolder.showHidden = state.sftpLocalShowHidden
	view.selected, view.lfolder.selected = -1, -1
	view.transferServer = location.name
	view.transferAddress = tab.session.Address
	if host := tab.hostView; host != nil {
		if host.transferAddress != "" {
			view.transferAddress = host.transferAddress
		}
		if host.transferHost != nil {
			view.transferHost = host.transferHost
		}
	}
	if view.transferHost == nil {
		view.transferHost = transferHostFor(&tab.session)
	}
	return view
}

func (w *sftpWindow) startContainerWorker(tab *sftpPaneTab, location *sftpContainerLocation) {
	state := w.owner
	view := location.view
	state.discardSFTPEditCopyTemp(view)
	connection := tab.session.conn
	if connection == nil {
		view.worker = nil
		view.openFiles = nil
		view.resetSharedFiles()
		view.busy = false
		view.errorText = state.messages.SFTPWindow.ContainerUnavailable
		return
	}
	// One runner carries every channel this view opens, taken from the budget
	// the host connection shares, so the session limit is respected by the
	// transfer that uses it.
	runner := newSFTPContainerRunner(connection, location.engine, location.id, state.containerBudget(connection))
	openFiles := func() (sftpclient.Remote, error) {
		return sftpclient.OpenContainer(runner), nil
	}
	view.openFiles = openFiles
	view.worker = sftpclient.NewWorker(openFiles, state.notifyForView(&tab.session, view))
	state.configureSFTPWorker(view)
	tab.boundConn = connection
	state.adoptContainerFiles(view)
}

// adoptContainerFiles points the view's open documents at the subsystem it now
// reads through, as a host reconnect and the sudo switch do: the shared pool
// belonged to the connection or privilege the view was reading before.
func (state *State) adoptContainerFiles(view *sftpView) {
	if state == nil || view == nil {
		return
	}
	view.resetSharedFiles()
	open := view.acquireFiles()
	for _, document := range state.fileWindows.documents {
		if document == nil || document.view != view || document.local || document.closed || document.worker == nil {
			continue
		}
		// Every answer the old worker owed came from the connection or privilege
		// the view read through before, so the document is pointed at the new one
		// and stops waiting for what the old one will no longer send.
		state.resetDocumentWorker(document, open)
	}
}

// resumeContainerTab connects the active container location's worker and lists
// the folder it was last showing.
func (w *sftpWindow) resumeContainerTab(tab *sftpPaneTab, location *sftpContainerLocation) {
	state := w.owner
	view := location.view
	view.container = true
	view.local = false
	w.startContainerWorker(tab, location)
	if view.worker == nil {
		return
	}
	target := view.sftpFolder.path
	if target == "" {
		target = view.restorePath
	}
	if target == "" {
		target = "/"
	}
	state.listSFTP(view, target)
}

// resumeHostTab connects the host's own view again and lists the folder it was
// showing before a container was entered.
func (w *sftpWindow) resumeHostTab(tab *sftpPaneTab) {
	state := w.owner
	view := tab.hostView
	if view == nil {
		view = tab.view
	}
	connection := tab.session.conn
	if connection == nil || !tab.connected() {
		return
	}
	mode := tab.session.host.Transfer
	tab.clearDirectoryTreeRequests()
	tab.boundConn = connection
	if !tab.ownsConnection {
		tab.sourceConn = connection
	}
	view.local = false
	view.startFileWorker(remoteFilesOpener(connection, mode), state.notifyForView(&tab.session, view))
	view.adoptSFTPFilenameEncoding(tab.session.host.Encoding)
	state.configureSFTPWorker(view)
	// The pool and the open documents were reading through the connection the tab
	// is no longer on, so they move to the one it is.
	state.adoptContainerFiles(view)
	target := view.sftpFolder.path
	if target == "" {
		target = view.restorePath
	}
	if target == "" {
		target = tab.initialPath
	}
	host := tab.session.host
	if target == "" {
		_, remoteStart := hostStartupFolders(host)
		switch {
		case remoteStart != "":
			state.listSFTPStartup(view, remoteStart, "")
		default:
			if lastRemote := state.lastSFTPRemoteDir(host, tab.session.Address); lastRemote != "" {
				state.listSFTPStartup(view, lastRemote, "")
			} else {
				state.listSFTP(view, "")
			}
		}
	} else {
		state.listSFTP(view, target)
	}
}

// suspendTabView stops the worker of a view the tab is leaving without losing
// what it was showing. The tab refused to switch while the view had active work.
func (w *sftpWindow) suspendTabView(tab *sftpPaneTab, view *sftpView) {
	if w == nil || view == nil {
		return
	}
	state := w.owner
	state.abandonSFTPDelete(view, false)
	state.discardSFTPEditCopyTemp(view)
	if view.worker != nil {
		view.worker.Interrupt()
		view.worker.Close()
		state.refreshSFTPTransfers(view)
		state.archiveTransfers(view)
		view.worker = nil
	}
	for id := range view.remoteCopies {
		state.releaseRemoteCopySource(view, id)
	}
	view.remoteCopies = nil
	view.openFiles = nil
	view.busy = false
	view.setSudo("", false)
	w.clearPendingSudoSFTP()
	if view.dialog != sftpDialogNone {
		state.closeSFTPDialog(view)
	}
	view.rename = nil
	view.navigation = sftpNavigation{}
	view.waitingNavigation = sftpNavigation{}
	view.waiting = ""
	view.preparingPath = ""
	view.abandonedPath = ""
	view.pathRequest = ""
	view.errorText = ""
	view.refreshStatus = sftpStatus{}
	view.status = sftpStatus{}
	view.listingStatus = ""
	view.extracting = false
	view.compression = nil
	view.dialogError = ""
	view.sftpFolder.stopSizeCalculation()
	view.sftpFolder.cancelSize = nil
	view.sftpFolder.pathEditing = false
	view.sftpFolder.headerMenuOpen = false
	view.sftpFolder.searchShown = false
	view.sftpFolder.search = nil
	view.sftpFolder.deep = false
	tab.boundConn = nil
}

func (w *sftpWindow) resetTabLocationUI(tab *sftpPaneTab, side int) {
	tab.clearDirectoryTreeRequests()
	resetDirectoryTree(&tab.directoryTree)
	tab.selection.valid = false
	tab.offset, tab.offsetSynced, tab.shownPath = 0, 0, ""
	if side >= 0 && side <= 1 {
		w.ui.offset[side], w.ui.offsetSynced[side] = 0, 0
	}
	if w.browse.enabled && (w.browse.tabIDs[0] == tab.id || w.browse.tabIDs[1] == tab.id) {
		w.browse.enabled, w.browse.pending = false, nil
	}
}

func (state *State) containerMenuErrorText(err error) string {
	m := state.messages.SFTPWindow
	switch {
	case errors.Is(err, remotetools.ErrNoContainerRuntime):
		return m.ContainerNoEngine
	case errors.Is(err, remotetools.ErrContainerPermission):
		return m.ContainerPermissionDenied
	}
	text := strings.TrimSpace(err.Error())
	if text == "" {
		text = m.ContainerUnavailable
	}
	return fmt.Sprintf(m.ContainerMenuFailedFmt, text)
}

// switchTabContainer changes the tab's location in place: nil returns it to the
// host's own filesystem, otherwise the container named by target is shown.
func (w *sftpWindow) switchTabContainer(tab *sftpPaneTab, side int, target *sftpContainerTarget) bool {
	if w == nil || tab == nil || tab.closed || tab.isLocal() || tab.view == nil {
		return false
	}
	state := w.owner
	m := state.messages.SFTPWindow
	if !w.containerFilesSupported(tab) || !tab.connected() {
		state.showActionError(m.ContainerFiles, m.ContainerUnsupported)
		return false
	}
	// A container's files are streamed through the host's own command pipe,
	// which has no sudo form: a pane that reaches the engine only through sudo
	// cannot browse a container's files.
	if tab.session.sudoCommands || tab.view.sudo {
		state.showActionError(m.ContainerFiles, m.ContainerSudoUnsupported)
		return false
	}
	if tab.hasWork() {
		state.showActionError(m.ContainerFiles, m.ContainerSwitchBusy)
		return false
	}
	if tab.view.dialog != sftpDialogNone || tab.view.bookmark.open || tab.view.rename != nil || tab.view.bookmarksOpen {
		state.showActionError(m.ContainerFiles, m.ContainerSwitchBusy)
		return false
	}
	if target == nil {
		if tab.container == nil {
			return true
		}
	} else {
		if !remotetools.ValidContainerFileID(target.id) || target.engine.program == "" {
			state.showActionError(m.ContainerFiles, m.ContainerUnavailable)
			return false
		}
		if tab.container != nil && tab.container.id == target.id {
			return true
		}
	}
	w.containerMenu.open = false
	w.containerMenu.seq++
	if tab.hostView == nil {
		tab.hostView = tab.view
	}
	w.suspendTabView(tab, tab.view)
	w.resetTabLocationUI(tab, side)
	if target == nil {
		tab.container = nil
		tab.view = tab.hostView
		tab.session.files = tab.view
		tab.view.local = false
		w.resumeHostTab(tab)
	} else {
		location := tab.containers[target.id]
		if location == nil {
			location = &sftpContainerLocation{id: target.id, name: target.name, engine: target.engine}
			if tab.containers == nil {
				tab.containers = map[string]*sftpContainerLocation{}
			}
			tab.containers[target.id] = location
		} else {
			location.name = target.name
			location.engine = target.engine
		}
		if location.view == nil {
			location.view = w.newContainerView(tab, location)
		}
		tab.container = location
		tab.view = location.view
		tab.session.files = location.view
		location.view.local = false
		w.resumeContainerTab(tab, location)
	}
	w.invalidate()
	state.save()
	return true
}

func (tab *sftpPaneTab) reconnectContainerBrowser(source *Session) {
	if tab == nil || tab.closed || tab.isLocal() || tab.container == nil || tab.view != tab.container.view ||
		source == nil || !tab.connected() {
		return
	}
	w := tab.owner
	state := w.owner
	view := tab.view
	prevAddress := view.transferAddress
	if prevAddress == "" {
		prevAddress = tab.session.Address
	}
	endpointChanged := source.Address != "" && prevAddress != "" && source.Address != prevAddress

	state.abandonSFTPDelete(view, true)
	state.discardSFTPEditCopyTemp(view)
	if view.worker != nil {
		view.worker.Interrupt()
		view.worker.Close()
		state.refreshSFTPTransfers(view)
		state.archiveTransfers(view)
	}
	for id := range view.remoteCopies {
		state.releaseRemoteCopySource(view, id)
	}
	view.remoteCopies = nil
	tab.clearDirectoryTreeRequests()
	invalidateDirectoryTreeState(&tab.directoryTree)
	view.forgetListings()
	view.remoteSeq++
	view.navigation = sftpNavigation{}
	view.waitingNavigation = sftpNavigation{}
	view.waiting = ""
	view.preparingPath = ""
	view.abandonedPath = ""
	view.pathRequest = ""
	view.errorText = ""
	view.refreshStatus = sftpStatus{}
	view.status = sftpStatus{}
	view.listingStatus = ""
	view.setSudo("", false)
	w.clearPendingSudoSFTP()
	view.busy = false
	if w.browse.enabled && (w.browse.tabIDs[0] == tab.id || w.browse.tabIDs[1] == tab.id) {
		w.browse.enabled, w.browse.pending = false, nil
	}
	if !tab.ownsConnection {
		tab.sourceConn = source.conn
		tab.session.HostID = source.HostID
		tab.session.Title = source.Title
		tab.session.Address = source.Address
		tab.session.host = source.host
		tab.session.jumpPath = source.jumpPath
		tab.session.jumpPolicies = slices.Clone(source.jumpPolicies)
		tab.session.proxyRoute = source.proxyRoute
		tab.session.conn = source.conn
		tab.session.phase = source.phase
		tab.session.endpoint = source.endpoint
		tab.session.sudoCommands, tab.session.sudoPassword = false, ""
		view.transferServer = tab.container.name
		view.transferAddress = source.Address
		if host := tab.hostView; host != nil && host.transferHost != nil {
			view.transferHost = host.transferHost
		} else {
			view.transferHost = transferHostFor(source)
		}
	}
	targetDir := view.sftpFolder.path
	if targetDir == "" {
		targetDir = view.restorePath
	}
	if endpointChanged {
		targetDir = "/"
		view.sftpFolder.history = sftpHistory{}
		view.sftpFolder.path = ""
		view.sftpFolder.setListingRows(nil)
		view.sftpFolder.rows = nil
		view.sftpFolder.crumbs = nil
		view.restorePath = "/"
		resetDirectoryTree(&tab.directoryTree)
		// The host view was left on the server this tab no longer reaches, so it
		// goes back to the root of the new one, as a reconnected host tab does.
		if host := tab.hostView; host != nil {
			host.sftpFolder.history = sftpHistory{}
			host.sftpFolder.path = ""
			host.sftpFolder.setListingRows(nil)
			host.sftpFolder.rows = nil
			host.sftpFolder.crumbs = nil
			host.restorePath = "/"
		}
		tab.initialPath = ""
	} else {
		view.restorePath = targetDir
		if targetDir == "" {
			targetDir = "/"
		}
	}
	w.startContainerWorker(tab, tab.container)
	if view.worker == nil {
		w.invalidate()
		return
	}
	state.listSFTP(view, targetDir)
	if tab.directoryTree.enabled {
		if tab.directoryTree.rootPath == "" {
			w.enableDirectoryTreeForTab(tab, targetDir)
		} else {
			w.loadExpandedDirectoryTreeForTab(tab)
		}
	}
	w.invalidate()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// maxContainerStreams is how many streams one connection may hold for
// container files at once: the transport opens no more files than the backend
// reports (sftpclient.ContainerStreams), and two more slots are left so a resumed
// copy can hold the stream it reads from and, beside it, the stream it checks the
// destination's prefix through.
const maxContainerStreams = sftpclient.ContainerStreams + 2

// maxContainerChannels bounds the container commands one connection runs at
// once: every container command is an SSH session channel of its own on the
// host's connection, and OpenSSH serves ten of them by default, shared with the
// terminal and every view the connection carries. Two channels above the streams
// are kept for the short commands (stat, mkdir) a transfer needs and for one that
// outlives them, such as the trim a pause runs. A connection carrying four split
// terminals and a saturated container view can still ask for one channel more than
// the default; the container's own commands fail then, and nothing else does.
const maxContainerChannels = maxContainerStreams + 2

// maxContainerWrites is how many files one connection writes through its
// containers at once. Two leave room in the stream budget for each to read back
// the prefix it appends to, which is the second stream a resumed write needs.
const maxContainerWrites = 2

// containerCommandOutputLimit is how much a container command may answer before
// it is reported as too large: a listing that lost its tail must not be taken for
// a whole one.
const containerCommandOutputLimit = 1 << 20

// containerChannelBudget is the session channels one host transport lends to
// container files. Every container view on that transport shares one budget, so
// two container tabs together cannot hold more channels than a single view may,
// and the terminal's own channel always has room.
type containerChannelBudget struct {
	// channels are the session channels in use, streams and commands together;
	// streams is the smaller share transfers may hold for their lifetime; writes
	// are the files written at once, fewer than the streams, so each of them can
	// hold the stream it reads back beside the one it already has.
	channels chan struct{}
	streams  chan struct{}
	writes   chan struct{}
}

func newContainerChannelBudget() *containerChannelBudget {
	return &containerChannelBudget{
		channels: make(chan struct{}, maxContainerChannels),
		streams:  make(chan struct{}, maxContainerStreams),
		writes:   make(chan struct{}, maxContainerWrites),
	}
}

// containerBudget returns the budget every view opened on connection's transport
// shares, making it on first use. A tab of a split or a copied tab borrows
// another tab's client but is a Connection of its own, so the budget is keyed on
// the transport behind the wrapper. Budgets of transports that ended are dropped
// here, so the map follows the live transports rather than every one a tab
// opened.
func (state *State) containerBudget(connection Connection) *containerChannelBudget {
	if state == nil || connection == nil {
		return nil
	}
	key := any(connection)
	if shared, ok := connection.(containerTransport); ok {
		if transport := shared.ContainerTransport(); transport != nil {
			key = transport
		}
	}
	state.containerBudgetMu.Lock()
	defer state.containerBudgetMu.Unlock()
	for existing := range state.containerBudgets {
		if transportEnded(existing) {
			delete(state.containerBudgets, existing)
		}
	}
	if budget, ok := state.containerBudgets[key]; ok {
		return budget
	}
	budget := newContainerChannelBudget()
	if state.containerBudgets == nil {
		state.containerBudgets = make(map[any]*containerChannelBudget)
	}
	state.containerBudgets[key] = budget
	return budget
}

// transportEnded reports whether the connection or transport a budget belongs to
// has stopped for good, so its budget can be dropped. A connection that retired
// while other tabs still borrow its client has not ended: their channels are on
// the same server connection, and they must keep sharing its budget.
func transportEnded(key any) bool {
	if ended, ok := key.(interface{ Ended() bool }); ok {
		return ended.Ended()
	}
	conn, ok := key.(interface{ Status() sshconn.Status })
	return ok && conn.Status().Phase == sshconn.PhaseClosed
}

// sftpContainerExecutor runs one host command for container files, preserving
// its stdout, stderr and exit status. An SSH connection and the local shell
// both provide it.
type sftpContainerExecutor interface {
	Exec(context.Context, string, int) (sshconn.ExecResult, error)
}

// sftpContainerRunner runs scripts inside one container through the host's
// connection (or this computer for a local terminal) and streams files through
// its command pipe.
type sftpContainerRunner struct {
	conn   sftpContainerExecutor
	engine sftpContainerEngine
	id     string
	// channels and streams are the slots this runner takes from the budget its
	// connection shares; nil channels leaves the runner unbounded, which only a
	// test does.
	channels chan struct{}
	streams  chan struct{}
	writes   chan struct{}
}

// newSFTPContainerRunner returns a runner that takes its channels from budget,
// the slots shared by every view of the host connection, so a transfer cannot
// outrun the host's session limit.
func newSFTPContainerRunner(conn sftpContainerExecutor, engine sftpContainerEngine, id string, budget *containerChannelBudget) *sftpContainerRunner {
	if budget == nil {
		budget = newContainerChannelBudget()
	}
	return &sftpContainerRunner{
		conn:     conn,
		engine:   engine,
		id:       id,
		channels: budget.channels,
		streams:  budget.streams,
		writes:   budget.writes,
	}
}

// newLocalSFTPContainerRunner returns a runner that executes container file
// commands on this computer for a local terminal.
func newLocalSFTPContainerRunner(engine sftpContainerEngine, id string, budget *containerChannelBudget) *sftpContainerRunner {
	return newSFTPContainerRunner(localContainerFilesExecutor{}, engine, id, budget)
}

// acquireChannel takes one channel slot, waiting for another command to finish
// or the context to end. The returned function gives the slot back.
func (runner *sftpContainerRunner) acquireChannel(ctx context.Context) (func(), error) {
	if runner == nil {
		return func() {}, nil
	}
	return acquireSlot(ctx, runner.channels)
}

// AcquireWrite takes one of the places a file written through this container
// takes on this transport. The backend keeps no more writes open than the
// transport has places, so the stream a resumed write reads its prefix through
// always has room beside the one it holds, even when another view is streaming
// through the same connection.
func (runner *sftpContainerRunner) AcquireWrite(ctx context.Context) (func(), error) {
	if runner == nil {
		return func() {}, nil
	}
	return acquireSlot(ctx, runner.writes)
}

// acquireStream takes one stream slot, and the channel it needs, for the life of
// a stream.
func (runner *sftpContainerRunner) acquireStream(ctx context.Context) (func(), error) {
	if runner == nil {
		return func() {}, nil
	}
	releaseStream, err := acquireSlot(ctx, runner.streams)
	if err != nil {
		return nil, err
	}
	releaseChannel, err := runner.acquireChannel(ctx)
	if err != nil {
		releaseStream()
		return nil, err
	}
	return func() {
		releaseChannel()
		releaseStream()
	}, nil
}

// acquireSlot takes one place in slots, or gives up when the context ends.
func acquireSlot(ctx context.Context, slots chan struct{}) (func(), error) {
	if slots == nil {
		return func() {}, nil
	}
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (runner *sftpContainerRunner) hostCommand(script string, input bool) (string, error) {
	if runner == nil || runner.conn == nil {
		return "", errors.New("container files: this connection is not available")
	}
	if input {
		return remotetools.ContainerExecCommandInput(runner.engine.runtime, runner.engine.program, runner.engine.dockerContext, runner.id, script)
	}
	return remotetools.ContainerExecCommand(runner.engine.runtime, runner.engine.program, runner.engine.dockerContext, runner.id, script)
}

func (runner *sftpContainerRunner) Run(ctx context.Context, script string) ([]byte, error) {
	command, err := runner.hostCommand(script, false)
	if err != nil {
		return nil, err
	}
	release, err := runner.acquireChannel(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	result, err := runner.conn.Exec(ctx, command, containerCommandOutputLimit)
	if err != nil {
		return result.Stdout, err
	}
	if result.Truncated {
		// The bytes past the limit are gone, and a listing that lost its tail must
		// not read as a whole one.
		return nil, fmt.Errorf("%w: limit %d bytes", sshconn.ErrCommandOutputTooLarge, containerCommandOutputLimit)
	}
	if result.ExitCode != 0 {
		message := strings.TrimSpace(string(result.Stderr))
		if message == "" {
			message = strings.TrimSpace(string(result.Output))
		}
		if message == "" {
			message = fmt.Sprintf("container command exited with status %d", result.ExitCode)
		}
		return result.Stdout, errors.New(message)
	}
	return result.Stdout, nil
}

type sftpContainerPiper interface {
	PipeCommand(context.Context, string, io.Reader, io.Writer) error
}

func (runner *sftpContainerRunner) OpenRead(ctx context.Context, script string) (io.ReadCloser, error) {
	command, err := runner.hostCommand(script, false)
	if err != nil {
		return nil, err
	}
	piper, ok := runner.conn.(sftpContainerPiper)
	if !ok {
		return nil, errors.New("container files: this connection cannot stream commands")
	}
	release, err := runner.acquireStream(ctx)
	if err != nil {
		return nil, err
	}
	commandCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer release()
		err := piper.PipeCommand(commandCtx, command, bytes.NewReader(nil), writer)
		if commandCtx.Err() != nil && err != nil {
			err = fmt.Errorf("%w: %v", sftpclient.ErrCanceled, err)
		}
		_ = writer.CloseWithError(err)
	}()
	return &sftpContainerReadCloser{reader: reader, writer: writer, cancel: cancel, done: done}, nil
}

type sftpContainerReadCloser struct {
	reader *io.PipeReader
	writer *io.PipeWriter
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (reader *sftpContainerReadCloser) Read(p []byte) (int, error) {
	return reader.reader.Read(p)
}

func (reader *sftpContainerReadCloser) Close() error {
	reader.once.Do(func() {
		reader.cancel()
		_ = reader.reader.CloseWithError(sftpclient.ErrCanceled)
		<-reader.done
		_ = reader.writer.Close()
	})
	return nil
}

func (runner *sftpContainerRunner) OpenWrite(ctx context.Context, script string) (io.WriteCloser, error) {
	command, err := runner.hostCommand(script, true)
	if err != nil {
		return nil, err
	}
	piper, ok := runner.conn.(sftpContainerPiper)
	if !ok {
		return nil, errors.New("container files: this connection cannot stream commands")
	}
	release, err := runner.acquireStream(ctx)
	if err != nil {
		return nil, err
	}
	commandCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := piper.PipeCommand(commandCtx, command, reader, io.Discard)
		if commandCtx.Err() != nil && err != nil {
			err = fmt.Errorf("%w: %v", sftpclient.ErrCanceled, err)
		}
		_ = reader.CloseWithError(err)
		release()
		done <- err
	}()
	return &sftpContainerWriteCloser{reader: reader, writer: writer, cancel: cancel, done: done}, nil
}

type sftpContainerWriteCloser struct {
	reader *io.PipeReader
	writer *io.PipeWriter
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error
}

// containerStreamWriteGrace bounds how long one write waits for the container to
// take its bytes. A frozen container stops reading the pipe, and a transfer stuck
// there can be paused or canceled by nothing: ending the command turns that into
// an error the transfer reports.
const containerStreamWriteGrace = time.Minute

// errContainerWriteStalled reports a write the container did not take in time.
var errContainerWriteStalled = errors.New("container: the write did not go through")

func (writer *sftpContainerWriteCloser) Write(p []byte) (int, error) {
	timer := time.AfterFunc(containerStreamWriteGrace, func() {
		writer.cancel()
		_ = writer.reader.CloseWithError(errContainerWriteStalled)
	})
	count, err := writer.writer.Write(p)
	timer.Stop()
	return count, err
}

// containerStreamCloseGrace bounds how long closing a container stream waits for
// its command to end. A frozen container answers nothing, and the transfer, its
// stream place and its channel place must not be held by that forever. It stays
// below the upload's own finalization timeout, so that timeout stays the answer a
// stalled commit reports.
const containerStreamCloseGrace = 20 * time.Second

func (writer *sftpContainerWriteCloser) Close() error {
	writer.once.Do(func() {
		_ = writer.writer.Close()
		timer := time.NewTimer(containerStreamCloseGrace)
		select {
		case writer.err = <-writer.done:
			timer.Stop()
			writer.cancel()
		case <-timer.C:
			// The command did not end after its input did. It is ended here and
			// reported as unfinished: waiting for a frozen container would hold the
			// transfer, and the places it took, forever. The goroutine gives its
			// places back once the link finally ends.
			writer.cancel()
			writer.err = fmt.Errorf("container: the write did not finish within %s", containerStreamCloseGrace)
		}
		_ = writer.reader.Close()
	})
	return writer.err
}
