package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// The real page and event driver cross between a desktop and an ordinary
// native text field. The recorder observes the desktop input boundary only;
// native Linux IME routing is exercised in Viva with a real input daemon.
func TestDesktopIMEFocusRoundTrip(t *testing.T) {
	state, remote, session, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	click := func(id gfx.ID) {
		t.Helper()
		hit := hitOf(t, driver, id)
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	click(hitNotesPanel)
	desktopID := hitTerminalList.At(int(session.ID))
	assertDesktop := func() {
		t.Helper()
		click(desktopID)
		input := state.TerminalInput(app.TextInputContext{ID: desktopID, Terminal: true})
		if input == nil || !input.DisableIME || !input.KeyReleases {
			t.Fatal("desktop did not request raw input without a local IME")
		}
		remote.takeKeys()
		if err := driver.KeyDown(gfx.KeyUnknown, "n"); err != nil {
			t.Fatal(err)
		}
		if err := driver.KeyUp(gfx.KeyUnknown, "n"); err != nil {
			t.Fatal(err)
		}
		keys := remote.takeKeys()
		if len(keys) != 2 || !keys[0].Down || keys[1].Down {
			t.Fatalf("desktop press/release=%+v", keys)
		}
	}
	assertDesktop()
	click(hitNoteSearch)
	if state.TerminalInput(app.TextInputContext{ID: hitNoteSearch}) != nil {
		t.Fatal("desktop input policy leaked to an ordinary field")
	}
	remote.takeKeys()
	if err := driver.Type("你好"); err != nil {
		t.Fatal(err)
	}
	if keys := remote.takeKeys(); len(keys) != 0 {
		t.Fatalf("local field sent keys to the desktop: %+v", keys)
	}
	if driver.Snapshot().Focused != hitNoteSearch || driver.Snapshot().Editor == nil {
		t.Fatal("ordinary native text input did not regain focus")
	}
	assertDesktop()
}
