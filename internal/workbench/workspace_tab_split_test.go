package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func openWorkspaceTabs(t *testing.T, state *State, hosts ...int) {
	t.Helper()
	launchTemporaryWorkspace(t, state, hosts...)
	state.Resize(gfx.Size{Width: 1400, Height: 900})
	state.Click(hitWorkspaceHeaderLayout)
	state.Click(hitWorkspaceHeaderPresets.At(5))
	state.Click(hitWorkspaceHeaderLayoutDismiss)
	state.ActivatePane(state.Panes(nil)[0].SessionID)
}

func TestTabbedWorkspaceSplitStaysInSelectedTab(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	before := state.Panes(nil)
	state.Click(hitPaneSplitHorizontal)
	panes := state.Panes(nil)
	if len(panes) != 3 || panes[0].ID != before[0].ID || panes[2].ID != before[1].ID ||
		panes[0].Bounds != (FractionBounds{Width: .5, Height: 1}) ||
		panes[1].Bounds != (FractionBounds{X: .5, Width: .5, Height: 1}) ||
		!panes[1].Active || panes[1].SessionID == 0 || panes[2].Bounds != (FractionBounds{}) {
		t.Fatalf("right split in first tab: %+v", panes)
	}
	if splits := state.PaneSplits(nil); len(splits) != 1 {
		t.Fatalf("visible dividers = %+v", splits)
	}
	canvas, _ := paintAt(state, state.viewport)
	tabs := 0
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && hit.Bounds.Y > 0 {
			tabs++
		}
	}
	if tabs != 2 {
		t.Fatalf("got %d workspace pane tabs, want 2", tabs)
	}
	state.Click(hitWorkspacePaneTabs.At(1))
	other := state.Panes(nil)
	if !other[2].Active || other[2].Bounds != (FractionBounds{Width: 1, Height: 1}) || len(state.PaneSplits(nil)) != 0 {
		t.Fatalf("second tab: %+v", other)
	}
	state.Click(hitWorkspacePaneTabs.At(0))
	if back := state.Panes(nil); back[0].Bounds != panes[0].Bounds || back[1].Bounds != panes[1].Bounds || !back[1].Active {
		t.Fatalf("returning to split tab: %+v", back)
	}
}

func TestTabbedWorkspaceRestoresNestedSplitsAndRatios(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	state.Click(hitPaneSplitHorizontal)
	state.Click(hitPaneSplitVertical)
	splits := state.PaneSplits(nil)
	if len(splits) != 2 {
		t.Fatalf("nested splits: %+v", splits)
	}
	if err := state.SetPaneRatio(splits[0].NodeID, .375); err != nil {
		t.Fatal(err)
	}
	state.Click(hitWorkspacePaneTabs.At(1))
	state.Click(hitPaneSplitVertical)
	restored := newTestState(t, options)
	if got := restored.PaneSplits(nil); len(got) != 1 || got[0].Bounds != (FractionBounds{Width: 1, Height: 1}) {
		t.Fatalf("restored second tab: %+v", got)
	}
	restored.Click(hitWorkspacePaneTabs.At(0))
	if panes := restored.Panes(nil); !panes[2].Active {
		t.Fatalf("restored first tab lost focus on its lower right pane: %+v", panes)
	}
	if got := restored.PaneSplits(nil); len(got) != 2 || got[0].Ratio != .375 || got[1].Bounds != (FractionBounds{X: .375, Width: .625, Height: 1}) {
		t.Fatalf("restored first tab: %+v", got)
	}
}

func TestTabbedWorkspaceCloseKeepsFocusInsideTab(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	before := state.Panes(nil)
	state.Click(hitPaneSplitHorizontal)
	state.Click(hitPaneClose)
	if panes := state.Panes(nil); len(panes) != 2 || !panes[0].Active || panes[0].ID != before[0].ID || panes[0].Bounds != (FractionBounds{Width: 1, Height: 1}) {
		t.Fatalf("closing a split switched tabs: %+v", panes)
	}
	state.Click(hitPaneClose)
	if panes := state.Panes(nil); len(panes) != 1 || !panes[0].Active || panes[0].ID != before[1].ID {
		t.Fatalf("closing last pane in first tab: %+v", panes)
	}
}

