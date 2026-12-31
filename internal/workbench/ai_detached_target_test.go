package workbench

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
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

// A detached assistant can be narrow, 520 by 720 here. The target selector
// keeps its own chip inside the message box rather than stretching over it, and
// its hit area lies wholly in the window so a click there opens the host list:
// the same paint path #3550 fixed, at the size where the composer is smallest.
func TestDetachedAssistantTargetSelectorInNarrowWindow(t *testing.T) {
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
		size := gfx.Size{Width: 520, Height: 720}
		view, err := headless.Open(win.config(520, 720, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached assistant: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		composer := state.ai.panel.composer
		trigger, ok := detachedHitByID(view, hitAITarget)
		if !ok || trigger.Bounds.Width <= 0 {
			t.Fatal("the narrow detached assistant has no target selector")
		}
		if !rectContains(composer, trigger.Bounds) {
			t.Fatalf("the target selector is at %v, outside the message box %v", trigger.Bounds, composer)
		}
		if window := (gfx.Rect{Width: size.Width, Height: size.Height}); !rectContains(window, trigger.Bounds) {
			t.Fatalf("the target selector is at %v, outside the narrow window %v", trigger.Bounds, size)
		}
		if trigger.Bounds.Width >= composer.Width {
			t.Fatalf("the target selector spans the narrow message box: %v in %v", trigger.Bounds, composer)
		}
		if err := view.Click(trigger.Bounds.X+trigger.Bounds.Width/2, trigger.Bounds.Y+trigger.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.targetOpen {
			t.Fatal("clicking the narrow window's target selector did not open its list")
		}
		row, ok := detachedHitByID(view, hitAITargets.At(1))
		if !ok || row.Bounds.Width <= 0 {
			t.Fatal("the narrow window's target list has no alpha row")
		}
		if window := (gfx.Rect{Width: size.Width, Height: size.Height}); !rectContains(window, row.Bounds) {
			t.Fatalf("the alpha row is at %v, outside the narrow window %v", row.Bounds, size)
		}
		if err := view.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !containsSessionID(state.aiSelectedIDs(), 1) {
			t.Fatalf("clicking alpha in the narrow window selected %v", state.aiSelectedIDs())
		}
	})
}

// The host list of a detached assistant opens on that window, so a press
// elsewhere in the window dismisses it and leaves the window itself alone, with
// its selector ready to open the list again. Before #3550 the backdrop belonged
// to the main window while the selector was painted there instead.
func TestDetachedAssistantTargetListClosesOnPressOutside(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
		addReadyTargetSession(t, state, 1, "alpha", "10.0.0.1")
		state.setAIPanelOpen(true)
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("the assistant panel did not detach")
		}
		win := state.moduleWindows.panels[sidePanelAssistant]
		if win == nil || win.closed {
			t.Fatal("the detached assistant window was not recorded")
		}
		size := gfx.Size{Width: 520, Height: 720}
		view, err := headless.Open(win.config(520, 720, nil), nil, headless.Options{Scale: 1})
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
		if err := view.Click(trigger.Bounds.X+trigger.Bounds.Width/2, trigger.Bounds.Y+trigger.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.targetOpen {
			t.Fatal("clicking the target selector did not open its list")
		}
		if _, ok := detachedHitByID(view, hitAITargets.At(1)); !ok {
			t.Fatal("the open target list has no alpha row")
		}
		before, beforeSelected := state.aiTarget().ID, state.aiSelectedIDs()
		// Press the message history, away from the list and the selector.
		if err := view.Click(size.Width/2, 120); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if state.ai.panel.targetOpen {
			t.Fatal("a press outside the host list left it open in the detached assistant")
		}
		if win.closed {
			t.Fatal("a press outside the host list closed the detached window")
		}
		if got := state.aiTarget().ID; got != before {
			t.Fatalf("a press outside the host list changed target %q to %q", before, got)
		}
		if got := state.aiSelectedIDs(); !slices.Equal(got, beforeSelected) {
			t.Fatalf("a press outside the host list changed the selection %v to %v", beforeSelected, got)
		}
		again, ok := detachedHitByID(view, hitAITarget)
		if !ok || again.Bounds.Width <= 0 {
			t.Fatal("the target selector left the detached window after the list closed")
		}
		if err := view.Click(again.Bounds.X+again.Bounds.Width/2, again.Bounds.Y+again.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.targetOpen {
			t.Fatal("the target selector did not open the list again after the press outside")
		}
	})
}

