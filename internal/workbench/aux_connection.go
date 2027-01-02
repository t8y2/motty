package workbench

import (
	"errors"
	"fmt"

	"motty/internal/sshconn"
)

// usesAuxiliaryConnection reports whether this terminal session was configured
// to carry auxiliary features (SFTP/SCP, resource monitor, server tools, and
// port forwards) over independent non-interactive SSH connections so the
// terminal's own transport remains strictly single-channel.
func (session *Session) usesAuxiliaryConnection() bool {
	if session == nil || session.isLocal() || !session.hasServer() {
		return false
	}
	if session.conn != nil {
		return session.interactiveOnly && !session.deviceConsole && session.interactiveAuxConn
	}
	return session.host.interactiveAuxConn()
}

// auxConnection owns one independent SSH connection dialed for an auxiliary
// surface (resource monitor, server tools, or session-scoped port forwards)
// beside a single-channel interactive terminal.
//
// Its hidden Session is not a tab: it participates in Motty's standard host-key,
// password, and key-passphrase dialogs and vault autofill without disturbing
// the terminal session.
type auxConnection struct {
	conn    Connection
	session Session
	ready   bool
	err     error
}

type auxConnectionEvent uint8

const (
	auxEventNone auxConnectionEvent = iota
	auxEventConnected
	auxEventFailed
)

// auxiliarySSHConfigFor builds a probe-free, non-interactive SSH config from
// host's saved endpoint, credentials, jump route, proxy, and algorithms so an
// auxiliary connection can carry SFTP/SCP, exec, or forwarding channels on its
// own transport without affecting a single-channel terminal.
func (state *State) auxiliarySSHConfigFor(aux *Session, host Host) (sshconn.Config, bool) {
	host.tcpKeepAlive = true
	host.InteractiveOnly = false
	host.InteractiveSFTP = false
	host.InteractiveAuxConn = false
	host.DeviceConsole = false
	host.ProbesRefused = false
	config, valid := state.sshConfigFor(aux, host)
	config.PrimaryShell = false
	config.NoProbes = true
	config.Auxiliary = true
	return config, valid
}

// dialAuxConnection starts an independent auxiliary SSH connection matching
// source's host and credentials. extraNotify, when non-nil, is called alongside
// source's relay so a standalone tool window wakes on connection progress.
func (state *State) dialAuxConnection(source *Session, extraNotify func()) (*auxConnection, error) {
	if state.appAccessBlocked() {
		return nil, errors.New(state.messages.AuxConnUnsupported)
	}
	host := source.host
	host.tcpKeepAlive = true
	aux := &auxConnection{
		session: Session{
			ID:       state.nextSessionID,
			HostID:   source.HostID,
			Title:    source.Title,
			Address:  source.Address,
			host:     host,
			endpoint: sshconn.Endpoint{Host: host.Address, Port: host.Port, User: state.login(host)},
			role:     sshconn.EndpointTarget,
			phase:    sshconn.PhaseConnecting,
		},
	}
	state.nextSessionID++
	baseNotify := state.notifyFor(source)
	aux.session.relay = source.relay
	config, valid := state.auxiliarySSHConfigFor(&aux.session, host)
	if !valid {
		if state.status != "" {
			return nil, errors.New(state.status)
		}
		return nil, errors.New(state.messages.AuxConnUnsupported)
	}
	if extraNotify != nil {
		config.Notify = func() {
			if baseNotify != nil {
				baseNotify()
			}
			extraNotify()
		}
	}
	aux.conn = state.options.Dial(config)
	aux.session.conn = aux.conn
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
	return aux, nil
}

