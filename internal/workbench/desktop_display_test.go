package workbench

import (
	"context"
	"encoding/binary"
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

// switchingDesktop is a desktop whose server names its screens in DisplayInfo2
// and switches between them itself, the way macOS Screen Sharing does.
type switchingDesktop struct {
	*followingDesktop
	screens        []desktop.Screen
	screensVersion uint64
	shown          uint32
	selected       []uint32
	regions        []desktop.Rect
}

func (s *switchingDesktop) Screens() ([]desktop.Screen, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screens, s.screensVersion
}

func (s *switchingDesktop) ShownScreen() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown
}

func (s *switchingDesktop) SelectScreen(id uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selected = append(s.selected, id)
	s.shown = id
	if id == 0 {
		s.width, s.height = 1600, 900
		return nil
	}
	for _, screen := range s.screens {
		if screen.ID == id {
			s.width, s.height = screen.Rect.Width, screen.Rect.Height
			break
		}
	}
	return nil
}

func (s *switchingDesktop) ViewRegion() desktop.Rect { return desktop.Rect{} }

func (s *switchingDesktop) SetViewRegion(rect desktop.Rect) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.regions = append(s.regions, rect)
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

// switchingState opens a VNC host on a desktop that switches screens itself.
func switchingState(t *testing.T, shape func(*switchingDesktop)) (*State, *Session, *switchingDesktop, *app.Driver) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	server := &switchingDesktop{followingDesktop: newFollowingDesktop(1600, 900, false)}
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

