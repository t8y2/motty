package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func openTwoWorkspaceTabs(t *testing.T, state *State) {
	t.Helper()
	launchTemporaryWorkspace(t, state, 0, 1)
	state.Resize(gfx.Size{Width: 1400, Height: 900})
	state.Click(hitWorkspaceHeaderLayout)
	state.Click(hitWorkspaceHeaderPresets.At(5))
	state.Click(hitWorkspaceHeaderLayoutDismiss)
	state.ActivatePane(state.Panes(nil)[0].SessionID)
}

func TestTabbedWorkspaceSplitStaysInSelectedTab(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openTwoWorkspaceTabs(t, state)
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
	openTwoWorkspaceTabs(t, state)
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
	if got := restored.PaneSplits(nil); len(got) != 2 || got[0].Ratio != .375 || got[1].Bounds != (FractionBounds{X: .375, Width: .625, Height: 1}) {
		t.Fatalf("restored first tab: %+v", got)
	}
}

func TestTabbedWorkspaceCloseKeepsFocusInsideTab(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openTwoWorkspaceTabs(t, state)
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

func TestTabbedWorkspaceTemplateKeepsSplitWithRepeatedSSHHost(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openTwoWorkspaceTabs(t, state)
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
	openTwoWorkspaceTabs(t, state)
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
	openTwoWorkspaceTabs(t, state)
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
