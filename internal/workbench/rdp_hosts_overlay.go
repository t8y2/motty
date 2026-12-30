package workbench

import layoutcore "motty/internal/workspace"

var hitSettingsRDPFloatingHosts = tree.ID(settingsHits, "rdp-floating-hosts")

// The session manager is window-wide. Its layout stays put as focus moves
// between a desktop and a terminal in the same split workspace.
func (state *State) rdpWorkspaceHostsOverlay() bool {
	return state.terminalPage() && state.rdpHostsOverlayFor(state.deck.ActiveWorkspace())
}

func (state *State) rdpHostsOverlayFor(workspace layoutcore.WorkspaceID) bool {
	if !state.rdpFloatingHosts || workspace == 0 {
		return false
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.host.Protocol == protocolRDP {
			owner, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
			if ok && owner == workspace {
				return true
			}
		}
	}
	return false
}
