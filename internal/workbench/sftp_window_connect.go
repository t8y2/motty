package workbench

import (
	"log"
	"errors"
	"motty/internal/sshconn"
)

// A host-menu connection has no terminal, pane or persisted session. SSH's
// existing authentication dialogs and vault still own host trust and secrets.
func (state *State) openHostSFTPWindow(host Host) {
	if (!host.isSSH() && host.Protocol != protocolFTP) || host.bootTerminal() || host.ID == localHostID {
		return
	}
	// An FTP host has no terminal, so its manager is the whole session: it opens
	// as a tab even where an SSH manager would open a separate window, which is
	// what connecting to one from the new-tab picker promises. A tab needs no
	// native window factory, so this also works where a window would not.
	asTab := state.sftpOpenMode == sftpOpenTab || host.Protocol == protocolFTP
	if !asTab && !state.sftpManagersAvailable() {
		return
	}
	for _, w := range state.sftpWindows {
		// A host with no ID is a one-off link target. Every such target shares
		// ID 0, so reusing by ID would show a window opened for another host.
		if host.ID != 0 && !w.closed && w.session.HostID == host.ID {
			w.reveal()
			return
		}
	}
	source := Session{ID: state.nextSessionID, HostID: host.ID, Title: host.Label, Address: state.sessionAddress(host), host: host, phase: sshconn.PhaseConnecting}
	state.nextSessionID++
	w := state.newSFTPWindow(&source)
	w.ownsConnection = true
	if asTab {
		w.openTab()
	} else {
		w.show()
	}
	w.connect()
}

// Keep connection progress and errors in the transfer window. A retry replaces
// only its initial handshake or reconnects a dropped standalone window.
func (w *sftpWindow) connect() {
	if w.closed || w.view.worker != nil {
		return
	}
	w.dialOwned(false)
}

func (w *sftpWindow) canReconnectOwned() bool {
	return w.ownsConnection && !w.closed && !w.connected() &&
		(w.session.phase == sshconn.PhaseClosed || w.session.phase == sshconn.PhaseFailed)
}

func (w *sftpWindow) connecting() bool {
	return w.session.phase == sshconn.PhaseConnecting || isPromptPhase(w.session.phase)
}

func (w *sftpWindow) dialOwned(automatic bool) {
	if w.closed || !w.ownsConnection {
		return
	}
	state, s := w.owner, &w.session
	if !automatic {
		state.cancelReconnect(s)
	}
	if s.conn != nil {
		s.conn.Cancel()
		s.conn = nil
	}
	if state.modalSession == s.ID {
		state.closeModal()
	}
	s.phase, s.version, s.answered, s.prompt, s.otpSent, s.passwordSaveChoice = sshconn.PhaseConnecting, 0, 0, 0, nil, false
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
	if state.shareConnections == shareConnectionsOn {
		s.conn, _ = state.shareFrom(s, s.host, 0)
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

func (state *State) raiseSFTPAuthentication(session *Session) {
	if state.options.Raise == nil {
		log.Printf("[motty/ftpwin] raiseSFTPAuthentication: no Raise option session=%d", session.ID)
		return
	}
	if w := state.sftpWindows[session.ID]; w != nil && w.ownsConnection && !w.closed {
		log.Printf("[motty/ftpwin] raiseSFTPAuthentication: raise for sftp window session=%d", session.ID)
		state.options.Raise()
		return
	}
	if state.dedicatedFileSession(session.ID) != nil {
		log.Printf("[motty/ftpwin] raiseSFTPAuthentication: raise for dedicated file session=%d", session.ID)
		state.options.Raise()
		return
	}
	log.Printf("[motty/ftpwin] raiseSFTPAuthentication: no matching window/session to raise id=%d", session.ID)
}

func (state *State) pumpSFTPConnections() {
	for _, w := range state.sftpWindows {
		if w.closed || !w.ownsConnection || w.session.conn == nil {
			continue
		}
		status := w.session.conn.Status()
		s := &w.session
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
			log.Printf("[motty/ftpwin] connected id=%d -> start/reconnect browser", s.ID)
			w.reveal()
			state.rememberSecret(s)
			state.warnFTPPlaintext(w, s)
			if w.view.worker == nil && w.view.lfolder.path == "" {
				w.startBrowser()
			} else if w.boundConn != s.conn || w.view.worker == nil {
				w.reconnectBrowser(s)
			}
		} else if s.phase == sshconn.PhaseFailed {
			log.Printf("[motty/ftpwin] failed id=%d err=%v", s.ID, s.err)
			w.reveal()
		} else if isPromptPhase(s.phase) {
			log.Printf("[motty/ftpwin] prompt phase id=%d phase=%v prompt=%d questions=%d", s.ID, s.phase, s.prompt, len(s.questions))
		}
		w.view.invalidateDetached()
	}
}

// Keep a standalone connection alive for remote documents opened from it, even
// after its file browser closes. Local documents do not hold the connection.
func (w *sftpWindow) releaseConnection() {
	if !w.closed {
		return
	}
	// A server-to-server copy that started here still reads through this
	// connection. Its last transfer releases the connection when it settles.
	if len(w.view.outgoingCopies) > 0 {
		return
	}
	if w.ownsConnection {
		for _, d := range w.owner.fileWindows.documents {
			if d.origin == w && !d.local && !d.closed {
				return
			}
		}
		w.ownsConnection = false
		if w.session.conn != nil && w.session.conn.Status().Phase != sshconn.PhaseClosed {
			w.session.conn.Cancel()
		}
	}
	if w.owner.sftpWindows[w.session.ID] == w {
		delete(w.owner.sftpWindows, w.session.ID)
	}
	if session, ok := w.owner.sessionByIDPointer(w.session.ID); ok {
		w.owner.releaseKeptConnection(session)
	}
}

func (state *State) releaseClosedSFTPConnections() {
	for _, w := range state.sftpWindows {
		if w.closed {
			w.releaseConnection()
		}
	}
}

// Include standalone SSH authentication without adding invisible terminal tabs.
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
			// A file panel's own connection asks through the same prompts as
			// every other connection.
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
		for _, w := range state.sftpWindows {
			if w.ownsConnection && !w.closed {
				if !yield(&w.session) {
					return
				}
			}
		}
	}
}
