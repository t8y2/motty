package workbench

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// filesTransport is where a file panel's worker opens its backend. It starts as
// the session's own connection and becomes the panel's separate connection when
// the server refuses to open another channel on the session's transport. The
// worker opens files on its own goroutine, so both sides synchronize here.
type filesTransport struct {
	mu   sync.Mutex
	conn Connection
}

// A desktop drop may ask for files after the panel closes or reconnects.
// Bind its opener to this transport, which can switch to a dedicated connection.
func (view *sftpView) attachFilesTransport(connection Connection, mode transferMode, notify func()) {
	transport := &filesTransport{conn: connection}
	view.transport = transport
	view.startFileWorker(func(ctx context.Context) (sftpclient.Remote, error) {
		return openRemoteFilesContext(ctx, transport.connection(), mode)
	}, notify)
}

// startFileWorker reads the view's files through open: the worker's queue, which
// can stop waiting for a subsystem, and everything that works beside it.
func (view *sftpView) startFileWorker(open func(context.Context) (sftpclient.Remote, error), notify func()) {
	view.openFiles = func() (sftpclient.Remote, error) { return open(context.Background()) }
	view.worker = sftpclient.NewWorkerContext(open, notify)
}

func (transport *filesTransport) connection() Connection {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return transport.conn
}

func (transport *filesTransport) use(conn Connection) {
	transport.mu.Lock()
	transport.conn = conn
	transport.mu.Unlock()
}

// sftpDedicated is the SSH connection a file panel opens for itself when the
// session's transport refuses another session channel. Embedded SSH servers —
// switches, routers and other appliances — commonly bind a connection to the
// service its first channel opened: once the terminal's shell owns the
// transport, SFTP cannot have a channel there, though the same account may open
// it on a connection of its own.
//
// The session in this struct is not a tab: it exists so the panel's connection
// asks its host-key and password questions through the same prompts, vault and
// host trust as every other connection.
type sftpDedicated struct {
	conn    Connection
	session Session
	// path is the folder to list once the connection is up; empty means the
	// account's home folder, as a listing of "" always does.
	path string
	// startup says path is the host's configured startup folder, which falls
	// back to fallback when it cannot be read.
	startup  bool
	fallback string
	// ready is set once the connection is authenticated and the panel has
	// switched to it.
	ready bool
}

// startFileConnection dials the connection a file panel uses in place of its
// session's transport. path is what to list once it is up; startup marks it as
// the host's startup folder with fallback for when it cannot be read.
func (state *State) startFileConnection(session *Session, view *sftpView, path string, startup bool, fallback string) {
	if state.appAccessBlocked() {
		return
	}
	host := session.host
	// The dedicated transport carries files only, so it uses OS TCP keepalive
	// rather than keepalive@openssh.com requests the gateway may not answer.
	host.tcpKeepAlive = true
	dedicated := &sftpDedicated{path: path, startup: startup, fallback: fallback}
	dedicated.session = Session{
		ID:       state.nextSessionID,
		HostID:   session.HostID,
		Title:    session.Title,
		Address:  session.Address,
		host:     host,
		endpoint: sshconn.Endpoint{Host: host.Address, Port: host.Port, User: state.login(host)},
		role:     sshconn.EndpointTarget,
		phase:    sshconn.PhaseConnecting,
	}
	state.nextSessionID++
	// Progress wakes the window the terminal tab is in, and follows the tab if
	// it moves: the relay is the terminal session's, not the hidden session's.
	state.notifyFor(session)
	dedicated.session.relay = session.relay
	var (
		config sshconn.Config
		valid  bool
	)
	if session.usesAuxiliaryConnection() {
		config, valid = state.auxiliarySSHConfigFor(&dedicated.session, host)
	} else {
		config, valid = state.sshConfigFor(&dedicated.session, host)
		// No shell rides on this connection, and the server may allow only one
		// session in all: a system probe must not take the file session's place.
		config.PrimaryShell = false
		config.NoProbes = true
	}
	if !valid {
		view.busy, view.operation = false, 0
		if session.usesAuxiliaryConnection() {
			view.errorText = state.auxConnErrorText(nil)
		} else {
			view.errorText = fmt.Sprintf(state.messages.SFTPDedicatedFailedFmt, state.messages.SFTPUnavailable)
		}
		return
	}
	dedicated.conn = state.options.Dial(config)
	dedicated.session.conn = dedicated.conn
	view.dedicated = dedicated
	view.busy, view.operation = true, sftpclient.OperationList
	view.errorText = ""
	if session.usesAuxiliaryConnection() {
		view.status = sftpStatus{text: state.messages.AuxConnConnecting}
	} else {
		view.status = sftpStatus{text: state.messages.SFTPDedicatedConnecting}
	}
	state.options.Invalidate()
}

