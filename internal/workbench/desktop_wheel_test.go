package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// vncWheelDesktop opens a loopback VNC desktop whose server is macOS Screen
// Sharing when apple is set (it describes its displays in DisplayInfo2), and
// returns the point over the picture to scroll at.
func vncWheelDesktop(t *testing.T, apple bool) (*State, *Session, *app.Driver, *vncFixture, gfx.Point) {
	t.Helper()
	fixture := startVNCFixture(t, "secret")
	if apple {
		fixture.displays = []fixtureDisplay{{id: 11, width: 200, height: 100, main: true}}
	}
	state, session := vncState(t, fixture)
	connectDesktop(t, state, session, "secret")
	driver := desktopDriver(t, state)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	if apple {
		waitUntil(t, state, "the displays", func() bool { return len(session.desk.screens) == 1 })
	}
	picture := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	at := gfx.Point{X: picture.Bounds.X + picture.Bounds.Width/2, Y: picture.Bounds.Y + picture.Bounds.Height/2}
	return state, session, driver, fixture, at
}

// wheelMessages counts the wheel notches the fixture received as presses of
// the wheel up and down buttons, and every pointer message it got.
func wheelMessages(messages [][]byte) (up, down, pointer int) {
	for _, message := range messages {
		if len(message) != 6 || message[0] != 5 {
			continue
		}
		pointer++
		if message[1]&16 != 0 {
			down++
		}
		if message[1]&8 != 0 {
			up++
		}
	}
	return up, down, pointer
}

// macOS Screen Sharing scrolls one point per wheel notch, so the workbench
// sends a notch per logical pixel of a trackpad gesture, while a classic wheel
// notch still moves the desktopWheelStep pixels it moves on other servers.
func TestAppleScreenSharingWheelSendsNotchesPerPixel(t *testing.T) {
	state, _, driver, fixture, at := vncWheelDesktop(t, true)
	if err := driver.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: 60, Precise: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "60 wheel-down notches", func() bool {
		up, down, pointer := wheelMessages(fixture.got())
		return up == 0 && down == 60 && pointer == 120
	})
	// A classic wheel notch arrives as a fraction of a line; it is floored to
	// desktopWheelStep logical pixels, which is that many notches here.
	if err := driver.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: 10}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "the classic wheel's 40 notches", func() bool {
		up, down, pointer := wheelMessages(fixture.got())
		return up == 0 && down == 100 && pointer == 200
	})
}

// A server that scrolls lines per notch keeps the old conversion: desktopWheelStep
// logical pixels per notch, with a classic wheel notch floored to one.
func TestStandardVNCWheelKeepsNotchStep(t *testing.T) {
	state, _, driver, fixture, at := vncWheelDesktop(t, false)
	if err := driver.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: 10}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "one wheel-down notch for a classic wheel", func() bool {
		up, down, pointer := wheelMessages(fixture.got())
		return up == 0 && down == 1 && pointer == 2
	})
	if err := driver.Scroll(gfx.ScrollEvent{X: at.X, Y: at.Y, DeltaY: 60, Precise: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "one more notch for 60 precise pixels", func() bool {
		up, down, pointer := wheelMessages(fixture.got())
		return up == 0 && down == 2 && pointer == 4
	})
}
