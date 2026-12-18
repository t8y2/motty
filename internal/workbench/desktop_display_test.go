package workbench

import (
	"context"
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/desktop"
)

// screenDesktop is a desktop whose server names screens and shows the region
// it is asked for, the way the VNC session does.
type screenDesktop struct {
	*followingDesktop
	screens        []desktop.Screen
	screensVersion uint64
	region         desktop.Rect
	regions        []desktop.Rect
}

func (s *screenDesktop) Screens() ([]desktop.Screen, uint64) { return s.screens, s.screensVersion }

func (s *screenDesktop) ViewRegion() desktop.Rect { return s.region }

func (s *screenDesktop) SetViewRegion(rect desktop.Rect) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.regions = append(s.regions, rect)
	s.region = rect
	view := rect
	if view.Empty() {
		view = desktop.Rect{Width: 1600, Height: 900}
	}
	s.width, s.height = view.Width, view.Height
	return nil
}

// displayState opens a VNC host on a desktop the test shapes.
func displayState(t *testing.T, shape func(*screenDesktop)) (*State, *Session, *screenDesktop, *app.Driver) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	server := &screenDesktop{followingDesktop: newFollowingDesktop(1600, 900, false)}
	shape(server)
	state.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return server, nil }
	driver := desktopDriver(t, state)
	addStreamHost(state, Host{Label: "Desk", Address: "127.0.0.1", Protocol: protocolVNC, Port: 5900})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width > 0 })
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	return state, session, server, driver
}

func clickDesktopBar(t *testing.T, driver *app.Driver, state *State, id gfx.ID) {
	t.Helper()
	hit, ok := hitByIDInSnapshot(driver.Snapshot(), id)
	if !ok {
		t.Fatalf("no %v in the desktop bar", id)
	}
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
}

func clickMenuRow(t *testing.T, driver *app.Driver, state *State, label string) {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label {
			if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := repaintDesktopDriver(driver, state); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no menu row %q", label)
}

// A server that names two screens offers them in the bar's displays menu; the
// choice shows that screen and is saved with the host.
func TestDisplayMenuChoosesAScreenTheServerNamed(t *testing.T) {
	state, session, server, driver := displayState(t, func(server *screenDesktop) {
		server.screens = []desktop.Screen{
			{ID: 7, Rect: desktop.Rect{Width: 1000, Height: 900}},
			{ID: 9, Rect: desktop.Rect{X: 1000, Width: 600, Height: 900}},
		}
		server.screensVersion = 1
	})
	m := state.messages.Desktop
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	if !snapshotHasMenuRow(driver.Snapshot(), m.DisplayAll) || !snapshotHasMenuRow(driver.Snapshot(), fmt.Sprintf(m.DisplayFmt, 1)) || !snapshotHasMenuRow(driver.Snapshot(), fmt.Sprintf(m.DisplayFmt, 2)) {
		t.Fatal("the displays menu does not list the whole desktop and both screens")
	}
	clickMenuRow(t, driver, state, fmt.Sprintf(m.DisplayFmt, 2))
	server.mu.Lock()
	regions := append([]desktop.Rect(nil), server.regions...)
	server.mu.Unlock()
	if len(regions) != 1 || regions[0] != server.screens[1].Rect {
		t.Fatalf("regions asked for = %v, want the second screen", regions)
	}
	if session.host.DesktopScreen != 9 || session.host.DesktopRegion != (desktop.Rect{}) {
		t.Fatalf("saved display = screen %d region %v", session.host.DesktopScreen, session.host.DesktopRegion)
	}
	// The choice is saved with the host and read back.
	for _, host := range state.hosts {
		if host.Protocol != protocolVNC {
			continue
		}
		if host.DesktopScreen != 9 {
			t.Fatalf("saved host screen = %d, want 9", host.DesktopScreen)
		}
		if restored := host; !restored.applyTransport(restored.transport()) || restored.DesktopScreen != 9 || !restored.DesktopRegion.Empty() {
			t.Fatalf("restored host display = %d %v", restored.DesktopScreen, restored.DesktopRegion)
		}
	}
	// The whole desktop is one click away again.
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	clickMenuRow(t, driver, state, m.DisplayAll)
	if session.host.DesktopScreen != 0 || !session.host.DesktopRegion.Empty() {
		t.Fatalf("saved display after showing all = %d %v", session.host.DesktopScreen, session.host.DesktopRegion)
	}
	if session.desk.width != 1600 || session.desk.height != 900 {
		t.Fatalf("picture = %dx%d, want the whole desktop", session.desk.width, session.desk.height)
	}
}

// A server that names no screens draws every display into its picture; the
// user draws the region that is one display on the picture, and it is saved.
func TestDisplayPickDrawsTheRegionToShow(t *testing.T) {
	state, session, server, driver := displayState(t, func(*screenDesktop) {})
	m := state.messages.Desktop
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	if snapshotHasMenuRow(driver.Snapshot(), fmt.Sprintf(m.DisplayFmt, 1)) {
		t.Fatal("a server that names no screens must not be given named screens")
	}
	clickMenuRow(t, driver, state, m.DisplayPick)
	if !session.desk.picking {
		t.Fatal("choosing a region did not start the pick")
	}
	area := state.desktopGeometry(session).area
	origin, scale := session.desk.place(area)
	shown := gfx.Rect{X: origin.X, Y: origin.Y, Width: float32(session.desk.width) * scale, Height: float32(session.desk.height) * scale}
	// Drag over the left half of the picture.
	from := gfx.Point{X: shown.X, Y: shown.Y}
	to := gfx.Point{X: shown.X + shown.Width/2, Y: shown.Y + shown.Height}
	target := hitTerminalList.At(int(session.ID))
	for _, event := range []gfx.PointerEvent{
		{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: from.X, Y: from.Y, Viewport: state.viewport, Target: target},
		{Kind: gfx.PointerMove, X: to.X, Y: to.Y, Viewport: state.viewport, Target: target},
		{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: to.X, Y: to.Y, Viewport: state.viewport, Target: target},
	} {
		state.Pointer(event)
		if err := repaintDesktopDriver(driver, state); err != nil {
			t.Fatal(err)
		}
	}
	if session.desk.picking {
		t.Fatal("the pick did not end with the drag")
	}
	server.mu.Lock()
	regions := append([]desktop.Rect(nil), server.regions...)
	server.mu.Unlock()
	if len(regions) != 1 {
		t.Fatalf("regions asked for = %v, want one", regions)
	}
	region := regions[0]
	// The picture is 1600x900: the left half is x 0..800, all of the height, give
	// or take the pixel the edge rounds to.
	if region.X != 0 || region.Y != 0 || region.Height != 900 || region.Width < 798 || region.Width > 802 {
		t.Fatalf("region = %v, want the left half of the 1600x900 picture", region)
	}
	if session.host.DesktopScreen != 0 || session.host.DesktopRegion != region {
		t.Fatalf("saved display = screen %d region %v, want %v", session.host.DesktopScreen, session.host.DesktopRegion, region)
	}
}

// A cancelled pick leaves the region that was shown before it.
func TestDisplayPickEscapeKeepsThePreviousRegion(t *testing.T) {
	state, session, server, driver := displayState(t, func(*screenDesktop) {})
	if err := server.SetViewRegion(desktop.Rect{X: 100, Y: 50, Width: 400, Height: 300}); err != nil {
		t.Fatal(err)
	}
	session.desk.present()
	m := state.messages.Desktop
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	clickMenuRow(t, driver, state, m.DisplayPick)
	if !session.desk.picking {
		t.Fatal("choosing a region did not start the pick")
	}
	if region := server.ViewRegion(); !region.Empty() {
		t.Fatalf("the pick starts on the whole desktop, not %v", region)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitTerminalList.At(int(session.ID))})
	if session.desk.picking {
		t.Fatal("Escape did not end the pick")
	}
	if region := server.ViewRegion(); region != (desktop.Rect{X: 100, Y: 50, Width: 400, Height: 300}) {
		t.Fatalf("region after Escape = %v, want the one shown before", region)
	}
	if session.host.DesktopRegion != (desktop.Rect{}) {
		t.Fatalf("a cancelled pick saved %v", session.host.DesktopRegion)
	}
}

