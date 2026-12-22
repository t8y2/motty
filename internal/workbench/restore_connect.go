package workbench

import (
	"slices"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sessionlog"
	"motty/internal/sshconn"
)

// restoreConnectPolicy is what reopening the app does with the tabs of the
// last session: nothing, connect the tab in front (all its panes), or connect
// them all. Either way a tab whose host needs the user (a password, a key passphrase or a host
// key to confirm) is left on its page instead of raising a dialog nobody asked
// for; it says so and waits for Connect.
type restoreConnectPolicy uint8

const (
	// restoreConnectOff is the zero value and the default: a restored tab is
	// metadata until the user connects it, so reopening the app never dials.
	restoreConnectOff restoreConnectPolicy = iota
	// restoreConnectActive is the tab in front, all its panes, when the user
	// chose to connect on restore.
	restoreConnectActive
	// restoreConnectAll is every restored tab, when the user chose it.
	restoreConnectAll
)

// maxAutoRestoreConnections bounds how many tabs one restore dials at once, so
// reopening a large workspace does not open dozens of connections together.
const maxAutoRestoreConnections = 8

func (policy restoreConnectPolicy) String() string {
	switch policy {
	case restoreConnectActive:
		return "current"
	case restoreConnectAll:
		return "all-tabs"
	default:
		return "off"
	}
}

// restoreConnectPolicyFromString reads a saved policy. Files written before the
// default changed carry "active" or "all": "active" was the old default and
// cannot be told apart from a choice, so both read as off and the user chooses
// again. Choices written since then use tokens of their own ("current",
// "all-tabs"), which is what keeps them from being taken for a legacy value. A
// state saved before the setting existed has none at all, which is off too.
func restoreConnectPolicyFromString(value string) restoreConnectPolicy {
	switch value {
	case restoreConnectActive.String():
		return restoreConnectActive
	case restoreConnectAll.String():
		return restoreConnectAll
	default:
		return restoreConnectOff
	}
}

// connectRestoredSessions dials the restored tabs the policy names. It runs
// once, from the first Wake after the saved state was applied: the window must
// exist so the connections can wake it.
func (state *State) connectRestoredSessions() {
	if state.restoreConnect == restoreConnectOff {
		return
	}
	// A startup local tab may already be in front. Restore every pane of the
	// tab that was active when the window was saved.
	var visible, sources map[uint32]bool
	if state.restoreConnect == restoreConnectActive {
		panes := state.deck.Panes(state.savedActiveWorkspace, nil)
		visible = make(map[uint32]bool, len(panes))
		for _, pane := range panes {
			visible[uint32(pane.SessionID)] = true
		}
		// A multiplexer tab in front attaches on the tab it was opened from,
		// which is usually in another tab: that one comes back with it, after
		// the panes in front. One on this computer borrows nothing.
		sources = make(map[uint32]bool)
		for _, pane := range panes {
			session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
			if !ok || session.isLocal() || !session.restored || !state.canReconnect(session) {
				continue
			}
			for hops := 0; ok && session.muxName != "" && session.muxSource != 0 && hops < len(state.sessions); hops++ {
				session, ok = state.sessionByIDPointer(session.muxSource)
				if ok && !visible[session.ID] {
					sources[session.ID] = true
				}
			}
		}
		for id := range sources {
			visible[id] = true
		}
	}
	dialed := 0
	// Multiplexer tabs go last, each after the tab it was opened from, whatever
	// their place: by then those tabs are dialing, and the multiplexer tabs
	// wait to borrow their connections rather than log in to the host again.
	order := make([]int, 0, len(state.sessions))
	for index := range state.sessions {
		if state.sessions[index].muxName == "" && !sources[state.sessions[index].ID] {
			order = append(order, index)
		}
	}
	for index := range state.sessions {
		if state.sessions[index].muxName == "" && sources[state.sessions[index].ID] {
			order = append(order, index)
		}
	}
	var muxTabs []int
	for index := range state.sessions {
		if state.sessions[index].muxName != "" {
			muxTabs = append(muxTabs, index)
		}
	}
	slices.SortStableFunc(muxTabs, func(a, b int) int {
		return state.muxDepth(&state.sessions[a]) - state.muxDepth(&state.sessions[b])
	})
	order = append(order, muxTabs...)
	for _, index := range order {
		session := &state.sessions[index]
		if !session.restored || !state.canReconnect(session) {
			continue
		}
		if visible != nil && !visible[session.ID] {
			continue
		}
		if session.muxName != "" {
			// A multiplexer tab borrows the connection of the tab it was
			// opened from, which this restore is bringing back: it dials
			// nothing of its own, so it takes none of the restore's
			// connections. One with nothing to borrow stays on its page; one on
			// this computer logs in to nothing.
			if session.isLocal() {
				session.autoRestore = true
				state.reconnect(session)
			} else if state.muxBorrowsRestoringSource(session) {
				state.restoreMux(session)
			}
			continue
		}
		if dialed == maxAutoRestoreConnections && !state.canJoinRestoringTab(session) {
			continue
		}
		// Mark the origin before dialing: a local shell can succeed synchronously.
		session.autoRestore = true
		state.reconnect(session)
		if session.waitingFor == nil && !session.shared && !session.usernameAsked {
			dialed++
		}
	}
}

