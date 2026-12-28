package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestHostFormProtocolResizeAndReducedMotion(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	// Keep the shared details visible so both protocols exceed the sidebar minimum.
	state.editor.detailsOpen = true
	state.editor.setProtocol(protocolTelnet)
	driver := modalEventDriverSize(t, state, 1100, 1200)
	height := func(after time.Duration) float32 {
		t.Helper()
		if err := driver.Advance(after); err != nil {
			t.Fatal(err)
		}
		return state.editor.form.viewport.Height
	}
	telnet := height(time.Second)
	clickPaintedHit(t, driver, hitHostTypeChoice.At(int(connectionSSH)))
	during := height(hostFormMotion.Duration / 3)
	ssh := height(time.Second)
	if !(ssh < during && during < telnet) {
		t.Fatalf("Telnet to SSH snapped: body heights %v -> %v -> %v", telnet, during, ssh)
	}
	clickPaintedHit(t, driver, hitHostTypeChoice.At(int(connectionTelnet)))
	during = height(hostFormMotion.Duration / 3)
	if !(ssh < during && during < telnet) || snapshotHitCount(driver, hitHostFormScrollbar) != 0 {
		t.Fatalf("growing back to Telnet flashed a scrollbar or snapped: %v -> %v -> %v", ssh, during, telnet)
	}
	state.animationsOff = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := height(time.Millisecond); got != telnet {
		t.Fatalf("disabling motion mid-transition left a height of %v, want %v", got, telnet)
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
		return paintedHit(t, driver, hitDialogDetails).Bounds.Y - form.viewport.Y
	}
	closed := position(time.Second)
	clickPaintedHit(t, driver, hitDialogOTPSection)
	opening := position(hostFormMotion.Duration / 3)
	clickPaintedHit(t, driver, hitDialogOTPSection)
	closing := position(hostFormMotion.Duration / 3)
	if !(closed < closing && closing < opening) {
		t.Fatalf("reversing disclosure jumped: details positions %v -> %v -> %v", closed, opening, closing)
	}
	for _, stop := range form.stops[:form.count] {
		switch stop.id {
		case hitDialogOTP, hitDialogOTPScan, hitDialogOTPPaste, hitDialogAppendTOTP:
			t.Fatalf("closed OTP still has a tab stop %v", stop.id)
		}
	}
	if got := position(time.Second); got != closed {
		t.Fatalf("details did not return: got %v, want %v", got, closed)
	}
	state.animationsOff = true
	clickPaintedHit(t, driver, hitDialogOTPSection)
	open := position(time.Millisecond)
	if open <= opening || open != position(time.Second) {
		t.Fatalf("reduced motion did not reveal OTP immediately: position %v, intermediate %v", open, opening)
	}
}

func TestHostFormCollapsedOptionsLeaveTabOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 900)
	advance := func(d time.Duration) {
		t.Helper()
		if err := driver.Advance(d); err != nil {
			t.Fatal(err)
		}
	}
	advance(time.Second)
	form := &state.editor.form
	check := func(want bool) {
		t.Helper()
		for _, id := range []gfx.ID{hitDialogIcon, hitDialogNotes, hitHostColors.At(0), hitDialogEncoding, hitHostProxyConfigure, hitExpectEnable} {
			found := false
			for _, stop := range form.stops[:form.count] {
				if stop.id == id {
					found = true
					break
				}
			}
			if found != want {
				t.Errorf("tab stop %v present=%v, want %v", id, found, want)
			}
		}
	}
	check(false)
	clickPaintedHit(t, driver, hitDialogDetails)
	advance(time.Second)
	clickPaintedHit(t, driver, hitDialogAdvanced)
	advance(time.Second)
	check(true)
	state.editor.notes.Insert("keep this note")
	clickPaintedHit(t, driver, hitDialogAdvanced)
	advance(hostFormMotion.Duration / 3)
	clickPaintedHit(t, driver, hitDialogDetails)
	advance(hostFormMotion.Duration / 3)
	check(false)
	advance(time.Second)
	check(false)
	if state.editor.notes.String() != "keep this note" {
		t.Fatal("closing details discarded the draft")
	}
}
