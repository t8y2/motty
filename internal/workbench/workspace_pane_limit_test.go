package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

func TestWorkspacePaneLimitSettingAppliesToTheDeck(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if got := state.workspacePanes(); got != layoutcore.DefaultMaxPanes {
		t.Fatalf("default limit = %d, want %d", got, layoutcore.DefaultMaxPanes)
	}
	if !state.setWorkspaceMaxPanes(4) {
		t.Fatal("the default was already four")
	}
	if got := state.deck.PaneLimit(); got != 4 {
		t.Fatalf("deck limit = %d, want 4", got)
	}
	if saved := state.snapshot(); saved.WorkspaceMaxPanes != 4 {
		t.Fatalf("saved limit = %d, want 4", saved.WorkspaceMaxPanes)
	}
	if state.setWorkspaceMaxPanes(4) {
		t.Fatal("setting the same limit reported a change")
	}
}

// A workspace that already holds more panes than a lowered setting keeps them:
// the setting refuses additions, it does not evict what is open.
func TestLoweringTheLimitKeepsOpenPanes(t *testing.T) {
	state := newTestState(t, testOptions(t))
	grown := state.deck
	if _, _, err := grown.Create("kept"); err != nil {
		t.Fatal(err)
	}
	for {
		panes := grown.Panes(grown.ActiveWorkspace(), nil)
		if len(panes) >= 5 {
			break
		}
		if _, err := grown.Split(grown.ActiveWorkspace(), panes[len(panes)-1].ID, layoutcore.Vertical); err != nil {
			t.Fatal(err)
		}
	}
	state.deck = grown
	state.setWorkspaceMaxPanes(2)
	if err := state.deck.Validate(); err != nil {
		t.Fatalf("a lowered setting invalidated the open deck: %v", err)
	}
	panes := state.deck.Panes(state.deck.ActiveWorkspace(), nil)
	if _, err := state.deck.Split(state.deck.ActiveWorkspace(), panes[len(panes)-1].ID, layoutcore.Vertical); err == nil {
		t.Fatal("a workspace over the lowered limit still split")
	}
}

func TestWorkspacePanesSettingRowStepsAndSaves(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 8000})
	if _, ok := hitByID(&canvas, hitSettingsWorkspacePanesValue); !ok {
		t.Fatal("the pane ceiling row is not on the General page")
	}
	if _, ok := hitByID(&canvas, hitSettingsWorkspacePanesPlus); !ok {
		t.Fatal("the pane ceiling row has no + button")
	}
	state.Click(hitSettingsWorkspacePanesPlus)
	if got := state.workspacePanes(); got != layoutcore.DefaultMaxPanes+1 {
		t.Fatalf("limit = %d, want %d", got, layoutcore.DefaultMaxPanes+1)
	}
	if saved := state.snapshot(); saved.WorkspaceMaxPanes != layoutcore.DefaultMaxPanes+1 {
		t.Fatalf("saved limit = %d", saved.WorkspaceMaxPanes)
	}
}
