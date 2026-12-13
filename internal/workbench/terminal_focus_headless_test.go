package workbench

import (
	"strings"
	"testing"

	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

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

func TestTerminalReportsHeadlessTabPaneAndSectionFocus(t *testing.T) {
	state, world, _, paneAShell := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	openHost(state)
	paneBConn := world.conns[1]
	paneBConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	paneBShell := paneBConn.shell(t)
	paneBShell.say("ready")
	state.Wake()

	// Open a second tab so we can exercise both pane switches and tab switches.
	state.Click(hitHosts)
	state.Click(hitHostList.At(0))
	openHost(state)
	tab2Conn := world.conns[2]
	tab2Conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	tab2Shell := tab2Conn.shell(t)
	tab2Shell.say("ready")
	state.Wake()

	view := openPickerView(t, state, 1)
	driver := view.Driver()

	paneAShell.say("\x1b[?1004h")
	paneBShell.say("\x1b[?1004h")
	tab2Shell.say("\x1b[?1004h")
	state.Wake()

	baseA, baseB, baseTab2 := len(paneAShell.typed()), len(paneBShell.typed()), len(tab2Shell.typed())
	assertTyped := func(step, wantA, wantB, wantTab2 string) {
		t.Helper()
		gotA := paneAShell.typed()[baseA:]
		gotB := paneBShell.typed()[baseB:]
		gotTab2 := tab2Shell.typed()[baseTab2:]
		if gotA != wantA || gotB != wantB || gotTab2 != wantTab2 {
			t.Fatalf("%s: got (A=%q, B=%q, tab2=%q), want (%q, %q, %q)", step, gotA, gotB, gotTab2, wantA, wantB, wantTab2)
		}
	}

	// Currently on tab 2; switching to tab 1 (where pane B is active) unfocuses
	// tab 2 and focuses pane B only.
	if !state.activateTab(0) {
		t.Fatal("activate tab 0")
	}
	assertTyped("switch tab2 -> tab1(paneB)", "", "\x1b[I", "\x1b[O")

	// Switching panes inside tab 1 moves focus from pane B to pane A.
	workspaceID := state.deck.ActiveWorkspace()
	panes := state.deck.Panes(workspaceID, nil)
	if len(panes) != 2 {
		t.Fatalf("panes = %d, want 2", len(panes))
	}
	if !state.activatePane(workspaceID, panes[0].ID) {
		t.Fatal("activate pane A")
	}
	assertTyped("switch paneB -> paneA", "\x1b[I", "\x1b[I\x1b[O", "\x1b[O")

	// Switching back to pane B moves focus from pane A to pane B.
	if !state.activatePane(workspaceID, panes[1].ID) {
		t.Fatal("activate pane B")
	}
	assertTyped("switch paneA -> paneB", "\x1b[I\x1b[O", "\x1b[I\x1b[O\x1b[I", "\x1b[O")

	// Leaving the terminal section for Hosts unfocuses pane B; returning focuses it.
	state.Click(hitHosts)
	assertTyped("leave terminal -> hosts", "\x1b[I\x1b[O", "\x1b[I\x1b[O\x1b[I\x1b[O", "\x1b[O")
	if !state.activateTab(0) {
		t.Fatal("return to tab 0")
	}
	assertTyped("return hosts -> tab1(paneB)", "\x1b[I\x1b[O", "\x1b[I\x1b[O\x1b[I\x1b[O\x1b[I", "\x1b[O")

	// Window deactivation unfocuses only the currently focused terminal (pane B).
	if err := driver.DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	assertTyped("window deactivate", "\x1b[I\x1b[O", "\x1b[I\x1b[O\x1b[I\x1b[O\x1b[I\x1b[O", "\x1b[O")

	// Switching tabs while the window is inactive sends nothing until activation.
	if !state.activateTab(1) {
		t.Fatal("activate tab 1 while inactive")
	}
	assertTyped("switch tab while inactive", "\x1b[I\x1b[O", "\x1b[I\x1b[O\x1b[I\x1b[O\x1b[I\x1b[O", "\x1b[O")
	if err := driver.ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	assertTyped("window activate on tab2", "\x1b[I\x1b[O", "\x1b[I\x1b[O\x1b[I\x1b[O\x1b[I\x1b[O", "\x1b[O\x1b[I")
}

func TestTerminalReportsFocusSymmetricallyAcrossAppLock(t *testing.T) {
	state, _, _, shell := liveSession(t)
	const password = "long fixture password"
	if err := finishAppLock(t, state, appLockEnable, "", password); err != nil {
		t.Fatalf("enable app lock: %v", err)
	}
	view := openPickerView(t, state, 1)
	driver := view.Driver()

	shell.say("\x1b[?1004h")
	state.Wake()
	base := len(shell.typed())
	assertTyped := func(step, want string) {
		t.Helper()
		if got := shell.typed()[base:]; got != want {
			t.Fatalf("%s: shell received %q, want %q", step, got, want)
		}
	}

	// Locking while active reports focus out; window events while locked stay silent.
	state.lockApplication()
	assertTyped("lock application", "\x1b[O")
	if err := driver.DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	assertTyped("deactivate while locked", "\x1b[O")
	if err := driver.ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	assertTyped("activate while locked", "\x1b[O")

	// Unlocking while window is active restores focus once.
	if err := finishAppLock(t, state, appLockUnlock, password, ""); err != nil {
		t.Fatalf("unlock application: %v", err)
	}
	assertTyped("unlock while active", "\x1b[O\x1b[I")

	// Unlocking while window is inactive waits until the window activates again.
	state.lockApplication()
	assertTyped("relock application", "\x1b[O\x1b[I\x1b[O")
	if err := driver.DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	if err := finishAppLock(t, state, appLockUnlock, password, ""); err != nil {
		t.Fatalf("unlock while inactive: %v", err)
	}
	assertTyped("unlock while inactive", "\x1b[O\x1b[I\x1b[O")
	if err := driver.ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	assertTyped("activate after unlock", "\x1b[O\x1b[I\x1b[O\x1b[I")
}

func TestTerminalReportsFocusAfterQueuedModeChanges(t *testing.T) {
	for _, mode := range []struct {
		name, initial, pending, want string
	}{
		{"enable", "\x1b[?1004l", "\x1b[?1004h", "\x1b[O"},
		{"disable", "\x1b[?1004h", "\x1b[?1004l", ""},
	} {
		t.Run(mode.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			shell.say(mode.initial)
			state.Wake()
			base := len(shell.typed())
			shell.say(strings.Repeat("x", 2*pumpSlice) + mode.pending)
			state.windowInactive = true
			state.syncTerminalFocus()
			if got := shell.typed()[base:]; got != "" {
				t.Fatalf("reported focus before parsing output backlog: %q", got)
			}
			state.Wake()
			state.Wake()
			if got := shell.typed()[base:]; got != mode.want {
				t.Fatalf("reported focus after mode change: %q, want %q", got, mode.want)
			}
		})
	}
}

func TestTerminalRetriesRejectedFocusReport(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[?1004h")
	state.Wake()
	base := len(shell.typed())
	shell.refuse = true
	state.windowInactive = true
	state.syncTerminalFocus()
	if got := shell.typed()[base:]; got != "" {
		t.Fatalf("rejected write reached shell: %q", got)
	}
	shell.refuse = false
	state.Wake()
	state.Wake()
	if got := shell.typed()[base:]; got != "\x1b[O" {
		t.Fatalf("retried focus report: %q, want exactly one focus-out", got)
	}
}
