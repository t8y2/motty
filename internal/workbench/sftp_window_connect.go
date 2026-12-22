package workbench

import (
	"log"
	"errors"
	"log"
	"motty/internal/sshconn"
)

// openHostSFTPWindow routes a Hosts-page "Files" action (or sftp:// link) into
// the single SFTP workspace (in its detached window when already popped out or
// configured for window mode, otherwise in the main window's pinned tab). If
// the host is already open in either pane it focuses that tab; otherwise it
// opens a new tab (reusing any live terminal connection to that host when
// present, or dialing an owned SSH connection).
func (state *State) openHostSFTPWindow(host Host) {
	if (!host.isSSH() && host.Protocol != protocolFTP) || host.bootTerminal() || host.ID == localHostID || state.terminalOnly {
		return
	}
	if !state.sftpManagersAvailable() {
		return
	}
	useWindow := state.sftpWorkspaceDetached() || state.moduleDefaultDetached(moduleSFTPWorkspace)
	w := state.ensureSFTPWorkspaceOnEntry(false)
	state.clearBroadcast()
	if host.ID != 0 {
		if existing, side := w.findOpenTabForHost(host.ID, host.linkOrigin); existing != nil {
			w.selectPaneTab(side, existing.id)
			if existing.pendingConnect {
				w.connectPendingTab(existing, false)
			}
			state.presentSFTPWorkspace(useWindow)
			state.save()
			w.invalidate()
			return
		}
	}
	side := w.targetSideForRemoteEntry()
	w.openRemoteTabFromHost(side, host, "", true)
	state.presentSFTPWorkspace(useWindow)
	w.invalidate()
}

func (tab *sftpPaneTab) connect() {
	if tab == nil || tab.closed || tab.isLocal() || tab.view.worker != nil {
		return
	}
	tab.dialOwned(false)
}

func (tab *sftpPaneTab) dialOwned(automatic bool) {
	if tab == nil || tab.closed || tab.isLocal() || !tab.ownsConnection {
		return
	}
	w := tab.owner
	state, s := w.owner, &tab.session
	if !automatic {
		state.cancelReconnect(s)
	}
	if state.connectionNeedsVaultIdentities(s.host) {
		if automatic {
			_ = state.tryLoadVaultIdentities()
		} else {
			_ = state.loadVaultIdentities()
		}
	}
	if s.conn != nil {
		s.conn.Cancel()
		s.conn = nil
	}
	s.shared = false
	if state.modalSession == s.ID {
		state.closeModal()
	}
	s.phase, s.version, s.answered, s.prompt, s.otpSent = sshconn.PhaseConnecting, 0, 0, 0, nil
	s.passwordSaveChoice = passwordSaveChoice{}
	s.attempt, s.round, s.exchange, s.seenExchange, s.factorAccepted = 0, 0, 0, 0, false
	s.questions, s.role = nil, sshconn.EndpointTarget
	s.err, s.hostKey, s.identity = nil, sshconn.HostKeyInfo{}, ""
	s.pendingSecretName, s.pendingSecretValue = "", ""
	s.endpoint = sshconn.Endpoint{Host: s.host.Address, Port: s.host.Port, User: state.login(s.host)}
	if s.host.Protocol == protocolFTP {
		// An FTP host is no SSH server: no host key to trust, no algorithm to
		// choose and no route to build. The connection logs in, and the panel
		// dials a session of its own for each listing and each transfer.
		s.conn = state.newFTPConn(s.host, state.notifyFor(s))
		w.invalidate()
		return
	}
	s.freezeDialedSSHPolicy(s.host)
	config, valid := state.sshConfigFor(s, s.host)
	if !valid {
		s.phase, s.err = sshconn.PhaseFailed, errors.New(state.status)
		w.invalidate()
		return
	}
	if state.shareConnections == shareConnectionsOn && !s.fileConnectionSeparate {
		s.conn, _ = state.shareFrom(s, s.host, 0)
		s.shared = s.conn != nil
	}
	if s.conn == nil {
		s.conn = state.options.Dial(config)
	}
	if s.relay != nil {
		s.relay.set(w.invalidate)
	}
	state.pumpSFTPConnections()
	w.invalidate()
}

// recoverOwnedFrom restores a dropped file tab when its host's terminal comes
// back. The file tab keeps ownership of its lease or its independent transport.
func (tab *sftpPaneTab) recoverOwnedFrom(source *Session) {
	if tab.closed || !tab.ownsConnection || tab.hostID == 0 || tab.hostID != source.HostID {
		return
	}
	state, s := tab.owner.owner, &tab.session
	if s.conn == nil || s.host.linkOrigin != 0 || source.host.linkOrigin != 0 ||
		s.Address != source.Address || !s.sameSSHPolicy(source) {
		return
	}
	status := s.conn.Status()
	if status.Phase != sshconn.PhaseClosed || !errors.Is(status.Err, sshconn.ErrDisconnected) {
		return
	}
	if state.shareConnections != shareConnectionsOn || s.fileConnectionSeparate {
		tab.dialOwned(true)
		return
	}
	// Match the dialed account, route and authentication policy. A saved host
	// may have been edited before the terminal connected again.
	conn, _ := state.shareFrom(s, s.host, source.ID)
	if conn == nil {
		return
	}
	s.conn.Cancel()
	s.conn, s.shared = conn, true
	s.phase, s.version = sshconn.PhaseConnecting, 0
}

