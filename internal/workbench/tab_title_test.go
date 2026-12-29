package workbench

import (
	"slices"
	"strings"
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

func activeTab(state *State) layoutcore.WorkspaceInfo {
	for _, tab := range state.deck.Workspaces(nil) {
		if tab.ID == state.deck.ActiveWorkspace() {
			return tab
		}
	}
	return layoutcore.WorkspaceInfo{}
}

// splitTabTitles is the title of each pane of the active tab, in pane order.
func splitTabTitles(t *testing.T, state *State) []string {
	t.Helper()
	var titles []string
	for _, pane := range state.deck.Panes(state.deck.ActiveWorkspace(), nil) {
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			t.Fatal("a pane has no session")
		}
		titles = append(titles, session.Title)
	}
	return titles
}

// distinctTitles joins titles in order, each once.
func distinctTitles(titles []string) string {
	var distinct []string
	for _, title := range titles {
		if !slices.Contains(distinct, title) {
			distinct = append(distinct, title)
		}
	}
	return strings.Join(distinct, "|")
}

// An unnamed split tab lists its connections in pane order, each once, and
// follows the panes as they are added, closed or focused.
func TestSplitTabListsItsConnections(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	titles := splitTabTitles(t, state)
	if len(titles) != 2 || titles[0] == titles[1] {
		t.Fatalf("expected two different connections, got %q", titles)
	}
	want := titles[0] + "|" + titles[1]
	if got := state.tabLabel(activeTab(state)); got != want {
		t.Fatalf("split tab = %q, want %q", got, want)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, hitTabList.At(int(state.deck.ActiveWorkspace()))); !ok || hit.Label != want {
		t.Fatalf("painted tab = %+v, present=%t, want %q", hit, ok, want)
	}
	if got := state.WindowTitle("Motty"); got != want+" - Motty" {
		t.Fatalf("window title = %q, want %q", got, want+" - Motty")
	}
	first := state.sessions[0].ID
	state.ActivatePane(first)
	if got := state.tabLabel(activeTab(state)); got != want {
		t.Fatalf("after focusing the first pane, tab = %q, want %q", got, want)
	}

	openHostInSplit(t, state, 1, layoutcore.Vertical)
	if got := state.tabLabel(activeTab(state)); got != want {
		t.Fatalf("a second pane on the first connection changed the tab to %q, want %q", got, want)
	}
	openHostInSplit(t, state, 3, layoutcore.Vertical)
	if got, want := state.tabLabel(activeTab(state)), distinctTitles(splitTabTitles(t, state)); got != want || strings.Count(got, "|") != 2 {
		t.Fatalf("after a third connection, tab = %q, want three names %q", got, want)
	}

	state.closeConfirmOff = true
	state.closeSession(first)
	if got, want := state.tabLabel(activeTab(state)), distinctTitles(splitTabTitles(t, state)); got != want {
		t.Fatalf("after closing a pane, tab = %q, want %q", got, want)
	}

	for _, mode := range []tabTitleMode{tabTitleTerminal, tabTitleDirectory} {
		state.tabTitleMode = mode
		if got, want := state.tabLabel(activeTab(state)), activeTab(state).Title; got != want {
			t.Fatalf("%s mode: tab = %q, want the active pane's %q", mode, got, want)
		}
	}
}

// Panes that all show one connection name the tab once.
func TestSplitTabOnOneConnectionShowsItOnce(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 1, layoutcore.Horizontal)
	openHostInSplit(t, state, 1, layoutcore.Vertical)
	titles := splitTabTitles(t, state)
	if len(titles) != 3 {
		t.Fatalf("tab has %d panes, want 3", len(titles))
	}
	if got := state.tabLabel(activeTab(state)); got != titles[0] {
		t.Fatalf("tab = %q, want %q", got, titles[0])
	}
}

