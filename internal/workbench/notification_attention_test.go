package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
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

// A program that asks to be shown only when the user is not looking (OSC 99
// o=unfocused, o=invisible) is not shown while the user is.
func TestNotificationOccasionFollowsWhatTheUserSees(t *testing.T) {
	state, _, _, _ := liveSession(t)
	var shown []string
	session := &state.sessions[0]
	state.options.Notify = func(n app.Notification) error {
		shown = append(shown, strings.TrimPrefix(n.Title, session.Title+" · "))
		return nil
	}
	send := func(occasion, text string) {
		session.didNotify = false // each step is past the rate limit
		state.applyOutput(session, []byte("\x1b]99;o="+occasion+";"+text+"\x1b\\"))
	}

	// The terminal in front of the user.
	send("unfocused", "u1")
	send("invisible", "i1")
	send("always", "a1")
	if strings.Join(shown, ",") != "a1" {
		t.Fatalf("terminal in view showed %q, want only a1", shown)
	}
	if got := state.workspaceProgramAlert(state.deck.ActiveWorkspace()); got != programAlertNone {
		t.Fatalf("a suppressed notification marked the tab %v", got)
	}

	// The window behind another application: neither focused nor seen.
	state.windowInactive = true
	shown = nil
	send("unfocused", "u2")
	send("invisible", "i2")
	if strings.Join(shown, ",") != "u2,i2" {
		t.Fatalf("background window showed %q", shown)
	}

	// Another page of the same window hides the terminal.
	state.windowInactive = false
	state.setActiveSection(sectionSettings)
	shown = nil
	send("unfocused", "u3")
	send("invisible", "i3")
	if strings.Join(shown, ",") != "u3,i3" {
		t.Fatalf("hidden terminal showed %q", shown)
	}
}

// The tab's hover says what the missed notification said, until it is seen.
func TestNotificationMarkShowsItsTextOnHover(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte("\x1b]99;i=1:d=0;omp\x1b\\\x1b]99;i=1:p=body;Waiting \u202efor input\x1b\\"))
	detail := state.tabHoverDetail(session)
	if !strings.Contains(detail, "omp") || !strings.Contains(detail, "Waiting for input") {
		t.Fatalf("hover detail = %q, want the notification", detail)
	}
	state.setActiveSection(sectionTerminal)
	if detail := state.tabHoverDetail(session); strings.Contains(detail, "Waiting") {
		t.Fatalf("seen notification still on hover: %q", detail)
	}
}

// omp also reports OSC 7501, whose "done" line says nothing about what
// finished. The hover still carries the missed notification beside it.
func TestNotificationTextShowsBesideProgramStatusOnHover(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=done:app=omp")))
	state.applyOutput(session, []byte("\x1b]99;i=1:d=0;Fix the parser\x1b\\\x1b]99;i=1:p=body;Complete\x1b\\"))
	detail := state.tabHoverDetail(session)
	if !strings.Contains(detail, state.messages.ProgramStatus.Done+" · omp") || !strings.Contains(detail, "Fix the parser") || !strings.Contains(detail, "Complete") {
		t.Fatalf("hover detail = %q, want the status and the notification", detail)
	}
	state.setActiveSection(sectionTerminal)
	if detail := state.tabHoverDetail(session); strings.Contains(detail, "Fix the parser") {
		t.Fatalf("seen notification still on hover: %q", detail)
	}
}

func TestNotificationMarkClearsOnAKeyInThatTerminal(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte("\x1b]777;notify;omp;Waiting for input\x07"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertBlocked {
		t.Fatalf("notification from a hidden terminal = %v, want blocked", got)
	}
	// Set the section directly, without the switch that marks it seen: only
	// the key clears the mark here.
	state.activeSection = sectionTerminal
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	state.activeSection = sectionSettings
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("a key in the terminal left the mark %v", got)
	}
}

// A terminal that stayed on screen while the window was behind another
// application is seen as soon as the user brings the window back, before the
// user ever leaves it; it must not mark its tab later.
func TestNotificationMarkClearsWhenTheWindowComesBack(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.windowInactive = true
	state.applyOutput(session, []byte("\x1b]99;i=1:d=0;omp\x1b\\\x1b]99;i=1:p=body;Complete\x1b\\"))
	state.windowInactive = false
	state.syncTerminalFocus()
	state.setActiveSection(sectionSettings)
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("a notification seen on return marked the tab %v", got)
	}
	if detail := state.tabHoverDetail(session); strings.Contains(detail, "Complete") {
		t.Fatalf("a notification seen on return stayed on hover: %q", detail)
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

// Asking the taskbar for the user is a notification too: notifications turned
// off or kept to the Dock count do not ask.
func TestAttentionFollowsTheNotificationSetting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*State)
	}{
		{"off", func(state *State) { state.notificationMode = terminalNotifyOff }},
		{"dock", func(state *State) {
			state.options.Group = NewGroup()
			state.options.Group.SetTerminalDockBadge(func(int) {})
			state.notificationMode = terminalNotifyDock
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, _ := liveSession(t)
			state.options.Notify = func(app.Notification) error { return nil }
			asked := 0
			state.options.RequestAttention = func() error { asked++; return nil }
			tc.setup(state)
			session := &state.sessions[0]
			state.windowInactive = true
			state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
			state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=blocked:kind=question")))
			if asked != 0 {
				t.Fatalf("asked for attention %d times", asked)
			}
		})
	}
}

// Of two panes on screen, only the one with the keyboard is focused: o=unfocused
// reaches the other, o=invisible does not.
func TestUnfocusedReachesTheOtherPaneOnScreen(t *testing.T) {
	state, world, _, _ := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	second := connect(t, state, world)
	second.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	second.shell(t).say("\x1b[0m")
	state.Wake()
	if len(state.sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(state.sessions))
	}
	other := &state.sessions[0]
	if !state.ActivatePane(state.sessions[1].ID) || !state.outputTerminalVisible(other) {
		t.Fatal("the first pane is not on screen beside the active one")
	}
	var shown []string
	state.options.Notify = func(n app.Notification) error {
		shown = append(shown, strings.TrimPrefix(n.Title, other.Title+" · "))
		return nil
	}
	state.applyOutput(other, []byte("\x1b]99;o=invisible;i\x1b\\"))
	other.didNotify = false
	state.applyOutput(other, []byte("\x1b]99;o=unfocused;u\x1b\\"))
	if strings.Join(shown, ",") != "u" {
		t.Fatalf("pane beside the active one showed %q, want only u", shown)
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
