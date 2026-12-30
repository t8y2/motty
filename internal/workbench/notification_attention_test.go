package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// A notification from a terminal the user is not looking at leaves its tab
// marked, since the system's toast is gone by the time the user comes back.
func TestBackgroundNotificationMarksTheTabUntilTheUserReturns(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()

	// The terminal on screen shows its own question: no mark.
	state.applyOutput(session, []byte("\x1b]99;;omp: Waiting for input\x1b\\"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("visible terminal marked its tab %v", got)
	}

	state.setActiveSection(sectionSettings)
	session.didNotify = false // the next notification is not held back by the rate limit
	state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertBlocked {
		t.Fatalf("background notification alert = %v, want blocked", got)
	}

	// Coming back to the terminal is seeing it.
	state.setActiveSection(sectionTerminal)
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("returning left the mark %v", got)
	}
}

func TestNotificationMarkClearsOnAKeyInThatTerminal(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.windowInactive = true // on screen, but the user is in another application
	state.applyOutput(session, []byte("\x1b]777;notify;omp;Waiting for input\x07"))
	state.windowInactive = false
	state.activeSection = sectionSettings
	if got := state.workspaceProgramAlert(workspace); got != programAlertBlocked {
		t.Fatalf("notification while the window was inactive = %v, want blocked", got)
	}
	state.activeSection = sectionTerminal
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	state.activeSection = sectionSettings
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("a key in the terminal left the mark %v", got)
	}
}

// A program that reports OSC 7501 says more than a notification does: an error
// it reported stays an error, not a question.
func TestProgramStatusOutranksANotificationMark(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=error")))
	state.applyOutput(session, []byte("\x1b]9;build failed\x07"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertError {
		t.Fatalf("alert = %v, want the reported error", got)
	}
}

func TestNotificationsOffLeaveNoMark(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.notificationMode = terminalNotifyOff
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("notifications off, alert = %v", got)
	}
}

// The taskbar asks for the user only when the user is elsewhere: a
// notification, or a program that starts waiting on the user.
func TestBackgroundWindowRequestsAttention(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	asked := 0
	state.options.RequestAttention = func() error { asked++; return nil }
	session := &state.sessions[0]

	state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
	if asked != 0 {
		t.Fatalf("a window in use asked for attention %d times", asked)
	}

	state.windowInactive = true
	session.didNotify = false
	state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
	if asked != 1 {
		t.Fatalf("background notification asked %d times, want 1", asked)
	}

	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=working")))
	if asked != 1 {
		t.Fatalf("working asked for attention: %d", asked)
	}
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=blocked:kind=question")))
	if asked != 2 {
		t.Fatalf("blocked asked %d times, want 2", asked)
	}
	// The same question reported again is not a new one.
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=blocked:kind=question:msg="+workbenchProgramText("still"))))
	if asked != 2 {
		t.Fatalf("an unchanged question asked again: %d", asked)
	}
}