// A workbench window narrower than the dock threshold shows the assistant as a
// drawer. Its selector stays in the drawer's message box, and a click there
// opens the host list above the drawer's own layer, where the rows are reachable
// and choosing one selects it.
func TestAITargetSelectorInNarrowWindowDrawer(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withModel(t, state)
	addReadyTargetSession(t, state, 2, "alpha", "10.0.0.1")
	state.setAIPanelOpen(true)
	view := openWorkbenchHeadless(t, state)
	if err := view.Resize(800, 600); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	panel := &state.ai.panel
	if panel.mode != aiPanelDrawer {
		t.Fatalf("the assistant is mode %v in a narrow window, want the drawer", panel.mode)
	}
	trigger, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAITarget)
	if !ok || trigger.Bounds.Width <= 0 {
		t.Fatal("the drawer assistant has no target selector")
	}
	if !rectContains(panel.composer, trigger.Bounds) {
		t.Fatalf("the drawer's target selector is at %v, outside the message box %v", trigger.Bounds, panel.composer)
	}
	window := gfx.Rect{Width: 800, Height: 600}
	if !rectContains(window, trigger.Bounds) {
		t.Fatalf("the drawer's target selector is at %v, outside the window %v", trigger.Bounds, window)
	}
	clickSnapshotHit(t, view, hitAITarget)
	if !panel.targetOpen {
		t.Fatal("clicking the drawer's target selector did not open its list")
	}
	none, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAITargets.At(0))
	if !ok || none.Bounds.Width <= 0 {
		t.Fatal("the drawer's target list has no none row")
	}
	if !rectContains(window, none.Bounds) {
		t.Fatalf("the none row is at %v, outside the drawer's window %v", none.Bounds, window)
	}
	clickSnapshotHit(t, view, hitAITargets.At(0))
	if panel.targetOpen {
		t.Fatal("choosing none left the drawer's host list open")
	}
	clickSnapshotHit(t, view, hitAITarget)
	row, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAITargets.At(2))
	if !ok || row.Bounds.Width <= 0 {
		t.Fatal("the drawer's target list has no alpha row")
	}
	if !rectContains(window, row.Bounds) {
		t.Fatalf("the alpha row is at %v, outside the drawer's window %v", row.Bounds, window)
	}
	clickSnapshotHit(t, view, hitAITargets.At(2))
	if !containsSessionID(state.aiSelectedIDs(), 2) {
		t.Fatalf("clicking alpha in the drawer's list selected %v", state.aiSelectedIDs())
	}
}

func addReadyTargetSession(t *testing.T, state *State, id uint32, title, address string) {
	t.Helper()
	_, added := addConnectedTestSession(t, state, id, title, address)
	added.term = newTerminal(80, 24)
	added.term.shell = &fakeShell{}
	added.term.live = true
}

// addSessionWithoutTab adds a ready session the deck does not show, for tests
// that bind it to a pane themselves.
func addSessionWithoutTab(t *testing.T, state *State, id uint32, title, address string) {
	t.Helper()
	host := Host{ID: id, Label: title, Address: address, User: "root", Port: 22}
	state.hosts = append(state.hosts, host)
	session := Session{
		ID:      id,
		HostID:  id,
		Title:   title,
		Address: address,
		host:    host,
		phase:   sshconn.PhaseConnected,
		term:    newTerminal(80, 24),
	}
	session.term.shell = &fakeShell{}
	session.term.live = true
	state.sessions = append(state.sessions, session)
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

// A split tab's row in the target list names the whole workspace, and a long
// name is elided by the row. The row's hint carries the full text so hovering
// it shows a tooltip instead of a truncated label (issue #4504).
func TestAITargetWorkspaceRowHintKeepsFullLabel(t *testing.T) {
	state := newTestState(t, Options{OpenContentWindow: func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }})
	withModel(t, state)
	ws, _ := addConnectedTestSession(t, state, 1, "alpha", "10.0.0.1")
	if session, ok := state.sessionByIDPointer(1); !ok {
		t.Fatal("the first session is missing")
	} else {
		session.term = newTerminal(80, 24)
		session.term.shell = &fakeShell{}
		session.term.live = true
	}
	pane, ok := state.deck.Pane(ws, state.deck.ActivePane(ws))
	if !ok || pane.SessionID == 0 {
		t.Fatal("the first session's pane is missing")
	}
	second, err := state.deck.Split(ws, pane.ID, layoutcore.Horizontal)
	if err != nil {
		t.Fatalf("deck.Split: %v", err)
	}
	addSessionWithoutTab(t, state, 2, "beta", "10.0.0.2")
	if err := state.deck.Bind(ws, second, layoutcore.SessionID(2)); err != nil {
		t.Fatalf("deck.Bind: %v", err)
	}
	if session, ok := state.sessionByIDPointer(2); !ok || session.term == nil {
		t.Fatal("the second session is missing")
	}
	state.setAIPanelOpen(true)
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	options := state.aiTargetOptions()
	label, number := "", ""
	for _, tab := range state.workspaceTabs {
		if tab.ID == ws {
			label = state.tabLabel(tab)
			number = state.workspaceTabNumber(tab.ID, state.visualWorkspaceTabs())
		}
	}
	want := numberedAITarget(number, fmt.Sprintf(state.messages.AIPanel.TargetGroupFmt, label, 2))
	found := false
	for _, option := range options {
		if _, ok := option.ID.In(hitAITargetTabs); ok {
			found = true
			if option.Label != want {
				t.Fatalf("workspace row label = %q, want %q", option.Label, want)
			}
			if option.Hint == "" {
				t.Fatal("the workspace row has no hint for the hover tooltip")
			}
			if option.Hint != want {
				t.Fatalf("workspace row hint = %q, want %q", option.Hint, want)
			}
		}
	}
	if !found {
		t.Fatal("the target list has no workspace row for the split tab")
	}
}
