package workbench

import (
	"motty/internal/sessionlog"
	layoutcore "motty/internal/workspace"
)

// closeOnEndPolicy is what happens to a tab when the session in it ends. Keeping
// the tab is what Motty has always done — the screen stays to be read, and Enter
// connects again — so a state that never chose one keeps it.
type closeOnEndPolicy uint8

const (
	closeOnEndKeep closeOnEndPolicy = iota
	closeOnEndClean
	closeOnEndAlways
)

func (policy closeOnEndPolicy) String() string {
	switch policy {
	case closeOnEndClean:
		return "clean"
	case closeOnEndAlways:
		return "always"
	default:
		return "keep"
	}
}

func closeOnEndPolicyFromString(value string) closeOnEndPolicy {
	switch value {
	case closeOnEndClean.String():
		return closeOnEndClean
	case closeOnEndAlways.String():
		return closeOnEndAlways
	default:
		return closeOnEndKeep
	}
}

var settingsCloseOnEndChoices = [...]closeOnEndPolicy{closeOnEndKeep, closeOnEndClean, closeOnEndAlways}

func (state *State) settingsCloseOnEndLabel(policy closeOnEndPolicy) string {
	switch policy {
	case closeOnEndClean:
		return state.messages.SettingsCloseOnEndClean
	case closeOnEndAlways:
		return state.messages.SettingsCloseOnEndAlways
	default:
		return state.messages.SettingsCloseOnEndKeep
	}
}

// shouldCloseEndedSession reports whether this tab's session has ended and the
// choice says the tab goes with it. An ended tab stays for the reasons it always
// did: a Disconnect keeps the screen on purpose, an automatic retry is about to
// connect again, a file window or file tab of its own still works over the
// connection, and a locked tab is only closed through its own question. A remote
// desktop is not a session with an exit status, so this choice leaves its tab
// alone. The docked file panel is not one of those reasons: it is part of the
// tab, so the tab's own choice takes both.
func (state *State) shouldCloseEndedSession(session *Session) bool {
	if state.closeOnEnd == closeOnEndKeep || session == nil || session.desk != nil {
		return false
	}
	t := session.term
	if t == nil || !t.live || !t.ended || session.reconnectPending || session.disconnected {
		return false
	}
	if state.closeOnEnd == closeOnEndClean && !t.endedClean {
		return false
	}
	if state.fileWindowInUse(session) {
		return false
	}
	if workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok &&
		state.deck.Locked(workspace) && len(state.deck.Panes(workspace, nil)) == 1 {
		return false
	}
	return true
}

// closeEndedSession closes one tab whose session ended. The journal row is
// finished here when the connection has not ended yet — a local shell, or one
// whose transport stayed up — because closing the tab finishes it as "closed by
// you", which is not what happened: the session ended on its own.
func (state *State) closeEndedSession(id uint32) {
	session, ok := state.sessionByIDPointer(id)
	if !ok {
		return
	}
	state.finishSessionLog(session, sessionlog.StatusEnded, sessionlog.ReasonNone)
	state.closeSession(id)
	state.leaveClosedTerminalOnly()
}