// The list follows the panes after the first connection's host is renamed
// and after its only pane is closed.
func TestSplitTabListOutlivesItsFirstConnection(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	openHostInSplit(t, state, 3, layoutcore.Vertical)
	first, stored := state.sessions[0].ID, state.sessions[0].Title

	previous := state.hosts[0]
	updated := previous
	updated.Label = "Renamed"
	state.replaceHost(0, previous, updated)
	if got, want := state.tabLabel(activeTab(state)), distinctTitles(splitTabTitles(t, state)); got != want || !strings.Contains(got, "Renamed") {
		t.Fatalf("after renaming a host, tab = %q, want %q", got, want)
	}

	state.closeConfirmOff = true
	state.closeSession(first)
	titles := splitTabTitles(t, state)
	if got, want := state.tabLabel(activeTab(state)), distinctTitles(titles); got != want || strings.Contains(got, stored) || strings.Contains(got, "Renamed") {
		t.Fatalf("after closing the only pane on the first host, tab = %q, want %q", got, want)
	}
	if got, want := state.WindowTitle("Motty"), distinctTitles(titles)+" - Motty"; got != want {
		t.Fatalf("window title = %q, want %q", got, want)
	}
}

// A temporary workspace takes the connection list in place of its default
// name, whatever language that name was given in.
func TestTemporaryWorkspaceListsItsConnections(t *testing.T) {
	state := newTestState(t, testOptions(t))
	id := launchTemporaryWorkspace(t, state, 0, 1)
	titles := splitTabTitles(t, state)
	if got, want := state.workspaceTitle(id), titles[0]+"|"+titles[1]; got != want {
		t.Fatalf("temporary workspace = %q, want %q", got, want)
	}
	if err := state.deck.Rename(id, "临时工作区"); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	if got, want := state.workspaceTitle(id), titles[0]+"|"+titles[1]; got != want {
		t.Fatalf("temporary workspace named in another language = %q, want %q", got, want)
	}
}

// The connection list does not replace a name the user chose, a template's
// name, nor the agent name a local pane in front shows.
func TestSplitTabKeepsUserTemplateAndAgentNames(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	stored := activeTab(state).Title
	state.applyTabRename(state.deck.ActiveWorkspace(), "工作台")
	if got := state.tabLabel(activeTab(state)); got != "工作台" {
		t.Fatalf("renamed split tab = %q, want 工作台", got)
	}
	// Even a name the user chose that equals a connection's stays.
	state.applyTabRename(state.deck.ActiveWorkspace(), stored)
	if got := state.tabLabel(activeTab(state)); got != stored {
		t.Fatalf("split tab renamed to %q = %q", stored, got)
	}

	library := newTestState(t, testOptions(t))
	template, err := NewWorkspaceTemplate("DB cluster", workspaceCatalogIDs(library, 0, 1), layoutcore.GridSpec(2))
	if err != nil {
		t.Fatal(err)
	}
	library.templates = append(library.templates, template)
	library.selectedWorkspaceTemplateID = template.ID
	library.applySelectedWorkspaceTemplate()
	if tab := activeTab(library); tab.PaneCount != 2 || library.tabLabel(tab) != "DB cluster" {
		t.Fatalf("template tab = %q with %d panes, want DB cluster with 2", library.tabLabel(tab), tab.PaneCount)
	}

	split := threeVisiblePaneState(t)
	session, ok := split.sessionByIDPointer(split.activeSessionID)
	if !ok {
		t.Fatal("no active session")
	}
	session.HostID = localHostID
	session.foreground.agent = agentClaude
	if got := split.tabLabel(activeTab(split)); got != agentName(agentClaude) {
		t.Fatalf("split tab with an agent in front = %q, want %q", got, agentName(agentClaude))
	}
}

// The tab strip asks for the label on every paint: a steady split tab returns
// the label it joined before instead of joining the names again.
func TestSplitTabLabelDoesNotAllocate(t *testing.T) {
	state := threeVisiblePaneState(t)
	tab := activeTab(state)
	label := state.tabLabel(tab)
	if allocations := testing.AllocsPerRun(100, func() { label = state.tabLabel(tab) }); allocations != 0 {
		t.Fatalf("tabLabel allocated %.0f times per call on a steady split tab", allocations)
	}
	if label == "" {
		t.Fatal("split tab has no label")
	}
}