func TestTabbedWorkspaceBackgroundExitKeepsKeyboardInActiveTab(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	state.Click(hitPaneSplitHorizontal)
	exiting := state.activeSessionID
	for _, conn := range world.conns {
		finishWorkspaceConnection(t, state, conn)
	}
	state.Click(hitWorkspacePaneTabs.At(1))
	driver := paneDriver(t, state, state.viewport)
	foreground, _ := state.sessionByIDPointer(state.activeSessionID)
	clickPaneGrid(t, state, driver, foreground)

	// The split was opened after the two original terminals.
	world.conns[2].shell(t).end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(exiting); ok {
		t.Fatal("the background split did not close")
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type("z"); err != nil {
		t.Fatal(err)
	}
	if a, b := world.conns[0].shell(t).typed(), world.conns[1].shell(t).typed(); a != "" || b != "z" {
		t.Fatalf("input after background exit: first tab %q, active tab %q", a, b)
	}
}

func TestTabbedWorkspaceTemplateKeepsSplitWithRepeatedSSHHost(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	state.Click(hitPaneSplitHorizontal)
	state.Click(hitWorkspaceHeaderSave)
	state.Click(hitWorkspaceSaveSubmit)
	if len(state.templates) != 1 {
		t.Fatalf("save failed: %s", state.workspaceSave.error)
	}
	restored := newTestState(t, options)
	restored.applySelectedWorkspaceTemplate()
	if panes := restored.Panes(nil); len(panes) != 3 || panes[0].Bounds.Width != .5 || panes[1].Bounds.Width != .5 || panes[2].Bounds.Width != 0 {
		t.Fatalf("template lost split: %+v", panes)
	}
	restored.Click(hitWorkspacePaneTabs.At(1))
	if got := restored.Panes(nil); !got[2].Active || got[2].Bounds.Width != 1 {
		t.Fatalf("template lost second tab: %+v", got)
	}
}

func TestTabbedWorkspaceReturnsToFocusedPaneAfterDuplicateAndClose(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	state.Click(hitPaneSplitHorizontal)
	panes := state.Panes(nil)
	left, right := panes[0], panes[1]
	state.Click(hitWorkspacePaneTabs.At(0))
	if state.activeSessionID != right.SessionID {
		t.Fatal("selecting the active tab changed pane focus")
	}
	session, _ := state.sessionByIDPointer(right.SessionID)
	if !state.duplicateTerminalSession(session).Handled {
		t.Fatal("could not duplicate the active terminal")
	}
	state.Click(hitWorkspacePaneTabs.At(0))
	if got := state.activeSessionID; got != right.SessionID {
		t.Errorf("return after duplicate focused session %d, want %d", got, right.SessionID)
	}
	state.ActivatePane(left.SessionID)
	state.Click(hitWorkspacePaneTabs.At(1))
	state.Click(hitPaneClose)
	state.Click(hitPaneClose)
	if got := state.activeSessionID; got != left.SessionID {
		t.Errorf("closing other tabs focused session %d, want %d", got, left.SessionID)
	}
}

func TestTabbedWorkspaceEditKeepsOtherTabsSplit(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openWorkspaceTabs(t, state, 0, 1)
	state.Click(hitPaneSplitHorizontal)
	if err := state.SetPaneRatio(state.PaneSplits(nil)[0].NodeID, .375); err != nil {
		t.Fatal(err)
	}
	state.Click(hitWorkspaceHeaderSave)
	state.Click(hitWorkspaceSaveSubmit)
	if len(state.templates) != 1 {
		t.Fatalf("save failed: %s", state.workspaceSave.error)
	}
	template := state.templates[0]
	for _, tc := range []struct {
		name  string
		edit  func()
		count int
	}{
		{"select current preset", func() { state.clickWorkspaceDraft(hitWorkspaceDraftPresets.At(5)) }, 3},
		{"remove other tab", func() { state.workspaceDraftRemoveItem(2) }, 2},
		{"duplicate other tab", func() { state.duplicateWorkspaceDraftItem(2) }, 4},
		{"add host", func() { state.clickWorkspaceDraft(workspaceDraftHostID(2)) }, 4},
		{"uncheck other host", func() { state.clickWorkspaceDraft(workspaceDraftHostID(1)) }, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state.templates[0] = template
			state.openWorkspaceDraftEdit(template.ID)
			tc.edit()
			draft := &state.workspaceDraft
			if len(draft.order) != tc.count || draft.layout.Validate(tc.count) != nil || !draft.layout.Tabbed() {
				t.Fatalf("invalid draft after edit: %+v, %d entries", draft.layout, len(draft.order))
			}
			state.submitWorkspaceDraft()
			if state.modal == modalWorkspaceDraft {
				t.Fatalf("save edited template: %s", draft.error)
			}
			restored := newTestState(t, options)
			restored.applySelectedWorkspaceTemplate()
			if panes := restored.Panes(nil); len(panes) != tc.count || panes[0].Bounds.Width != .375 || panes[1].Bounds.Width != .625 {
				t.Fatalf("edited template changed split: %+v", panes)
			}
		})
	}
}

