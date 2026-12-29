package workbench

import (
	"github.com/vivaui/viva/gfx"
)

// The terminal-only interface is the window of a terminal application: tabs of
// local shells and nothing of host management around them. It is one switch
// over the rest of the preferences, not a rewrite of them: the sidebar's pages,
// the toolbar layouts and the startup choice keep what they hold, and the
// window shows them again as they were once the switch is off. Saved hosts,
// keys and notes are not touched either way.
//
// What the window keeps is what a terminal needs: its tabs, splits, find,
// history, completion, snippets, the assistant, and the window-bar switch and
// settings page that lead back. What it leaves out is every page but the
// terminals and settings, the panels of host management beside the panes
// (hosts, files, notes, monitor), the tool rails, and the commands, shortcuts
// and menu entries that would open any of them. The home of
// such a window is a terminal: it opens on one, its new-tab button starts one,
// and closing its last tab closes the window, as a terminal application does.

// hitTerminalOnlyToggle is the command palette's way in and out of the mode,
// so a window that shows nothing but terminals still has one.
var hitTerminalOnlyToggle = tree.ID(shellHits, "terminal-only-toggle")

// setTerminalOnly turns the terminal-only interface on or off and reports
// whether that changed anything. Turning it on closes the panels the mode has
// no room for; they are view state, not preferences, and reopen on demand.
func (state *State) setTerminalOnly(on bool) bool {
	if on {
		// The toolbars and the sidebar are not in this window: nor their editors.
		state.closeSettingsSheet()
	}
	if state.terminalOnly == on {
		return false
	}
	state.terminalOnly = on
	state.terminalOnlyAtomic.Store(on)
	if on {
		state.closeTerminalOnlyPanels()
		if !state.sectionInTerminalOnly(state.activeSection) {
			state.setActiveSection(sectionHosts)
		}
	}
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	return true
}

// IsEphemeralTerminalOnly reports whether this window is an external-launch
// local terminal window that has not been promoted to the full interface.
func (state *State) IsEphemeralTerminalOnly() bool {
	return state.isEphemeralTerminalOnly()
}

// CanShowNotes reports whether this window can display the Notes section
// (regular workbench windows rather than terminal-only or elevated windows).
// Safe to call from any goroutine (e.g. single-instance launch routing).
func (state *State) CanShowNotes() bool {
	return !state.terminalOnlyAtomic.Load() && !state.elevated
}

// isEphemeralTerminalOnly reports whether this window is an external-launch
// local terminal window that has not been promoted to the full interface.
func (state *State) isEphemeralTerminalOnly() bool {
	return state.ephemeralWindow && state.temporaryTerminalOnly
}

// persistedTerminalOnly returns the global TerminalOnly preference to write
// back to config.db, keeping a window-local temporary override from polluting
// the user's saved interface preference.
func (state *State) persistedTerminalOnly() bool {
	if state.temporaryTerminalOnly {
		return state.savedTerminalOnly
	}
	return state.terminalOnly
}

// chooseTerminalOnly is the user's switch between the interfaces, from the
// window bar, the command palette or the settings. Going local-terminal only
// hides much of the window at once, so it asks first and says what goes and
// how to come back; going back to the full window needs no question.
func (state *State) chooseTerminalOnly(on bool) {
	if state.elevated {
		return // an elevated window is only ever a terminal
	}
	if !on {
		wasTemporary := state.temporaryTerminalOnly
		state.temporaryTerminalOnly = false
		changed := state.setTerminalOnly(false)
		if wasTemporary {
			if state.savedTerminalOnly {
				state.savedTerminalOnly = false
				state.save()
			}
			return
		}
		if changed {
			state.savedTerminalOnly = false
			state.save()
		}
		return
	}
	if state.terminalOnly {
		return
	}
	m := state.messages
	state.openForm(formDialog{
		title: m.SettingsInterfaceConfirmTitle, description: m.SettingsInterfaceConfirmBody, submit: m.SettingsInterfaceConfirm,
		run: func(state *State, _ *formDialog) string {
			state.temporaryTerminalOnly = false
			state.savedTerminalOnly = true
			state.setTerminalOnly(true)
			state.openTerminalOnlyHome()
			state.save()
			return ""
		},
	})
}

// closeTerminalOnlyPanels closes the panels of host management beside the
// panes, in every tab: the hosts, notes and monitor panels and the context
// panel (files, details) a workspace keeps. The assistant stays as it is.
func (state *State) closeTerminalOnlyPanels() {
	if state.hostsPanel.open {
		state.hostsPanel.open, state.hostsPanel.resizing = false, false
		state.refitForHostsPanel()
	}
	state.closeMuxPanel()
	if state.history.panel.open {
		state.history.panel.open, state.history.panel.resizing = false, false
		state.refitForPanelEdge()
	}
	for _, sidebar := range state.noteSidebars {
		if sidebar.open {
			sidebar.open = false
			sidebar.stopCapture()
		}
	}
	state.closeDetachedSidePanel(sidePanelNotes)
	for i := len(state.moduleWindows.sessionPanels) - 1; i >= 0; i-- {
		w := state.moduleWindows.sessionPanels[i]
		if w == nil {
			continue
		}
		if w.panel == sidePanelMonitor {
			session, _ := state.sessionByIDPointer(w.sessionID)
			state.closeDetachedPanelWindow(w)
			state.stopRemoteStats(session)
			if state.monitorMenuSession == w.sessionID {
				state.monitorMenu = false
			}
			if state.remote.processDetails.fromMonitor && state.remote.session == w.sessionID {
				state.closeRemoteProcessDetails()
			}
		} else if w.panel == sidePanelFiles {
			session, _ := state.sessionByIDPointer(w.sessionID)
			state.closeDetachedPanelWindow(w)
			state.releaseIdleSFTP(session)
			if state.sftpMenu.session == w.sessionID {
				state.sftpMenu.open = false
			}
		}
	}
	if state.monitorShown(state.deck.ActiveWorkspace()) {
		state.closeMonitor()
	}
	for i := len(state.remoteWindows) - 1; i >= 0; i-- {
		if w := state.remoteWindows[i]; w != nil && !w.closed && w.inMainPanel {
			w.dispose()
		}
	}
	for _, workspace := range state.deck.Workspaces(nil) {
		if context, ok := state.deck.Context(workspace.ID); ok && (context.Open || context.MonitorOpen) {
			if context.MonitorOpen {
				if sid := state.workspaceActiveSessionID(workspace.ID); sid != 0 {
					if session, found := state.sessionByIDPointer(sid); found {
						state.stopRemoteStats(session)
					}
				}
			}
			context.Open = false
			context.MonitorOpen = false
			_ = state.deck.SetContext(workspace.ID, context)
			state.fitWorkspaceTerminals(workspace.ID)
		}
	}
}

