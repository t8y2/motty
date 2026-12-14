package workbench

import (
	layoutcore "motty/internal/workspace"
)

// hitSFTPDetachPanel opens the full file manager from the docked panel's title
// row. The rail's hitSFTPDetach runs the same action, but one identity names one
// painted control, so the panel has its own: the rail's placement is checked
// against the panel's rectangle, and a shared name would read as a misplaced
// rail.
var hitSFTPDetachPanel = tree.ID(sftpHits, "detach-panel")

// Defaults initialize a workspace once. Selecting a tab, reconnecting or adding
// a split must not overwrite the presentation already chosen for it.
// A cold application restore deliberately starts from the configured defaults.
func (state *State) initializeSFTPPanel(id layoutcore.WorkspaceID, restoring bool) {
	context, ok := state.deck.Context(id)
	if !ok || context.Kind != layoutcore.ContextNone && (!restoring || context.Kind != layoutcore.ContextSFTP) {
		return
	}
	pane, _ := state.deck.Pane(id, state.deck.ActivePane(id))
	session, capable := state.sessionByIDPointer(uint32(pane.SessionID))
	capable = capable && session.canBrowseFiles()
	if !capable && context.Kind == layoutcore.ContextNone {
		return // an empty tab can initialize when a file-capable host is bound
	}
	context.Kind, context.Open = layoutcore.ContextSFTP, capable && state.sftpPanelAutoOpen
	if !restoring {
		if state.sftpPanelWidth > 0 {
			context.Width = state.sftpPanelWidth
		}
		if state.monitorWidth > 0 {
			context.MonitorWidth = state.monitorWidth
		}
	}
	_ = state.deck.SetContext(id, context)
	if !restoring {
		if state.notesPanelAutoOpen {
			state.noteSidebarFor(id).open = true
		}
		if state.monitorPanelAutoOpen {
			if state.autoMonitorPending == nil {
				state.autoMonitorPending = make(map[layoutcore.WorkspaceID]bool)
			}
			state.autoMonitorPending[id] = true
		}
	}
	if state.aiPanelAutoOpen && !state.autoPanelAIConsumed {
		state.autoPanelAIConsumed = true
		if !restoring && (!state.monitorShown(id) || state.monitorAndAICanCoexist(id, state.viewport)) {
			state.setAIPanelOpen(true)
		}
	}
}

func (state *State) autoOpenMonitor(session *Session) {
	if session == nil || !state.monitorPanelAutoOpen || session.ID != state.activeSessionID || state.activeSection != sectionTerminal {
		return
	}
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok || state.deck.ActiveWorkspace() != workspace || !state.autoMonitorPending[workspace] || !state.monitorOffered(session) {
		return
	}
	delete(state.autoMonitorPending, workspace)
	if !state.monitorShown(workspace) {
		state.showMonitor()
	}
}