func TestCustomLayoutSplitTargetsOnlyTheSelectedPane(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openWorkspaceTabs(t, state, 0, 1, 2)
	state.Click(hitPaneSplitHorizontal)

	// Dock C beside B, leaving the first tab's two panes in the top row.
	state.Click(hitWorkspaceHeaderLayout)
	state.dockWorkspaceCard(workspaceCardRegion{view: workspaceCardsRuntime, index: 3}, 2, zoneRight)
	state.Click(hitWorkspaceHeaderLayoutDismiss)
	before := state.Panes(nil)
	if state.workspaceTabbed(state.deck.ActiveWorkspace()) || len(before) != 4 || before[1].Bounds.Width != .5 {
		t.Fatalf("custom layout: %+v", before)
	}
	state.ActivatePane(before[0].SessionID)
	state.Click(hitPaneSplitHorizontal)
	after := state.Panes(nil)
	if len(after) != 5 || after[0].ID != before[0].ID || !after[1].Active ||
		after[0].Bounds.Width != .25 || after[1].Bounds.Width != .25 ||
		after[2].ID != before[1].ID || after[2].Bounds != before[1].Bounds {
		t.Fatalf("splitting the top left pane moved its neighbour: %+v", after)
	}
}

func TestTabbedWorkspaceFocusSurvivesReorderingOtherTabs(t *testing.T) {
	for _, mode := range []string{"layout cards", "maximized tabs"} {
		t.Run(mode, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			openWorkspaceTabs(t, state, 0, 1, 2)
			state.Click(hitPaneSplitHorizontal)
			before := state.Panes(nil)
			state.Click(hitWorkspacePaneTabs.At(1))
			if mode == "maximized tabs" {
				state.togglePaneMaximized(0)
				state.reorderWorkspaceFocusTab(state.deck.ActiveWorkspace(), before[3].ID, 2)
				state.togglePaneMaximized(0)
			} else {
				state.Click(hitWorkspaceHeaderLayout)
				state.moveWorkspaceCard(workspaceCardRegion{view: workspaceCardsRuntime, index: 3}, 2)
				state.Click(hitWorkspaceHeaderLayoutDismiss)
			}
			if panes := state.Panes(nil); len(panes) != 4 || panes[2].ID != before[3].ID || panes[3].ID != before[2].ID {
				t.Fatalf("other tabs did not swap: %+v", panes)
			}
			state.Click(hitWorkspacePaneTabs.At(0))
			if panes := state.Panes(nil); !panes[1].Active || panes[1].Bounds.Width != .5 || panes[1].ID != before[1].ID {
				t.Fatalf("lost focus on the right pane: %+v", panes)
			}
		})
	}
}

