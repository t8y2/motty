package workbench

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// monitorDesktop is a server that takes several monitors, as an RDP server
// with a display control channel does.
type monitorDesktop struct {
	*followingDesktop
	max     int
	mu      sync.Mutex
	layouts [][]desktop.Monitor
}

func (s *monitorDesktop) MaxMonitors() int { return s.max }

func (s *monitorDesktop) ResizeMonitors(monitors []desktop.Monitor) error {
	right, bottom := 0, 0
	for _, monitor := range monitors {
		right, bottom = max(right, monitor.X+monitor.Width), max(bottom, monitor.Y+monitor.Height)
	}
	s.mu.Lock()
	s.layouts = append(s.layouts, append([]desktop.Monitor(nil), monitors...))
	s.mu.Unlock()
	s.followingDesktop.mu.Lock()
	s.followingDesktop.width, s.followingDesktop.height = right, bottom
	s.followingDesktop.mu.Unlock()
	return nil
}

func (s *monitorDesktop) lastLayout() []desktop.Monitor {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.layouts) == 0 {
		return nil
	}
	return s.layouts[len(s.layouts)-1]
}

var _ desktop.MonitorResizer = (*monitorDesktop)(nil)

// monitorsState is an RDP desktop in a window whose computer has two monitors
// side by side, the second left of the primary one.
func monitorsState(t *testing.T, allMonitors bool, accepts int) (*State, *Session, *monitorDesktop, *app.Driver) {
	t.Helper()
	host := Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP,
		DesktopScale: desktopScaleStandard, AllMonitors: allMonitors}
	state, session, server, _, _ := followStateOf(t, 1, true, gfx.Size{Width: 1400, Height: 900}, host)
	remote := &monitorDesktop{followingDesktop: server, max: accepts}
	session.desk.session, session.desk.resizer = remote, remote
	driver := desktopDriver(t, state)
	state.SetMonitorControl(func() ([]app.Monitor, error) { return driver.Monitors(), nil }, driver.SetFullscreenAllMonitors)
	scale := driver.Monitors()[0].Scale
	if err := driver.SetMonitors([]app.Monitor{
		{Width: 1920, Height: 1080, Scale: scale, Primary: true},
		{X: -1280, Y: 56, Width: 1280, Height: 1024, Scale: scale},
	}); err != nil {
		t.Fatal(err)
	}
	return state, session, remote, driver
}

