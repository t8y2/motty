package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
	layoutcore "motty/internal/workspace"
)

// Switching a pane's connection puts another saved host or local shell in the
// pane a session occupies: the session is closed and the new one opens in the
// same pane, so the other panes and the split around it stay as they are. The
// button sits on the terminal toolbar for the pane in front, and beside every
// connection: on its pane bar, its tab in a tabbed workspace and its tab while
// a pane is maximized, over a restored or connecting pane, on a desktop's bar
// and its fullscreen bar. Each of those names the session it switches. The
// terminal menu has it too, the way in for a window without the toolbar.
var (
	hitSwitchConnection             = tree.ID(shellHits, "switch-connection")
	hitPaneSwitchConnectionList     = tree.Sub(shellHits, tree.Name("pane-switch-connection"))
	hitPaneTabSwitchConnectionList  = tree.Sub(shellHits, tree.Name("pane-tab-switch-connection"))
	hitFocusTabSwitchConnectionList = tree.Sub(shellHits, tree.Name("focus-tab-switch-connection"))
)

// clickSwitchConnection opens the picker for the session a switch button names.
func (state *State) clickSwitchConnection(id gfx.ID) bool {
	switch {
	case id == hitSwitchConnection:
		state.openSwitchConnectionPicker(state.activeSessionID)
	case id.Scope() == hitPaneSwitchConnectionList, id.Scope() == hitPaneTabSwitchConnectionList, id.Scope() == hitFocusTabSwitchConnectionList:
		state.openSwitchConnectionPicker(uint32(item(id)))
	default:
		return false
	}
	return true
}

// declareSwitchConnectionButton is the switch button beside one connection.
func (state *State) declareSwitchConnectionButton(id gfx.ID) ui.Box {
	return state.declareIconButtonWithOptions(id, iconSwitchConnection, state.messages.SwitchConnection, false, iconButtonQuiet, 14, gfx.HitOptions{}).
		Size(barToolSize, barToolSize).Shrink(0)
}

// openSwitchConnectionPicker opens the new-tab picker to choose what replaces the
// session. Any session in a pane of the tab in front can be switched: a live
// terminal, one still connecting or failed, a restored one or a desktop.
func (state *State) openSwitchConnectionPicker(sessionID uint32) {
	if !state.terminalPage() {
		return
	}
	if _, ok := state.sessionByIDPointer(sessionID); !ok {
		return
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID))
	if !ok || workspaceID != state.deck.ActiveWorkspace() {
		return
	}
	state.openConnectPickerFor(sessionID)
}

// connectionChoice is what replaces a session: a saved host by ID, or a local
// terminal running shell (the default shell when it is zero). It is resolved
// from the picker's row when the row is chosen, so the shell list being read
// again while the confirmation is open cannot change which shell starts.
type connectionChoice struct {
	host  uint32
	local bool
	shell localshell.Choice
}

// switchConnectionChoice is the replacement a picker row stands for: a local
// shell or a saved host that opens in a pane. A web host opens in the browser
// and would leave the pane empty, so it is not offered.
func (state *State) switchConnectionChoice(target gfx.ID) (connectionChoice, bool) {
	switch {
	case target == hitConnectPickLocal:
		return connectionChoice{local: true}, true
	case target.Scope() == hitConnectPickShells:
		if index := item(target); index >= 0 && index < len(state.localShellMenu.choices) {
			return connectionChoice{local: true, shell: state.localShellMenu.choices[index]}, true
		}
	case target.Scope() == hitConnectPickList:
		if host, ok := state.hostByID(uint32(item(target))); ok && state.switchOffersHost(host) {
			return connectionChoice{host: host.ID}, true
		}
	}
	return connectionChoice{}, false
}

// switchOffersHost reports whether a saved host can replace a session. A
// terminal-only window, an elevated one among them, reaches no saved host:
// only this computer's shells replace a session there. A web host opens in
// the browser and would leave the pane empty.
func (state *State) switchOffersHost(host Host) bool {
	return !state.terminalOnly && !host.isWeb()
}

// chooseSwitchConnection acts on the picker's choice. A running session is only
// replaced after the user confirms; cancelling keeps it.
func (state *State) chooseSwitchConnection(sessionID uint32, target gfx.ID) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok {
		return
	}
	choice, ok := state.switchConnectionChoice(target)
	if !ok {
		return
	}
	if _, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID)); !ok {
		return
	}
	if !state.closeConfirmOff && sessionRunning(session) {
		state.tabsClose = tabsClose{session: sessionID, count: 1, running: []string{state.runningLabel(session)}, switchTo: &choice}
		state.modal = modalCloseTabs
		return
	}
	state.switchConnection(sessionID, choice)
}

// switchConnection closes the session and opens the choice in its pane, then
// gives the keyboard to the new terminal. A host is looked up again: the catalog
// may have changed while the question was open, and a host that is gone must
// not cost the user the terminal.
func (state *State) switchConnection(sessionID uint32, choice connectionChoice) {
	var host Host
	if !choice.local {
		if state.terminalOnly {
			return
		}
		var ok bool
		if host, ok = state.hostByID(choice.host); !ok || host.isWeb() {
			return
		}
	}
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID))
	if !ok {
		return
	}
	state.pauseSave++
	defer func() {
		state.pauseSave--
		state.save()
	}()
	state.endSession(sessionID, true)
	state.pendingWorkspace, state.pendingPane = workspaceID, paneID
	var opened *Session
	if choice.local {
		opened = state.openLocalTerminalWith(choice.shell)
	} else {
		opened = state.newHostSession(host)
	}
	state.pendingWorkspace, state.pendingPane = 0, 0
	// Binding the new session renamed the tab as syncWorkspaceAutoTitle does
	// for any tab, which leaves template and temporary workspaces their titles.
	if opened != nil {
		state.rebuildTabOptions()
	}
	state.refreshWorkspaceViews()
	if state.modal == modalNone && state.terminalPage() && state.pendingFocus.IsZero() {
		state.returnKeyboardToTerminal()
	}
}

// switching reports whether the picker is choosing a replacement for a session
// rather than a new tab.
func (palette *commandPalette) switching() bool {
	return palette.connect && palette.switchSession != 0
}