// needsSeparateFileConnection reports a file worker error that a connection of
// the panel's own can get around: the server refused a session channel on the
// terminal's transport, or accepted one but wrote text on it before the
// protocol began, as servers do whose session setup prints to every session of
// a connection that already has a shell. The second only counts while the panel
// is starting; a transfer already under way is never started over.
func needsSeparateFileConnection(result sftpclient.Result) bool {
	if sshconn.IsChannelRefused(result.Err) {
		return true
	}
	return result.Operation == sftpclient.OperationList && sftpclient.IsChannelNoise(result.Err)
}

// separateFileConnection takes over a file worker error that a connection of the
// panel's own can get around (see needsSeparateFileConnection). It starts the panel's own connection and
// reports that the error was handled; the listing is asked for again once that
// connection is up.
func (state *State) separateFileConnection(session *Session, view *sftpView, result sftpclient.Result) bool {
	if session.interactiveSFTP || session.host.InteractiveSFTP || session.usesAuxiliaryConnection() || !needsSeparateFileConnection(result) {
		return false
	}
	if tab := view.paneTab; tab != nil && tab.ownsConnection && session.shared &&
		result.Operation == sftpclient.OperationList {
		// The workspace tab owns the lease and can replace it through its
		// normal dial path while leaving the terminal connected.
		session.fileConnectionSeparate = true
		tab.dialOwned(true)
		return true
	}
	if view.dedicated != nil || view.transport == nil {
		return false
	}
	path := view.path
	if result.Operation == sftpclient.OperationList {
		path = result.Path
	}
	// Every later panel request goes to the separate connection, including one
	// made after the panel is closed and opened again on this session.
	session.fileConnectionSeparate = true
	if result.Operation == sftpclient.OperationList {
		view.navigation = sftpNavigation{}
	}
	view.refreshStatus = sftpStatus{}
	state.startFileConnection(session, view, path, false, "")
	return true
}

// pumpFileConnection moves a panel's own connection along: it publishes what
// the connection asks and switches the panel to it once it is authenticated.
func (state *State) pumpFileConnection(session *Session, view *sftpView) {
	dedicated := view.dedicated
	if dedicated == nil || dedicated.ready || dedicated.conn == nil {
		return
	}
	status := dedicated.conn.Status()
	hidden := &dedicated.session
	if hidden.version == status.Version && hidden.phase == status.Phase {
		return
	}
	hidden.version, hidden.phase = status.Version, status.Phase
	state.adoptAuthPrompt(hidden, status)
	hidden.hostKey, hidden.questions, hidden.identity = status.HostKey, status.Questions, status.IdentityPath
	hidden.role, hidden.err = status.EndpointRole, status.Err
	if status.Endpoint.Host != "" {
		hidden.endpoint = status.Endpoint
	}
	switch hidden.phase {
	case sshconn.PhaseConnected:
		dedicated.ready = true
		view.busy, view.operation = false, 0
		view.status = sftpStatus{}
		view.errorText = ""
		if view.transport != nil {
			view.transport.use(dedicated.conn)
		}
		state.rememberSecret(hidden)
		if view.container {
			if location := sessionContainerLocation(session, view); location != nil && session.files == view {
				state.resumeSessionContainer(session, location)
			}
			break
		}
		if dedicated.startup {
			state.listSFTPStartup(view, dedicated.path, dedicated.fallback)
		} else {
			state.listSFTP(view, dedicated.path)
		}
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		view.dedicated = nil
		view.busy, view.operation = false, 0
		view.status = sftpStatus{}
		if state.modalSession == hidden.ID {
			state.closeModal()
		}
		if session.usesAuxiliaryConnection() {
			view.errorText = state.auxConnErrorText(hidden.err)
		} else if errors.Is(hidden.err, sshconn.ErrCanceled) {
			view.errorText = state.messages.SFTPDedicatedCanceled
		} else if hidden.err != nil {
			view.errorText = fmt.Sprintf(state.messages.SFTPDedicatedFailedFmt, hidden.err)
		} else {
			view.errorText = fmt.Sprintf(state.messages.SFTPDedicatedFailedFmt, state.messages.SFTPUnavailable)
		}
	}
	state.options.Invalidate()
}

