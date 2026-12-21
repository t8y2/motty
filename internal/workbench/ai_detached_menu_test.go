package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/agent"
	"motty/internal/ai/risk"
)

// In the detached assistant window the chip menus are declared by that
// window's own page. Pressing one of their rows must reach that page's click
// handler, not be taken for a press outside the workbench page and swallowed
// while the menu holds the pointer: before the fix the menu stayed open and
// the detached window stopped responding to the pointer.
func TestDetachedAssistantScopeMenuClickClosesAndApplies(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
		state.setAIMode(agent.ModeAgent)
		state.setAIPanelOpen(true)
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("the assistant panel did not detach")
		}
		win := state.moduleWindows.panels[sidePanelAssistant]
		if win == nil || win.closed {
			t.Fatal("the detached assistant window was not recorded")
		}
		view, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached assistant: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}

		var chip gfx.Hit
		foundChip := false
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == hitAIAutoScope && hit.Bounds.Width > 0 {
				chip, foundChip = hit, true
				break
			}
		}
		if !foundChip {
			t.Fatal("the detached assistant has no approval scope chip")
		}
		if err := view.Click(chip.Bounds.X+chip.Bounds.Width/2, chip.Bounds.Y+chip.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.autoMenu {
			t.Fatal("clicking the chip did not open the approval scope menu")
		}

		row, ok := snapshotMenuHit(view, state.aiScopeName(risk.Medium))
		if !ok {
			t.Fatal("the approval scope menu has no medium row")
		}
		if err := view.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if state.ai.panel.autoMenu {
			t.Fatal("the menu stayed open after choosing a scope in the detached assistant")
		}
		if got := state.aiAutoUpTo(); got != risk.Medium {
			t.Fatalf("scope is %v after choosing medium in the detached assistant, want %v", got, risk.Medium)
		}
	})
}
