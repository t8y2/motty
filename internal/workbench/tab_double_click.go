package workbench

import (
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// tabDoubleClickAction is what a double click on a session tab does. It is a
// saved string rather than a run-local number so a state file that predates the
// setting reads as the default terminal copy.
type tabDoubleClickAction string

const (
	tabDoubleClickTerminal  tabDoubleClickAction = "duplicate_terminal"
	tabDoubleClickDuplicate tabDoubleClickAction = "duplicate"
	tabDoubleClickRename    tabDoubleClickAction = "rename"
	tabDoubleClickClose     tabDoubleClickAction = "close"
	tabDoubleClickNone      tabDoubleClickAction = "none"
)

func (action tabDoubleClickAction) String() string { return string(action) }

// tabDoubleClickFromString reads a saved choice. An unknown value, including a
// state file that predates the setting, is the default.
func tabDoubleClickFromString(value string) tabDoubleClickAction {
	switch action := tabDoubleClickAction(value); action {
	case tabDoubleClickRename, tabDoubleClickDuplicate, tabDoubleClickClose, tabDoubleClickNone:
		return action
	}
	return tabDoubleClickTerminal
}

// tabSessionForWorkspace is the session behind the pane a tab shows.
func (state *State) tabSessionForWorkspace(workspace layoutcore.WorkspaceID) (*Session, bool) {
	paneID := state.deck.ActivePane(workspace)
	pane, ok := state.deck.Pane(workspace, paneID)
	if !ok || pane.SessionID == 0 {
		return nil, false
	}
	return state.sessionByIDPointer(uint32(pane.SessionID))
}

// duplicateTab opens a session for the tab's host and puts the new
// tab immediately after it. The tab menu, a double click and the duplicate
// shortcut all go through here, so the new tab lands in the same place however
// it was asked for.
func (state *State) duplicateTab(workspace layoutcore.WorkspaceID) bool {
	session, ok := state.tabSessionForWorkspace(workspace)
	if !ok {
		return false
	}
	return copySessionToTab(state, workspace, session, false)
}

// copyLender is the tab whose transport a terminal copy of session borrows. A
// tab the multiplexer panel opened on another tab's connection records no SSH
// policy a copy could be matched against, so the copy goes back through the
// tabs it was opened from to the first that dialed: the tab itself once it has
// dialed on its own. While a tab on the way is gone the copy borrows from the
// last one reached, which then cannot lend.
func (state *State) copyLender(session *Session) *Session {
	lender := session
	for range len(state.sessions) { // a cycle cannot loop forever
		if lender.dialedPolicy || !lender.commandSeesHostFiles || lender.muxSource == 0 {
			break
		}
		source, ok := state.sessionByIDPointer(lender.muxSource)
		if !ok {
			break
		}
		lender = source
	}
	return lender
}

// copySessionToTab puts either copy next to its source. Only a terminal copy
// requests the source transport and inherits a custom terminal title.
func copySessionToTab(state *State, workspace layoutcore.WorkspaceID, session *Session, terminal bool) bool {
	index, ok := state.workspaceTab(workspace)
	if !ok {
		return false
	}
	host, title, custom := session.host, session.Title, session.customTitle
	if terminal && host.isWSL() && host.Address == "" {
		if distro := session.wslDistro(); distro != "" {
			host.Address = distro
		}
	}
	if terminal && host.isSSH() && !session.isLocal() {
		// An explicit copy borrows only its source, like a split. ShareTabs
		// controls automatic matching when opening a host independently.
		lender := state.copyLender(session)
		m := state.messages
		var reason string
		switch {
		case state.shareConnections == shareConnectionsOff:
			reason = m.ConnShareDisabled
		case lender.disconnected || lender.conn == nil || lender.conn.Status().Phase != sshconn.PhaseConnected:
			reason = m.ConnShareUnavailable
		}
		if reason != "" {
			state.showActionError(m.ShortcutDuplicateTerminal, reason)
			return false
		}
		state.pendingSplitFrom = lender.ID
	}
	state.pendingWorkspace, state.pendingPane, state.pendingDirectory = 0, 0, ""
	if terminal || (host.isSSH() && !session.isLocal()) {
		state.pendingDirectory = session.splitDirectory()
	} else if session.isLocal() && state.localStart == localStartRemember {
		state.pendingDirectory = session.localDirectory
	}
	if terminal {
		state.pendingDuplicateWorkspace = state.deck.ActiveWorkspace()
		if state.pendingDuplicateWorkspace == 0 {
			state.pendingDuplicateWorkspace = workspace
		}
	}
	copied := state.newHostSession(host)
	state.pendingDuplicateWorkspace = 0
	if copied == nil {
		return false
	}
	if copied.duplicatePending && (copied.conn == nil || copied.shellFailed) {
		closeFailedDuplicate(state, copied, false)
		return false
	}
	if terminal && custom {
		state.renameSession(copied, title)
		copied.customTitle = true
	}
	if duplicate := state.deck.ActiveWorkspace(); duplicate != 0 {
		_ = state.deck.MoveWorkspace(duplicate, index+1)
		state.rebuildTabOptions()
		state.save()
	}
	return true
}
