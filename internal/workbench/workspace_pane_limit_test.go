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

func TestMovingWorkspaceAboveLoweredLimit(t *testing.T) {
	for _, docking := range []bool{false, true} {
		t.Run(map[bool]string{false: "move", true: "rejected-dock-rolls-back"}[docking], func(t *testing.T) {
			pair := newTwoWindows(t)
			live := liveTab(t, pair.first, pair.firstW, 0)
			liveTab(t, pair.second, pair.secondW, 1)
			id := pair.first.deck.ActiveWorkspace()
			for len(pair.first.deck.Panes(id, nil)) < 4 {
				panes := pair.first.deck.Panes(id, nil)
				if _, err := pair.first.deck.Split(id, panes[0].ID, layoutcore.Vertical); err != nil {
					t.Fatal(err)
				}
			}
			pair.first.setWorkspaceMaxPanes(2)
			pair.second.setWorkspaceMaxPanes(2)
			drop := tabDrop{kind: dropReorder}
			if docking {
				drop.kind = dropDock
			}
			pair.first.moveTabOut(tabDrag{workspace: id, peer: pair.second, drop: drop})
			owner := pair.second
			if docking {
				owner = pair.first
			}
			found := false
			for i := range owner.sessions {
				found = found || owner.sessions[i].conn == Connection(live)
			}
			if !found || live.canceled != 0 {
				t.Fatal("moving the workspace lost its live session")
			}
			if got := len(owner.deck.Panes(owner.deck.ActiveWorkspace(), nil)); got != 4 {
				t.Fatalf("moving the workspace retained %d panes, want 4", got)
			}
		})
	}
}

func TestWorkspacePanesSettingRowStepsAndSaves(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsLayout)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvLayout)))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 8000})
	if _, ok := hitByID(&canvas, hitSettingsWorkspacePanesValue); !ok {
		t.Fatal("the pane ceiling row is not on the Layout page")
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

func TestWorkspacePanesSettingCommitsTypedLimitOnEnter(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsLayout)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvLayout)))
	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 2400})
	clickPaintedHit(t, driver, hitSettingsWorkspacePanesValue)
	if err := driver.Type("4"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if got := state.deck.PaneLimit(); got != 4 {
		t.Fatalf("pane limit after Enter = %d, want 4", got)
	}
	if got := newTestState(t, options).workspacePanes(); got != 4 {
		t.Fatalf("reloaded pane limit = %d, want 4", got)
	}
}
