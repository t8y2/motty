package workbench

import (
	"slices"
	"strings"
	"time"

	"motty/internal/sshconn"
)

// tabShare is the part of a terminal dial that sameSSHPolicy doesn't already
// capture. It also identifies a single attempt while other tabs wait for it.
// There is no extra reference to the transport after the last tab closes.
type tabShare struct {
	id                       uint32
	endpoint                 sshconn.Endpoint
	agent                    string
	forwardAgent, forwardX11 bool
	appendTOTP               bool
	jumps                    []tabJump
	keepAlive                time.Duration
	secrets                  [][32]byte
}

type tabJump struct {
	endpoint   sshconn.Endpoint
	auth       sshconn.Authentication
	appendTOTP bool
}

func (a tabJump) equal(b tabJump) bool {
	return a.endpoint == b.endpoint && a.appendTOTP == b.appendTOTP && a.auth.Equal(b.auth)
}

func (state *State) tabShareFor(session *Session, config sshconn.Config) *tabShare {
	host := session.host
	if !host.ShareTabs || host.CatalogID == "" || host.linkOrigin != 0 || session.containerCommand != "" ||
		session.mcpOwner != "" || config.Proxy != nil && config.Proxy.Err != nil {
		return nil
	}
	policy := &tabShare{
		id: session.ID, endpoint: sshconn.Endpoint{Host: config.Host, Port: config.Port, User: config.User},
		agent: config.AgentAddress, keepAlive: state.connectionKeepAlive,
		forwardAgent: host.AgentForward, forwardX11: host.ForwardX11, appendTOTP: host.AppendTOTP,
	}
	// A missing password on both hosts permits one interactive login. Saved
	// passwords, keys and OTP seeds must refer to the same unchanged records.
	// Never retain the user's answers or put them in a lookup key.
	var failed bool
	add := func(name string) {
		if state.secrets.vault == nil || failed {
			return
		}
		revision, err := state.secrets.vault.Revision(name)
		failed = err != nil
		policy.secrets = append(policy.secrets, revision)
	}
	endpoint := func(h Host, e sshconn.Endpoint, role sshconn.EndpointRole) {
		add(state.passwordSecret(host, e, role))
		add(otpName(h))
		auth := config.Authentication[e]
		for _, files := range [][]string{auth.IdentityFiles, auth.AdditionalIdentityFiles} {
			for _, file := range files {
				if strings.HasPrefix(file, sshconn.StoredKeyPrefix) {
					add(file)
				}
			}
		}
	}
	endpoint(host, policy.endpoint, sshconn.EndpointTarget)
	for i, jump := range session.jumpPolicies {
		h, ok := state.hostByID(jump.id)
		if !ok || i >= len(config.ProxyJumps) {
			return nil
		}
		e := config.ProxyJumps[i]
		policy.jumps = append(policy.jumps, tabJump{e, config.Authentication[e], h.AppendTOTP})
		endpoint(h, e, sshconn.EndpointProxyJump)
	}
	if config.Proxy != nil && config.Proxy.Username != "" {
		switch {
		case host.ProxyProfile != "":
			profile, ok := state.proxyProfileByID(host.ProxyProfile)
			if !ok {
				return nil
			}
			add(profile.passwordSecretName())
		case host.Proxy != nil:
			add(hostProxyPasswordSecret(host.CatalogID, host.Proxy))
		default:
			add(proxyPasswordSecret)
		}
	}
	if failed {
		return nil
	}
	return policy
}

func (s *Session) matchesTab(other *Session) bool {
	a, b := s.tabShare, other.tabShare
	return a != nil && b != nil && s.host.ShareTabs && other.host.ShareTabs &&
		s.host.linkOrigin == other.host.linkOrigin &&
		a.endpoint == b.endpoint && a.agent == b.agent && a.keepAlive == b.keepAlive &&
		a.forwardAgent == b.forwardAgent && a.forwardX11 == b.forwardX11 &&
		a.appendTOTP == b.appendTOTP && slices.EqualFunc(a.jumps, b.jumps, tabJump.equal) &&
		slices.Equal(a.secrets, b.secrets) && s.sameSSHPolicy(other)
}