// A server that switches screens itself (macOS Screen Sharing) gets the choice
// by display id; it changes the picture's size and saves the choice with the
// host.
func TestDisplayMenuSwitchesAScreenOnTheServer(t *testing.T) {
	state, session, server, driver := switchingState(t, func(server *switchingDesktop) {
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
	selected := append([]uint32(nil), server.selected...)
	regions := append([]desktop.Rect(nil), server.regions...)
	server.mu.Unlock()
	if len(selected) != 1 || selected[0] != 9 || len(regions) != 0 {
		t.Fatalf("selected = %v, regions = %v, want display 9 switched on the server", selected, regions)
	}
	if session.host.DesktopScreen != 9 || !session.host.DesktopRegion.Empty() {
		t.Fatalf("saved display = screen %d region %v", session.host.DesktopScreen, session.host.DesktopRegion)
	}
	if session.desk.width != 600 || session.desk.height != 900 {
		t.Fatalf("picture = %dx%d, want the second screen", session.desk.width, session.desk.height)
	}
	// Back to every display together.
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	clickMenuRow(t, driver, state, m.DisplayAll)
	server.mu.Lock()
	selected = append([]uint32(nil), server.selected...)
	server.mu.Unlock()
	if len(selected) != 2 || selected[1] != 0 || session.host.DesktopScreen != 0 {
		t.Fatalf("selected = %v, saved screen %d, want all displays", selected, session.host.DesktopScreen)
	}
	if session.desk.width != 1600 || session.desk.height != 900 {
		t.Fatalf("picture = %dx%d, want the whole desktop", session.desk.width, session.desk.height)
	}
}

// The saved screen is asked of a server that switches screens once it names
// it, and a screen it stops naming falls back to all of them until it returns.
func TestSyncScreensSelectsTheSavedScreenOnTheServer(t *testing.T) {
	server := &switchingDesktop{followingDesktop: newFollowingDesktop(1600, 900, false)}
	view := &desktopView{session: server, screenID: 9}
	server.screens = []desktop.Screen{
		{ID: 7, Rect: desktop.Rect{Width: 1000, Height: 900}},
		{ID: 9, Rect: desktop.Rect{X: 1000, Width: 600, Height: 900}},
	}
	server.screensVersion = 1
	view.syncScreens()
	server.screens = []desktop.Screen{{ID: 7, Rect: desktop.Rect{Width: 1600, Height: 900}}}
	server.screensVersion = 2
	view.syncScreens()
	server.screens = []desktop.Screen{
		{ID: 7, Rect: desktop.Rect{Width: 1000, Height: 900}},
		{ID: 9, Rect: desktop.Rect{X: 1000, Width: 600, Height: 900}},
	}
	server.screensVersion = 3
	view.syncScreens()
	server.mu.Lock()
	selected := append([]uint32(nil), server.selected...)
	server.mu.Unlock()
	if len(selected) != 3 || selected[0] != 9 || selected[1] != 0 || selected[2] != 9 {
		t.Fatalf("selected = %v, want display 9, all, display 9", selected)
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

// Through the loopback VNC server, drawing a region on a picture whose server
// names no screens shows that region alone and saves it with the host.
func TestDisplayPickOverLoopbackVNC(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	driver := desktopDriver(t, state)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "the picture", func() bool { return session.desk.width == 200 && session.desk.height == 100 })
	m := state.messages.Desktop
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	clickMenuRow(t, driver, state, m.DisplayPick)
	if !session.desk.picking {
		t.Fatal("choosing a region did not start the pick")
	}
	area := state.desktopGeometry(session).area
	origin, scale := session.desk.place(area)
	from := gfx.Point{X: origin.X, Y: origin.Y}
	to := gfx.Point{X: origin.X + 100*scale, Y: origin.Y + 100*scale}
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
	// The drag edge rounds to remote pixels, so the region is the left half
	// give or take a pixel.
	waitUntil(t, state, "the chosen region", func() bool {
		return !session.desk.picking && session.desk.width >= 99 && session.desk.width <= 102 &&
			session.desk.height >= 99 && session.desk.height <= 101
	})
	region := session.host.DesktopRegion
	if region.X != 0 || region.Y != 0 || region.Height < 99 || region.Height > 101 || region.Width < 99 || region.Width > 102 {
		t.Fatalf("saved region = %v, want the left half of the 200x100 picture", region)
	}
}

// Through the loopback server, a Mac that names its displays in DisplayInfo2
// offers them in the bar; choosing the second sends SetDisplay, the picture
// becomes that display's and shows its pixels, and choosing all sends the
// combined picture back.
func TestDisplayMenuOverLoopbackAppleDisplays(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	fixture.displays = []fixtureDisplay{
		{id: 11, width: 100, height: 100, main: true},
		{id: 22, x: 100, width: 100, height: 100},
	}
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	driver := desktopDriver(t, state)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "the displays", func() bool { return len(session.desk.screens) == 2 })
	m := state.messages.Desktop
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	if !snapshotHasMenuRow(driver.Snapshot(), fmt.Sprintf(m.DisplayFmt, 1)) || !snapshotHasMenuRow(driver.Snapshot(), fmt.Sprintf(m.DisplayFmt, 2)) {
		t.Fatal("the displays menu does not list both displays the Mac named")
	}
	clickMenuRow(t, driver, state, fmt.Sprintf(m.DisplayFmt, 2))
	waitUntil(t, state, "the chosen display", func() bool { return session.desk.width == 100 && session.desk.height == 100 })
	waitUntil(t, state, "SetDisplay for display 22", func() bool {
		displays := fixture.gotSetDisplays()
		return len(displays) == 1 && displays[0][0] == 0x0d && displays[0][1] == 0 && binary.BigEndian.Uint32(displays[0][4:]) == 22
	})
	// The chosen display's picture: the right half of the combined one, blue 100.
	waitUntil(t, state, "the chosen display's picture", func() bool {
		pix, width, height := session.desk.session.Snapshot(nil)
		return width == 100 && height == 100 && len(pix) >= 4 && pix[0] == 100
	})
	if session.host.DesktopScreen != 22 || !session.host.DesktopRegion.Empty() {
		t.Fatalf("saved display = screen %d region %v", session.host.DesktopScreen, session.host.DesktopRegion)
	}
	// The whole desktop is one click away again.
	clickDesktopBar(t, driver, state, hitDesktopDisplay)
	clickMenuRow(t, driver, state, m.DisplayAll)
	waitUntil(t, state, "every display together", func() bool { return session.desk.width == 200 && session.desk.height == 100 })
	waitUntil(t, state, "SetDisplay for every display", func() bool {
		displays := fixture.gotSetDisplays()
		return len(displays) == 2 && displays[1][1] == 1
	})
	waitUntil(t, state, "every display's picture", func() bool {
		pix, width, height := session.desk.session.Snapshot(nil)
		return width == 200 && height == 100 && len(pix) >= 101*4 && pix[0] == 200 && pix[100*4] == 100
	})
	if session.host.DesktopScreen != 0 {
		t.Fatalf("saved display = screen %d, want all displays", session.host.DesktopScreen)
	}
}