func TestTabbedWorkspaceFocusFollowsPaneToAnotherWindow(t *testing.T) {
	source := newTestState(t, testOptions(t))
	openWorkspaceTabs(t, source, 0, 1)
	source.Click(hitPaneSplitHorizontal)
	source.Click(hitWorkspacePaneTabs.At(1))
	before := source.Panes(nil)

	// Occupy the original IDs so that every imported pane gets a different ID.
	target := newTestState(t, testOptions(t))
	launchTemporaryWorkspace(t, target, 0, 1, 2)
	payload, ok := source.detachWorkspace(source.deck.ActiveWorkspace())
	if !ok || !target.attachPayload(payload, tabDrop{kind: dropReorder}) {
		t.Fatal("workspace transfer failed")
	}
	if panes := target.Panes(nil); len(panes) != 3 || !panes[2].Active || panes[1].ID == before[1].ID {
		t.Fatalf("transferred workspace: %+v", panes)
	}
	target.Click(hitWorkspacePaneTabs.At(0))
	if panes := target.Panes(nil); !panes[1].Active || panes[1].Bounds.Width != .5 {
		t.Fatalf("transferred tab lost focus on the right pane: %+v", panes)
	}
}

func TestTabbedWorkspaceReorderAcrossSplit(t *testing.T) {
	for _, mode := range []string{"maximized tabs", "layout cards"} {
		t.Run(mode, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			openWorkspaceTabs(t, state, 0, 1)
			state.Click(hitPaneSplitHorizontal)
			if err := state.SetPaneRatio(state.PaneSplits(nil)[0].NodeID, .375); err != nil {
				t.Fatal(err)
			}
			panes := state.Panes(nil)
			left, right, b := panes[0], panes[1], panes[2]
			state.Click(hitWorkspacePaneTabs.At(1))
			if mode == "maximized tabs" {
				state.togglePaneMaximized(0)
				state.reorderWorkspaceFocusTab(state.deck.ActiveWorkspace(), b.ID, 0)
				state.togglePaneMaximized(0)
			} else {
				state.Click(hitWorkspaceHeaderLayout)
				state.moveWorkspaceCard(workspaceCardRegion{view: workspaceCardsRuntime, index: 2}, 0)
				state.Click(hitWorkspaceHeaderLayoutDismiss)
			}
			check := func(s *State) {
				t.Helper()
				if got := s.Panes(nil); len(got) != 3 || got[0].ID != b.ID || !got[0].Active || got[0].Bounds.Width != 1 {
					t.Fatalf("B should be the active standalone tab: %+v", got)
				}
				s.Click(hitWorkspacePaneTabs.At(1))
				if got := s.Panes(nil); got[1].ID != left.ID || got[2].ID != right.ID ||
					got[1].Bounds != left.Bounds || got[2].Bounds != right.Bounds || !got[2].Active {
					t.Fatalf("split tab lost its panes, ratio or focus: %+v", got)
				}
			}
			restored := newTestState(t, options)
			check(state)
			check(restored)
		})
	}
}

func TestTabbedWorkspaceReorderNestedSplitFromChild(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openWorkspaceTabs(t, state, 0, 1)
	state.Click(hitPaneSplitHorizontal)
	state.Click(hitPaneSplitVertical)
	before := state.Panes(nil)
	state.Click(hitWorkspacePaneTabs.At(1))
	state.Click(hitPaneSplitVertical)
	state.togglePaneMaximized(0)
	// Drag a child of A past B. Both tabs have their own dividers and focus.
	state.reorderWorkspaceFocusTab(state.deck.ActiveWorkspace(), before[1].ID, 5)
	state.togglePaneMaximized(0)
	if got := state.Panes(nil); len(got) != 5 || got[0].ID != before[3].ID || !got[1].Active || got[1].Bounds.Height != .5 {
		t.Fatalf("B lost its vertical split or focus: %+v", got)
	}
	state.Click(hitWorkspacePaneTabs.At(1))
	after := state.Panes(nil)
	for i, pane := range before[:3] {
		if got := after[i+2]; got.ID != pane.ID || got.Bounds != pane.Bounds || got.Active != pane.Active {
			t.Fatalf("nested pane %d: got %+v, want %+v", i, got, pane)
		}
	}
}
