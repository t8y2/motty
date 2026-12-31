package workbench

import (
	"testing"
	"time"

	"motty/internal/desktop"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func desktopDriver(t *testing.T, state *State) *app.Driver {
	t.Helper()
	// Workers may already be reading options.Invalidate when the driver attaches.
	canvas := &gfx.Canvas{}
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "Remote desktop", Width: 1400, Height: 900,
		Invalidator: state.options.Invalidator,
		WindowMode:  app.WindowCustomTitlebar, TitlebarHeight: TitlebarHeight,
		Paint: state.Paint, OnWake: state.Wake, OnResize: state.Resize,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnPointer: state.Pointer, OnScroll: state.Scroll,
		OnFullscreen: state.SetWindowFullscreen,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			return state.TerminalInput(context)
		},
	}), canvas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	state.SetFullscreenControl(driver.SetFullscreen)
	eventCanvases[state] = canvas
	return driver
}

func repaintDesktopDriver(driver *app.Driver, state *State) error {
	state.options.Invalidator.Invalidate()
	return driver.Pump()
}

func hitByIDInSnapshot(snapshot app.Snapshot, id gfx.ID) (gfx.Hit, bool) {
	for _, hit := range snapshot.Hits {
		if hit.ID == id {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

type measuredDesktop struct {
	*followingDesktop
	rtt     time.Duration
	sampled time.Time
}

func (s *measuredDesktop) NetworkRTT() (time.Duration, time.Time) { return s.rtt, s.sampled }

var _ desktop.LatencySource = (*measuredDesktop)(nil)

// openFullscreenDesktop opens a loopback desktop and enters its fullscreen page.
func openFullscreenDesktop(t *testing.T) (*State, *Session, *app.Driver) {
	t.Helper()
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	driver := desktopDriver(t, state)
	button, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopFullscreen)
	if !ok {
		t.Fatal("no fullscreen button")
	}
	if err := driver.Click(button.Bounds.X+button.Bounds.Width/2, button.Bounds.Y+button.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	return state, session, driver
}

// moveDesktopPointer moves the pointer, paints what follows, as the window
// does between events, and lets a slide of the bar that started finish, so the
// next check reads where the bar settled rather than where it is on the way.
func moveDesktopPointer(t *testing.T, driver *app.Driver, state *State, x, y float32) {
	t.Helper()
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: x, Y: y, Viewport: state.viewport})
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(desktopBarSlideMotion.Duration + time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
}

// unpinDesktopBar clicks the fullscreen bar's pin so the bar auto-hides.
func unpinDesktopBar(t *testing.T, driver *app.Driver, state *State) {
	t.Helper()
	pin, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopBarPin)
	if !ok {
		t.Fatal("no pin in the fullscreen bar")
	}
	if err := driver.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.desktopBar.autoHide {
		t.Fatal("the bar did not unpin")
	}
}

// barShown reports whether the next paint declares the fullscreen bar.
func barShown(t *testing.T, driver *app.Driver) bool {
	t.Helper()
	_, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopBarPin)
	return ok
}

// snapshotHasMenuRow reports whether the painted menu has a row named label.
func snapshotHasMenuRow(snapshot app.Snapshot, label string) bool {
	for _, hit := range snapshot.Hits {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label {
			return true
		}
	}
	return false
}
