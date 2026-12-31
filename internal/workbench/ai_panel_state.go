package workbench

import (
	"slices"

	layoutcore "motty/internal/workspace"
)

// savedAssistantPanel is where the assistant panel stands open: on the section
// pages, and per workspace beside its terminals. It belongs to one window and
// travels with its tabs, like the notes sidebars beside them.
type savedAssistantPanel struct {
	Open       bool                     `json:"open,omitempty"`
	Workspaces []layoutcore.WorkspaceID `json:"workspaces,omitempty"`
}

func (state *State) savedAssistantPanel() *savedAssistantPanel {
	saved := savedAssistantPanel{Open: state.ai.open}
	if len(state.ai.openWorkspaces) > 0 {
		workspaces := state.deck.Workspaces(nil)
		present := make(map[layoutcore.WorkspaceID]bool, len(workspaces))
		for _, workspace := range workspaces {
			present[workspace.ID] = true
		}
		for workspace, open := range state.ai.openWorkspaces {
			if open && present[workspace] {
				saved.Workspaces = append(saved.Workspaces, workspace)
			}
		}
		slices.Sort(saved.Workspaces)
	}
	if !saved.Open && len(saved.Workspaces) == 0 {
		return nil
	}
	return &saved
}

// restoreAssistantPanelModel opens the assistant's database when the panel
// came back open from the window record. Its model line reads what the
// database holds, which an open by hand reads in setAIPanelOpen; a restored
// panel skipped that and showed the setup card for a configured model.
func (state *State) restoreAssistantPanelModel() {
	if state.elevated || !state.aiPanelVisible() {
		return
	}
	_, _ = state.aiStore()
}

func (state *State) restoreAssistantPanel(saved *savedAssistantPanel) {
	if saved == nil {
		return
	}
	state.ai.open = saved.Open
	if len(saved.Workspaces) == 0 {
		return
	}
	workspaces := state.deck.Workspaces(nil)
	present := make(map[layoutcore.WorkspaceID]bool, len(workspaces))
	for _, workspace := range workspaces {
		present[workspace.ID] = true
	}
	for _, workspace := range saved.Workspaces {
		if !present[workspace] {
			continue
		}
		if state.ai.openWorkspaces == nil {
			state.ai.openWorkspaces = make(map[layoutcore.WorkspaceID]bool)
		}
		state.ai.openWorkspaces[workspace] = true
	}
}
