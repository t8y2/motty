package workbench

import (
	"testing"

	layoutcore "motty/internal/workspace"
)

func createEmptyWorkspace(t testing.TB, state *State, paneCount int) (layoutcore.WorkspaceID, []layoutcore.PaneID) {
	t.Helper()
	workspaceID, first, err := state.deck.Create("Workspace")
	if err != nil {
		t.Fatal(err)
	}
	panes := []layoutcore.PaneID{first}
	for len(panes) < paneCount {
		paneID, err := state.deck.Insert(workspaceID, panes[len(panes)-1], layoutcore.Horizontal, 0.5, layoutcore.After)
		if err != nil {
			t.Fatal(err)
		}
		panes = append(panes, paneID)
	}
	if err := state.deck.SetLayout(workspaceID, panes, layoutcore.GridSpec(uint8(min(paneCount, 3)))); err != nil {
		t.Fatal(err)
	}
	state.syncActiveSession()
	return workspaceID, panes
}

func testWorkspaceHost(label, address string) Host {
	host := Host{ID: uint32(len(address)), CatalogID: "host_" + label, Label: label, Address: address, Port: 22}
	host.finish()
	return host
}
