package workbench

import (
	"errors"
	"fmt"
	"log"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// MenuBar is the File/Edit/View menu the macOS application menu bar shows. Its
// entries are the shortcuts the user kept, so a remapped key shows the key the
// application listens for; a session-less window disables the entries that need
// one.
func (state *State) MenuBar() []app.Menu {
	hasSession := state.menuBarHasSession()
	hasTerminal := state.menuBarHasTerminal()
	item := func(action shortcutAction, disabled bool) app.MenuBarItem {
		entry := app.MenuBarItem{
			Title:    state.shortcutActionLabel(action),
			Disabled: disabled || state.appAccessBlocked(),
			OnSelect: func() gfx.EventResult { return state.runMenuAction(action) },
		}
		// AppKit runs a key equivalent when the window lets the chord through.
		// Keep the menu action clickable while the terminal owns its keys.
		if !state.menuBarTerminalInput || state.shortcutStaysInTerminal(action) {
			entry.Shortcut = state.shortcuts.chords.Chord(action)
		}
		return entry
	}
	view := []app.MenuBarItem{item(shortcutCommandPalette, false), item(shortcutAssistant, false)}
	// The terminal-only window has neither the hosts nor the files panel; their
	// entries go with their shortcuts.
	if !state.terminalOnly {
		view = append(view, item(shortcutHostsPanel, false), item(shortcutSFTP, !hasSession))
	}
	view = append(view,
		app.MenuBarItem{Separator: true},
		item(shortcutZoomIn, false),
		item(shortcutZoomOut, false),
		item(shortcutZoomReset, false),
	)
	return []app.Menu{
		{Title: state.messages.MenuFile, Items: []app.MenuBarItem{
			item(shortcutNewWindow, false),
			item(shortcutNewTab, false),
			item(shortcutLocalTerminal, false),
			{Separator: true},
			item(shortcutCloseTab, !hasSession),
			{Separator: true},
			item(shortcutSettings, false),
		}},
		{Title: state.messages.MenuEdit, Items: []app.MenuBarItem{
			item(shortcutCopy, !hasSession),
			item(shortcutPaste, !hasSession),
			{Separator: true},
			item(shortcutFind, !hasSession),
			{Separator: true},
			item(shortcutSelectAll, !hasTerminal),
		}},
		{Title: state.messages.MenuView, Items: view},
	}
}

// SyncMenuBar builds the menu bar now, if the window has one and the state it
// shows changed. The application calls it once at startup; Wake calls it after.
func (state *State) SyncMenuBar() { state.syncMenuBar() }

func (state *State) setMenuBarTerminalInput(terminal bool) {
	if state.menuBarTerminalInput != terminal {
		state.menuBarTerminalInput = terminal
		state.syncMenuBar()
	}
}

func (state *State) syncMenuBar() {
	if state.setMenuBar == nil || state.menuBarInactive {
		return
	}
	signature := fmt.Sprintf("%t|%t|%t|%t|%d|%s|%d|%t|%t", state.appAccessBlocked(), state.terminalOnly, state.menuBarHasSession(), state.menuBarHasTerminal(), state.activeSessionID, state.messages.MenuFile, state.shortcuts.revision, state.menuBarTerminalInput, state.terminalCtrlWCloseTab)
	if signature == state.menuBarSig {
		return
	}
	state.menuBarSig = signature
	if err := state.setMenuBar(state.MenuBar()); err != nil && !errors.Is(err, app.ErrUnsupported) {
		log.Print("motty: application menu bar: ", err)
	}
}

func (state *State) menuBarSession() (*Session, bool) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term == nil {
		return nil, false
	}
	return session, true
}

func (state *State) menuBarHasSession() bool {
	_, ok := state.menuBarSession()
	return ok
}

func (state *State) menuBarHasTerminal() bool {
	session, ok := state.menuBarSession()
	return ok && session.desk == nil
}

// runMenuAction runs one of the window's own shortcut actions from a menu
// choice, on the event-loop thread, and returns what it did. A native menu runs
// the entry outside the window's event handlers; the application carries the
// result out on the window, so a command chosen from the menu moves the
// keyboard exactly as its shortcut does.
func (state *State) runMenuAction(action shortcutAction) gfx.EventResult {
	if state.closed || state.callbacksClosed.Load() || state.appAccessBlocked() {
		return gfx.EventResult{}
	}
	defer state.syncWindowTitle()
	result := state.executeShortcut(action)
	// The menu writes the clipboard itself so a failure reaches the user as a
	// notice; the field is cleared so the runtime does not write it again.
	if result.ClipboardText != "" && state.options.SetClipboardText != nil {
		if err := state.options.SetClipboardText(result.ClipboardText); err != nil {
			// The main window does not paint state.status, so the failure has to
			// reach the user through the action notice, which asks for its own
			// repaint.
			state.showActionFailure(state.messages.MenuCopy, err, state.messages.ActionFeedback.ClipboardFailed)
		}
		result.ClipboardText = ""
	}
	return result
}
