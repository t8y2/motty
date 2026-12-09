//go:build darwin || windows || linux

package workbench

import (
	"slices"
	"testing"
)

func TestWorkspaceDraftDuplicateSSHPaneKeepsCommandsIndependent(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.activeSection = sectionWorkspaces
	state.openWorkspaceDraft(workspaceDraftFixed)
	state.workspaceDraft.name.Insert("Two jobs")
	host := state.hosts[0]
	state.workspaceDraft.query.Insert(host.Label)
	view := openWorkspaceCommandWindow(t, state, 1280)
	clickWorkspaceCommandHit(t, view, hitWorkspaceDraftHostList.At(0))
	clickWorkspaceCommandHit(t, view, hitWorkspaceDraftDuplicateItem.At(0))
	if got := state.workspaceDraftOrderedIDs(); !slices.Equal(got, []string{host.CatalogID, host.CatalogID}) {
		t.Fatalf("duplicating one SSH pane selected %v", got)
	}
	clickWorkspaceCommandHit(t, view, hitWorkspaceCommandEdit.At(int(host.ID)))
	first, second := hitWorkspaceCommandField.At(int(host.ID)), hitWorkspaceDraftPaneField.At(1)
	clickWorkspaceCommandHit(t, view, first)
	if err := view.Type("journalctl -f"); err != nil {
		t.Fatal(err)
	}
	clickWorkspaceCommandHit(t, view, second)
	if err := view.Type("htop"); err != nil {
		t.Fatal(err)
	}
	if !state.moveWorkspaceDraftItem(1, 0) {
		t.Fatal("could not move the second pane into the first slot")
	}
	state.Click(hitWorkspaceDraftSubmit)
	if len(state.templates) != 1 {
		t.Fatalf("expected one saved template: %s", state.workspaceDraft.error)
	}
	template := state.templates[0]
	if got := template.paneCommands(); !slices.Equal(got, []WorkspaceCommand{{Command: "htop"}, {Command: "journalctl -f"}}) {
		t.Fatalf("command order after moving the second pane: %v", got)
	}
	state.openWorkspaceDraftEdit(template.ID)
	state.Click(hitWorkspaceDraftRemoveItem.At(0))
	state.Click(hitWorkspaceDraftSubmit)
	if got := state.templates[0].paneCommands(); !slices.Equal(got, []WorkspaceCommand{{Command: "journalctl -f"}}) {
		t.Fatalf("removing the first pane changed the other command: %v", got)
	}
}

func TestWorkspaceDraftCopiesRespectThePaneLimitAndHostCheckbox(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openWorkspaceDraft(workspaceDraftTemporary)
	state.Click(workspaceDraftHostID(0))
	for range state.workspacePanes() + 1 {
		state.Click(hitWorkspaceDraftDuplicateItem.At(0))
	}
	if count := len(state.workspaceDraftOrderedIDs()); count != state.workspacePanes() {
		t.Fatalf("selected %d panes, limit %d", count, state.workspacePanes())
	}
	state.Click(workspaceDraftHostID(0))
	if count := state.workspaceDraftSelectionCount(); count != 0 {
		t.Fatalf("clearing the host left %d selected panes", count)
	}
}
