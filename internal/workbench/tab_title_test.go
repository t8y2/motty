package workbench

import (
	"slices"
	"testing"

	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
)

func workspaceTitles(state *State) []string {
	workspaces := state.deck.Workspaces(nil)
	titles := make([]string, len(workspaces))
	for index, workspace := range workspaces {
		titles[index] = workspace.Title
	}
	return titles
}

func openNamedTestTab(t *testing.T, state *State, label string) (layoutcore.WorkspaceID, uint32) {
	t.Helper()
	session := state.newHostSession(Host{
		Label:   label,
		Address: label + ".example.com",
		User:    "root",
		Port:    22,
	})
	if session == nil {
		t.Fatalf("failed to open tab %q", label)
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		t.Fatalf("session %q has no workspace pane", label)
	}
	return workspaceID, session.ID
}

func TestCombinedTabTitleDockAndUndockRestoresRemainingSession(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.language = i18n.Chinese
	state.applyLanguage()

	wsA, sessA := openNamedTestTab(t, state, "A")
	wsB, sessB := openNamedTestTab(t, state, "B")
	wsC, sessC := openNamedTestTab(t, state, "C")

	// Dock B and C into A; the combined tab should use LabelCombinedTab.
	state.activateWorkspace(wsA)
	paneA := state.deck.Panes(wsA, nil)[0].ID
	if !state.dockWorkspace(wsB, paneA, dockRight) {
		t.Fatal("docking B into A failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab, "C"}) {
		t.Fatalf("after docking B into A: titles = %v, want [%q, \"C\"]", got, state.messages.LabelCombinedTab)
	}
	if !state.dockWorkspace(wsC, paneA, dockBottom) {
		t.Fatal("docking C into A failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab}) {
		t.Fatalf("after docking C into A: titles = %v, want [%q]", got, state.messages.LabelCombinedTab)
	}
	if state.deck.Named(wsA) {
		t.Fatal("automatic combined tab should not be marked as manually named")
	}

	// Undock B then A; the remaining tab holding only C should automatically rename to C.
	_, paneB, ok := state.deck.PaneForSession(layoutcore.SessionID(sessB))
	if !ok {
		t.Fatal("missing pane for session B")
	}
	if !state.undockPane(wsA, paneB, 1) {
		t.Fatal("undocking B failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab, "B"}) {
		t.Fatalf("after undocking B: titles = %v, want [%q, \"B\"]", got, state.messages.LabelCombinedTab)
	}

	_, paneA, ok = state.deck.PaneForSession(layoutcore.SessionID(sessA))
	if !ok {
		t.Fatal("missing pane for session A")
	}
	if !state.undockPane(wsA, paneA, 2) {
		t.Fatal("undocking A failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{"C", "B", "A"}) {
		t.Fatalf("after undocking A: titles = %v, want [\"C\", \"B\", \"A\"]", got)
	}
	remainingPanes := state.deck.Panes(wsA, nil)
	if len(remainingPanes) != 1 || uint32(remainingPanes[0].SessionID) != sessC {
		t.Fatalf("remaining workspace panes = %+v, want single pane bound to session C (%d)", remainingPanes, sessC)
	}
}

func TestCombinedTabTitleSplitAndClosePaneRestoresRemainingSession(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.language = i18n.Chinese
	state.applyLanguage()
	state.Resize(gfx.Size{Width: 1200, Height: 800})

	wsA, sessA := openNamedTestTab(t, state, "A")
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("splitActivePane failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab}) {
		t.Fatalf("after split: titles = %v, want [%q]", got, state.messages.LabelCombinedTab)
	}

	// Bind B into the new split pane and close A; the remaining tab should rename to B.
	panes := state.deck.Panes(wsA, nil)
	if len(panes) != 2 {
		t.Fatalf("pane count = %d, want 2", len(panes))
	}
	emptyPane := panes[1].ID
	if panes[0].SessionID == 0 {
		emptyPane = panes[0].ID
	}
	state.pendingWorkspace, state.pendingPane = wsA, emptyPane
	if sessionB := state.newHostSession(Host{Label: "B", Address: "b.example.com", User: "root", Port: 22}); sessionB == nil {
		t.Fatal("failed to bind session B to split pane")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab}) {
		t.Fatalf("with two bound panes: titles = %v, want [%q]", got, state.messages.LabelCombinedTab)
	}

	state.closeSession(sessA)
	if got := workspaceTitles(state); !slices.Equal(got, []string{"B"}) {
		t.Fatalf("after closing A: titles = %v, want [\"B\"]", got)
	}

	// Split again into an empty pane and close it; the tab should restore to B.
	if !state.splitActivePane(layoutcore.Vertical) {
		t.Fatal("second splitActivePane failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab}) {
		t.Fatalf("after second split: titles = %v, want [%q]", got, state.messages.LabelCombinedTab)
	}
	emptyPane = state.deck.ActivePane(wsA)
	state.closeEmptyPane(emptyPane)
	if got := workspaceTitles(state); !slices.Equal(got, []string{"B"}) {
		t.Fatalf("after closing empty pane: titles = %v, want [\"B\"]", got)
	}
}

func TestCombinedTabTitlePreservesManualRenameAndManagedWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.language = i18n.Chinese
	state.applyLanguage()

	// Case 1: rename single-pane tab A to Test, dock B and C into A -> becomes LabelCombinedTab.
	// Undocking A and B should yield C (Named=false), Test (Named=true), and B (Named=false).
	wsA, sessA := openNamedTestTab(t, state, "A")
	wsB, sessB := openNamedTestTab(t, state, "B")
	wsC, _ := openNamedTestTab(t, state, "C")
	state.applyTabRename(wsA, "Test")
	state.activateWorkspace(wsA)
	if !state.dockWorkspace(wsB, state.deck.Panes(wsA, nil)[0].ID, dockRight) {
		t.Fatal("docking B into renamed single tab A failed")
	}
	if !state.dockWorkspace(wsC, state.deck.Panes(wsA, nil)[0].ID, dockBottom) {
		t.Fatal("docking C into combined tab failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{state.messages.LabelCombinedTab}) {
		t.Fatalf("after docking B and C into renamed A: titles = %v, want [%q]", got, state.messages.LabelCombinedTab)
	}
	if state.deck.Named(wsA) {
		t.Fatal("single-pane rename should not carry Named=true onto combined container")
	}
	_, paneA, ok := state.deck.PaneForSession(layoutcore.SessionID(sessA))
	if !ok || !state.undockPane(wsA, paneA, 1) {
		t.Fatal("undocking A failed")
	}
	_, paneB, ok := state.deck.PaneForSession(layoutcore.SessionID(sessB))
	if !ok || !state.undockPane(wsA, paneB, 2) {
		t.Fatal("undocking B failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{"C", "Test", "B"}) {
		t.Fatalf("after undocking A and B: titles = %v, want [\"C\", \"Test\", \"B\"]", got)
	}
	wsAStandalone, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sessA))
	if !ok || !state.deck.Named(wsAStandalone) {
		t.Fatal("undocked renamed session A should keep Named=true")
	}
	if state.deck.Named(wsA) {
		t.Fatal("remaining unrenamed session C should have Named=false")
	}

	// Case 2: rename a multi-pane tab to "排查组"; docking another tab keeps "排查组",
	// and dissolving back to a single pane restores the surviving session's title.
	wsD, sessD := openNamedTestTab(t, state, "D")
	wsE, _ := openNamedTestTab(t, state, "E")
	wsF, _ := openNamedTestTab(t, state, "F")
	state.activateWorkspace(wsD)
	if !state.dockWorkspace(wsE, state.deck.Panes(wsD, nil)[0].ID, dockRight) {
		t.Fatal("docking E into D failed")
	}
	state.applyTabRename(wsD, "排查组")
	if !state.dockWorkspace(wsF, state.deck.Panes(wsD, nil)[0].ID, dockBottom) {
		t.Fatal("docking F into named combined tab failed")
	}
	var titleD string
	for _, ws := range state.deck.Workspaces(nil) {
		if ws.ID == wsD {
			titleD = ws.Title
			break
		}
	}
	if titleD != "排查组" {
		t.Fatalf("named combined tab changed when docking F: got %q, want \"排查组\"", titleD)
	}
	_, paneD, ok := state.deck.PaneForSession(layoutcore.SessionID(sessD))
	if !ok || !state.undockPane(wsD, paneD, 10) {
		t.Fatal("undocking D failed")
	}
	// Two panes (E and F) remain, so the explicit container name "排查组" stays.
	for _, ws := range state.deck.Workspaces(nil) {
		if ws.ID == wsD && ws.Title != "排查组" {
			t.Fatalf("named combined tab with 2 panes left: got %q, want \"排查组\"", ws.Title)
		}
	}
	// Close one of the remaining panes so the combined tab dissolves back to a single pane.
	remainingBeforeClose := state.deck.Panes(wsD, nil)
	state.closeSession(uint32(remainingBeforeClose[0].SessionID))
	expectedSurviving := "F"
	if survivingSession, ok := state.sessionByIDPointer(uint32(remainingBeforeClose[1].SessionID)); ok {
		expectedSurviving = survivingSession.Title
	}
	for _, ws := range state.deck.Workspaces(nil) {
		if ws.ID == wsD && ws.Title != expectedSurviving {
			t.Fatalf("dissolved combined tab title = %q, want %q", ws.Title, expectedSurviving)
		}
	}
	if state.deck.Named(wsD) {
		t.Fatal("dissolved combined tab with unrenamed surviving session should clear Named")
	}

	// Case 3: managed workspace templates always preserve their template title.
	wsManaged, _ := openNamedTestTab(t, state, "生产集群")
	state.managedWorkspaceLayouts[wsManaged] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutGrid}
	wsG, _ := openNamedTestTab(t, state, "G")
	state.activateWorkspace(wsManaged)
	if !state.dockWorkspace(wsG, state.deck.Panes(wsManaged, nil)[0].ID, dockRight) {
		t.Fatal("docking G into managed workspace failed")
	}
	var managedTitle string
	for _, ws := range state.deck.Workspaces(nil) {
		if ws.ID == wsManaged {
			managedTitle = ws.Title
			break
		}
	}
	if managedTitle != "生产集群" {
		t.Fatalf("managed workspace title changed on dock: got %q, want \"生产集群\"", managedTitle)
	}
}

func TestCombinedTabTitleLanguageSwitchAndDynamicModes(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.language = i18n.Chinese
	state.applyLanguage()

	wsA, _ := openNamedTestTab(t, state, "A")
	wsB, sessB := openNamedTestTab(t, state, "B")
	state.activateWorkspace(wsA)
	if !state.dockWorkspace(wsB, state.deck.Panes(wsA, nil)[0].ID, dockRight) {
		t.Fatal("docking B into A failed")
	}
	if got := workspaceTitles(state); !slices.Equal(got, []string{"组合标签"}) {
		t.Fatalf("Chinese combined tab title = %v, want [\"组合标签\"]", got)
	}

	// Switching language should refresh the automatic combined tab title.
	state.language = i18n.English
	state.applyLanguage()
	if got := workspaceTitles(state); !slices.Equal(got, []string{"Combined tab"}) {
		t.Fatalf("English combined tab title = %v, want [\"Combined tab\"]", got)
	}

	// Directory and terminal title modes should still follow the active pane (newly docked B).
	sessionB, ok := state.sessionByIDPointer(sessB)
	if !ok || sessionB.term == nil || sessionB.term.screen == nil {
		t.Fatal("session B terminal not initialized")
	}
	sessionB.term.reportedDirectory.Path = "/var/log/app"
	state.tabTitleMode = tabTitleDirectory
	wsInfo := state.deck.Workspaces(nil)[0]
	if got := state.tabLabel(wsInfo); got != "/var/log/app" {
		t.Fatalf("directory mode tabLabel = %q, want \"/var/log/app\"", got)
	}

	sessionB.term.screen.Write([]byte("\x1b]2;deploy@prod\x07"))
	state.tabTitleMode = tabTitleTerminal
	if got := state.tabLabel(wsInfo); got != "deploy@prod" {
		t.Fatalf("terminal mode tabLabel = %q, want \"deploy@prod\"", got)
	}
}

func TestCombinedTabTitlePreservesLaunchedTemplateAndTemporaryWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.language = i18n.Chinese
	state.applyLanguage()

	hostA := Host{Label: "web-1", Address: "web-1.example.com", User: "root", Port: 22}
	hostB := Host{Label: "web-2", Address: "web-2.example.com", User: "root", Port: 22}

	// Single-pane managed workspace template must keep its template title during launch.
	singleLayout := layoutcore.LayoutSpec{Kind: layoutcore.LayoutGrid, Columns: 1}
	singleID, _, err := state.launchWorkspaceWithIdentity(
		WorkspaceLaunchPlan{
			Hosts:  []Host{hostA},
			Layout: singleLayout,
		},
		"单机模板",
		workspaceLaunchIdentity{managedLayout: singleLayout},
	)
	if err != nil {
		t.Fatalf("launch single-pane template failed: %v", err)
	}

	// Multi-pane managed workspace template must keep its template title during launch.
	multiLayout := layoutcore.LayoutSpec{Kind: layoutcore.LayoutGrid, Columns: 2}
	multiID, _, err := state.launchWorkspaceWithIdentity(
		WorkspaceLaunchPlan{
			Hosts:  []Host{hostA, hostB},
			Layout: multiLayout,
		},
		"生产集群",
		workspaceLaunchIdentity{managedLayout: multiLayout},
	)
	if err != nil {
		t.Fatalf("launch multi-pane template failed: %v", err)
	}

	// Temporary workspace must keep its title even when managedLayout is zero.
	tempID, _, err := state.launchWorkspaceWithIdentity(
		WorkspaceLaunchPlan{
			Hosts:  []Host{hostA, hostB},
			Layout: multiLayout,
		},
		"临时巡检",
		workspaceLaunchIdentity{temporary: true, temporaryLayout: multiLayout},
	)
	if err != nil {
		t.Fatalf("launch temporary workspace failed: %v", err)
	}

	titlesByID := make(map[layoutcore.WorkspaceID]string)
	for _, ws := range state.deck.Workspaces(nil) {
		titlesByID[ws.ID] = ws.Title
	}
	if titlesByID[singleID] != "单机模板" {
		t.Fatalf("single-pane template title = %q, want \"单机模板\"", titlesByID[singleID])
	}
	if titlesByID[multiID] != "生产集群" {
		t.Fatalf("multi-pane template title = %q, want \"生产集群\"", titlesByID[multiID])
	}
	if titlesByID[tempID] != "临时巡检" {
		t.Fatalf("temporary workspace title = %q, want \"临时巡检\"", titlesByID[tempID])
	}
}

func TestCombinedTabTitleRestoreLegacyMultiPaneWorkspace(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.language = i18n.Chinese
	state.applyLanguage()

	// Build a state containing an unmanaged multi-pane tab, a named multi-pane tab,
	// and a managed template tab, then simulate a legacy saved title on the unmanaged one.
	wsLegacy, _ := openNamedTestTab(t, state, "A")
	wsB, _ := openNamedTestTab(t, state, "B")
	state.activateWorkspace(wsLegacy)
	if !state.dockWorkspace(wsB, state.deck.Panes(wsLegacy, nil)[0].ID, dockRight) {
		t.Fatal("docking B into A failed")
	}
	// Simulate an older version that persisted "A" with Named=false for a multi-pane tab.
	if err := state.deck.Rename(wsLegacy, "A"); err != nil {
		t.Fatalf("rename legacy workspace failed: %v", err)
	}

	wsNamed, _ := openNamedTestTab(t, state, "C")
	wsD, _ := openNamedTestTab(t, state, "D")
	state.activateWorkspace(wsNamed)
	if !state.dockWorkspace(wsD, state.deck.Panes(wsNamed, nil)[0].ID, dockRight) {
		t.Fatal("docking D into C failed")
	}
	state.applyTabRename(wsNamed, "排查组")

	hostA := Host{Label: "web-1", Address: "web-1.example.com", User: "root", Port: 22}
	hostB := Host{Label: "web-2", Address: "web-2.example.com", User: "root", Port: 22}
	multiLayout := layoutcore.LayoutSpec{Kind: layoutcore.LayoutGrid, Columns: 2}
	if _, _, err := state.launchWorkspaceWithIdentity(
		WorkspaceLaunchPlan{
			Hosts:  []Host{hostA, hostB},
			Layout: multiLayout,
		},
		"生产集群",
		workspaceLaunchIdentity{managedLayout: multiLayout},
	); err != nil {
		t.Fatalf("launch managed template failed: %v", err)
	}
	state.save()

	restored := newTestState(t, options)
	if got := workspaceTitles(restored); !slices.Equal(got, []string{restored.messages.LabelCombinedTab, "排查组", "生产集群"}) {
		t.Fatalf("restored workspace titles = %v, want [%q, \"排查组\", \"生产集群\"]", got, restored.messages.LabelCombinedTab)
	}
}

func TestCombinedTabTitleKeepsRenamedEmptyTab(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.language = i18n.Chinese
	state.applyLanguage()

	ws, pane, err := state.deck.Create(state.messages.LabelNewTab)
	if err != nil {
		t.Fatalf("create empty tab failed: %v", err)
	}
	state.applyTabRename(ws, "我的工作区")
	check := func(t *testing.T, state *State, stage string) {
		t.Helper()
		titles := workspaceTitles(state)
		if len(titles) != 1 || titles[0] != "我的工作区" || !state.deck.Named(ws) {
			t.Fatalf("%s: title = %v named = %v, want [\"我的工作区\"] named", stage, titles, state.deck.Named(ws))
		}
	}

	state.language = i18n.English
	state.applyLanguage()
	check(t, state, "after language switch")

	state.pendingWorkspace, state.pendingPane = ws, pane
	if session := state.newHostSession(Host{Label: "H", Address: "h.example.com", User: "root", Port: 22}); session == nil {
		t.Fatal("failed to bind host session to renamed empty tab")
	}
	check(t, state, "after connecting a host")

	state.save()
	restored := newTestState(t, options)
	titles := workspaceTitles(restored)
	if len(titles) != 1 || titles[0] != "我的工作区" {
		t.Fatalf("after restore: title = %v, want [\"我的工作区\"]", titles)
	}
}
