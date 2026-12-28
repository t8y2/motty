package workbench

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"
)

func TestWorkspaceTemplateRestoresLocalPaneDirectories(t *testing.T) {
	state := &State{nextSessionID: 1, messages: i18n.For(i18n.English)}
	state.localShellMenu.loaded = true
	tab, panes := createEmptyWorkspace(t, state, 2)
	root := realTempDir(t)
	first, second := filepath.Join(root, "frontend app"), filepath.Join(root, "backend")
	for i, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		session := state.bindWorkspaceSession(tab, panes[i], localHost("Local"), "")
		session.setStartDirectory(dir)
	}
	composition, err := state.workspaceSaveComposition(tab)
	if err != nil {
		t.Fatal(err)
	}
	template, err := composition.template("Project", state.workspaceLayoutSpec(tab))
	if err != nil {
		t.Fatal(err)
	}
	state.templates = []WorkspaceTemplate{template}
	state.sessions[0].setStartDirectory(second) // later navigation must not change the template

	// Shared records must never carry this machine's folders.
	entries, local, _, err := splitState(state.snapshot(), newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if bytes.Contains(entry.Payload, []byte(filepath.Base(first))) || bytes.Contains(entry.Payload, []byte(filepath.Base(second))) {
			t.Fatalf("local directory in shared record %s", entry.Kind)
		}
	}
	saved, _, err := joinState(entries, local)
	if err != nil {
		t.Fatal(err)
	}
	state.restoreWorkspaceTemplates(saved)
	if len(state.templates) != 1 {
		t.Fatal("missing template after reload")
	}
	plan, err := state.workspaceTemplatePlan(state.templates[0])
	if err != nil || len(plan.Hosts) != 2 {
		t.Fatalf("launch plan: %v, %v", plan, err)
	}
	for i, want := range []string{first, second} {
		host := plan.Hosts[i]
		session := Session{host: host, HostID: host.ID}
		plan.configurePane(&session, i)
		if got := state.localConnection(&session, host).dir; got != want {
			t.Errorf("pane %d starts in %q, want %q", i, got, want)
		}
	}
}

func TestWorkspaceTemplateDirectoryOrder(t *testing.T) {
	state := &State{}
	state.localShellMenu.loaded = true
	local := workspaceLocalTerminalRef
	template, err := NewWorkspaceTemplate("Project", []string{local, "missing", local}, DefaultWorkspaceLayout(3))
	if err != nil {
		t.Fatal(err)
	}
	first, second := realTempDir(t), realTempDir(t)
	template.setLocalDirectory(0, first)
	template.setLocalDirectory(2, second)
	state.reorderWorkspaceTemplatePanes(&template, []int{3, 2, 1})
	plan, err := state.workspaceTemplatePlan(template)
	if err != nil || !slices.Equal(plan.localDirectories, []string{second, first}) {
		t.Fatalf("partial launch after reorder: %v, %v", plan, err)
	}
	state.templates = []WorkspaceTemplate{template}
	state.openWorkspaceDraftEdit(template.ID)
	state.duplicateWorkspaceDraftItem(2)
	state.workspaceDraftRemoveItem(0)
	draft := &state.workspaceDraft
	if got := draft.directories[local]; got != first || draft.directories[draft.order[2]] != first {
		t.Fatalf("wrong directories after promoting a copy: %v", draft.directories)
	}
}

func TestWorkspaceTemplateLocalDirectoryAfterHostMerge(t *testing.T) {
	state := &State{}
	local := workspaceLocalTerminalRef
	template, err := NewWorkspaceTemplate("Project", []string{local, "ssh-old"}, DefaultWorkspaceLayout(2))
	if err != nil {
		t.Fatal(err)
	}
	dir := realTempDir(t)
	template.setLocalDirectory(0, dir)
	var saved savedState
	saved.saveWorkspaceTemplates([]WorkspaceTemplate{template})
	merges := []hostMerge{{dropped: Host{CatalogID: "ssh-old"}, kept: Host{CatalogID: "ssh-kept"}}}
	folded, err := state.foldMergedHosts(saved, merges)
	if err != nil {
		t.Fatal(err)
	}
	state.restoreWorkspaceTemplates(folded)
	if len(state.templates) != 1 || !slices.Equal(state.templates[0].HostIDs, []string{local, "ssh-kept"}) {
		t.Fatalf("unexpected merged templates: %+v", state.templates)
	}
	if got := state.templates[0].localDirectories; !slices.Equal(got, []string{dir, ""}) {
		t.Fatalf("local directories after host merge: %q", got)
	}
	if !slices.Equal(saved.WorkspaceDirectories[template.ID].HostIDs, template.HostIDs) {
		t.Fatal("host merge mutated the original directory snapshot")
	}

	// A template edited on another device may now refer to an unrelated host.
	saved.WorkspaceTemplates[0].HostIDs = []string{local, "ssh-other"}
	folded, err = state.foldMergedHosts(saved, merges)
	if err != nil {
		t.Fatal(err)
	}
	state.restoreWorkspaceTemplates(folded)
	if state.templates[0].localDirectories != nil {
		t.Fatal("host merge revived stale directories after a synced edit")
	}
}

func TestWorkspaceTemplateStaleLocalDirectories(t *testing.T) {
	state := &State{}
	local := workspaceLocalTerminalRef
	template, err := NewWorkspaceTemplate("Project", []string{local, local}, DefaultWorkspaceLayout(2))
	if err != nil {
		t.Fatal(err)
	}
	template.setLocalDirectory(0, realTempDir(t))
	var saved savedState
	saved.saveWorkspaceTemplates([]WorkspaceTemplate{template})
	saved.WorkspaceDirectories[template.ID].Paths[0] = "relative"
	state.restoreWorkspaceTemplates(saved)
	if state.templates[0].localDirectories != nil {
		t.Fatal("accepted a relative startup directory")
	}
	missing := filepath.Join(realTempDir(t), "missing")
	saved.WorkspaceDirectories[template.ID].Paths[0] = missing
	state.restoreWorkspaceTemplates(saved)
	if got := localStartupDirectory(state.templates[0].localDirectories[0], ""); got != "" {
		t.Fatalf("missing folder did not fall back: %q", got)
	}
	saved.WorkspaceTemplates[0].HostIDs = []string{"other", local}
	state.restoreWorkspaceTemplates(saved)
	if state.templates[0].localDirectories != nil {
		t.Fatal("applied stale directories after a synced template edit")
	}
}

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
	composition, err := state.workspaceSaveComposition(tab)
	if err != nil || !slices.Equal(composition.hostIDs, hostCatalogIDs(state.hosts[:2])) {
		t.Fatalf("temporary workspace: %v, %v", composition.hostIDs, err)
	}
	state.sessions[0].host = state.hosts[1]
	state.sessions[0].HostID = state.hosts[1].ID
	if _, err := state.workspaceSaveComposition(tab); err != ErrWorkspaceTemplateDupID {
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
