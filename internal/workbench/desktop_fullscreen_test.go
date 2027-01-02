package workbench

import (
	"errors"
	"slices"
	"testing"
	"time"

	"motty/internal/desktop"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func desktopDriver(t *testing.T, state *State) *app.Driver {
	t.Helper()
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	canvas := &gfx.Canvas{}
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "Remote desktop", Width: 1400, Height: 900,
		Invalidator: &invalidator,
		WindowMode:  app.WindowCustomTitlebar, TitlebarHeight: TitlebarHeight,
		Paint: state.Paint, OnWake: state.Wake, OnResize: state.Resize,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnPointer: state.Pointer, OnScroll: state.Scroll,
		OnFullscreen: state.SetWindowFullscreen,
		OnMinimize:   state.SetWindowMinimized,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			return state.TerminalInput(context)
		},
	}), canvas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	state.SetFullscreenControl(driver.SetFullscreen)
	state.SetMinimizeControl(func() error { return driver.SetMinimized(true) })
	eventCanvases[state] = canvas
	return driver
}

func repaintDesktopDriver(driver *app.Driver, state *State) error {
	state.options.Invalidate()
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
	return openFullscreenVNC(t, startVNCFixture(t, "secret"))
}

func openFullscreenVNC(t *testing.T, fixture *vncFixture) (*State, *Session, *app.Driver) {
	t.Helper()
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
	settleDesktopBar(t, driver, state)
}

func settleDesktopBar(t *testing.T, driver *app.Driver, state *State) {
	t.Helper()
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

func TestDesktopFullscreenMinimizeLayout(t *testing.T) {
	state, session, driver := openFullscreenDesktop(t)
	barID := state.paneIdentity(session, hitDesktopBarDrag)
	bar := hitOf(t, driver, barID).Bounds
	switcher := hitOf(t, driver, hitPaneSwitchConnectionList.At(int(session.ID))).Bounds
	button := hitOf(t, driver, hitDesktopBarMinimize)
	dock := hitOf(t, driver, hitDesktopBarDock).Bounds
	if button.Label != state.messages.LabelWindowMinimize {
		t.Fatalf("minimize label = %q, want %q", button.Label, state.messages.LabelWindowMinimize)
	}
	b := button.Bounds
	if b.Width != barToolSize || b.Height != barToolSize || b.X < bar.X || b.Y < bar.Y ||
		b.X+b.Width > bar.X+bar.Width || b.Y+b.Height > bar.Y+bar.Height {
		t.Fatalf("minimize button %+v should be a %v square inside %+v", b, barToolSize, bar)
	}
	if switcher.X+switcher.Width+barToolGap != b.X || b.X+b.Width+barToolGap != dock.X {
		t.Fatalf("unexpected spacing between switch %+v, minimize %+v and dock %+v", switcher, b, dock)
	}
	if gap := bar.X + bar.Width - (dock.X + dock.Width); gap != 4 {
		t.Fatalf("right padding with minimize = %v, want 4", gap)
	}

	state.SetMinimizeControl(nil)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopBarMinimize); ok {
		t.Fatal("minimize button painted without window support")
	}
	compact := hitOf(t, driver, barID).Bounds
	if diff := bar.Width - compact.Width; diff != barToolSize+barToolGap {
		t.Fatalf("bar shrank by %v, want %v", diff, barToolSize+barToolGap)
	}
	dock = hitOf(t, driver, hitDesktopBarDock).Bounds
	if gap := compact.X + compact.Width - (dock.X + dock.Width); gap != 4 {
		t.Fatalf("right padding without minimize = %v, want 4", gap)
	}
}

