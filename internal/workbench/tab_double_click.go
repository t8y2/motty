package workbench

import (
	"github.com/vivaui/viva/gfx"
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

// paneTabDoubleClick runs the General -> Double-click tab choice on a tab of a
// tabbed workspace, as it runs on the window's own tabs and on an SFTP pane's
// sub-tabs. A copy becomes a new tab of the same workspace, and a maximized
// pane gives its strip back to show it.
func (state *State) paneTabDoubleClick(workspace layoutcore.WorkspaceID, pane layoutcore.PaneID) gfx.EventResult {
	session, ok := state.paneSession(workspace, pane)
	if !ok {
		return gfx.EventResult{}
	}
	switch state.tabDoubleClick {
	case tabDoubleClickTerminal:
		return state.duplicateTerminalToPane(session)
	case tabDoubleClickRename:
		state.openTerminalRename(session)
		return gfx.EventResult{Handled: true, Repaint: true}
	case tabDoubleClickClose:
		state.requestCloseSession(session.ID)
		return gfx.EventResult{Handled: true, Repaint: true}
	case tabDoubleClickNone:
		return gfx.EventResult{Handled: true}
	default:
		if state.copySessionToPane(session, false) != nil {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
}

// duplicateTerminalToPane copies a pane's session beside it inside the
// workspace, borrowing the source connection like the tab gesture does.
func (state *State) duplicateTerminalToPane(session *Session) gfx.EventResult {
	if !hasTerminalSource(session) {
		return gfx.EventResult{}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	reason := duplicateTerminalRestriction(state, session)
	if reason != "" {
		state.showActionError(state.messages.ShortcutDuplicateTerminal, reason)
		return result
	}
	if state.copySessionToPane(session, true) != nil {
		result.Focus = state.activeTerminalFocusHit()
	}
	return result
}

// copySessionToPane copies a session into a pane of its own workspace the way
// copySessionToTab copies one into a tab of the window: the copy lands after
// the source and takes the focus, a terminal copy borrows the source transport
// and inherits a custom title, and a maximized workspace shows its strip again.
func (state *State) copySessionToPane(session *Session, terminal bool) *Session {
	if session == nil {
		return nil
	}
	workspace, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		return nil
	}
	if !state.workspaceTabbed(workspace) {
		if _, ok := state.paneSplitBounds(workspace, pane, layoutcore.Horizontal); !ok {
			return nil
		}
	}
	host, title, custom := session.host, session.Title, session.customTitle
	if terminal && host.isWSL() && host.Address == "" {
		if distro := session.wslDistro(); distro != "" {
			host.Address = distro
		}
	}
	if terminal && host.isSSH() && !session.isLocal() {
		reason := duplicateSSHRestriction(state, session)
		if reason != "" {
			state.showActionError(state.messages.ShortcutDuplicateTerminal, reason)
			return nil
		}
		state.pendingSplitFrom = session.ID
	}
	split, err := state.deck.Split(workspace, pane, layoutcore.Horizontal)
	if err != nil {
		state.pendingSplitFrom = 0
		return nil
	}
	state.refreshWorkspaceViews()
	state.pendingWorkspace, state.pendingPane, state.pendingDirectory = workspace, split, ""
	if terminal || (host.isSSH() && !session.isLocal()) {
		state.pendingDirectory = session.splitDirectory()
	} else if session.isLocal() && state.localStart == localStartRemember {
		state.pendingDirectory = session.localDirectory
	}
	if terminal {
		state.pendingDuplicate = tabDuplicate{workspace: workspace, source: session.ID}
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
	if _, copyPane, ok := state.deck.PaneForSession(layoutcore.SessionID(copied.ID)); ok && state.deck.PaneMaximized(workspace) {
		state.setPaneMaximized(workspace, copyPane, false)
	}
	return copied
}

// paneSession is the session a workspace pane shows.
func (state *State) paneSession(workspace layoutcore.WorkspaceID, pane layoutcore.PaneID) (*Session, bool) {
	bound, ok := state.deck.Pane(workspace, pane)
	if !ok || bound.SessionID == 0 {
		return nil, false
	}
	return state.sessionByIDPointer(uint32(bound.SessionID))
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
	source    uint32                 // source session for a copy in the same workspace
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
		_ = state.deck.MoveWorkspace(duplicate, index+1)
		state.rebuildTabOptions()
		state.save()
	}
	return copied
}
