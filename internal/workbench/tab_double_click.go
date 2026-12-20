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
	return copySessionToTab(state, workspace, session, false, nil) != nil
}

// duplicateSSHRestriction checks whether an explicit SSH copy can be attempted.
func duplicateSSHRestriction(state *State, session *Session) string {
	m := state.messages
	var reason string
	switch {
	case state.shareConnections == shareConnectionsOff:
		reason = m.ConnShareDisabled
	case session.disconnected || session.conn == nil || session.conn.Status().Phase != sshconn.PhaseConnected:
		reason = m.ConnShareUnavailable
	}
	return reason
}

type tabDuplicate struct {
	workspace layoutcore.WorkspaceID // restore focus here on failure
	request   *mcpDuplicateRequest   // nil for a desktop gesture
}

// copySessionToTab puts either copy next to its source. Only a terminal copy
// requests the source transport and inherits a custom terminal title.
func copySessionToTab(state *State, workspace layoutcore.WorkspaceID, session *Session, terminal bool, request *mcpDuplicateRequest) *Session {
	index, ok := state.workspaceTab(workspace)
	if !ok {
		return nil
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
		reason := duplicateSSHRestriction(state, session)
		if reason != "" {
			state.showActionError(state.messages.ShortcutDuplicateTerminal, reason)
			return nil
		}
		state.pendingSplitFrom = session.ID
	}
	state.pendingWorkspace, state.pendingPane, state.pendingDirectory = 0, 0, ""
	if request == nil && (terminal || (host.isSSH() && !session.isLocal())) {
		state.pendingDirectory = session.splitDirectory()
	} else if session.isLocal() && state.localStart == localStartRemember {
		state.pendingDirectory = session.localDirectory
	}
	if terminal {
		state.pendingDuplicate = tabDuplicate{workspace: state.deck.ActiveWorkspace(), request: request}
		if state.pendingDuplicate.workspace == 0 {
			state.pendingDuplicate.workspace = workspace
		}
	}
	copied := state.newHostSession(host)
	state.pendingDuplicate = tabDuplicate{}
	if copied == nil {
		return nil
	}
	if copied.duplicatePending && (copied.conn == nil || copied.shellFailed) {
		closeFailedDuplicate(state, copied, false)
		return nil
	}
	if terminal && custom {
		state.renameSession(copied, title)
		copied.customTitle = true
	}
	if duplicate := state.deck.ActiveWorkspace(); duplicate != 0 {
		sourceGroup := state.deck.WorkspaceGroup(workspace)
		if err := state.deck.MoveWorkspaceToSlot(duplicate, index+1, sourceGroup); err != nil {
			_ = state.deck.MoveWorkspace(duplicate, index+1)
		}
		state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
		state.chrome.geometry.valid = false
		state.rebuildTabOptions()
		state.save()
	}
	return copied
}
