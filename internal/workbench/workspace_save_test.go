package workbench

import (
	"testing"

	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
)

func launchTemporaryWorkspace(t testing.TB, state *State, hostIndexes ...int) layoutcore.WorkspaceID {
	t.Helper()
	return launchTemporaryWorkspaceWithColumns(t, state, 0, hostIndexes...)
}

func launchTemporaryWorkspaceWithColumns(t testing.TB, state *State, columns uint8, hostIndexes ...int) layoutcore.WorkspaceID {
	t.Helper()
	state.activeSection = sectionWorkspaces
	state.Click(hitWorkspaceNew)
	for _, index := range hostIndexes {
		state.Click(workspaceDraftHostID(index))
	}
	if columns != 0 {
		state.Click(workspaceDraftColumnID(columns))
	}
	state.Click(hitWorkspaceDraftSubmit)
	if state.modal != modalNone || state.activeSection != sectionTerminal {
		t.Fatalf("temporary launch left modal=%d section=%d", state.modal, state.activeSection)
	}
	workspaceID := state.deck.ActiveWorkspace()
	if workspaceID == 0 {
		t.Fatal("temporary launch created no workspace")
	}
	return workspaceID
}

func workspaceCatalogIDs(state *State, indexes ...int) []string {
	ids := make([]string, len(indexes))
	for index, hostIndex := range indexes {
		ids[index] = state.hosts[hostIndex].CatalogID
	}
	return ids
}

func workspaceDraftColumnID(columns uint8) gfx.ID {
	switch columns {
	case 2:
		return hitWorkspaceDraftPresets.At(1)
	case 3:
		return hitWorkspaceDraftPresets.At(2)
	default:
		return hitWorkspaceDraftPresets.At(0)
	}
}