func settleDesktop(t *testing.T, state *State, driver *app.Driver) {
	t.Helper()
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(desktopResizeDelay + time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

// A host that uses all monitors goes fullscreen over every one of them, and the
// server is given those monitors, not one picture: they touch, the primary is
// at the origin, and together they are the window's pixels.
func TestRDPAllMonitorsFullscreenGivesTheServerEveryMonitor(t *testing.T) {
	state, session, server, driver := monitorsState(t, true, 16)
	state.toggleDesktopFullscreen(session)
	settleDesktop(t, state, driver)

	layout := server.lastLayout()
	if len(layout) != 2 {
		t.Fatalf("the server was given %d monitors, want 2: %+v", len(layout), layout)
	}
	primary, other := layout[0], layout[1]
	if !primary.Primary || primary.X != 0 || primary.Y != 0 || other.Primary {
		t.Fatalf("primary monitor: %+v", layout)
	}
	if other.X+other.Width != primary.X {
		t.Fatalf("the monitor left of the primary does not touch it: %+v", layout)
	}
	// One factor maps this computer's pixels to the remote's, so monitors keep
	// their proportions: each is the size of its display, scaled alike.
	displays := driver.Monitors()
	for index, monitor := range layout {
		ratio := float64(monitor.Width) / float64(displays[index].Width)
		first := float64(layout[0].Width) / float64(displays[0].Width)
		if math.Abs(ratio-first) > 0.01 || monitor.Height <= 0 {
			t.Fatalf("monitor %d is %+v of display %+v: scaled unlike the primary", index, monitor, displays[index])
		}
	}
	if !session.desk.fullscreen || session.desk.span == nil {
		t.Fatal("the desktop does not know its fullscreen window covers monitors")
	}

	// Leaving asks for the pane's one desktop again, even when it has the
	// size the monitors made.
	before := len(server.followingDesktop.asked())
	state.toggleDesktopFullscreen(session)
	settleDesktop(t, state, driver)
	if session.desk.span != nil || session.desk.spanSent {
		t.Fatalf("leaving fullscreen kept the monitor layout: span=%v sent=%v", session.desk.span, session.desk.spanSent)
	}
	if got := server.followingDesktop.asked(); len(got) != before+1 {
		t.Fatalf("leaving fullscreen did not ask for the pane's desktop: %v", got)
	}
}

// Without the switch, or when the server takes fewer monitors than there are,
// the desktop is fullscreen on one monitor and one picture of it.
func TestRDPFullscreenStaysOnOneMonitorUnlessAllMonitorsCanBeUsed(t *testing.T) {
	for name, fixture := range map[string]struct {
		allMonitors bool
		accepts     int
		warn        bool
	}{
		"switch off":       {false, 16, false},
		"server takes one": {true, 1, true},
		"channel not open": {true, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			state, session, server, driver := monitorsState(t, fixture.allMonitors, fixture.accepts)
			state.status = ""
			state.toggleDesktopFullscreen(session)
			settleDesktop(t, state, driver)
			if !driver.Fullscreen() || session.desk.span != nil || len(server.layouts) != 0 {
				t.Fatalf("fullscreen=%v span=%v layouts=%v", driver.Fullscreen(), session.desk.span, server.layouts)
			}
			wantStatus := ""
			if fixture.warn {
				wantStatus = state.messages.Desktop.AllMonitorsUnavailable
			}
			if state.status != wantStatus {
				t.Fatalf("status = %q, want %q", state.status, wantStatus)
			}
			one := driver.Monitors()[0]
			if frame := driver.Frame(); float32(one.Width)/one.Scale != frame.Width && frame.Width >= float32(one.Width+1280)/one.Scale {
				t.Fatalf("the window covers more than one monitor: %+v", frame)
			}
		})
	}
}

// A window that cannot span, as a Wayland compositor's, still goes fullscreen.
func TestRDPAllMonitorsFallsBackWhenTheWindowCannotSpan(t *testing.T) {
	state, session, server, driver := monitorsState(t, true, 16)
	state.SetMonitorControl(func() ([]app.Monitor, error) { return driver.Monitors(), nil },
		func(bool) error { return app.ErrUnsupported })
	state.status = ""
	state.toggleDesktopFullscreen(session)
	settleDesktop(t, state, driver)
	if !driver.Fullscreen() || session.desk.span != nil || len(server.layouts) != 0 {
		t.Fatalf("fullscreen=%v span=%v layouts=%v", driver.Fullscreen(), session.desk.span, server.layouts)
	}
	if state.status != state.messages.Desktop.AllMonitorsUnavailable {
		t.Fatalf("a window that cannot span said nothing: status = %q", state.status)
	}
}

// The switch says how to make it work when fullscreen cannot cover every
// monitor, before the user tries it.
func TestRDPAllMonitorsSwitchExplainsWhenAndWhereItApplies(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	size := gfx.Size{Width: 900, Height: 1400}
	paintAt(state, size)
	scrollHostFormToControl(t, state, hitDialogAllMonitors)
	canvas, texts := paintAt(state, size)
	if !contains(texts, state.messages.Desktop.AllMonitors) {
		t.Fatalf("the switch was not painted: %q", texts)
	}
	help, ok := hitByID(canvas, hitDialogAllMonitorsHelp)
	if !ok || help.Hint != state.messages.Desktop.AllMonitorsNote {
		t.Fatalf("help = %+v, ok=%v, want the all-monitors note", help, ok)
	}
}
