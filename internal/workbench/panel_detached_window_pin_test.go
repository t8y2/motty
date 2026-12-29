package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// Every detached module window offers a pin toggle in its titlebar (issue
// #3714). The headless host cannot keep a window above others, so the toggle
// must come back unpinned after a click: the button shows the level the window
// manager granted, never the one it asked for.
func TestDetachedPanelTitlebarOffersPin(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("the assistant panel did not detach")
		}
		win := state.moduleWindows.panels[sidePanelAssistant]
		if win == nil || win.closed {
			t.Fatal("the detached assistant window was not recorded")
		}
		if win.pinned() {
			t.Fatal("a fresh detached window starts pinned")
		}
		view, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached assistant: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}

		pin, ok := detachedHitByID(view, detachedPanelPinIDs[sidePanelAssistant])
		if !ok || pin.Bounds.Width <= 0 {
			t.Fatal("the detached assistant titlebar has no pin button")
		}
		if pin.Hint != state.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Pin)
		}
		if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if win.pinned() {
			t.Fatal("the headless host granted a pin it cannot keep")
		}

		// The pin hit ID belongs to the titlebar's Clicked() handler and must
		// not leak into the panel's own click routing.
		win.click(detachedPanelPinIDs[sidePanelAssistant])
		if win.closed {
			t.Fatal("routing the pin hit to the panel closed the window")
		}
	})
}

// A host that can keep the level must let the pin actually toggle: one click
// reports pinned with the hint flipped to Unpin, and a second click unpins.
func TestDetachedPanelPinTogglesOnACapableHost(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		host.acceptTopmost = true
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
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

		pin, ok := detachedHitByID(view, detachedPanelPinIDs[sidePanelAssistant])
		if !ok || pin.Bounds.Width <= 0 {
			t.Fatal("the detached assistant titlebar has no pin button")
		}
		if pin.Hint != state.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Pin)
		}
		if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !win.pinned() {
			t.Fatal("a click on a capable host did not pin the window")
		}
		pin, ok = detachedHitByID(view, detachedPanelPinIDs[sidePanelAssistant])
		if !ok {
			t.Fatal("the pin button disappeared after the first click")
		}
		if pin.Hint != state.messages.ModuleWindows.Unpin {
			t.Fatalf("the pinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Unpin)
		}
		if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if win.pinned() {
			t.Fatal("a second click did not unpin the window")
		}
		pin, ok = detachedHitByID(view, detachedPanelPinIDs[sidePanelAssistant])
		if !ok {
			t.Fatal("the pin button disappeared after the second click")
		}
		if pin.Hint != state.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Pin)
		}
	})
}

// togglePinned on a host that rejects the level must leave the state alone,
// and a closed window must neither panic nor report a level.
func TestDetachedPanelPinToggleFollowsTheHost(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withModel(t, state)
		if !state.detachSidePanelAt(sidePanelNotes, nil) {
			t.Fatal("the notes panel did not detach")
		}
		win := state.moduleWindows.panels[sidePanelNotes]
		if win == nil || win.closed {
			t.Fatal("the detached notes window was not recorded")
		}
		win.togglePinned()
		if win.pinned() {
			t.Fatal("togglePinned pinned a window whose host rejected the level")
		}

		closed := &detachedPanelWindow{owner: state, panel: sidePanelFiles, closed: true}
		closed.togglePinned()
		if closed.pinned() {
			t.Fatal("a closed detached window reported pinned")
		}
	})
}

// The shared document window (the note editor above) routes its pin through
// titlebarWindow(), which returns the shared window while the manager paints.
// On a capable host one click must pin it and flip the hint to Unpin, and the
// second click must unpin it again.
func TestDocumentWindowPinTogglesOnACapableHost(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		host.acceptTopmost = true
		state, _, _ := newModuleWindowTestState(t, application)
		state.notes.list = append(state.notes.list, savedNote{ID: "n1", Title: "Runbook", Body: "# Steps"})
		state.openNoteWindow("n1")
		doc := state.fileWindows.documents["note:n1"]
		if doc == nil || doc.inMainTab || state.fileWindows.window == nil {
			t.Fatal("the note did not open in a standalone window")
		}
		docWin := host.windows[len(host.windows)-1]
		paint := func() (gfx.Hit, bool) {
			var c gfx.Canvas
			docWin.config.Paint(&c, gfx.Size{Width: 980, Height: 720})
			for _, hit := range c.Hits() {
				if hit.ID == hitDocumentTitlebarPin {
					return hit, true
				}
			}
			return gfx.Hit{}, false
		}
		pin, ok := paint()
		if !ok || pin.Bounds.Width <= 0 {
			t.Fatal("the detached document window has no pin button")
		}
		if pin.Hint != state.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Pin)
		}
		click := func() {
			var c gfx.Canvas
			c.BeginEventPass(hitDocumentTitlebarPin, gfx.ClickInfo{})
			docWin.config.Paint(&c, gfx.Size{Width: 980, Height: 720})
			c.EndEventPass()
			c.RunAfterPaint()
		}
		click()
		if !pinnedContentWindow(state.fileWindows.window) {
			t.Fatal("a click on a capable host did not pin the document window")
		}
		pin, ok = paint()
		if !ok {
			t.Fatal("the pin button disappeared after the first click")
		}
		if pin.Hint != state.messages.ModuleWindows.Unpin {
			t.Fatalf("the pinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Unpin)
		}
		click()
		if pinnedContentWindow(state.fileWindows.window) {
			t.Fatal("a second click did not unpin the document window")
		}
		pin, ok = paint()
		if !ok {
			t.Fatal("the pin button disappeared after the second click")
		}
		if pin.Hint != state.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, state.messages.ModuleWindows.Pin)
		}
	})
}
