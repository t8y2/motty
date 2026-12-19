package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/agent"
)

// targetSelectorHit is the assistant's target selector as a window painted it.
func targetSelectorHit(view *headless.Session) (gfx.Hit, bool) {
	return hitByIDSnapshot(view.Snapshot().Hits, hitAITarget)
}

// targetRowHit is the assistant target list's no-host row as a window painted it.
func targetRowHit(view *headless.Session) (gfx.Hit, bool) {
	return hitByIDSnapshot(view.Snapshot().Hits, hitAITargets.At(0))
}

// The assistant's target selector sits in the message box. A detached assistant
// window is a page of its own: the selector must be painted and hit-tested there,
// inside that box, so clicking it opens the list of hosts. Before the fix the
// workbench window painted it from the detached layout's coordinates, in the
// other window, and this one answered no click on it (#3550).
func TestDetachedAssistantTargetSelectorPaintsAndOpensInItsWindow(t *testing.T) {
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
		view, err := headless.Open(win.config(520, 720, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached assistant: %v", err)
		}
		defer view.Close()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		panel := &state.ai.panel
		chip, ok := targetSelectorHit(view)
		if !ok {
			t.Fatal("the detached assistant paints no target selector")
		}
		if !rectContains(panel.composer, chip.Bounds) {
			t.Fatalf("the target selector is at %v, outside the message box %v", chip.Bounds, panel.composer)
		}
		clickSnapshotHit(t, view, hitAITarget)
		if !panel.targetOpen {
			t.Fatal("clicking the target selector in the detached assistant did not open the host list")
		}
		// A press elsewhere in the window dismisses the list, as the backdrop's
		// hit belongs to this window now that the selector is painted here.
		if err := view.Click(10, 40); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if panel.targetOpen {
			t.Fatal("a press outside the host list left it open in the detached assistant")
		}
		clickSnapshotHit(t, view, hitAITarget)
		none, ok := targetRowHit(view)
		if !ok {
			t.Fatal("the detached assistant paints no row for the no-host choice")
		}
		window := gfx.Rect{Width: 520, Height: 720}
		if !rectContains(window, none.Bounds) {
			t.Fatalf("the host list row is at %v, outside the detached window %v", none.Bounds, window)
		}
		clickSnapshotHit(t, view, hitAITargets.At(0))
		if panel.targetOpen {
			t.Fatal("choosing the no-host row left the host list open in the detached assistant")
		}

		// The workbench window no longer paints the detached panel's selector.
		workbench := openWorkbenchHeadless(t, state)
		if hit, ok := targetSelectorHit(workbench); ok {
			t.Fatalf("the workbench window paints the detached assistant's target selector at %v", hit.Bounds)
		}
	})
}

// A panel docked in the workbench window keeps its selector where it always was:
// inside the message box, and a click there opens the host list.
func TestDockedAssistantTargetSelectorPaintsAndOpens(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setAIMode(agent.ModeAgent)
	state.setAIPanelOpen(true)
	view := openWorkbenchHeadless(t, state)
	panel := &state.ai.panel
	chip, ok := targetSelectorHit(view)
	if !ok {
		t.Fatalf("the docked assistant paints no target selector in the message box %v", panel.composer)
	}
	if !rectContains(panel.composer, chip.Bounds) {
		t.Fatalf("the target selector is at %v, outside the message box %v", chip.Bounds, panel.composer)
	}
	clickSnapshotHit(t, view, hitAITarget)
	if !panel.targetOpen {
		t.Fatal("clicking the target selector in the docked assistant did not open the host list")
	}
	clickSnapshotHit(t, view, hitAITargets.At(0))
	if panel.targetOpen {
		t.Fatal("choosing the no-host row left the host list open in the docked assistant")
	}

	// A window too narrow to dock the panel beside the panes shows it as a
	// drawer: the selector still paints in the box, and a click there still
	// opens the host list from the drawer's own layer.
	if err := view.Resize(800, 600); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if panel.mode != aiPanelDrawer {
		t.Fatalf("the assistant is mode %v in a narrow window, want the drawer", panel.mode)
	}
	chip, ok = targetSelectorHit(view)
	if !ok {
		t.Fatalf("the drawer assistant paints no target selector in the message box %v", panel.composer)
	}
	if !rectContains(panel.composer, chip.Bounds) {
		t.Fatalf("the drawer's target selector is at %v, outside the message box %v", chip.Bounds, panel.composer)
	}
	clickSnapshotHit(t, view, hitAITarget)
	if !panel.targetOpen {
		t.Fatal("clicking the target selector in the drawer assistant did not open the host list")
	}
	clickSnapshotHit(t, view, hitAITargets.At(0))
	if panel.targetOpen {
		t.Fatal("choosing the no-host row left the host list open in the drawer assistant")
	}
}
