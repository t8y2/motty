package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// The bar's hide button drops the top bar and status line at once, saving the
// choice with the host like the tab menu's checkbox; the tab menu brings them
// back while they are hidden.
func TestDesktopBarHidesAndRestoresBars(t *testing.T) {
	state, session, _, _, _ := followState(t, 1, false, gfx.Size{Width: 1400, Height: 900})
	driver := desktopDriver(t, state)
	hitOf(t, driver, hitDesktopHideBars)
	clickDesktopBar(t, driver, state, hitDesktopHideBars)
	if !session.desk.chromeless {
		t.Fatal("the bar's hide button did not hide the bars")
	}
	saved, ok := state.hostByID(session.HostID)
	if !ok || !saved.Chromeless {
		t.Fatalf("saved host Chromeless = %v (found=%v), want true", saved.Chromeless, ok)
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopHideBars); ok {
		t.Fatal("the hidden bar still painted its hide button")
	}
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	state.chooseTabMenu(hitTabMenuHideBars)
	state.tabMenu.open = false
	if session.desk.chromeless {
		t.Fatal("the tab menu did not restore the bars")
	}
	saved, ok = state.hostByID(session.HostID)
	if !ok || saved.Chromeless {
		t.Fatalf("saved host Chromeless = %v (found=%v), want false", saved.Chromeless, ok)
	}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	hitOf(t, driver, hitDesktopHideBars)
}

// A picture-alone view drops the top bar and the status line: hiding the bars
// in the window gives their room to the picture, and fullscreen shows only the
// picture with its floating bar. Declaring the bars as absolute children after
// the picture laid them back on top of it (#4118).
func TestDesktopPictureAloneAndFullscreenKeepBarsOffThePicture(t *testing.T) {
	state, session, _, _, _ := followState(t, 1, false, gfx.Size{Width: 1400, Height: 900})
	driver := desktopDriver(t, state)
	pictureID := hitTerminalList.At(int(session.ID))
	clipboardID := state.paneIdentity(session, hitDesktopClipboard)
	title := session.Title
	if title == "" {
		title = session.Address
	}
	chord := fmt.Sprintf(state.messages.Desktop.StripCaptured, desktopEscapeChord)
	drawnIn := func(snapshot app.Snapshot, text string, top, bottom float32) bool {
		for _, label := range snapshot.Labels {
			if label.Value == text && label.Bounds.Y+label.Bounds.Height > top && label.Bounds.Y < bottom {
				return true
			}
		}
		return false
	}
	checkPictureAlone := func(t *testing.T, top, bottom float32) {
		t.Helper()
		snapshot := driver.Snapshot()
		picture, ok := hitByIDInSnapshot(snapshot, pictureID)
		if !ok {
			t.Fatal("the picture has no hit")
		}
		if picture.Bounds.Y > top+0.5 || picture.Bounds.Y+picture.Bounds.Height < bottom-0.5 {
			t.Fatalf("the picture covers %+v, want all of %v..%v", picture.Bounds, top, bottom)
		}
		for _, id := range []gfx.ID{
			clipboardID,
			state.paneIdentity(session, hitDesktopHideBars),
			state.paneIdentity(session, hitDesktopFit),
		} {
			if hit, ok := hitByIDInSnapshot(snapshot, id); ok {
				t.Fatalf("a bar control %v is still painted at %+v over the picture", id, hit.Bounds)
			}
		}
		if drawnIn(snapshot, title, top, top+infoBarHeight) {
			t.Fatalf("the top bar still draws %q over the picture", title)
		}
		if drawnIn(snapshot, chord, bottom-desktopStripHeight, bottom) {
			t.Fatalf("the status line still draws %q over the picture", chord)
		}
	}
	withBars := hitOf(t, driver, pictureID).Bounds
	top := withBars.Y - infoBarHeight
	bottom := withBars.Y + withBars.Height + desktopStripHeight
	if !drawnIn(driver.Snapshot(), title, top, top+infoBarHeight) {
		t.Fatalf("the window with its bars does not draw %q in the top bar", title)
	}
	hitOf(t, driver, clipboardID)

	clickDesktopBar(t, driver, state, hitDesktopHideBars)
	if !session.desk.chromeless {
		t.Fatal("the hide button did not hide the bars")
	}
	checkPictureAlone(t, top, bottom)

	// Bring the bars back from the tab menu and enter fullscreen.
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	state.chooseTabMenu(hitTabMenuHideBars)
	state.tabMenu.open = false
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	clickDesktopBar(t, driver, state, hitDesktopFullscreen)
	if state.fullscreenDesktop() == nil || !session.desk.fullscreen {
		t.Fatal("the fullscreen control did not enter fullscreen")
	}
	hitOf(t, driver, hitDesktopBarPin)
	checkPictureAlone(t, 0, float32(driver.Snapshot().Height))

	// A picture-alone host keeps only the floating bar in fullscreen as well.
	state.setDesktopChromeless(session, true)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	if !session.desk.chromeless || !session.desk.fullscreen {
		t.Fatalf("chromeless %v, fullscreen %v; want both on", session.desk.chromeless, session.desk.fullscreen)
	}
	hitOf(t, driver, hitDesktopBarPin)
	checkPictureAlone(t, 0, float32(driver.Snapshot().Height))
}