// dedicatedFileSession returns the hidden prompt session of a panel connection.
func (state *State) dedicatedFileSession(id uint32) *Session {
	for index := range state.sessions {
		for _, files := range sessionSFTPViews(&state.sessions[index]) {
			if files != nil && files.dedicated != nil && !files.dedicated.ready && files.dedicated.session.ID == id {
				return &files.dedicated.session
			}
		}
	}
	return nil
}

// sessionDedicatedView is the file view that currently holds the panel's own
// connection, if the session opened one.
func sessionDedicatedView(session *Session) *sftpView {
	for _, view := range sessionSFTPViews(session) {
		if view != nil && view.dedicated != nil {
			return view
		}
	}
	return nil
}

// sessionDedicatedConnecting reports that the panel is still bringing up the
// connection it opens when the session's transport refused a channel.
func sessionDedicatedConnecting(session *Session) bool {
	view := sessionDedicatedView(session)
	return view != nil && view.dedicated != nil && !view.dedicated.ready
}

// adoptSessionDedicated moves the panel's own connection onto view, so the
// view the panel is showing is the one that keeps, pumps and later closes it.
func adoptSessionDedicated(session *Session, view *sftpView) {
	if session == nil || view == nil {
		return
	}
	holder := sessionDedicatedView(session)
	if holder == nil || holder == view {
		return
	}
	view.dedicated = holder.dedicated
	holder.dedicated = nil
}

// sessionOwnFileConnection reports whether any view of the docked panel talks
// over the panel's own SSH connection.
func sessionOwnFileConnection(session *Session) bool {
	for _, view := range sessionSFTPViews(session) {
		if view.ownConnection() {
			return true
		}
	}
	return false
}

// ownConnection reports whether the panel talks over its own SSH connection,
// opened because the session's transport refused it a channel.
func (view *sftpView) ownConnection() bool {
	return view.dedicated != nil && view.dedicated.ready
}

// fileConnection is the SSH connection the panel's own commands run on: the
// session's transport, or the panel's separate connection once it is up.
func (view *sftpView) fileConnection(session *Session) Connection {
	if view.ownConnection() {
		return view.dedicated.conn
	}
	if holder := sessionDedicatedView(session); holder != nil && holder.ownConnection() {
		return holder.dedicated.conn
	}
	if view.paneTab != nil && view.paneTab.ownsConnection {
		return session.conn
	}
	if session != nil && session.usesAuxiliaryConnection() {
		return nil
	}
	return session.conn
}

// stopFileConnection closes the panel's own connection, if it has one, and
// drops any prompt that belongs to it.
func (state *State) stopFileConnection(view *sftpView) {
	dedicated := view.dedicated
	if dedicated == nil {
		return
	}
	view.dedicated = nil
	if state.modalSession == dedicated.session.ID {
		state.closeModal()
	}
	if dedicated.conn != nil && dedicated.conn.Status().Phase != sshconn.PhaseClosed {
		dedicated.conn.Cancel()
	}
}
