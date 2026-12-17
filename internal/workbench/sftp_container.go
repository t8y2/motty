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

func (state *State) sftpItemsFormat(view *sftpView) string {
	if view != nil && view.approximate {
		if view.container {
			return state.messages.SFTPWindow.ContainerItemsFmt
		}
		return state.messages.SCPItemsFmt
	}
	return state.messages.SFTPItemsFmt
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
		readOnly:  true,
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
	connection := tab.session.conn
	if connection == nil {
		view.worker = nil
		view.openFiles = nil
		view.busy = false
		view.errorText = state.messages.SFTPWindow.ContainerUnavailable
		return
	}
	engine := location.engine
	id := location.id
	openFiles := func() (sftpclient.Remote, error) {
		return sftpclient.OpenContainer(&sftpContainerRunner{conn: connection, engine: engine, id: id}), nil
	}
	view.openFiles = openFiles
	view.worker = sftpclient.NewWorker(openFiles, state.notifyForView(&tab.session, view))
	state.configureSFTPWorker(view)
	tab.boundConn = connection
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
	view.openFiles = func() (sftpclient.Remote, error) { return openRemoteFiles(connection, mode) }
	view.worker = sftpclient.NewWorker(view.openFiles, state.notifyForView(&tab.session, view))
	view.adoptSFTPFilenameEncoding(tab.session.host.Encoding)
	state.configureSFTPWorker(view)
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
	view.sudo = false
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
	view.refreshStatus = ""
	view.status = ""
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
	view.refreshStatus = ""
	view.status = ""
	view.listingStatus = ""
	view.sudo = false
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
		view.sftpFolder.allRows = nil
		view.sftpFolder.rows = nil
		view.sftpFolder.crumbs = nil
		view.restorePath = "/"
		resetDirectoryTree(&tab.directoryTree)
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

// sftpContainerRunner runs scripts inside one container through the host's SSH
// connection and streams files through its command pipe.
type sftpContainerRunner struct {
	conn   Connection
	engine sftpContainerEngine
	id     string
}

func (runner *sftpContainerRunner) hostCommand(script string, input bool) (string, error) {
	if runner == nil || runner.conn == nil {
		return "", errors.New("container files: this connection is not available")
	}
	if input {
		return remotetools.ContainerExecCommandInput(runner.engine.program, runner.engine.dockerContext, runner.id, script)
	}
	return remotetools.ContainerExecCommand(runner.engine.program, runner.engine.dockerContext, runner.id, script)
}

func (runner *sftpContainerRunner) Run(ctx context.Context, script string) ([]byte, error) {
	command, err := runner.hostCommand(script, false)
	if err != nil {
		return nil, err
	}
	result, err := runner.conn.Exec(ctx, command, 1<<20)
	if err != nil {
		return result.Stdout, err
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
	commandCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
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
	commandCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := piper.PipeCommand(commandCtx, command, reader, io.Discard)
		if commandCtx.Err() != nil && err != nil {
			err = fmt.Errorf("%w: %v", sftpclient.ErrCanceled, err)
		}
		_ = reader.CloseWithError(err)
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

func (writer *sftpContainerWriteCloser) Write(p []byte) (int, error) {
	return writer.writer.Write(p)
}

func (writer *sftpContainerWriteCloser) Close() error {
	writer.once.Do(func() {
		_ = writer.writer.Close()
		writer.err = <-writer.done
		writer.cancel()
		_ = writer.reader.Close()
	})
	return writer.err
}
