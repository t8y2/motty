package workbench

import (
	"path/filepath"
	"slices"
	"strings"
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
	order := []layoutcore.PaneID{panes[0], panes[2], panes[1]}
	spec := layoutcore.LayoutSpec{Kind: layoutcore.LayoutMainBottom}
	if err := state.deck.SetLayout(tab, order, spec); err != nil {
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
	want := []string{workspaceLocalTerminalRef, workspaceLocalTerminalRef, state.hosts[1].CatalogID}
	expected, err := layoutcore.NewLayout([]layoutcore.SessionID{1, 2, 3}, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.HostIDs, want) || !saved.Layout.Equal(expected.Spec()) {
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
	for _, host := range []Host{{Address: "unsaved.example.com"}, {ID: state.hosts[0].ID, CatalogID: "gone"}, {ID: state.hosts[0].ID, Protocol: protocolRDP, CatalogID: state.hosts[0].CatalogID}} {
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
	state.applyTabRename(tab, strings.Repeat("测", maxWorkspaceTemplateNameRunes+1))
	state.openWorkspaceSave(tab)
	if state.modal != modalWorkspaceSave {
		t.Fatal("cannot save a single SSH tab")
	}
	if state.workspaceSave.name.RuneCount() != maxWorkspaceTemplateNameRunes {
		t.Fatal("the suggested template name must fit the name field")
	}
	state.hosts = nil
	state.submitWorkspaceSave()
	if len(state.templates) != 0 || state.workspaceSave.error != state.messages.WorkspaceDraftMissingHost {
		t.Fatal("did not recheck the host before saving")
	}
}

func TestWorkspaceSaveRejectsTypedTargetMatchingCatalogID(t *testing.T) {
	state := newTestState(t, testOptions(t))
	// A saved host keeps its original ID when its address changes.
	state.hosts, state.nextHostID = decodeHosts(sampleHosts, nil, 1)
	original := state.hosts[0]
	changed := original
	changed.Address = "moved.example.com"
	changed.finish()
	state.replaceHost(0, original, changed)
	state.indexHosts()
	state.connectParsedInNewTab(connection{target: target{host: original.Address, port: original.Port, user: original.User}})
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.HostID != 0 || session.host.CatalogID != changed.CatalogID {
		t.Fatal("expected a typed target sharing the saved host's ID")
	}
	if state.canSaveWorkspace(state.deck.ActiveWorkspace()) {
		t.Fatal("template would reopen the moved host instead of the typed target")
	}
	// Attaching the tab to another window remaps HostID by catalog ID.
	session.HostID = changed.ID
	if state.canSaveWorkspace(state.deck.ActiveWorkspace()) {
		t.Fatal("moving a typed tab to another window made it reusable")
	}
}

func TestWorkspaceSaveTemporaryWithTelnet(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[1].Protocol = protocolTelnet
	tab, panes := createEmptyWorkspace(t, state, 2)
	state.temporaryWorkspaceLayouts[tab] = DefaultWorkspaceLayout(2)
	for i, pane := range panes {
		if state.bindWorkspaceSession(tab, pane, state.hosts[i], "") == nil {
			t.Fatal("bind session")
		}
	}
	ids, _, err := state.workspaceSaveComposition(tab)
	if err != nil || !slices.Equal(ids, hostCatalogIDs(state.hosts[:2])) {
		t.Fatalf("temporary workspace: %v, %v", ids, err)
	}
	state.sessions[0].host = state.hosts[1]
	state.sessions[0].HostID = state.hosts[1].ID
	if _, _, err := state.workspaceSaveComposition(tab); err != ErrWorkspaceTemplateDupID {
		t.Fatalf("duplicate Telnet host: %v", err)
	}
}

func TestWorkspaceTemplateIncludesTelnet(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Protocol = protocolTelnet
	host := state.hosts[0]
	state.openWorkspaceDraft(workspaceDraftFixed)
	state.workspaceDraft.name.Insert("Console")
	index := slices.Index(hostCatalogIDs(state.workspaceDraftHosts()), host.CatalogID)
	if index < 0 {
		t.Fatal("saved Telnet host missing from template picker")
	}
	state.clickWorkspaceDraft(hitWorkspaceDraftHostList.At(index))
	state.submitWorkspaceDraft()
	if len(state.templates) != 1 || !slices.Equal(state.templates[0].HostIDs, []string{host.CatalogID}) {
		t.Fatalf("Telnet template not saved: %q", state.workspaceDraft.error)
	}
	saved := state.templates[0]
	plan, err := PlanWorkspaceLaunch(state.workspaceLaunchCatalog(saved.HostIDs), saved.HostIDs, saved.Layout, state.workspacePanes())
	if err != nil || len(plan.Hosts) != 1 || plan.Hosts[0].Protocol != protocolTelnet {
		t.Fatalf("Telnet launch plan: %v, %v", plan.Hosts, err)
	}
	tab, panes := createEmptyWorkspace(t, state, 1)
	if state.bindWorkspaceSession(tab, panes[0], host, "") == nil {
		t.Fatal("bind Telnet session")
	}
	if !state.canSaveWorkspace(tab) {
		t.Fatal("ordinary Telnet tab cannot be saved as a template")
	}
}