// A split tab closed down to one terminal takes that terminal's name, as a
// one-terminal tab has: on the tab, in the stored title renaming starts from,
// and in the window title.
func TestCollapsedSplitTabTakesTheRemainingConnectionsName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	first, remaining := state.sessions[0].ID, state.sessions[1].Title
	state.closeConfirmOff = true
	state.closeSession(first)
	tab := activeTab(state)
	if tab.PaneCount != 1 || tab.Title != remaining || state.tabLabel(tab) != remaining {
		t.Fatalf("collapsed tab = %+v, label %q, want %q", tab, state.tabLabel(tab), remaining)
	}
	if got, want := state.WindowTitle("Motty"), remaining+" - Motty"; got != want {
		t.Fatalf("window title = %q, want %q", got, want)
	}
}

// Closing an empty pane collapses a split tab too.
func TestSplitTabCollapsedByClosingAnEmptyPaneTakesTheRemainingName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	remaining := state.sessions[1].Title
	if !state.splitActivePane(layoutcore.Vertical) {
		t.Fatal("could not create an empty split pane")
	}
	empty := state.deck.ActivePane(state.deck.ActiveWorkspace())
	state.closeConfirmOff = true
	state.closeSession(state.sessions[0].ID)
	state.activeSection = sectionTerminal
	state.closeEmptyPane(empty)
	if tab := activeTab(state); tab.PaneCount != 1 || tab.Title != remaining {
		t.Fatalf("tab after closing the empty pane = %+v, want %q", tab, remaining)
	}
}

// A temporary workspace closed down to one terminal takes that terminal's name
// in place of its default one, as a temporary workspace of one host has.
func TestCollapsedTemporaryWorkspaceTakesTheRemainingConnectionsName(t *testing.T) {
	temporary := newTestState(t, testOptions(t))
	id := launchTemporaryWorkspace(t, temporary, 0, 1)
	panes := temporary.deck.Panes(id, nil)
	kept, _ := temporary.sessionByIDPointer(uint32(panes[1].SessionID))
	name := kept.Title
	temporary.closeConfirmOff = true
	temporary.closeSession(uint32(panes[0].SessionID))
	if got := activeTab(temporary).Title; got != name {
		t.Fatalf("collapsed temporary workspace = %q, want %q", got, name)
	}
}

// Collapsing keeps a template's name.
func TestCollapsedTemplateWorkspaceKeepsItsName(t *testing.T) {
	library := newTestState(t, testOptions(t))
	template, err := NewWorkspaceTemplate("DB cluster", workspaceCatalogIDs(library, 0, 1), layoutcore.GridSpec(2))
	if err != nil {
		t.Fatal(err)
	}
	library.templates = append(library.templates, template)
	library.selectedWorkspaceTemplateID = template.ID
	library.applySelectedWorkspaceTemplate()
	library.closeConfirmOff = true
	library.closeSession(library.sessions[0].ID)
	if tab := activeTab(library); tab.PaneCount != 1 || tab.Title != "DB cluster" {
		t.Fatalf("collapsed template tab = %+v, want DB cluster", tab)
	}
}

// Two panes on the same unsaved address are one connection, however their
// terminals are numbered or renamed.
func TestSplitTabShowsAnUnsavedConnectionOnce(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.numberDuplicateTabs = true
	state.hosts = nil
	quickConnect := func() {
		state.clearSearch()
		typeSearch(state, "192.168.3.222")
		state.Click(hitConnect)
	}
	quickConnect()
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("could not create an empty split pane")
	}
	state.chooseHostSection()
	if state.pendingPane == 0 {
		t.Fatal("the split left no pane to connect into")
	}
	quickConnect()
	tab := activeTab(state)
	if len(state.sessions) != 2 || tab.PaneCount != 2 || state.sessions[1].Address != state.sessions[0].Address ||
		state.sessions[1].Title == state.sessions[0].Title {
		t.Fatalf("want two numbered panes in one tab, got %d sessions %q/%q in %d panes",
			len(state.sessions), state.sessions[0].Title, state.sessions[1].Title, tab.PaneCount)
	}
	want := state.sessions[0].host.Label
	if got := state.tabLabel(tab); got != want {
		t.Fatalf("tab = %q, want %q once", got, want)
	}
	state.renameSession(&state.sessions[1], "staging shell")
	if got := state.tabLabel(activeTab(state)); got != want {
		t.Fatalf("after renaming a pane, tab = %q, want %q once", got, want)
	}
}