// sectionInTerminalOnly reports whether the terminal-only window shows the
// section: the terminals, the settings page, the file-manager tabs a session
// already has, and a development build's own page.
func (state *State) sectionInTerminalOnly(section uint8) bool {
	switch section {
	case sectionTerminal, sectionSettings, sectionSFTP, sectionDocument, sectionDebug:
		return true
	}
	return false
}

// terminalOnlySection is the section the window shows in place of the one
// asked for. A page the mode leaves out gives way to the tab in front; with no
// tab left it stays the home section, which the action that emptied the
// window turns into a terminal or a closed window (openTerminalOnlyHome,
// leaveClosedTerminalOnly) before the next paint.
func (state *State) terminalOnlySection(section uint8) uint8 {
	if !state.terminalOnly || state.sectionInTerminalOnly(section) {
		return section
	}
	if state.deck.ActiveWorkspace() != 0 {
		return sectionTerminal
	}
	return sectionHosts
}

// terminalOnlyEmpty reports whether the terminal-only window has nothing in
// front: no terminal tab, no settings page and no file-manager tab, the state
// in which a full window shows its hosts page.
func (state *State) terminalOnlyEmpty() bool {
	return state.terminalOnly && !state.sectionInTerminalOnly(state.activeSection) &&
		state.deck.ActiveWorkspace() == 0 && !state.hasHostedTab()
}

// openTerminalOnlyHome opens a local terminal in a terminal-only window that
// has nothing in front, the way a terminal application's window always shows
// one: at launch, once the restored tabs are back, and after a page that was
// the last tab (the settings) goes away.
func (state *State) openTerminalOnlyHome() {
	if !state.terminalOnlyEmpty() || state.options.InitialLocalTerminal != nil {
		return
	}
	var session *Session
	if state.elevated {
		session = state.openLocalTerminalWith(state.elevatedShellChoice(state.takeElevatedShell()))
	} else {
		session = state.openLocalTerminal()
	}
	if session != nil {
		state.ActivatePane(session.ID)
		state.pendingFocus = state.activeTerminalFocusHit()
	}
}

// WindowShown is the window's app.Config.OnShow. A terminal-only window whose
// last tab was closed hides instead of closing while the application stays in
// the status area; brought back from there or the Dock, it opens on a fresh
// terminal, as a terminal application's reopened window does, instead of
// showing nothing.
func (state *State) WindowShown() {
	state.jmsHandlerQueried = false
	state.openTerminalOnlyHome()
}

// leaveClosedTerminalOnly is what a terminal-only window does once the user
// has closed its last tab: it closes, as a terminal application's window does.
// A host that cannot close the window gets a fresh terminal instead, so the
// window is never left with nothing in it.
func (state *State) leaveClosedTerminalOnly() {
	if !state.terminalOnlyEmpty() {
		return
	}
	if state.options.CloseWindow != nil {
		state.options.CloseWindow()
		return
	}
	state.openTerminalOnlyHome()
}

// shortcutInTerminalOnly reports whether the action is one the terminal-only
// window has: those that open a panel it leaves out are not bound there, so
// their keys reach the terminal.
func shortcutInTerminalOnly(action shortcutAction) bool {
	switch action {
	case shortcutSFTP, shortcutHostsPanel, shortcutSnippetPicker:
		return false
	}
	return true
}

// terminalOnlyWindowTool reports whether a window-bar tool is shown in the
// terminal-only window: the assistant, the switch that leads back to the full
// interface, the theme, the project link and the settings.
func terminalOnlyWindowTool(id gfx.ID) bool {
	switch id {
	case hitAIToggle, hitTerminalOnlyToggle, hitTheme, hitGitHub, hitWindowSettings:
		return true
	}
	return false
}

// navigationRailShown reports whether the shell lays the sidebar beside a page
// that does not fill the window. The terminal-only window has no pages to list,
// so it keeps the rail only where the tabs are listed down it.
func (state *State) navigationRailShown() bool {
	return !state.terminalOnly && !state.appNavigationPagesHidden() || state.verticalTabsInRail()
}

// navigationRailWidth is the width the sidebar takes from such a page.
func (state *State) navigationRailWidth() float32 {
	if state.navigationRailShown() {
		return navigationWidth
	}
	return 0
}

// navPageShown reports whether the sidebar has a row for the page.
func (state *State) navPageShown(page navPage) bool {
	return !state.terminalOnly && !state.appNavigationPagesHidden() && !state.hiddenNav.has(page)
}
