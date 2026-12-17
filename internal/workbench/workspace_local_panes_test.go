package workbench

import (
	"path/filepath"
	"slices"
	"testing"

	layoutcore "motty/internal/workspace"
)

func TestWorkspaceEditRepeatsLocalTerminals(t *testing.T) {
	for _, tc := range []struct{ name, id string }{
		{"default", workspaceLocalTerminalRef},
		{"named", workspaceLocalShellReference(filepath.Join(t.TempDir(), "shell"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.id
			options := testOptions(t)
			state := newTestState(t, options)
			ssh := state.hosts[0].CatalogID
			tpl, err := NewWorkspaceTemplate("Development", []string{id, ssh}, DefaultWorkspaceLayout(2))
			if err != nil {
				t.Fatal(err)
			}
			tpl.setPaneCommands([]WorkspaceCommand{{}, {Command: "uptime"}})
			state.templates = []WorkspaceTemplate{tpl}
			state.openWorkspaceDraftEdit(tpl.ID)
			state.clickWorkspaceDraft(hitWorkspaceDraftDuplicateItem.At(0))
			state.submitWorkspaceDraft()
			want := []string{id, id, ssh}
			if !slices.Equal(state.templates[0].HostIDs, want) {
				t.Fatalf("edited template = %v, want %v (error %q)", state.templates[0].HostIDs, want, state.workspaceDraft.error)
			}
			restored := newTestState(t, options)
			if len(restored.templates) != 1 {
				t.Fatal("lost template on reload")
			}
			saved := restored.templates[0]
			plan, err := PlanWorkspaceLaunch(restored.workspaceLaunchCatalog(saved.HostIDs), saved.HostIDs, saved.Layout, restored.workspacePanes())
			if err != nil {
				t.Fatal(err)
			}
			plan = orderedWorkspaceLaunch(plan, saved.HostIDs)
			if got := hostCatalogIDs(plan.Hosts); !slices.Equal(got, want) || saved.paneCommand(2).Command != "uptime" {
				t.Fatalf("launch hosts %v, commands %v", got, saved.paneCommands())
			}
			restored.openWorkspaceDraftEdit(tpl.ID)
			restored.clickWorkspaceDraft(hitWorkspaceDraftRemoveItem.At(0))
			if got := restored.workspaceDraftOrderedIDs(); !slices.Equal(got, []string{id, ssh}) {
				t.Fatalf("removing one copy left %v", got)
			}
		})
	}
}

func TestWorkspaceSaveOrdinaryTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	tab, panes := createEmptyWorkspace(t, state, 3)
	local := localHost("Local")
	for i, host := range []Host{local, state.hosts[1], local} {
		if state.bindWorkspaceSession(tab, panes[i], host, "") == nil {
			t.Fatal("bind session")
		}
	}
	if err := state.deck.SetLayout(tab, panes, layoutcore.LayoutSpec{Kind: layoutcore.LayoutMainBottom}); err != nil {
		t.Fatal(err)
	}
	state.newHostSession(state.hosts[0])
	active := state.deck.ActiveWorkspace()
	state.setTabBroadcast(tab, true)
	state.tabMenu = tabMenu{open: true, workspace: tab}
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitTabMenuSaveWorkspace); !ok {
		t.Fatal("no save action for the split tab")
	}
	state.chooseTabMenu(hitTabMenuSaveWorkspace)
	if state.modal != modalWorkspaceSave {
		t.Fatal("no save dialog")
	}
	state.submitWorkspaceSave()
	if len(state.templates) != 1 {
		t.Fatalf("save failed: %q", state.workspaceSave.error)
	}
	saved := state.templates[0]
	want := []string{workspaceLocalTerminalRef, state.hosts[1].CatalogID, workspaceLocalTerminalRef}
	if !slices.Equal(saved.HostIDs, want) || !saved.Layout.Equal(state.workspaceLayoutSpec(tab)) {
		t.Fatalf("saved wrong tab or layout: %+v", saved)
	}
	if state.deck.ActiveWorkspace() != active || state.workspaceManaged(tab) || state.activeSection != sectionTerminal || !state.tabBroadcasting(tab) {
		t.Fatal("saving changed the open tabs")
	}
}

func TestWorkspaceSaveRequiresReusableTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	tab, panes := createEmptyWorkspace(t, state, 1)
	state.rebuildTabOptions()
	state.openWorkspaceSave(tab)
	if state.modal != modalNone {
		t.Fatal("offered to save an empty pane")
	}
	session := state.bindWorkspaceSession(tab, panes[0], state.hosts[0], "")
	for _, host := range []Host{{Address: "unsaved.example.com"}, {CatalogID: "gone"}, {Protocol: protocolRDP, CatalogID: state.hosts[0].CatalogID}} {
		session.host = host
		state.openWorkspaceSave(tab)
		if state.modal != modalNone {
			t.Fatalf("offered to save an unsupported host %q", host.CatalogID)
		}
	}
	session.host = state.hosts[0]
	state.managedWorkspaceLayouts[tab] = DefaultWorkspaceLayout(1)
	state.openWorkspaceSave(tab)
	if state.modal != modalNone {
		t.Fatal("offered to save a fixed template again")
	}
	delete(state.managedWorkspaceLayouts, tab)
	session.containerCommand = "docker exec -it demo sh"
	state.openWorkspaceSave(tab)
	if state.modal != modalNone {
		t.Fatal("offered to save a container shell as its host")
	}
	session.containerCommand = ""
	state.openWorkspaceSave(tab)
	if state.modal != modalWorkspaceSave {
		t.Fatal("cannot save a single SSH tab")
	}
	state.hosts = nil
	state.submitWorkspaceSave()
	if len(state.templates) != 0 || state.workspaceSave.error != state.messages.WorkspaceDraftMissingHost {
		t.Fatal("did not recheck the host before saving")
	}
}
