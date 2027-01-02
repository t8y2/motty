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

// A split can inherit an open panel from another terminal. For an opted-in
// gateway, only a user action may create its first file view on this dial.
func (session *Session) needsFilePanelWorker() bool {
	if session.files == nil {
		return !session.interactiveSFTP && !session.usesAuxiliaryConnection()
	}
	return !session.files.local && session.files.worker == nil
}

// Defaults initialize a workspace once. Selecting a tab, reconnecting or adding
// a split must not overwrite the presentation already chosen for it.
// A cold restore keeps the open state the workspace was left in, so a panel the
// user opened stays open and one they closed stays closed; a workspace saved
// before the panel had a state starts from the configured default.
func (state *State) initializeSFTPPanel(id layoutcore.WorkspaceID, restoring bool) {
	context, ok := state.deck.Context(id)
	if !ok || context.Kind != layoutcore.ContextNone && (!restoring || context.Kind != layoutcore.ContextSFTP) {
		return
	}
	pane, _ := state.deck.Pane(id, state.deck.ActivePane(id))
	session, capable := state.sessionByIDPointer(uint32(pane.SessionID))
	// A host with probes disabled is not auto-opened in a file
	// channel: opening one may be what a single-channel gateway tears down on.
	// The user can still open its file panel explicitly.
	capable = capable && session.canBrowseFiles() && !session.host.probesDisabled() && !session.interactiveOnly
	if !capable && context.Kind == layoutcore.ContextNone {
		return // an empty tab can initialize when a file-capable host is bound
	}
	if restoring && context.Kind == layoutcore.ContextSFTP {
		context.Open = context.Open && capable
	} else {
		context.Kind, context.Open = layoutcore.ContextSFTP, capable && state.sftpPanelAutoOpen
	}
	if !restoring {
		if state.sftpPanelWidth > 0 {
			context.Width = state.sftpPanelWidth
		}
		if state.monitorWidth > 0 {
			context.MonitorWidth = state.monitorWidth
		}
	}
	_ = state.deck.SetContext(id, context)
	if id == state.deck.ActiveWorkspace() {
		state.reconcileWorkspacePanels(state.viewport, sidePanelFiles)
	}
}
