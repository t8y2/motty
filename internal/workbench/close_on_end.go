package workbench

import (
	"motty/internal/sessionlog"
	layoutcore "motty/internal/workspace"
)

// closeOnEndPolicy is what happens to a tab when the session in it ends. The
// default is closeOnEndClean: a session that exits on its own (an "exit" from a
// shell, a clean remote close) takes its pane with it, and the last pane takes
// the tab. An unclean end — a crash, a dropped link — keeps the screen to be
// read and to reconnect from with Enter; so does a tab the user chose to keep.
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

// saved is the policy as a state records it: nothing for the default, which a
// state that saved nothing reads back as, so a computer that never chose one
// writes no record to outrank another computer's choice.
func (policy closeOnEndPolicy) saved() string {
	if policy == closeOnEndClean {
		return ""
	}
	return policy.String()
}

// closeOnEndPolicyFromString reads a saved choice. A state that saved nothing —
// a fresh install, or one written before this setting existed — gets the
// default, closeOnEndClean. A saved "keep" is a real choice and stays keep;
// "clean" and "always" read as themselves.
func closeOnEndPolicyFromString(value string) closeOnEndPolicy {
	switch value {
	case closeOnEndKeep.String():
		return closeOnEndKeep
	case closeOnEndAlways.String():
		return closeOnEndAlways
	default:
		return closeOnEndClean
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
	tools := session.containerTools
	// Only the shell on screen goes back to its tools window: one that ends in
	// a tab the user left, or while the user is in another application, must
	// not bring the window, or the application, up.
	shown := !state.windowInactive && state.activeSessionID == id && state.activeSection == sectionTerminal
	state.finishSessionLog(session, sessionlog.StatusEnded, sessionlog.ReasonNone)
	state.closeSession(id)
	state.leaveClosedTerminalOnly()
	// A container shell opened from a tools window came from that window: an
	// exit from the shell goes back to it, not to the terminal behind.
	if shown && tools != nil && !tools.closed {
		if tools.inMainPanel && tools.owner != nil && !tools.owner.closed {
			tools.owner.activateWorkspaceForConnection(tools.connection)
			tools.owner.setActiveSection(sectionTerminal)
			if tools.owner != state && tools.owner.options.Raise != nil {
				tools.owner.options.Raise()
			}
		} else if tools.window != nil {
			tools.window.Show()
		}
	}
}
