package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestRDPFullscreenDisplaySurvivesSaveAndTargetsOneMonitor(t *testing.T) {
	state, session, server, driver := monitorsState(t, false, 16)
	displays := driver.Monitors()
	displays[0].ID, displays[1].ID = "primary", "side"
	if err := driver.SetMonitors(displays); err != nil {
		t.Fatal(err)
	}
	state.SetFullscreenMonitorControl(driver.SetFullscreenOnMonitor)
	host := session.host
	host.FullscreenMonitor = displays[1].ID
	saved := savedHostFromHost(host)
	restored := session.host
	if !restored.applyTransport(saved.savedTransport) {
		t.Fatal("saved RDP transport could not be restored")
	}
	if sameSavedHost(saved, savedHostFromHost(session.host)) {
		t.Fatal("changing the fullscreen monitor did not mark the host for persistence")
	}
	session.host = restored
	session.autoFullscreen = true

	previous := driver.Frame()
	state.enterAutoFullscreen()
	settleDesktop(t, state, driver)
	display := displays[1]
	want := gfx.Rect{X: float32(display.X) / display.Scale, Y: float32(display.Y) / display.Scale,
		Width: float32(display.Width) / display.Scale, Height: float32(display.Height) / display.Scale}
	if frame := driver.Frame(); !driver.Fullscreen() || frame != want {
		t.Fatalf("fullscreen=%t, frame=%v, want %v", driver.Fullscreen(), frame, want)
	}
	if session.desk.span != nil || len(server.lastLayout()) != 0 {
		t.Fatal("a single-display fullscreen requested a multimonitor desktop")
	}
	state.toggleDesktopFullscreen(session)
	if frame := driver.Frame(); driver.Fullscreen() || frame != previous || session.autoFullscreen {
		t.Fatalf("exiting fullscreen: fullscreen=%t, frame=%v, want %v", driver.Fullscreen(), frame, previous)
	}

	if err := driver.SetMonitors(displays[:1]); err != nil {
		t.Fatal(err)
	}
	state.toggleDesktopFullscreen(session)
	if !driver.Fullscreen() || state.status != state.messages.Desktop.FullscreenDisplayUnavailable {
		t.Fatalf("missing display did not fall back to fullscreen with a notice: %q", state.status)
	}
	if session.host.FullscreenMonitor != display.ID {
		t.Fatal("fallback cleared the saved display preference")
	}
}
