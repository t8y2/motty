package workbench

import (
	"testing"
	"time"
)

func TestHostFormProtocolResizeAndReducedMotion(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 1200)
	height := func(after time.Duration) float32 {
		t.Helper()
		if err := driver.Advance(after); err != nil {
			t.Fatal(err)
		}
		return state.editor.form.viewport.Height
	}
	ssh := height(time.Second)
	clickPaintedHit(t, driver, hitHostTypeChoice.At(int(connectionTelnet)))
	during := height(hostFormMotion.Duration / 3)
	telnet := height(time.Second)
	if !(telnet < during && during < ssh) {
		t.Fatalf("SSH to Telnet snapped: body heights %v -> %v -> %v", ssh, during, telnet)
	}
	clickPaintedHit(t, driver, hitHostTypeChoice.At(int(connectionSSH)))
	during = height(hostFormMotion.Duration / 3)
	if !(telnet < during && during < ssh) || snapshotHitCount(driver, hitHostFormScrollbar) != 0 {
		t.Fatalf("growing back to SSH flashed a scrollbar or snapped: %v -> %v -> %v", telnet, during, ssh)
	}
	state.animationsOff = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := height(time.Millisecond); got != ssh {
		t.Fatalf("disabling motion mid-transition left a height of %v, want %v", got, ssh)
	}
}

func TestHostFormDisclosureReversesWithoutLeavingHiddenTabStops(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 1200)
	form := &state.editor.form
	// The dialog itself is moving. Measure the following row relative to the
	// form to distinguish the disclosure from moving the entire dialog.
	position := func(after time.Duration) float32 {
		t.Helper()
		if err := driver.Advance(after); err != nil {
			t.Fatal(err)
		}
		return paintedHit(t, driver, hitDialogGroup).Bounds.Y - form.viewport.Y
	}
	closed := position(time.Second)
	clickPaintedHit(t, driver, hitDialogOTPSection)
	opening := position(hostFormMotion.Duration / 3)
	clickPaintedHit(t, driver, hitDialogOTPSection)
	closing := position(hostFormMotion.Duration / 3)
	if !(closed < closing && closing < opening) {
		t.Fatalf("reversing disclosure jumped: group positions %v -> %v -> %v", closed, opening, closing)
	}
	for _, stop := range form.stops[:form.count] {
		switch stop.id {
		case hitDialogOTP, hitDialogOTPScan, hitDialogOTPPaste, hitDialogAppendTOTP:
			t.Fatalf("closed OTP still has a tab stop %v", stop.id)
		}
	}
	if got := position(time.Second); got != closed {
		t.Fatalf("group did not return: got %v, want %v", got, closed)
	}
	state.animationsOff = true
	clickPaintedHit(t, driver, hitDialogOTPSection)
	open := position(time.Millisecond)
	if open <= opening || open != position(time.Second) {
		t.Fatalf("reduced motion did not reveal OTP immediately: position %v, intermediate %v", open, opening)
	}
}
