package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// The target selector in the detached assistant must be painted and hit-tested
// by that window's own canvas. Before the fix the detached window never painted
// it, while the main window painted it from the detached composer's local
// coordinates: the chip appeared at the wrong place in the main window and the
// detached window could not click it (issue #3550).
func TestDetachedAssistantTargetSelectorLivesInItsWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
		addReadyTargetSession(t, state, 1, "alpha", "10.0.0.1")
		addReadyTargetSession(t, state, 2, "beta", "10.0.0.2")
		state.setAIPanelOpen(true)
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("the assistant panel did not detach")
		}
		win := state.moduleWindows.panels[sidePanelAssistant]
		if win == nil || win.closed {
			t.Fatal("the detached assistant window was not recorded")
		}
		size := gfx.Size{Width: 480, Height: 760}
		view, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached assistant: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}

		trigger, ok := detachedHitByID(view, hitAITarget)
		if !ok || trigger.Bounds.Width <= 0 {
			t.Fatal("the detached assistant has no target selector")
		}
		if trigger.Bounds.X < 0 || trigger.Bounds.Y < 0 ||
			trigger.Bounds.X+trigger.Bounds.Width > size.Width || trigger.Bounds.Y+trigger.Bounds.Height > size.Height {
			t.Fatalf("the target selector lies outside the detached window: %+v", trigger.Bounds)
		}
		if err := view.Click(trigger.Bounds.X+trigger.Bounds.Width/2, trigger.Bounds.Y+trigger.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.targetOpen {
			t.Fatal("clicking the target selector did not open its list")
		}

		row, ok := detachedHitByID(view, hitAITargets.At(1))
		if !ok || row.Bounds.Width <= 0 {
			t.Fatal("the target list has no alpha row in the detached assistant")
		}
		if err := view.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !containsSessionID(state.aiSelectedIDs(), 1) {
			t.Fatalf("clicking alpha in the target list selected %v", state.aiSelectedIDs())
		}

		none, ok := detachedHitByID(view, hitAITargets.At(0))
		if !ok || none.Bounds.Width <= 0 {
			t.Fatal("the target list has no none row in the detached assistant")
		}
		if err := view.Click(none.Bounds.X+none.Bounds.Width/2, none.Bounds.Y+none.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if state.ai.panel.targetOpen {
			t.Fatal("choosing none did not close the target list")
		}
		if got := state.aiTarget().ID; got != "" {
			t.Fatalf("target is %q after choosing none, want none", got)
		}

		var main gfx.Canvas
		state.Paint(&main, gfx.Size{Width: 1400, Height: 900})
		if _, painted := hitByID(&main, hitAITarget); painted {
			t.Fatal("the main window painted the detached assistant's target selector")
		}
	})
}

// TestMainWindowTargetSelectorPaintsInMainWindow keeps the main window's
// selector working through the same paint path: it is painted on the main
// canvas when the assistant is docked there.
func TestMainWindowTargetSelectorPaintsInMainWindow(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
		addReadyTargetSession(t, state, 1, "alpha", "10.0.0.1")
		state.setAIPanelOpen(true)
		// Open and dock back once so the application has its window for the
		// remote-window fixture, leaving the assistant docked in the main window.
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("the assistant panel did not detach")
		}
		state.dockDetachedPanelWindow(state.moduleWindows.panels[sidePanelAssistant], nil)
		size := gfx.Size{Width: 1400, Height: 900}
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		trigger, ok := hitByID(&canvas, hitAITarget)
		if !ok || trigger.Bounds.Width <= 0 {
			t.Fatal("the main window has no target selector")
		}
		canvas.BeginEventPass(trigger.ID, gfx.ClickInfo{})
		state.Paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		if !state.ai.panel.targetOpen {
			t.Fatal("clicking the main window's target selector did not open its list")
		}
	})
}

func addReadyTargetSession(t *testing.T, state *State, id uint32, title, address string) {
	t.Helper()
	_, added := addConnectedTestSession(t, state, id, title, address)
	added.term = newTerminal(80, 24)
	added.term.shell = &fakeShell{}
	added.term.live = true
}

func detachedHitByID(view *headless.Session, id gfx.ID) (gfx.Hit, bool) {
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func containsSessionID(ids []uint32, id uint32) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}