// muxBorrowsRestoringSource reports whether a restored multiplexer tab's
// source tab is connected, or coming back, for it to borrow.
func (state *State) muxBorrowsRestoringSource(session *Session) bool {
	borrow, wait := state.muxRedialSource(session)
	return borrow != 0 || wait
}

// muxDepth counts the multiplexer tabs between a tab and the shell tab it was
// first opened from.
func (state *State) muxDepth(session *Session) int {
	depth := 0
	for session.muxName != "" && session.muxSource != 0 && depth <= len(state.sessions) {
		source, ok := state.sessionByIDPointer(session.muxSource)
		if !ok {
			break
		}
		session = source
		depth++
	}
	return depth
}

// isPromptPhase reports whether the connection is waiting for the user.
func isPromptPhase(phase sshconn.Phase) bool {
	return phase == sshconn.PhaseHostKeyPrompt || phase == sshconn.PhaseKeyPassphrasePrompt || phase == sshconn.PhasePasswordPrompt
}

// abandonRestoredConnect takes a restored tab back to its page when the
// connection restore started reaches a question for the user. The connection is
// cancelled, so no dialog opens; the page explains, and Connect starts it again
// as an ordinary connection that may ask.
func (state *State) abandonRestoredConnect(session *Session) {
	if session.conn != nil {
		session.conn.Cancel()
	}
	// No PhaseClosed is applied after this: the tab goes back to its page with
	// the connection dropped, so its row is closed here as a canceled attempt.
	state.finishSessionLog(session, sessionlog.StatusEnded, sessionlog.ReasonCanceled)
	if state.modalSession == session.ID && (state.modal == modalHostKey || state.modal == modalKeyPassphrase || state.modal == modalPassword) {
		state.closeModal()
	}
	session.conn = nil
	session.sudoCommands, session.sudoPassword = false, ""
	session.term = nil
	session.restored = true
	session.autoRestore = false
	session.phase = sshconn.PhaseClosed
	session.attempt = 0
	session.round = 0
	session.prompt = 0
	session.exchange, session.seenExchange, session.factorAccepted = 0, 0, false
	session.passwordSaveChoice = passwordSaveChoice{}
	session.busy = false
	session.tone = toneBusy // the zero tone, as a freshly restored tab has
	session.stage, session.since, session.finished = stageConnect, 0, 0
	session.err = nil
	session.agentErr = nil
	session.restoreNote = state.messages.SessionRestoreNeedsYou
	state.status = state.messages.StatusReadyIdle
}

func (state *State) setRestoreConnectPolicy(policy restoreConnectPolicy) bool {
	if state.restoreConnect == policy {
		return false
	}
	state.restoreConnect = policy
	return true
}

// restoredPageKey lets Enter bring a restored tab back from its page. Nothing on
// that page has the keyboard (it has no terminal yet), so the key is the page's.
func (state *State) restoredPageKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Key != gfx.KeyEnter || event.Repeat || state.modal != modalNone || state.activeSection != sectionTerminal {
		return gfx.EventResult{}, false
	}
	// Choosing a tab leaves the keyboard on that tab, and a live terminal takes it
	// from there by itself. This page has nothing to take it with, so Enter on the
	// tab that is already showing it means the page's one action.
	if !event.Target.IsZero() && event.Target != hitTabList.At(int(state.deck.ActiveWorkspace())) {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.restored || session.term != nil {
		return gfx.EventResult{}, false
	}
	state.reconnect(session)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// shareConnectionsPolicy is whether a split borrows the connection of the pane
// it repeats. It is the zero value, on: the second shell then needs no
// handshake, no host-key check and no password. Cross-tab reuse is a separate
// choice on each SSH host.
type shareConnectionsPolicy uint8

const (
	shareConnectionsOn shareConnectionsPolicy = iota
	shareConnectionsOff
)

func (policy shareConnectionsPolicy) String() string {
	if policy == shareConnectionsOff {
		return "off"
	}
	return "on"
}

func shareConnectionsPolicyFromString(value string) shareConnectionsPolicy {
	if value == shareConnectionsOff.String() {
		return shareConnectionsOff
	}
	return shareConnectionsOn
}

func (state *State) setShareConnections(policy shareConnectionsPolicy) bool {
	if state.shareConnections == policy {
		return false
	}
	state.shareConnections = policy
	return true
}