func (state *State) raiseSFTPAuthentication(session *Session) {
	if state.options.Raise == nil {
		log.Printf("[motty/ftpwin] raiseSFTPAuthentication: no Raise option session=%d", session.ID)
		return
	}
	if w := state.sftpWorkspace; w != nil && !w.closed {
		for _, tab := range w.allTabs() {
			if tab.ownsConnection && tab.session.ID == session.ID {
				state.options.Raise()
				return
			}
		}
	}
	if state.dedicatedFileSession(session.ID) != nil {
		log.Printf("[motty/ftpwin] raiseSFTPAuthentication: raise for dedicated file session=%d", session.ID)
		state.options.Raise()
		return
	}
	log.Printf("[motty/ftpwin] raiseSFTPAuthentication: no matching window/session to raise id=%d", session.ID)
}

func (state *State) pumpSFTPConnections() {
	w := state.sftpWorkspace
	if w == nil || w.closed {
		return
	}
	for _, tab := range w.allTabs() {
		if tab.isLocal() || !tab.ownsConnection || tab.session.conn == nil {
			continue
		}
		status := tab.session.conn.Status()
		s := &tab.session
		if s.version == status.Version && s.phase == status.Phase {
			continue
		}
		log.Printf("[motty/ftpwin] session id=%d host=%s proto=%d phase %v->%v prompt=%d attempt=%d ver=%d->%d", s.ID, s.Address, s.host.Protocol, s.phase, status.Phase, status.Prompt, status.Attempt, s.version, status.Version)
		s.version, s.phase = status.Version, status.Phase
		state.adoptAuthPrompt(s, status)
		s.hostKey, s.questions, s.identity = status.HostKey, status.Questions, status.IdentityPath
		s.role, s.err = status.EndpointRole, status.Err
		if status.Endpoint.Host != "" {
			s.endpoint = status.Endpoint
		}
		if shouldAdoptSystem(s.host.System, status.System, status.SystemProvisional) {
			s.host.System = status.System
		}
		if state.modalSession == s.ID && !isPromptPhase(s.phase) {
			state.closeModal()
		}
		state.updateReconnect(s, status)
		if s.phase == sshconn.PhaseConnected {
			state.rememberSecret(s)
			state.warnFTPPlaintext(w, s)
			if tab.view.worker == nil {
				tab.startBrowser()
			} else if tab.boundConn != s.conn {
				tab.reconnectBrowser(s)
			}
		}
		w.invalidate()
	}
}

func (state *State) releaseClosedSFTPConnections() {
	// Closed remote tabs stay in w.retired only while open file documents or
	// outgoing remote copies still hold their connection; retry release here as
	// those settle and drop tabs once their connection is released.
	w := state.sftpWorkspace
	if w == nil || len(w.retired) == 0 {
		return
	}
	kept := w.retired[:0]
	for _, tab := range w.retired {
		if tab == nil {
			continue
		}
		tab.releaseConnection()
		if tab.ownsConnection || tab.sourceSessionID != 0 || tab.hasOutgoingCopies() {
			kept = append(kept, tab)
		}
	}
	for i := len(kept); i < len(w.retired); i++ {
		w.retired[i] = nil
	}
	w.retired = kept
}

// connectionSessions yields every session participating in SSH authentication
// prompts, including standalone remote tabs opened inside the SFTP workspace.
func (state *State) connectionSessions() func(func(*Session) bool) {
	return func(yield func(*Session) bool) {
		for _, source := range state.dashboard.sources {
			if !yield(&source.session) {
				return
			}
		}
		for i := range state.sessions {
			if !yield(&state.sessions[i]) {
				return
			}
			if files := state.sessions[i].files; files != nil && files.dedicated != nil && !files.dedicated.ready {
				if !yield(&files.dedicated.session) {
					return
				}
			}
		}
		for _, tunnel := range state.forwardTunnels {
			if !yield(&tunnel.session) {
				return
			}
		}
		if w := state.sftpWorkspace; w != nil && !w.closed {
			for _, tab := range w.allTabs() {
				if !tab.isLocal() && tab.ownsConnection && !tab.pendingConnect {
					if !yield(&tab.session) {
						return
					}
				}
			}
		}
	}
}
