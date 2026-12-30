package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestHostFormSidebarKeepsDialogInPlace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 1200)
	advance := func(d time.Duration) {
		t.Helper()
		if err := driver.Advance(d); err != nil {
			t.Fatal(err)
		}
	}
	advance(time.Second)
	form := &state.editor.form
	view := form.viewport
	submit := paintedHit(t, driver, hitDialogSubmit).Bounds
	for _, kind := range []hostConnectionType{connectionRDP, connectionSSH} {
		clickPaintedHit(t, driver, hitHostTypeChoice.At(int(kind)))
		for _, d := range []time.Duration{hostFormMotion.Duration / 3, time.Second} {
			advance(d)
			if form.viewport != view || paintedHit(t, driver, hitDialogSubmit).Bounds != submit {
				t.Fatalf("switch to %v moved the dialog: viewport %v, want %v", kind, form.viewport, view)
			}
		}
		if state.editor.connectionType() != kind || form.offset != 0 {
			t.Fatalf("switch to %v left type %v at offset %v", kind, state.editor.connectionType(), form.offset)
		}
		if kind == connectionRDP {
			if err := driver.Scroll(gfx.ScrollEvent{X: view.X + 20, Y: view.Y + 20, DeltaY: view.Height, Precise: true}); err != nil {
				t.Fatal(err)
			}
			advance(time.Second)
			if form.offset <= 0 || form.viewport != view {
				t.Fatalf("RDP did not scroll inside the form: offset %v, viewport %v", form.offset, form.viewport)
			}
		}
	}
	if err := driver.Resize(1100, 520); err != nil {
		t.Fatal(err)
	}
	advance(time.Second)
	if form.viewport.Height >= view.Height {
		t.Fatal("the split dialog did not shrink with the window")
	}
}

func TestHostFormCompactResizeAndReducedMotion(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 720, 1200)
	height := func(after time.Duration) float32 {
		t.Helper()
		if err := driver.Advance(after); err != nil {
			t.Fatal(err)
		}
		return state.editor.form.viewport.Height
	}
	closed := height(time.Second)
	clickPaintedHit(t, driver, hitDialogDetails)
	during := height(hostFormMotion.Duration / 3)
	if snapshotHitCount(driver, hitHostFormScrollbar) != 0 {
		t.Fatal("growing the compact form flashed a scrollbar")
	}
	open := height(time.Second)
	if !(closed < during && during < open) {
		t.Fatalf("opening details snapped: body heights %v -> %v -> %v", closed, during, open)
	}
	clickPaintedHit(t, driver, hitDialogDetails)
	during = height(hostFormMotion.Duration / 3)
	if !(closed < during && during < open) {
		t.Fatalf("closing details snapped: body heights %v -> %v -> %v", open, during, closed)
	}
	state.animationsOff = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := height(time.Millisecond); got != closed {
		t.Fatalf("disabling motion mid-transition left a height of %v, want %v", got, closed)
	}
}

func TestHostFormDisclosureReversesWithoutLeavingHiddenTabStops(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 1200)
	form := &state.editor.form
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
	scrollHostFormToControl(t, state, hitDialogAdvanced)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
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
