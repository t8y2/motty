package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

// remoteToolsPinWindow opens the Processes standalone window through the
// remote-tools window path and returns it with the host window that carries
// the pin button.
func remoteToolsPinWindow(t *testing.T, application *app.Application) *remoteToolsWindow {
	t.Helper()
	state, _, fake, _ := liveSession(t)
	server := &remoteServer{}
	fake.runCommand = server.run
	useTestApplication(state, application)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	state.openProcessToolsWindow(source)
	if len(state.remoteWindows) != 1 {
		t.Fatalf("remoteWindows = %d, want 1", len(state.remoteWindows))
	}
	win := state.remoteWindows[0]
	if win.window == nil || win.window.Closed() {
		t.Fatal("the Processes window did not open a standalone content window")
	}
	return win
}

// The Processes/Containers standalone titlebar offers the same pin toggle as
// the other detached module windows. The headless host cannot keep a window
// above others, so one click must come back showing the unpinned level: the
// button reports what the window manager granted, never what it asked for.
func TestRemoteToolsTitlebarOffersPin(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		win := remoteToolsPinWindow(t, application)
		if pinnedContentWindow(win.window) {
			t.Fatal("a fresh Processes window starts pinned")
		}
		view, err := headless.Open(win.config(), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open Processes window: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		pin, ok := detachedHitByID(view, hitRemoteToolsTitlebarPin)
		if !ok || pin.Bounds.Width <= 0 {
			t.Fatal("the Processes titlebar has no pin button")
		}
		if pin.Hint != win.ui.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, win.ui.messages.ModuleWindows.Pin)
		}
		if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if pinnedContentWindow(win.window) {
			t.Fatal("the headless host granted a pin it cannot keep")
		}
		pin, ok = detachedHitByID(view, hitRemoteToolsTitlebarPin)
		if !ok {
			t.Fatal("the pin button disappeared after the click")
		}
		if pin.Hint != win.ui.messages.ModuleWindows.Pin {
			t.Fatalf("the pin button hint after a refused pin = %q, want %q", pin.Hint, win.ui.messages.ModuleWindows.Pin)
		}
	})
}

// A host that can keep the level must let the pin truly toggle: the first
// click pins the window and flips the hint to Unpin, the second unpins it.
func TestRemoteToolsPinTogglesOnACapableHost(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		host.acceptTopmost = true
		win := remoteToolsPinWindow(t, application)
		view, err := headless.Open(win.config(), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open Processes window: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		pin, ok := detachedHitByID(view, hitRemoteToolsTitlebarPin)
		if !ok || pin.Bounds.Width <= 0 {
			t.Fatal("the Processes titlebar has no pin button")
		}
		if pin.Hint != win.ui.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, win.ui.messages.ModuleWindows.Pin)
		}
		if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !pinnedContentWindow(win.window) {
			t.Fatal("a click on a capable host did not pin the Processes window")
		}
		pin, ok = detachedHitByID(view, hitRemoteToolsTitlebarPin)
		if !ok {
			t.Fatal("the pin button disappeared after the first click")
		}
		if pin.Hint != win.ui.messages.ModuleWindows.Unpin {
			t.Fatalf("the pinned pin button hint = %q, want %q", pin.Hint, win.ui.messages.ModuleWindows.Unpin)
		}
		if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if pinnedContentWindow(win.window) {
			t.Fatal("a second click did not unpin the Processes window")
		}
		pin, ok = detachedHitByID(view, hitRemoteToolsTitlebarPin)
		if !ok {
			t.Fatal("the pin button disappeared after the second click")
		}
		if pin.Hint != win.ui.messages.ModuleWindows.Pin {
			t.Fatalf("the unpinned pin button hint = %q, want %q", pin.Hint, win.ui.messages.ModuleWindows.Pin)
		}
	})
}
