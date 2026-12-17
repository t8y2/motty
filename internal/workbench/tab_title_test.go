package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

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

// A split tab keeps the stored title of the connection it started with, as
// workspaces saved before tabs listed their connections do. The list follows
// the panes even after that connection is renamed or closed.
func TestSplitTabListOutlivesItsFirstConnection(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	openHostInSplit(t, state, 3, layoutcore.Vertical)
	stored := activeTab(state).Title
	first := state.sessions[0].ID
	if state.sessions[0].Title != stored {
		t.Fatalf("tab stored %q, want its first connection's %q", stored, state.sessions[0].Title)
	}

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
	session.agent = agentClaude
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

// Collapsing keeps a name the user or a template gave the tab.
func TestCollapsedSplitTabKeepsUserAndTemplateNames(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	state.applyTabRename(state.deck.ActiveWorkspace(), "工作台")
	state.closeConfirmOff = true
	state.closeSession(state.sessions[0].ID)
	if tab := activeTab(state); tab.PaneCount != 1 || tab.Title != "工作台" {
		t.Fatalf("collapsed renamed tab = %+v, want 工作台", tab)
	}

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
