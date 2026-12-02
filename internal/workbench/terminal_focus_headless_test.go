package workbench

import "testing"

func TestTerminalReportsHeadlessWindowFocus(t *testing.T) {
	state, _, _, shell := liveSession(t)
	view := openPickerView(t, state, 1)
	driver := view.Driver()
	initial := shell.typed()
	focus := func(event func() error, want string) {
		t.Helper()
		if err := event(); err != nil {
			t.Fatal(err)
		}
		if got := shell.typed()[len(initial):]; got != want {
			t.Fatalf("shell received %q, want %q", got, want)
		}
	}

	focus(driver.DeactivateWindow, "")
	focus(driver.ActivateWindow, "")

	// The mode change can arrive just before the window event, between paints.
	shell.say("\x1b[?1004h")
	focus(driver.DeactivateWindow, "\x1b[O")
	focus(driver.ActivateWindow, "\x1b[O\x1b[I")

	shell.say("\x1b[?1004l")
	focus(driver.DeactivateWindow, "\x1b[O\x1b[I")
	focus(driver.ActivateWindow, "\x1b[O\x1b[I")
}
