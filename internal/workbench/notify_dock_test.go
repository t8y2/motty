package workbench

import (
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
)

func TestDockNotificationCountsUnreadTerminalsAcrossWindows(t *testing.T) {
	var badges []int
	group := NewGroup()
	group.SetTerminalDockBadge(func(unread int) { badges = append(badges, unread) })
	options := freshOptions(t)
	options.Group = group
	openWindow := func(id int) *State {
		options.WindowID = id
		state := newTestState(t, options)
		state.terminalBellOff = true
		state.options.Notify = func(app.Notification) error {
			t.Error("Dock notification also posted a system notification")
			return nil
		}
		state.sessions = []Session{{ID: 1, Title: "Shell", term: newTerminal(80, 4)}}
		state.sessions[0].term.live = true
		state.configureTerminal(&state.sessions[0])
		state.activeSection, state.activeSessionID = sectionTerminal, 1
		return state
	}
	first := openWindow(1)
	first.setNotificationMode(terminalNotifyDock)
	first.save()
	second := openWindow(2)
	firstWindow, secondWindow := first.WindowConfig(app.Config{}), second.WindowConfig(app.Config{})
	firstWindow.OnActivate()
	secondWindow.OnDeactivate()
	osc := []byte("\x1b]9;Finished\a")
	first.sessions[0].term.screen.Write(osc)
	if !slices.Equal(badges, []int{0}) {
		t.Fatalf("viewed terminal set a Dock badge: %v", badges)
	}

	firstWindow.OnDeactivate()
	first.sessions[0].term.screen.Write(osc)
	first.sessions[0].term.screen.Write(osc)
	first.sessions[0].term.screen.Write([]byte("\a"))
	second.sessions[0].term.screen.Write([]byte("\a"))
	if !slices.Equal(badges, []int{0, 1, 2}) {
		t.Fatalf("repeated OSC or BEL changed the number of unread sessions: %v", badges)
	}

	firstWindow.OnActivate()
	second.Close()
	if !slices.Equal(badges, []int{0, 1, 2, 1, 0}) {
		t.Fatalf("viewing and closing the sessions did not clear their badges: %v", badges)
	}

	firstWindow.OnDeactivate()
	first.sessions[0].term.screen.Write(osc)
	first.setNotificationMode(terminalNotifyOff)
	first.sessions[0].term.screen.Write(osc)
	first.sessions[0].term.screen.Write([]byte("\a"))
	if !slices.Equal(badges, []int{0, 1, 2, 1, 0, 1, 0}) {
		t.Fatalf("turning off notifications did not clear and suppress the badge: %v", badges)
	}

	first.setNotificationMode(terminalNotifyDock)
	first.sessions[0].term.screen.Write(osc)
	first.closeSession(1)
	if !slices.Equal(badges, []int{0, 1, 2, 1, 0, 1, 0, 1, 0}) {
		t.Fatalf("closing the tab did not clear its badge: %v", badges)
	}
}

func TestTerminalNotificationSettingsPreserveSystemDelivery(t *testing.T) {
	group := NewGroup()
	group.SetTerminalDockBadge(func(int) {})
	options := freshOptions(t)
	options.Group = group
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	clickSettingsChoice(t, state, state.messages.Tools.NotifyDock)
	state.Close()

	reopened := newTestState(t, options)
	if !reopened.usesTerminalDockBadge() {
		t.Fatal("reopening the profile lost the Dock preference")
	}

	// A profile with the Dock mode selected can still use notifications on a
	// desktop that does not provide a Dock.
	options.Group = nil
	other := newTestState(t, options)
	now := time.Duration(0)
	other.options.Now = func() time.Duration { return now }
	other.sessions = []Session{{ID: 1, Title: "Shell", term: newTerminal(80, 4)}}
	other.configureTerminal(&other.sessions[0])
	var notes []app.Notification
	other.options.Notify = func(note app.Notification) error {
		notes = append(notes, note)
		return nil
	}
	screen := other.sessions[0].term.screen
	screen.Write([]byte("\x1b]777;notify;Build;Finished\a"))
	screen.Write([]byte("\x1b]9;Duplicate\a"))
	if len(notes) != 1 || notes[0].Title != "Shell (Build)" || notes[0].Body != "Finished" {
		t.Fatalf("system delivery changed its title, body or rate limit: %+v", notes)
	}
	now += notifyInterval
	other.setNotifications(false)
	screen.Write([]byte("\x1b]9;Muted\a"))
	if len(notes) != 1 {
		t.Fatalf("disabled notifications still delivered: %+v", notes)
	}
}
