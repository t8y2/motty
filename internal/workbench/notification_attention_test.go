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
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("background notification alert = %v, want unread", got)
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
		shown = append(shown, n.Title)
		return nil
	}
	send := func(occasion, text string) {
		session.didNotify = false // each step is past the rate limit
		state.applyOutput(session, []byte("\x1b]99;o="+occasion+";"+text+"\x1b\\"))
	}

	driver := modalEventDriverSize(t, state, 1280, 760)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, state.activeTerminalFocusHit())
	if got := state.runningTerminalSession(driver.Snapshot().Focused); got != session {
		t.Fatal("the terminal did not take keyboard focus")
	}

	// The terminal in front of the user has the keyboard.
	send("unfocused", "u1")
	send("invisible", "i1")
	send("always", "a1")
	if strings.Join(shown, ",") != "Production (a1)" {
		t.Fatalf("terminal in view showed %q, want only a1", shown)
	}
	if got := state.workspaceProgramAlert(state.deck.ActiveWorkspace()); got != programAlertNone {
		t.Fatalf("a suppressed notification marked the tab %v", got)
	}

	// Terminal search leaves the terminal visible and gives its editor the
	// keyboard. Only the notification for an unfocused terminal should show.
	openFindForTest(t, state)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitTerminalFindField)
	if got := driver.Snapshot().Focused; got != hitTerminalFindField {
		t.Fatalf("terminal search did not take keyboard focus: %v", got)
	}
	shown = nil
	send("invisible", "search-hidden")
	send("unfocused", "search-unfocused")
	if strings.Join(shown, ",") != "Production (search-unfocused)" {
		t.Fatalf("while searching the terminal showed %q", shown)
	}
	if got := state.workspaceProgramAlert(state.deck.ActiveWorkspace()); got != programAlertNone {
		t.Fatalf("terminal visible behind search marked its tab %v", got)
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if got := state.runningTerminalSession(driver.Snapshot().Focused); got != session {
		t.Fatal("closing terminal search did not return keyboard focus")
	}
	shown = nil
	send("unfocused", "after-search")
	if len(shown) != 0 {
		t.Fatalf("terminal with restored keyboard focus showed %q", shown)
	}

	// The window behind another application: neither focused nor seen.
	state.windowInactive = true
	shown = nil
	send("unfocused", "u2")
	send("invisible", "i2")
	if strings.Join(shown, ",") != "Production (u2),Production (i2)" {
		t.Fatalf("background window showed %q", shown)
	}

	// Another page of the same window hides the terminal.
	state.windowInactive = false
	state.setActiveSection(sectionSettings)
	shown = nil
	send("unfocused", "u3")
	send("invisible", "i3")
	if strings.Join(shown, ",") != "Production (u3),Production (i3)" {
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
	detail := tabHover(state)
	if !strings.Contains(detail, "omp") || !strings.Contains(detail, "Waiting for input") {
		t.Fatalf("hover = %q, want the notification", detail)
	}
	state.setActiveSection(sectionTerminal)
	if detail := tabHover(state); strings.Contains(detail, "Waiting") {
		t.Fatalf("seen notification still on hover: %q", detail)
	}
}

// tabHover is the hover of the active workspace's tab, as the tab strip
// builds it.
func tabHover(state *State) string {
	workspace := state.deck.ActiveWorkspace()
	for _, info := range state.deck.Workspaces(nil) {
		if info.ID == workspace {
			return state.workspaceTabHint(info, state.tabLabel(info), "")
		}
	}
	return ""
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
	detail := tabHover(state)
	if !strings.Contains(detail, state.messages.ProgramStatus.Done+" · omp") || !strings.Contains(detail, "Fix the parser") || !strings.Contains(detail, "Complete") {
		t.Fatalf("hover = %q, want the status and the notification", detail)
	}
	state.setActiveSection(sectionTerminal)
	if detail := tabHover(state); strings.Contains(detail, "Fix the parser") {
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
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("notification from a hidden terminal = %v, want unread", got)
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
	if detail := tabHover(state); strings.Contains(detail, "Complete") {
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
	state := splitSessions(t)
	other := &state.sessions[0]
	if !state.ActivatePane(state.sessions[1].ID) || !state.outputTerminalVisible(other) {
		t.Fatal("the first pane is not on screen beside the active one")
	}
	var shown []string
	state.options.Notify = func(n app.Notification) error {
		shown = append(shown, n.Title)
		return nil
	}
	state.applyOutput(other, []byte("\x1b]99;o=invisible;i\x1b\\"))
	other.didNotify = false
	state.applyOutput(other, []byte("\x1b]99;o=unfocused;u\x1b\\"))
	if strings.Join(shown, ",") != "Production (u)" {
		t.Fatalf("pane beside the active one showed %q, want only u", shown)
	}
}

// splitSessions is one workspace with two live terminals side by side; the
// second has the keyboard.
func splitSessions(t *testing.T) *State {
	t.Helper()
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
	state.options.Notify = func(app.Notification) error { return nil }
	return state
}

// A pane hidden behind a maximized one is not visible to the user (OSC 99:
// "unfocused and not visible"): it shows o=invisible, keeps its mark while it
// stays hidden, and is seen only once it is on screen again.
func TestPaneHiddenBehindAMaximizedOneIsNotSeen(t *testing.T) {
	state := splitSessions(t)
	workspace := state.deck.ActiveWorkspace()
	hidden, front := &state.sessions[0], &state.sessions[1]
	_, frontPane, _ := state.deck.PaneForSession(layoutcore.SessionID(front.ID))
	state.setPaneMaximized(workspace, frontPane, true)
	shown := 0
	state.options.Notify = func(app.Notification) error { shown++; return nil }

	state.applyOutput(hidden, []byte("\x1b]99;o=invisible;omp: Complete\x1b\\"))
	if shown != 1 {
		t.Fatalf("hidden pane showed %d o=invisible notifications, want 1", shown)
	}
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("hidden pane marked its tab %v, want unread", got)
	}
	// The window coming back does not show the user a pane still hidden.
	state.windowInactive = true
	state.windowInactive = false
	state.syncTerminalFocus()
	// Nor does leaving the workspace and coming back to it.
	state.setActiveSection(sectionSettings)
	state.setActiveSection(sectionTerminal)
	state.markWorkspaceProgramStatusSeen(workspace)
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("a pane still hidden was marked seen: alert %v", got)
	}
	// Restoring the layout puts it back on screen: the user sees it then, so
	// leaving the workspace afterwards must not bring the mark back.
	state.setPaneMaximized(workspace, frontPane, false)
	if hidden.notifyUnseen {
		t.Fatal("the restored pane's notification is still unseen")
	}
	state.setActiveSection(sectionSettings)
	if got := state.workspaceProgramAlert(workspace); got != programAlertNone {
		t.Fatalf("a notification seen on restore marked the tab %v", got)
	}
}

// A pane in another pane tab of a tabbed workspace is hidden the same way:
// coming back to the workspace does not mark it seen; opening its tab does.
func TestPaneInAnotherPaneTabIsNotSeen(t *testing.T) {
	state := splitSessions(t)
	workspace := state.deck.ActiveWorkspace()
	hidden, front := &state.sessions[0], &state.sessions[1]
	_, hiddenPane, _ := state.deck.PaneForSession(layoutcore.SessionID(hidden.ID))
	_, frontPane, _ := state.deck.PaneForSession(layoutcore.SessionID(front.ID))
	state.managedWorkspaceLayouts[workspace] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutTabs}
	if err := state.deck.SetLayout(workspace, []layoutcore.PaneID{hiddenPane, frontPane}, state.managedWorkspaceLayouts[workspace]); err != nil {
		t.Fatalf("SetLayout(tabs): %v", err)
	}
	state.refreshWorkspaceViews()
	if !state.activatePane(workspace, frontPane) || state.paneVisible(workspace, hiddenPane) {
		t.Fatal("the first pane tab is not hidden behind the second")
	}

	state.applyOutput(hidden, []byte("\x1b]99;o=invisible;omp: Complete\x1b\\"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("hidden pane tab marked its tab %v, want unread", got)
	}
	state.markWorkspaceProgramStatusSeen(workspace)
	if !hidden.notifyUnseen {
		t.Fatal("returning to the workspace marked a hidden pane tab seen")
	}
	state.activatePane(workspace, hiddenPane)
	if hidden.notifyUnseen {
		t.Fatal("opening the pane tab left its notification unseen")
	}
}

// The tab's hover names what raised its mark, though the pane that raised it
// is not the one the tab reads its identity from.
func TestTabHoverShowsTheNotificationOfThePaneThatMarkedIt(t *testing.T) {
	state := splitSessions(t)
	marker := &state.sessions[0]
	state.ActivatePane(state.sessions[1].ID)
	state.setActiveSection(sectionSettings)
	state.applyOutput(marker, []byte("\x1b]99;i=1:d=0;omp\x1b\\\x1b]99;i=1:p=body;Waiting for input\x1b\\"))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	workspace := state.deck.ActiveWorkspace()
	hit, ok := hitByID(&canvas, hitTabList.At(int(workspace)))
	if !ok {
		t.Fatal("workspace tab not painted")
	}
	if !strings.Contains(hit.Hint, "Waiting for input") {
		t.Fatalf("tab hover = %q, want the marking pane's notification", hit.Hint)
	}
}

// An unread notification is a mark that waits; it does not animate. Only a
// program that reports OSC 7501 blocked pulses the tab.
func TestUnreadMarkIsStaticButBlockedPulses(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("unread alert = %v, want unread", got)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if delay, ok := canvas.NextFrame(); ok && delay <= pulseStep {
		t.Fatalf("an unread mark repaints every %v", delay)
	}
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=blocked:kind=question")))
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if delay, ok := canvas.NextFrame(); !ok || delay > pulseStep {
		t.Fatalf("blocked asks its next frame after %v, %v; it pulses", delay, ok)
	}
}

// A program that reports it is idle says nothing about a notification it sent:
// the mark stays.
func TestIdleProgramStatusKeepsTheUnreadMark(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Notify = func(app.Notification) error { return nil }
	session := &state.sessions[0]
	workspace := state.deck.ActiveWorkspace()
	state.setActiveSection(sectionSettings)
	state.applyOutput(session, []byte(workbenchProgramStatusOSC("state=idle")))
	state.applyOutput(session, []byte("\x1b]9;omp: Complete\x07"))
	if got := state.workspaceProgramAlert(workspace); got != programAlertUnread {
		t.Fatalf("idle status hid the mark: alert = %v", got)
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
