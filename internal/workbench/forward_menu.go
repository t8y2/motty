package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

var forwardMenuHits = tree.Feature("forward-menu")

var (
	hitForwardMenu        = tree.ID(forwardMenuHits, "forward-menu")
	hitForwardMenuNew     = tree.ID(forwardMenuHits, "forward-menu-new")
	hitForwardMenuSession = tree.ID(forwardMenuHits, "forward-menu-session")
	hitForwardMenuPage    = tree.ID(forwardMenuHits, "forward-menu-page")
	hitForwardMenuRow     = tree.Sub(forwardMenuHits, tree.Name("forward-menu-row"))
)

// forwardMenu is the popover under the terminal toolbar's port forwarding
// button, where saved host forwards can be toggled and the session panel opened.
type forwardMenu struct {
	open    bool
	session uint32
	anchor  gfx.Rect
}

// sessionForwardable reports whether the terminal can carry SSH forwards.
func (state *State) sessionForwardable(session *Session) bool {
	return session != nil && session.term != nil && session.hasServer()
}

func (state *State) sessionHasSavedForwards(session *Session) bool {
	_, saved := state.hostByID(session.host.ID)
	return saved
}

// sessionForwarding controls the toolbar highlight for an open session panel
// or a live forward of the session or its saved host.
func (state *State) sessionForwarding(session *Session) bool {
	if panel := session.forwards; panel != nil {
		if panel.open {
			return true
		}
		for i := range panel.rules {
			if forwardRunnerActive(&panel.rules[i]) {
				return true
			}
		}
	}
	for index := range state.forwards {
		if forward := &state.forwards[index]; state.forwardActive(forward) && state.forwardsThrough(forward, session) {
			return true
		}
	}
	return false
}

func (state *State) forwardsThrough(forward *forwardRecord, session *Session) bool {
	host, found := state.forwardHost(*forward)
	return found && host.ID == session.host.ID
}

func (state *State) openForwardMenu(session *Session) {
	if state.modal != modalNone || !state.sessionForwardable(session) {
		return
	}
	menu := &state.forwardMenu
	if !state.sessionHasSavedForwards(session) {
		menu.open = false
		state.toggleSessionForwardPanel(session)
		return
	}
	if menu.open && menu.session == session.ID {
		menu.open = false
		return
	}
	menu.open, menu.session, menu.anchor = true, session.ID, state.toolbarMenuAnchor(hitForwardMenu)
}

func (state *State) declareForwardMenu() {
	menu := &state.forwardMenu
	if !menu.open {
		return
	}
	session, ok := state.sessionByIDPointer(menu.session)
	// Another session can become the active one while the menu is open.
	if state.modal != modalNone || !state.terminalPage() || !ok || session.ID != state.activeSessionID || !state.sessionForwardable(session) {
		menu.open = false
		return
	}
	var rows menuRows
	rows.add(components.ContextMenuItem{
		ID: hitForwardMenuSession, Label: state.messages.ForwardSessionTitle,
		Kind: components.ContextMenuCheckbox, Checked: session.forwards != nil && session.forwards.open,
	})
	rows.separate()
	savedRows := 0
	for index := range state.forwards {
		forward := &state.forwards[index]
		if !state.forwardsThrough(forward, session) {
			continue
		}
		savedRows++
		// The menu stays open: a start can wait for the connection or fail, and
		// the row says which.
		rows.addStay(components.ContextMenuItem{
			ID:          hitForwardMenuRow.At(int(forward.ID)),
			Label:       forward.Label,
			Description: state.forwardMenuDetail(forward),
			Kind:        components.ContextMenuCheckbox,
			Checked:     state.forwardActive(forward),
		})
	}
	if savedRows == 0 {
		rows.add(components.ContextMenuItem{Label: state.messages.ForwardEmpty, Disabled: true})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitForwardMenuNew, Label: state.messages.ForwardAdd, Icon: lucideIcons[iconPlus]})
	rows.add(components.ContextMenuItem{ID: hitForwardMenuPage, Label: state.messages.ForwardTitle, Icon: lucideIcons[iconForward]})
	state.declareMenuAt(&menu.open, menu.anchor, false, &rows, func(id gfx.ID) {
		state.clickForwardMenu(id)
	})
}

// forwardMenuDetail is the second line of a forward's row: why it failed, or
// where it listens and where that leads.
func (state *State) forwardMenuDetail(forward *forwardRecord) string {
	switch forward.status {
	case forwardWaiting:
		return state.messages.ForwardWaiting
	case forwardStarting:
		return state.messages.ForwardStarting
	case forwardRunningError, forwardStoppedError:
		// The cause closes a Go error chain. The rest repeats the listener, and
		// would make the menu as wide as the window.
		return strings.TrimSpace(forward.detail[strings.LastIndex(forward.detail, ": ")+1:])
	default:
		return forward.displayListener(state.messages) + " → " + forward.displayDestination(state.messages)
	}
}

func (state *State) clickForwardMenu(id gfx.ID) bool {
	switch id {
	case hitForwardMenu:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.openForwardMenu(session)
		}
		return true
	case hitForwardMenuSession:
		state.forwardMenu.open = false
		if session, ok := state.sessionByIDPointer(state.forwardMenu.session); ok && session.ID == state.activeSessionID {
			state.toggleSessionForwardPanel(session)
		}
		return true
	case hitForwardMenuNew:
		state.forwardMenu.open = false
		if session, ok := state.sessionByIDPointer(state.forwardMenu.session); ok {
			state.openForwardDialogFor(session.host.ID)
		}
		return true
	case hitForwardMenuPage:
		state.forwardMenu.open = false
		state.Click(hitPortForwarding)
		return true
	}
	if forwardID, ok := id.In(hitForwardMenuRow); ok {
		menu := &state.forwardMenu
		if !menu.open || menu.session != state.activeSessionID {
			return true
		}
		session, found := state.sessionByIDPointer(menu.session)
		forward, saved := state.forwardByIDPointer(uint32(forwardID))
		if found && saved && state.sessionForwardable(session) && state.forwardsThrough(forward, session) {
			state.toggleForward(forward, session)
		}
		return true
	}
	return false
}
