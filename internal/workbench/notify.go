package workbench

import (
	"errors"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

// Desktop notifications a program in a terminal asks for (OSC 9, 777 and 99).
// The system receives rate-limited, sanitized messages. The Dock shows the
// number of background terminals that have asked for attention.

// notifyHits is the place of the controls this file paints.
var notifyHits = tree.Feature("notify")

var (
	hitSettingsNotifyToggle = tree.ID(notifyHits, "settings-notify")
)

// notifyInterval is the least time between two notifications of one terminal.
const notifyInterval = time.Second

type terminalNotificationMode string

const (
	terminalNotifySystem terminalNotificationMode = ""
	terminalNotifyDock   terminalNotificationMode = "dock"
	terminalNotifyOff    terminalNotificationMode = "off"
)

var terminalNotificationChoices = [...]terminalNotificationMode{terminalNotifySystem, terminalNotifyDock, terminalNotifyOff}

func terminalNotificationModeFromString(value string) terminalNotificationMode {
	switch mode := terminalNotificationMode(value); mode {
	case terminalNotifyDock, terminalNotifyOff:
		return mode
	default:
		return terminalNotifySystem
	}
}

func (state *State) terminalNotificationLabel(mode terminalNotificationMode) string {
	switch mode {
	case terminalNotifyDock:
		return state.messages.Tools.NotifyDock
	case terminalNotifyOff:
		return state.messages.AIPanel.SettingsOff
	default:
		return state.messages.Tools.NotifySystem
	}
}

func (state *State) terminalNotificationDescription() string {
	if state.terminalDockBadgeAvailable() {
		return state.messages.Tools.NotifyDockDescription
	}
	return state.messages.Tools.NotifyDescription
}

func (state *State) setNotifications(on bool) bool {
	if on == (state.notificationMode != terminalNotifyOff) {
		return false
	}
	if on {
		return state.setNotificationMode(terminalNotifySystem)
	}
	return state.setNotificationMode(terminalNotifyOff)
}

func (state *State) setNotificationMode(mode terminalNotificationMode) bool {
	if state.notificationMode == mode {
		return false
	}
	wasDock := state.usesTerminalDockBadge()
	state.notificationMode = mode
	if wasDock {
		for i := range state.sessions {
			state.sessions[i].notifyUnread = false
		}
		state.options.Group.refreshTerminalDockBadge()
	}
	return true
}

// terminalNotification is what a terminal's program asked to show.
func (state *State) terminalNotification(sessionID uint32, note term.Notification) {
	if err := state.deliverTerminalNotification(sessionID, note); err != nil {
		state.status = err.Error()
	}
}

func (state *State) deliverTerminalNotification(sessionID uint32, note term.Notification) error {
	if state.notificationMode == terminalNotifyOff || state.appAccessBlocked() {
		return nil
	}
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || !state.notificationOccasionMet(session, note.When) {
		return nil
	}
	if state.usesTerminalDockBadge() {
		state.markTerminalNotificationUnread(session)
		return nil
	}
	now := state.now()
	if session.didNotify && now-session.notified < notifyInterval {
		return nil // a program that notifies in a loop is shown the first time only
	}
	session.notified, session.didNotify = now, true
	if state.inBackground() || !state.notificationTerminalVisible(session) {
		session.notifyUnseen = true
		session.notifyUnseenHint = notificationHint(note)
	}
	state.requestAttention()
	title := session.Title
	if note.Title != "" {
		title += " (" + note.Title + ")"
	}
	return state.options.Notify(app.Notification{Title: title, Body: note.Body})
}

// SetTerminalDockBadge connects the group's unread count to the application
// icon. It is called once during startup on the shared window thread.
func (group *Group) SetTerminalDockBadge(set func(unread int)) {
	group.setDockBadge = set
	set(group.dockUnread)
}

func (state *State) terminalDockBadgeAvailable() bool {
	return state.options.Group != nil && state.options.Group.setDockBadge != nil
}

func (state *State) usesTerminalDockBadge() bool {
	return state.notificationMode == terminalNotifyDock && state.terminalDockBadgeAvailable()
}

func (state *State) usesSystemNotifications() bool {
	return state.notificationMode != terminalNotifyOff && !state.usesTerminalDockBadge()
}

func (state *State) terminalVisibleForNotification() bool {
	return !state.windowInactive && !state.WindowMinimized() && state.WindowVisible()
}

func (state *State) markTerminalNotificationUnread(session *Session) {
	if session.notifyUnread {
		return
	}
	if state.activeSessionID == session.ID && state.terminalVisibleForNotification() {
		if _, visible := state.terminalSideRailSession(); visible {
			return
		}
	}
	session.notifyUnread = true
	state.options.Group.refreshTerminalDockBadge()
}

// Only transitions between read and unread reach the Dock. Repeated alerts in
// one terminal keep the same badge, regardless of how far apart they arrive.
func (group *Group) refreshTerminalDockBadge() {
	if group.setDockBadge == nil {
		return
	}
	unread := 0
	group.mu.Lock()
	for _, member := range group.members {
		for i := range member.sessions {
			if member.sessions[i].notifyUnread {
				unread++
			}
		}
	}
	group.mu.Unlock()
	if group.dockUnread != unread {
		group.dockUnread = unread
		group.setDockBadge(unread)
	}
}

// notificationOccasionMet applies a program's condition for showing a
// notification. A terminal is seen when it is painted in a window the user is
// in, and focused when it is also the pane that takes the keyboard.
func (state *State) notificationOccasionMet(session *Session, when term.NotifyOccasion) bool {
	if when == term.NotifyAlways || state.inBackground() {
		return true
	}
	if !state.notificationTerminalVisible(session) {
		return true
	}
	if when == term.NotifyInvisible {
		return false
	}
	workspace, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	return !ok || state.deck.ActivePane(workspace) != pane
}

// requestAttention marks the window in the taskbar while the user works in
// another application. A window in use is already seen. The request is a
// notification of its own, so it follows the notification setting: off and
// the Dock count do not ask.
func (state *State) requestAttention() {
	if state.options.RequestAttention == nil || !state.inBackground() ||
		!state.usesSystemNotifications() || state.appAccessBlocked() {
		return
	}
	// A platform that cannot ask leaves the tab mark alone to say it.
	if err := state.options.RequestAttention(); err != nil && !errors.Is(err, app.ErrUnsupported) {
		state.status = err.Error()
	}
}

// notificationHint is a missed notification as the tab's hover shows it: the
// title, then the body on its own line. The text came from the terminal, so it
// is disarmed like a program status before it leaves the grid.
func notificationHint(note term.Notification) string {
	title := cleanProgramDisplayText(note.Title, 80)
	body := cleanProgramDisplayText(note.Body, 240)
	if title == "" || body == "" {
		return title + body
	}
	return title + "\n" + body
}

func notifyString(off bool) string {
	if off {
		return "off"
	}
	return ""
}