// undockFirstPane drags the first pane of the active tab out to a tab of its
// own and returns the tab it left and the new one.
func undockFirstPane(t *testing.T, state *State) (left, undocked layoutcore.WorkspaceID) {
	t.Helper()
	left = state.deck.ActiveWorkspace()
	pane := state.deck.Panes(left, nil)[0]
	if !state.undockPane(left, pane.ID, len(state.workspaceTabs)) {
		t.Fatal("undocking the first pane failed")
	}
	undocked, _, ok := state.deck.PaneForSession(pane.SessionID)
	if !ok || undocked == left {
		t.Fatal("the undocked pane has no tab of its own")
	}
	state.activateWorkspace(left)
	return left, undocked
}

// tabByID is the tab with id.
func tabByID(state *State, id layoutcore.WorkspaceID) layoutcore.WorkspaceInfo {
	for _, tab := range state.deck.Workspaces(nil) {
		if tab.ID == id {
			return tab
		}
	}
	return layoutcore.WorkspaceInfo{}
}

// Undocking the first pane of a mixed split leaves a tab named after the
// remaining connection, and the undocked pane's tab is named after its own.
func TestUndockedSplitTabTakesTheRemainingConnectionsName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	moved, remaining := state.sessions[0].Title, state.sessions[1].Title
	left, undocked := undockFirstPane(t, state)
	if tab := tabByID(state, left); tab.PaneCount != 1 || tab.Title != remaining || state.tabLabel(tab) != remaining {
		t.Fatalf("tab left behind = %+v, label %q, want %q", tab, state.tabLabel(tab), remaining)
	}
	if got, want := state.WindowTitle("Motty"), remaining+" - Motty"; got != want {
		t.Fatalf("window title = %q, want %q", got, want)
	}
	if tab := tabByID(state, undocked); tab.Title != moved || tab.Named || state.tabLabel(tab) != moved {
		t.Fatalf("undocked tab = %+v, want %q, not named", tab, moved)
	}
}

// A temporary workspace undocked down to one terminal takes that terminal's
// name in place of its default one; one the user named keeps its name.
func TestUndockedTemporaryWorkspaceTakesTheRemainingConnectionsName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	launchTemporaryWorkspace(t, state, 0, 1)
	remaining := splitTabTitles(t, state)[1]
	left, _ := undockFirstPane(t, state)
	if tab := tabByID(state, left); tab.Title != remaining || state.tabLabel(tab) != remaining {
		t.Fatalf("undocked temporary workspace = %+v, want %q", tab, remaining)
	}
	if got, want := state.WindowTitle("Motty"), remaining+" - Motty"; got != want {
		t.Fatalf("window title = %q, want %q", got, want)
	}

	named := newTestState(t, testOptions(t))
	id := launchTemporaryWorkspace(t, named, 0, 1)
	named.applyTabRename(id, "巡检")
	left, _ = undockFirstPane(t, named)
	if tab := tabByID(named, left); tab.Title != "巡检" {
		t.Fatalf("undocked named temporary workspace = %+v, want 巡检", tab)
	}
}

// Undocking keeps a template's name.
func TestUndockedTemplateWorkspaceKeepsItsName(t *testing.T) {
	library := newTestState(t, testOptions(t))
	template, err := NewWorkspaceTemplate("DB cluster", workspaceCatalogIDs(library, 0, 1), layoutcore.GridSpec(2))
	if err != nil {
		t.Fatal(err)
	}
	library.templates = append(library.templates, template)
	library.selectedWorkspaceTemplateID = template.ID
	library.applySelectedWorkspaceTemplate()
	left, _ := undockFirstPane(t, library)
	if tab := tabByID(library, left); tab.PaneCount != 1 || tab.Title != "DB cluster" {
		t.Fatalf("undocked template tab = %+v, want DB cluster", tab)
	}
}
