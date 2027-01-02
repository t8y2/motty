package workbench

import (
	"errors"
	"motty/internal/sshconn"
)

// openHostSFTPWindow routes a Hosts-page "Files" action (or sftp:// link) into
// the single SFTP workspace (in its detached window when already popped out or
// configured for window mode, otherwise in the main window's pinned tab). If
// the host is already open in either pane it focuses that tab; otherwise it
// opens a new tab (reusing any live terminal connection to that host when
// present, or dialing an owned SSH connection).
func (state *State) openHostSFTPWindow(host Host) {
	if !host.fileEndpoint() || state.terminalOnly {
		return
	}
	useWindow := state.sftpWorkspaceDetached() || state.moduleDefaultDetached(moduleSFTPWorkspace)
	w := state.ensureSFTPWorkspaceOnEntry(false)
	state.clearBroadcast()
	if host.ID != 0 {
		if existing, side := w.findOpenTabForHost(host); existing != nil {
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

func (state *State) ownedSFTPTab(id uint32) *sftpPaneTab {
	if w := state.sftpWorkspace; w != nil && !w.closed {
		for _, tab := range w.allTabs() {
			if !tab.isLocal() && tab.ownsConnection && tab.session.ID == id {
				return tab
			}
		}
	}
	return nil
}

func (tab *sftpPaneTab) dialOwned(automatic bool) {
	if tab == nil || tab.closed || tab.isLocal() || !tab.ownsConnection {
		return
	}
	s := &tab.session
	if !automatic && s.host.PromptUsername {
		if s.conn != nil {
			s.conn.Cancel()
			s.conn = nil
		}
		if state := tab.owner.owner; state.waitForSSHUsername(s, s.host.forNewLogin()) {
			return
		}
	}
	tab.dialResolved(automatic)
}

func (tab *sftpPaneTab) dialResolved(automatic bool) {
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
		s.conn = state.newFTPConn(s.host, state.notifyFor(s))
		s.relay.set(w.invalidate)
		state.pumpSFTPConnections()
		w.invalidate()
		return
	}
	// This tab's own transport carries files only: OS TCP keepalive keeps it
	// alive without global requests a file gateway may not answer.
	s.host.tcpKeepAlive = true
	s.freezeDialedSSHPolicy(s.host)
	auxConn := s.host.interactiveAuxConn()
	var (
		config sshconn.Config
		valid  bool
	)
	if auxConn {
		config, valid = state.auxiliarySSHConfigFor(s, s.host)
		// Restore the dialed host policy on the tab session so host matching
		// still recognizes it as an interactive-aux tab.
		s.interactiveOnly = s.host.InteractiveOnly
		s.interactiveAuxConn = true
	} else {
		config, valid = state.sshConfigFor(s, s.host)
	}
	if !valid {
		s.phase, s.err = sshconn.PhaseFailed, errors.New(state.status)
		if _, _, target := state.hostCatalog.resolveProxyChain(s.host, true, nil); target != "" {
			s.err = state.relayApprovalError(target)
		}
		w.invalidate()
		return
	}
	if s.host.isSSH() && state.shareConnections == shareConnectionsOn && !s.fileConnectionSeparate && !auxConn {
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
	if state.shareConnections != shareConnectionsOn || s.fileConnectionSeparate || s.host.interactiveAuxConn() || source.usesAuxiliaryConnection() {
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
	if state.dedicatedFileSession(session.ID) != nil || state.auxPromptSession(session.ID) != nil {
		state.options.Raise()
	}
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
		initialAuxFailure := s.host.interactiveAuxConn() && !s.established && s.reconnectAttempt == 0 &&
			(s.phase == sshconn.PhaseFailed || s.phase == sshconn.PhaseClosed)
		if initialAuxFailure {
			state.cancelReconnect(s)
			if s.err != nil {
				s.err = errors.New(state.auxConnErrorText(s.err))
			}
		} else {
			state.updateReconnect(s, status)
		}
		if s.phase == sshconn.PhaseConnected {
			state.rememberSecret(s)
			if tab.view.worker == nil {
				tab.startBrowser()
			} else if tab.boundConn != s.conn {
				tab.reconnectBrowser(s)
			}
		}
		tab.view.invalidateDetached()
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
		for _, web := range state.webBrowsers {
			if !web.closed && !yield(&web.session) {
				return
			}
		}
		if !state.auxConnectionSessions(yield) {
			return
		}
		if w := state.sftpWorkspace; w != nil && !w.closed {
			for side := range w.panes {
				for _, tab := range w.panes[side].tabs {
					if tab != nil && !tab.closed && !tab.isLocal() && tab.ownsConnection && !tab.pendingConnect && !yield(&tab.session) {
						return
					}
				}
			}
		}
	}
}