// pumpAuxConnection advances an auxiliary connection's handshake, prompts, and
// liveness. Failures are returned once so callers can surface a clear error
// without scheduling automatic retries or disturbing the terminal.
func (state *State) pumpAuxConnection(aux *auxConnection) (auxConnectionEvent, error) {
	if aux == nil || aux.conn == nil {
		return auxEventNone, nil
	}
	status := aux.conn.Status()
	hidden := &aux.session
	if hidden.version == status.Version && hidden.phase == status.Phase {
		return auxEventNone, nil
	}
	hidden.version, hidden.phase = status.Version, status.Phase
	state.adoptAuthPrompt(hidden, status)
	hidden.hostKey, hidden.questions, hidden.identity = status.HostKey, status.Questions, status.IdentityPath
	hidden.role, hidden.err = status.EndpointRole, status.Err
	if status.Endpoint.Host != "" {
		hidden.endpoint = status.Endpoint
	}
	if state.modalSession == hidden.ID && !isPromptPhase(hidden.phase) {
		state.closeModal()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
	switch hidden.phase {
	case sshconn.PhaseConnected:
		if !aux.ready {
			aux.ready = true
			state.rememberSecret(hidden)
			return auxEventConnected, nil
		}
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		aux.err = hidden.err
		return auxEventFailed, hidden.err
	}
	return auxEventNone, nil
}

// stopAuxConnection cancels an auxiliary connection and closes any open auth
// prompt associated with it.
func (state *State) stopAuxConnection(slot **auxConnection) {
	if slot == nil || *slot == nil {
		return
	}
	aux := *slot
	*slot = nil
	state.closeBitwardenSession(aux.session.ID)
	if state.modalSession == aux.session.ID {
		state.closeModal()
	}
	if aux.conn != nil && aux.conn.Status().Phase != sshconn.PhaseClosed {
		aux.conn.Cancel()
	}
}

func (state *State) auxConnErrorText(err error) string {
	if errors.Is(err, sshconn.ErrCanceled) {
		return state.messages.AuxConnCanceled
	}
	if err != nil {
		return fmt.Sprintf(state.messages.AuxConnFailedFmt, err)
	}
	return state.messages.AuxConnUnsupported
}

func (state *State) auxConnectionSessions(yield func(*Session) bool) bool {
	for i := range state.sessions {
		s := &state.sessions[i]
		if s.stats != nil && s.stats.aux != nil && !s.stats.aux.ready {
			if !yield(&s.stats.aux.session) {
				return false
			}
		}
		if s.forwards != nil && s.forwards.aux != nil && !s.forwards.aux.ready {
			if !yield(&s.forwards.aux.session) {
				return false
			}
		}
	}
	if state.remote.aux != nil && !state.remote.aux.ready {
		if !yield(&state.remote.aux.session) {
			return false
		}
	}
	for _, w := range state.remoteWindows {
		if w != nil && !w.closed && w.aux != nil && !w.aux.ready {
			if !yield(&w.aux.session) {
				return false
			}
		}
	}
	return true
}

func (state *State) auxPromptSession(id uint32) *Session {
	for i := range state.sessions {
		s := &state.sessions[i]
		if s.stats != nil && s.stats.aux != nil && !s.stats.aux.ready && s.stats.aux.session.ID == id {
			return &s.stats.aux.session
		}
		if s.forwards != nil && s.forwards.aux != nil && !s.forwards.aux.ready && s.forwards.aux.session.ID == id {
			return &s.forwards.aux.session
		}
	}
	if state.remote.aux != nil && !state.remote.aux.ready && state.remote.aux.session.ID == id {
		return &state.remote.aux.session
	}
	for _, w := range state.remoteWindows {
		if w != nil && !w.closed && w.aux != nil && !w.aux.ready && w.aux.session.ID == id {
			return &w.aux.session
		}
	}
	return nil
}

func (state *State) closeSessionAuxModals(session *Session) {
	if session == nil {
		return
	}
	if session.stats != nil && session.stats.aux != nil && state.modalSession == session.stats.aux.session.ID {
		state.closeModal()
	}
	if session.forwards != nil && session.forwards.aux != nil && state.modalSession == session.forwards.aux.session.ID {
		state.closeModal()
	}
	if state.remote.aux != nil && state.remote.session == session.ID && state.modalSession == state.remote.aux.session.ID {
		state.closeModal()
	}
}
