package workbench

import (
	"context"
	"errors"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/remotetools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// sessionSFTPViews collects every view the docked file panel owns for a
// session: the active view, the host view and visited containers.
func sessionSFTPViews(session *Session) []*sftpView {
	if session == nil {
		return nil
	}
	views := make([]*sftpView, 0, 2+len(session.filesContainers))
	seen := map[*sftpView]bool{}
	add := func(view *sftpView) {
		if view == nil || seen[view] {
			return
		}
		seen[view] = true
		views = append(views, view)
	}
	add(session.files)
	add(session.filesHost)
	if session.filesContainer != nil {
		add(session.filesContainer.view)
	}
	for _, location := range session.filesContainers {
		if location != nil {
			add(location.view)
		}
	}
	return views
}

// sessionContainerLocation is the container a view of the docked panel shows, if
// it shows one.
func sessionContainerLocation(session *Session, view *sftpView) *sftpContainerLocation {
	if session == nil || view == nil || !view.container {
		return nil
	}
	if session.filesContainer != nil && session.filesContainer.view == view {
		return session.filesContainer
	}
	for _, location := range session.filesContainers {
		if location != nil && location.view == view {
			return location
		}
	}
	return nil
}

func (state *State) sessionContainerSupported(session *Session) bool {
	if session == nil || commandSystem(session) == sshconn.SystemWindows {
		return false
	}
	if session.isLocal() {
		return session.wslDistro() == "" && session.conn != nil && session.conn.Status().Phase == sshconn.PhaseConnected
	}
	if !session.hasServer() || session.phase != sshconn.PhaseConnected {
		return false
	}
	// A container is browsed through the connection the host's own files are read
	// through, so it is offered wherever those files are reachable.
	connection := containerConnection(session)
	return connection != nil && connection.Status().Phase == sshconn.PhaseConnected
}

// containerConnection is the connection container files travel on: the panel's own
// file connection when the host refused files on the session's transport, and the
// session's transport otherwise. Browsing a container is browsing the host's
// files, so it uses the connection those files use. While that connection is
// still coming up the answer is none: the transport that refused files would only
// refuse them again.
func containerConnection(session *Session) Connection {
	if session == nil {
		return nil
	}
	waited := false
	for _, view := range sessionSFTPViews(session) {
		if view == nil || view.dedicated == nil {
			continue
		}
		waited = true
		if view.dedicated.ready && view.dedicated.conn != nil {
			return view.dedicated.conn
		}
	}
	if waited {
		return nil
	}
	return session.conn
}

func (state *State) newSessionContainerView(session *Session, location *sftpContainerLocation) *sftpView {
	view := &sftpView{container: true, local: false}
	view.sftpFolder.showHidden = state.sftpShowHidden
	view.lfolder.showHidden = state.sftpLocalShowHidden
	view.selected, view.lfolder.selected = -1, -1
	view.transferServer = location.name
	view.transferAddress = session.Address
	if host := session.filesHost; host != nil {
		if host.transferAddress != "" {
			view.transferAddress = host.transferAddress
		}
		if host.transferHost != nil {
			view.transferHost = host.transferHost
		}
	}
	if view.transferHost == nil {
		view.transferHost = transferHostFor(session)
	}
	return view
}

func (state *State) startSessionContainerWorker(session *Session, location *sftpContainerLocation) {
	if session == nil || location == nil || location.view == nil {
		return
	}
	view := location.view
	var runner *sftpContainerRunner
	if session.isLocal() {
		runner = newLocalSFTPContainerRunner(location.engine, location.id, nil)
	} else {
		adoptSessionDedicated(session, view)
		if !state.prepareContainerFileConnection(session, view) {
			return
		}
		connection := containerConnection(session)
		if connection == nil {
			view.worker = nil
			view.openFiles = nil
			view.resetSharedFiles()
			view.busy = false
			view.errorText = state.messages.SFTPWindow.ContainerUnavailable
			return
		}
		if view.transport == nil {
			view.transport = &filesTransport{conn: connection}
		} else {
			view.transport.use(connection)
		}
		// One runner carries every channel this view opens, taken from the budget
		// the host connection shares, so the session limit is respected by the
		// transfer that uses it.
		runner = newSFTPContainerRunner(connection, location.engine, location.id, state.containerBudget(connection))
	}
	if view.worker != nil {
		// The previous worker still holds the transport that refused a
		// channel, or a runner bound to an earlier connection.
		view.worker.Interrupt()
		view.worker.Close()
		view.worker = nil
	}
	openFiles := func() (sftpclient.Remote, error) {
		return sftpclient.OpenContainer(runner), nil
	}
	view.openFiles = openFiles
	view.worker = sftpclient.NewWorker(openFiles, state.notifyForView(session, view))
	state.configureSFTPWorker(view)
	view.container = true
	view.local = false
	state.adoptContainerFiles(view)
}

// prepareContainerFileConnection brings up the connection container files use.
// It reports whether that connection is ready; while the panel is still dialing
// its own connection the container view waits instead of listing on the
// transport that already refused a channel.
func (state *State) prepareContainerFileConnection(session *Session, view *sftpView) bool {
	if session == nil || view == nil {
		return false
	}
	adoptSessionDedicated(session, view)
	if view.transport == nil {
		connection := session.conn
		if view.ownConnection() {
			connection = view.dedicated.conn
		}
		view.transport = &filesTransport{conn: connection}
	}
	if view.dedicated != nil {
		if view.dedicated.ready && view.dedicated.conn != nil && view.dedicated.conn.Status().Phase == sshconn.PhaseConnected {
			view.transport.use(view.dedicated.conn)
			return true
		}
		if !view.dedicated.ready {
			if view.worker != nil {
				view.worker.Interrupt()
				view.worker.Close()
				view.worker = nil
			}
			view.busy, view.operation = true, sftpclient.OperationList
			connecting := state.messages.SFTPDedicatedConnecting
			if session.usesAuxiliaryConnection() {
				connecting = state.messages.AuxConnConnecting
			}
			view.status = sftpStatus{text: connecting}
			view.errorText = ""
			return false
		}
	}
	if session.fileConnectionSeparate || session.usesAuxiliaryConnection() {
		path := view.sftpFolder.path
		if path == "" {
			path = view.restorePath
		}
		if path == "" {
			path = "/"
		}
		state.startFileConnection(session, view, path, false, "")
		return false
	}
	return true
}

func (state *State) resumeSessionContainer(session *Session, location *sftpContainerLocation) {
	view := location.view
	state.startSessionContainerWorker(session, location)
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

func (state *State) suspendSessionView(view *sftpView) {
	if view == nil {
		return
	}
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
	view.setSudo("", false)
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
}

func (state *State) sessionViewHasWork(session *Session) bool {
	for _, view := range sessionSFTPViews(session) {
		if view.extracting {
			return true
		}
		if state.edits.opening.active && state.edits.opening.view == view {
			return true
		}
		for i := range state.edits.list {
			if state.edits.list[i].view == view {
				return true
			}
		}
		if len(view.outgoingCopies) > 0 {
			return true
		}
		if view.worker != nil && sftpTransfersActive(view.worker.Transfers(nil)) {
			return true
		}
	}
	return false
}

// switchSessionContainer shows a container's filesystem in the docked file
// panel, or returns it to the host's filesystem when target is nil.
func (state *State) switchSessionContainer(session *Session, target *sftpContainerTarget) bool {
	if state == nil || session == nil || session.files == nil {
		return false
	}
	m := state.messages.SFTPWindow
	if !state.sessionContainerSupported(session) {
		state.showActionError(m.ContainerFiles, m.ContainerUnsupported)
		return false
	}
	// The container's files are streamed through the host's own command pipe,
	// which has no sudo form.
	if session.sudoCommands || (session.files != nil && session.files.sudo) {
		state.showActionError(m.ContainerFiles, m.ContainerSudoUnsupported)
		return false
	}
	view := session.files
	if state.sessionViewHasWork(session) {
		state.showActionError(m.ContainerFiles, m.ContainerSwitchBusy)
		return false
	}
	if view.dialog != sftpDialogNone || view.bookmark.open || view.rename != nil || view.bookmarksOpen {
		state.showActionError(m.ContainerFiles, m.ContainerSwitchBusy)
		return false
	}
	if target == nil {
		if session.filesContainer == nil {
			return true
		}
	} else {
		if !remotetools.ValidContainerFileID(target.id) || target.engine.program == "" {
			state.showActionError(m.ContainerFiles, m.ContainerUnavailable)
			return false
		}
		if session.filesContainer != nil && session.filesContainer.id == target.id {
			return true
		}
	}
	state.closePanelContainerMenu()
	if session.filesContainer == nil && !view.container {
		session.filesHost = view
	}
	state.suspendSessionView(view)
	if target == nil {
		host := session.filesHost
		session.filesContainer = nil
		if host == nil {
			session.files = nil
			state.openSFTP(session)
			state.invalidateWindow()
			state.save()
			return true
		}
		session.files = host
		if session.isLocal() {
			host.local = true
			host.container = false
			path := host.lfolder.path
			if path == "" {
				path = state.localPanelStart(session)
			}
			_ = state.listLocal(host, path)
		} else {
			host.local = false
			adoptSessionDedicated(session, host)
			state.openSFTP(session)
		}
	} else {
		state.openSessionContainer(session, target)
	}
	state.invalidateWindow()
	state.save()
	return true
}

func (state *State) openSessionContainer(session *Session, target *sftpContainerTarget) {
	if session.filesContainers == nil {
		session.filesContainers = map[string]*sftpContainerLocation{}
	}
	location := session.filesContainers[target.id]
	if location == nil {
		location = &sftpContainerLocation{id: target.id, name: target.name, engine: target.engine}
		session.filesContainers[target.id] = location
	} else {
		location.name, location.engine = target.name, target.engine
	}
	if location.view == nil {
		location.view = state.newSessionContainerView(session, location)
	}
	session.filesContainer = location
	session.files = location.view
	state.resumeSessionContainer(session, location)
}

func (state *State) togglePanelContainerMenu(session *Session) {
	if state == nil || session == nil || session.files == nil {
		return
	}
	mtext := state.messages.SFTPWindow
	if !state.sessionContainerSupported(session) {
		state.showActionError(mtext.ContainerFiles, mtext.ContainerUnsupported)
		return
	}
	// The container's files are streamed through the host's own command pipe,
	// which has no sudo form.
	if session.sudoCommands || (session.files != nil && session.files.sudo) {
		state.showActionError(mtext.ContainerFiles, mtext.ContainerSudoUnsupported)
		return
	}
	m := &state.panelContainerMenu
	if m.open && m.sessionID == session.ID {
		state.closePanelContainerMenu()
		state.invalidateWindow()
		return
	}
	state.closePanelContainerMenu()
	*m = sftpContainerMenu{
		seq:       m.seq,
		open:      true,
		sessionID: session.ID,
		loading:   true,
	}
	m.searchEditor = *text.NewEditor("")
	state.loadPanelContainerMenu(session)
}

func (state *State) closePanelContainerMenu() {
	m := &state.panelContainerMenu
	if m.open || m.loading {
		m.open = false
		m.loading = false
		m.seq++
	}
	m.menuRect = gfx.Rect{}
	m.detail.dismiss()
}

func (state *State) loadPanelContainerMenu(session *Session) {
	if state == nil || session == nil {
		return
	}
	m := &state.panelContainerMenu
	m.seq++
	seq := m.seq
	m.sessionID = session.ID
	m.loading, m.loaded, m.failed = true, false, false
	m.errorText = ""
	m.containers = nil
	m.engine = sftpContainerEngine{}
	if !state.sessionContainerSupported(session) || session.files == nil {
		m.loading = false
		m.failed = true
		m.errorText = state.messages.SFTPWindow.ContainerUnsupported
		state.invalidateWindow()
		return
	}
	source := *session
	// The engine and the container list are read over the same connection the
	// files will be, so a host that needed a file connection of its own answers
	// here too.
	source.conn = containerConnection(session)
	system := commandSystem(session).String()
	unsupported := state.messages.SFTPWindow.ContainerUnsupported
	ctxBase := state.remoteToolsContext()
	dockerContext := state.activeDockerContext()
	go func() {
		ctx, cancel := context.WithTimeout(ctxBase, remoteTimeout)
		defer cancel()
		runner := remotetools.ForContainerTool(commandRunnerFor(&source), system, source.host.ContainerTool)
		runner = remotetools.ForContext(runner, dockerContext)
		resolved, runtime, err := remotetools.ResolveEngine(ctx, runner)
		var (
			containers []remotetools.Container
			engine     sftpContainerEngine
		)
		if err == nil {
			program, _, dockerContext, ok := remotetools.ResolvedEngine(resolved)
			if !ok {
				err = errors.New(unsupported)
			} else {
				engine = sftpContainerEngine{program: program, dockerContext: dockerContext, runtime: runtime}
				containers, err = remotetools.Containers(ctx, resolved)
			}
		}
		state.aiPost(func(state *State) {
			m := &state.panelContainerMenu
			if m.seq != seq {
				return
			}
			m.loading = false
			m.loaded = true
			m.engine = engine
			if err != nil {
				m.failed = true
				m.containers = nil
				m.errorText = state.containerMenuErrorText(err)
			} else {
				m.failed = false
				m.containers = containers
				m.errorText = ""
			}
			state.invalidateWindow()
		})
	}()
	state.invalidateWindow()
}

func (state *State) clickPanelContainerMenu(session *Session, id gfx.ID) bool {
	m := &state.panelContainerMenu
	if !m.open || session == nil || m.sessionID != session.ID {
		return false
	}
	if id == hitSFTPContainerRefresh {
		m.open = true
		state.loadPanelContainerMenu(session)
		return true
	}
	if id == hitSFTPContainerCard || id == hitSFTPContainerSearch || id == hitSFTPContainerDetailCard {
		return true
	}
	if _, ok := id.In(sftpWindowContainerDetails); ok {
		return true
	}
	if id == hitSFTPContainerHost {
		state.closePanelContainerMenu()
		state.switchSessionContainer(session, nil)
		return true
	}
	if index, ok := id.In(sftpWindowContainerRows); ok {
		if index < 0 || index >= len(m.containers) {
			return true
		}
		container := m.containers[index]
		if !container.Running() || !remotetools.ValidContainerFileID(container.ID) {
			return true
		}
		engine := m.engine
		state.closePanelContainerMenu()
		state.switchSessionContainer(session, &sftpContainerTarget{id: container.ID, name: container.Name, engine: engine})
		return true
	}
	return false
}

func (state *State) declarePanelContainerMenu() {
	if state == nil {
		return
	}
	m := &state.panelContainerMenu
	if !m.open {
		m.menuRect = gfx.Rect{}
		m.detail.dismiss()
		return
	}
	session, ok := state.sessionByIDPointer(m.sessionID)
	if !ok || m.sessionID != state.activeSessionID || state.activeSection != sectionTerminal || session.files == nil {
		state.closePanelContainerMenu()
		return
	}
	anchor := state.chrome.sftpPanel.containerAnchor
	if !anchor.Valid() {
		state.closePanelContainerMenu()
		return
	}
	currentID := ""
	hostActive := session.filesContainer == nil
	if session.filesContainer != nil {
		currentID = session.filesContainer.id
	}
	declareContainerMenuPopup(state, m, anchor, currentID, hostActive)
}

// panelContainerInput serves the search field of the docked panel's container
// menu.
func (state *State) panelContainerInput(context app.TextInputContext) *app.TextInput {
	if state == nil || !state.panelContainerMenu.open || context.ID != hitSFTPContainerSearch {
		return nil
	}
	m := &state.panelContainerMenu
	m.searchInput = app.TextInput{Editor: &m.searchEditor}
	return &m.searchInput
}

// panelContainerClick intercepts presses inside the docked panel's container
// menu popover before the page handles them.
func (state *State) panelContainerClick(id gfx.ID) bool {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		return false
	}
	return state.clickPanelContainerMenu(session, id)
}
