package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The keyboard switch names who has the keyboard in words on a bar with room,
// as the bar's other tools do, and compacts to its icon only on a narrow bar.
func TestDesktopKeyboardSwitchNamesItsOwner(t *testing.T) {
	state, session, _, _, _ := followState(t, 1, false, gfx.Size{Width: 1400, Height: 900})
	driver := desktopDriver(t, state)
	m := state.messages.Desktop
	switchID := hitPaneSwitchConnectionList.At(int(session.ID))
	capture := hitOf(t, driver, hitDesktopCapture)
	if got := capture.Label; got != m.CaptureOwnerDesktop {
		t.Fatalf("captured switch label = %q, want %q", got, m.CaptureOwnerDesktop)
	}
	if got := capture.Hint; got != fmt.Sprintf(m.TipCapture, desktopEscapeChord) {
		t.Fatalf("captured switch hint = %q, want %q", got, fmt.Sprintf(m.TipCapture, desktopEscapeChord))
	}
	if capture.Bounds.Width <= barToolSize {
		t.Fatalf("named switch width = %v, want wider than the %v icon", capture.Bounds.Width, barToolSize)
	}
	neighbor := hitOf(t, driver, switchID)
	if capture.Bounds.X+capture.Bounds.Width > neighbor.Bounds.X {
		t.Fatalf("switch %+v overlaps the connection switch %+v", capture.Bounds, neighbor.Bounds)
	}

	clickDesktopBar(t, driver, state, hitDesktopCapture)
	if !session.desk.released {
		t.Fatal("the switch did not keep the keyboard in Motty")
	}
	capture = hitOf(t, driver, hitDesktopCapture)
	if got := capture.Label; got != m.CaptureOwnerMotty {
		t.Fatalf("released switch label = %q, want %q", got, m.CaptureOwnerMotty)
	}
	if got := capture.Hint; got != fmt.Sprintf(m.TipRelease, desktopEscapeChord) {
		t.Fatalf("released switch hint = %q, want %q", got, fmt.Sprintf(m.TipRelease, desktopEscapeChord))
	}
	neighbor = hitOf(t, driver, switchID)
	if capture.Bounds.X+capture.Bounds.Width > neighbor.Bounds.X {
		t.Fatalf("released switch %+v overlaps the connection switch %+v", capture.Bounds, neighbor.Bounds)
	}

	clickDesktopBar(t, driver, state, hitDesktopCapture)
	if session.desk.released {
		t.Fatal("the switch did not send the keyboard back to the desktop")
	}
	capture = hitOf(t, driver, hitDesktopCapture)
	if got := capture.Label; got != m.CaptureOwnerDesktop {
		t.Fatalf("switch label after sending the keyboard back = %q, want %q", got, m.CaptureOwnerDesktop)
	}
}

func TestDesktopKeyboardSwitchCompactsOnNarrowBar(t *testing.T) {
	state, session, _, _, _ := followState(t, 1, false, gfx.Size{Width: 1400, Height: 900})
	driver := desktopDriver(t, state)
	if err := driver.Resize(899, 900); err != nil {
		t.Fatal(err)
	}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	m := state.messages.Desktop
	capture := hitOf(t, driver, hitDesktopCapture)
	if capture.Bounds.Width != barToolSize || capture.Bounds.Height != barToolSize {
		t.Fatalf("narrow bar switch bounds = %+v, want %v square", capture.Bounds, barToolSize)
	}
	if got := capture.Label; got != fmt.Sprintf(m.TipCapture, desktopEscapeChord) {
		t.Fatalf("narrow bar switch label = %q, want %q", got, fmt.Sprintf(m.TipCapture, desktopEscapeChord))
	}
	clickDesktopBar(t, driver, state, hitDesktopCapture)
	if !session.desk.released {
		t.Fatal("the compact switch did not keep the keyboard in Motty")
	}
	capture = hitOf(t, driver, hitDesktopCapture)
	if got := capture.Label; got != fmt.Sprintf(m.TipRelease, desktopEscapeChord) {
		t.Fatalf("narrow released switch label = %q, want %q", got, fmt.Sprintf(m.TipRelease, desktopEscapeChord))
	}
}

// The fullscreen bar lays its controls out by hand, so its reserved width and
// its neighbours have to take the named switch's room into account.
func TestDesktopKeyboardSwitchGivesFullscreenBarItsRoom(t *testing.T) {
	state, session, driver := openFullscreenDesktop(t)
	clickDesktopBar(t, driver, state, hitDesktopCapture)
	capture := hitOf(t, driver, hitDesktopCapture)
	if got, want := capture.Label, state.messages.Desktop.CaptureOwnerMotty; got != want {
		t.Fatalf("fullscreen switch label = %q, want %q", got, want)
	}
	if capture.Bounds.Width <= barToolSize {
		t.Fatalf("named fullscreen switch width = %v, want wider than the %v icon", capture.Bounds.Width, barToolSize)
	}
	bar := hitOf(t, driver, state.paneIdentity(session, hitDesktopBarDrag))
	if capture.Bounds.X < bar.Bounds.X || capture.Bounds.X+capture.Bounds.Width > bar.Bounds.X+bar.Bounds.Width {
		t.Fatalf("switch %+v lies outside its bar %+v", capture.Bounds, bar.Bounds)
	}
	switchButton := hitOf(t, driver, hitPaneSwitchConnectionList.At(int(session.ID)))
	dock := hitOf(t, driver, hitDesktopBarDock)
	if capture.Bounds.X+capture.Bounds.Width > switchButton.Bounds.X {
		t.Fatalf("switch %+v overlaps the connection switch %+v", capture.Bounds, switchButton.Bounds)
	}
	if switchButton.Bounds.X+switchButton.Bounds.Width > dock.Bounds.X {
		t.Fatalf("connection switch %+v overlaps the dock button %+v", switchButton.Bounds, dock.Bounds)
	}
}
