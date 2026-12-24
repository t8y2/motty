package workbench

import (
	"testing"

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