// shareTab prefers a working shell. The first channel belongs to the dialing
// tab (PrimaryShell), so even an authenticated transport may still need time.
func (state *State) shareTab(session *Session) {
	if session.tabShare == nil {
		return
	}
	for i := range state.sessions {
		other := &state.sessions[i]
		if other == session || other.conn == nil || other.disconnected || other.term == nil || other.term.ended ||
			other.phase == sshconn.PhaseClosed || other.phase == sshconn.PhaseFailed || !session.matchesTab(other) {
			continue
		}
		lender, ok := other.conn.(sharer)
		if !ok {
			continue
		}
		if other.phase != sshconn.PhaseConnected || other.term.shell == nil {
			session.waitingFor = other.tabShare
			continue
		}
		if shared, err := lender.Share(state.notifyFor(session)); err == nil {
			session.conn, session.waitingFor = shared, nil
			return
		}
	}
}

// advanceTabShares runs on the window thread after every connection and
// pending shell has been polled. Closing a waiter simply removes its session.
// If the dialing tab disappeared, the first remaining tab takes its place.
func (state *State) advanceTabShares() {
	for i := range state.sessions {
		s := &state.sessions[i]
		attempt := s.waitingFor
		if attempt == nil {
			continue
		}
		owner, ok := state.sessionByIDPointer(attempt.id)
		if ok && owner.tabShare == attempt {
			switch {
			case owner.restored:
				s.waitingFor = nil
				state.abandonRestoredConnect(s)
				continue
			case owner.phase == sshconn.PhaseFailed || owner.phase == sshconn.PhaseClosed:
				// One refused or canceled login ends the whole attempt.
				s.waitingFor = nil
				state.apply(s, sshconn.Status{Phase: owner.phase, Err: owner.err})
				continue
			case owner.term != nil && !owner.term.ended && owner.term.shell == nil:
				continue
			}
		}
		// Resolve again in case the host, credentials or route changed
		// while the other tab was answering a prompt.
		if !s.host.isSSH() || s.host.bootTerminal() {
			s.waitingFor = nil
			state.apply(s, sshconn.Status{Phase: sshconn.PhaseClosed, Err: sshconn.ErrCanceled})
			continue
		}
		s.freezeDialedSSHPolicy(s.host)
		s.endpoint = sshconn.Endpoint{Host: s.host.Address, Port: s.host.Port, User: state.login(s.host)}
		state.connectSSHTransport(s, loopbackTunnel(s.host), 0)
		if s.shared {
			state.startBorrowedShell(s)
		} else {
			state.describe(s)
		}
	}
}

// Check the current settings without starting a connection. This also keeps
// edits made on a restored tab from silently dialing a different destination.
func (state *State) restoredTabPolicy(s *Session) *Session {
	if !s.host.ShareTabs || !s.host.isSSH() || s.host.bootTerminal() || loopbackTunnel(s.host) {
		return nil
	}
	candidate := &Session{host: s.host}
	candidate.freezeDialedSSHPolicy(s.host)
	if config, valid := state.sshConfigFor(candidate, s.host); valid {
		candidate.tabShare = state.tabShareFor(candidate, config)
	}
	return candidate
}

// The restore limit counts transports, not shells on an existing transport.
func (state *State) canJoinRestoringTab(s *Session) bool {
	candidate := state.restoredTabPolicy(s)
	if candidate == nil {
		return false
	}
	for i := range state.sessions {
		other := &state.sessions[i]
		if other.autoRestore && other.conn != nil && candidate.matchesTab(other) {
			_, ok := other.conn.(sharer)
			return ok
		}
	}
	return false
}

// Only tabs that actually participated in silent restore have a tabShare.
// A successful manual login from any of them releases the rest of the group.
func (state *State) resumeRestoredTabs(owner *Session) {
	for i := range state.sessions {
		s := &state.sessions[i]
		if !s.restored || !s.matchesTab(owner) {
			continue
		}
		if candidate := state.restoredTabPolicy(s); candidate != nil && candidate.matchesTab(owner) {
			s.autoRestore = true
			state.startConnection(s, s.host)
		}
	}
}