func TestDesktopFullscreenMinimizeAndRestore(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session, driver := openFullscreenVNC(t, fixture)
	picture := hitTerminalList.At(int(session.ID))
	state.Key(gfx.KeyEvent{Target: picture, Key: gfx.KeyControlLeft})
	waitUntil(t, state, "remote Ctrl down", func() bool {
		return slices.Contains(keySyms(fixture.got()), "down ffe3")
	})
	unpinDesktopBar(t, driver, state)
	moveDesktopPointer(t, driver, state, 700, 450)
	if barShown(t, driver) {
		t.Fatal("unpinned bar did not retract")
	}
	marker := state.desktopBar.marker
	moveDesktopPointer(t, driver, state, marker.X+marker.Width/2, marker.Y+marker.Height/2)
	if len(session.desk.held) == 0 {
		t.Fatal("Ctrl was released before minimizing")
	}
	clickDesktopBar(t, driver, state, hitDesktopBarMinimize)
	if !driver.Minimized() || !state.WindowMinimized() || !driver.Fullscreen() || !session.desk.fullscreen {
		t.Fatalf("minimized = %t/%t, fullscreen = %t/%t", driver.Minimized(), state.WindowMinimized(), driver.Fullscreen(), session.desk.fullscreen)
	}
	if session.desk.dockMenu || state.desktopBar.over {
		t.Fatal("minimizing left the dock menu or bar hover active")
	}
	waitUntil(t, state, "remote Ctrl up", func() bool {
		return slices.Contains(keySyms(fixture.got()), "up ffe3")
	})
	if err := driver.SetMinimized(false); err != nil {
		t.Fatal(err)
	}
	settleDesktopBar(t, driver, state)
	if driver.Minimized() || state.WindowMinimized() || !driver.Fullscreen() || !session.desk.fullscreen {
		t.Fatal("restore did not return to the fullscreen desktop")
	}
	if !state.desktopBar.autoHide || barShown(t, driver) || state.desktopBar.marker != marker {
		t.Fatal("restored bar did not retract behind its marker")
	}
	if got := driver.Snapshot().Focused; got != picture {
		t.Fatalf("restored focus = %v, want desktop %v", got, picture)
	}
}

func TestDesktopFullscreenMinimizeClosesDockMenu(t *testing.T) {
	state, session, driver := openFullscreenDesktop(t)
	clickDesktopBar(t, driver, state, hitDesktopBarDock)
	if !session.desk.dockMenu {
		t.Fatal("dock menu did not open")
	}
	// Viva consumes outside presses to dismiss menus. Dispatch the action
	// directly to check that minimize itself closes an open menu.
	state.Click(hitOf(t, driver, hitDesktopBarMinimize).ID)
	if !driver.Minimized() || session.desk.dockMenu {
		t.Fatal("minimize did not close the dock menu")
	}
}

func TestDesktopFullscreenMinimizeFocusKeepsBarShown(t *testing.T) {
	state, session, driver := openFullscreenDesktop(t)
	clickDesktopBar(t, driver, state, hitDesktopCapture)
	unpinDesktopBar(t, driver, state)
	for remaining := len(driver.Snapshot().Hits); remaining > 0 && driver.Snapshot().Focused != hitDesktopBarMinimize; remaining-- {
		if err := driver.Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
	}
	moveDesktopPointer(t, driver, state, 700, 450)
	if !session.desk.released || state.desktopBar.over || eventCanvases[state].FocusVisible() != hitDesktopBarMinimize || !barShown(t, driver) {
		t.Fatal("keyboard focus on minimize did not keep the unpinned bar visible")
	}
}

func TestDesktopFullscreenMinimizeFailure(t *testing.T) {
	state, session, driver := openFullscreenDesktop(t)
	failure := errors.New("window could not minimize")
	state.SetMinimizeControl(func() error { return failure })
	clickDesktopBar(t, driver, state, hitDesktopBarMinimize)
	if driver.Minimized() || state.WindowMinimized() || !driver.Fullscreen() || !session.desk.fullscreen {
		t.Fatal("failed minimize changed the fullscreen window state")
	}
	notices := state.fileNotices.items
	if len(notices) != 1 || notices[0].kind != components.ToastError ||
		notices[0].title != state.messages.LabelWindowMinimize || notices[0].detail != failure.Error() {
		t.Fatalf("minimize failure notices = %+v", notices)
	}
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