// Through the loopback VNC server, a server that describes two screens is
// offered them in the bar; choosing the second shows that screen's pixels, asks
// the server for that half alone and sends the pointer where the screen is on
// the remote desktop.
func TestDisplayMenuOverLoopbackVNC(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	fixture.screens = [][4]int{{0, 0, 100, 100}, {100, 0, 100, 100}}
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	driver := desktopDriver(t, state)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "the screens", func() bool { return len(session.desk.screens) == 2 })
	m := state.messages.Desktop
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	clickMenuRow(t, driver, state, fmt.Sprintf(m.DisplayFmt, 2))
	waitUntil(t, state, "the screen's picture", func() bool { return session.desk.width == 100 && session.desk.height == 100 })
	// The picture is the right half of the desktop: blue 100, not 200.
	pix, width, height := session.desk.session.Snapshot(nil)
	if width != 100 || height != 100 || pix[0] != 100 {
		t.Fatalf("picture = %dx%d, first pixel %v", width, height, pix[:3])
	}
	// The server is asked for that half alone.
	waitUntil(t, state, "the request for the screen", func() bool {
		for _, request := range fixture.gotRequests() {
			if !request.incremental && request == (updateRequest{false, 100, 0, 100, 100}) {
				return true
			}
		}
		return false
	})
	// The pointer at the picture's (10, 20) is at the desktop's (110, 20).
	target := hitTerminalList.At(int(session.ID))
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 0, Y: 0, Viewport: state.viewport, Target: target})
	// Send a click at a known point of the picture.
	area := state.desktopGeometry(session).area
	origin, scale := session.desk.place(area)
	point := gfx.Point{X: origin.X + 10.5*scale, Y: origin.Y + 20.5*scale}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: point.X, Y: point.Y, Viewport: state.viewport, Target: target})
	waitUntil(t, state, "the pointer on the remote desktop", func() bool {
		for _, message := range fixture.got() {
			if len(message) == 6 && message[0] == 5 && message[1]&1 != 0 {
				return message[2] == 0 && message[3] == 110 && message[4] == 0 && message[5] == 20
			}
		}
		return false
	})
}
