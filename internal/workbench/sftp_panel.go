package workbench

import (
	layoutcore "motty/internal/workspace"
)

var hitSFTPHeaderDirectoryTree = tree.ID(sftpHits, "header-directory-tree")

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
}

func (state *State) applyPanelDirectoryTreeDefault(view *sftpView) {
	if view == nil || view.detached != nil {
		return
	}
	for side := range 2 {
		tree := &view.directoryTree[side]
		if state.sftpDirectoryTree {
			if !tree.enabled {
				view.enableDirectoryTree(side, view.folder(side == 0).path)
			}
		} else if tree.enabled {
			tree.enabled = false
			resetDirectoryTree(tree)
		}
	}
}

func (state *State) toggleSFTPDirectoryTree(view *sftpView) {
	state.sftpDirectoryTree = !state.sftpDirectoryTree
	if view != nil {
		state.applyPanelDirectoryTreeDefault(view)
	}
	for index := range state.sessions {
		if state.sessions[index].files != view {
			state.applyPanelDirectoryTreeDefault(state.sessions[index].files)
		}
	}
	for _, window := range state.sftpWindows {
		if window != nil && !window.closed {
			window.setDirectoryTreeDefault(state.sftpDirectoryTree)
		}
	}
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}
