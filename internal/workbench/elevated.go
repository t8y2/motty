package workbench

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
	"motty/internal/localshell"
)

// An elevated window is a window of the copy of the program that StartElevated
// started with administrator rights, to give the user a terminal of an
// administrator. The system keeps that copy apart from the ordinary one on
// purpose: a process cannot type into a process of higher rights, which is what
// stops a program running as the user from typing into an administrator's shell.
// This is therefore a second program instance, not a tab with other rights, and
// it follows from that:
//
//   - It never writes the profile. Two copies of the program writing one
//     configuration store would issue the same stamp twice, and everything an
//     elevated process writes is owned by the administrator. It reads the user's
//     settings once, for the look and the terminal's behavior, and keeps what
//     the user does in this window to this window.
//   - It is a terminal and nothing else: no saved hosts or connections, no saved
//     passwords, no assistant (an agent connected to the program would be an
//     agent in an administrator's shell), no sync, no updates, no command history
//     recorded. Its interface is the terminal-only one, which cannot be left.
//   - A request to open another one is a request from a process of lower rights,
//     since any process of the user's can send it, so it can only name a shell the
//     computer itself lists; see elevatedShellChoice. For the same reason the
//     profile it reads cannot choose a program to run, nor lines for a shell to
//     type: see limitToElevatedTerminals.

// ElevatedTerminalFlag is the launch argument that makes a copy of the program
// an elevated one, with the shell of its first terminal after "=".
const ElevatedTerminalFlag = "--elevated-terminal"

// ElevatedTerminalArgs is the command line that starts an elevated copy whose
// first terminal runs shell. An empty shell is the default one.
func ElevatedTerminalArgs(shell string) []string {
	if shell == "" {
		return []string{ElevatedTerminalFlag}
	}
	return []string{ElevatedTerminalFlag + "=" + shell}
}

// ParseElevatedTerminal reads the launch arguments of an elevated copy: exactly
// one, the flag with or without a shell. Anything else is not one.
func ParseElevatedTerminal(args []string) (shell string, ok bool) {
	if len(args) != 1 {
		return "", false
	}
	if args[0] == ElevatedTerminalFlag {
		return "", true
	}
	shell, ok = strings.CutPrefix(args[0], ElevatedTerminalFlag+"=")
	return shell, ok && shell != ""
}

// WindowTitle is the name the system gives this window in its taskbar and window
// list. An elevated window says so, because the window itself has no title bar
// to carry it.
func (state *State) WindowTitle(product string) string {
	if state.elevated {
		return fmt.Sprintf("%s (%s)", product, state.messages.Administrator)
	}
	return product
}

// openProfile loads the profile for a window. An elevated window reads the
// user's store without opening it for writing: no store comes back, so nothing
// it does can reach the file.
func (state *State) openProfile() (*configstore.Store, savedState, *configBase, loadReport, error) {
	if state.elevated {
		saved, base := readElevatedProfile(state.options.StatePath)
		return nil, saved, base, loadReport{outcome: loadOK}, nil
	}
	return openConfig(state.options.StatePath, state.windowID)
}

// readElevatedProfile is the user's saved settings, or the defaults when the
// store cannot be read: one that is missing, damaged, busy or from a newer build
// is left exactly as it is, and the window simply looks as a new one does. The
// window records of the user's windows are not read: this window shows no tabs
// of theirs, and takes no place of theirs.
func readElevatedProfile(path string) (savedState, *configBase) {
	fresh := savedState{Version: stateFileVersion, HostCatalogVersion: hostCatalogSchemaVersion, ShortcutVersion: shortcutSchemaVersion}
	entries, local, err := configstore.ReadOnly(path, configFormat)
	if err != nil {
		return fresh, newConfigBase()
	}
	saved, base, err := joinState(entries, local[localKey])
	if err != nil {
		return fresh, newConfigBase()
	}
	// A window of its own, not the first: it has no window record to name.
	saved = applyWindowState(saved, nil, 2)
	// An elevated window has no notes interface and never writes the profile, so
	// it must not load the user's notes, restore note sidebars, or watch linked
	// note files with administrator rights.
	saved.Notes, saved.NoteFolders, saved.NoteSidebars, saved.NoteView = nil, nil, nil, savedNoteView{}
	return saved, base
}

// limitToElevatedTerminals turns what a restored profile asked for into what an
// elevated window is: a terminal-only one that starts nothing of the user's.
// It runs after the profile is applied and before the first terminal is chosen.
func (state *State) limitToElevatedTerminals() {
	if !state.elevated {
		return
	}
	state.setTerminalOnly(true)
	// What a launch opens, and what a restart restores, are the user's own
	// choices for their window: saved hosts would connect, and a local startup
	// would not be the shell that was asked for.
	state.startupEnabled, state.startupLocal, state.startupShell, state.startupHosts = false, false, "", nil
	state.restoreConnect = restoreConnectOff
	// Nothing typed here is kept for the user's later completion, and closing
	// the window never asks what to do with its windows next time.
	state.history.on = false
	state.keepWindows = keepWindowsNever
	state.updateAtStart = false
	state.sync = syncState{}
	state.closeAction = closeQuits
	// The profile is a file any process of the user's can write, so nothing in it
	// may choose what runs with the administrator's rights: the lines a shell types
	// when it starts and the arguments it is launched with are dropped, and the
	// default shell stands only when it is one the computer lists itself.
	state.localStartupCommands, state.localShellArgs = nil, nil
	if state.elevatedShellChoice(state.localShell).Path == "" {
		state.localShell = ""
	}
}

// takeElevatedShell is the shell the window's first terminal was asked to run,
// once: later terminals of the window start the default one.
func (state *State) takeElevatedShell() string {
	shell := state.elevatedShell
	state.elevatedShell = ""
	return shell
}

// elevatedShellChoice is the shell a request names, when the computer lists it
// itself: the request comes from a process of lower rights and must not be able
// to run a program of its own choosing with the administrator's.
func (state *State) elevatedShellChoice(shell string) localshell.Choice {
	if shell == "" {
		return localshell.Choice{}
	}
	if distro, ok := localshell.WSLDistro(shell); ok {
		return localshell.Choice{Name: localshell.WSLName(distro), Path: shell}
	}
	if !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	for _, choice := range state.localShellMenu.choices {
		if strings.EqualFold(choice.Path, shell) {
			return choice
		}
	}
	return localshell.Choice{}
}

// openElevatedShell opens a terminal for a request that reached this window from
// outside: a second request to the same elevated copy.
func (state *State) openElevatedShell(shell string) {
	state.pendingWorkspace, state.pendingPane = 0, 0
	if session := state.openLocalTerminalWith(state.elevatedShellChoice(shell)); session != nil {
		state.ActivatePane(session.ID)
		state.pendingFocus = state.activeTerminalFocusHit()
	}
}

// elevatedHidesTool is the window-bar tools an elevated window leaves out: the
// assistant, the settings (its changes would be kept nowhere), notes, and the
// switch to the full interface, which an elevated window does not have.
func elevatedHidesTool(id gfx.ID) bool {
	switch id {
	case hitAIToggle, hitWindowSettings, hitTerminalOnlyToggle, hitNotesPanel:
		return true
	}
	return false
}

// declareElevatedBadge says in the window bar that this window runs with
// administrator rights. The window has no title bar of the system's to say it,
// and what is typed here is not what is typed in a window of the user's.
func (state *State) declareElevatedBadge(c ui.C) {
	if !state.elevated {
		return
	}
	pal := state.pal
	ui.Row(c).Height(barButtonSize).Shrink(0).Items(ui.Center).PadSides(0, 8, 0, 8).MarginSides(0, barGap+2, 0, 0).
		Radius(radius.item).Background(withAlpha(pal.warning, 0.16)).Children(func() {
		ui.Icon(c, lucideIcons[iconShield]).Size(14, 14).Shrink(0).Color(pal.warning).MarginSides(0, 6, 0, 0)
		ui.Text(c, state.messages.Administrator).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.warning).LineHeight(20).Shrink(0)
	})
}

// canStartElevated reports whether the window offers an elevated terminal: the
// system has a way to ask, and this window does not already have the rights.
func (state *State) canStartElevated() bool {
	return state.options.StartElevated != nil && !state.elevated
}

// startElevatedTerminal asks for an elevated copy whose first terminal runs
// shell. A refused consent prompt is the user's answer and says nothing more.
func (state *State) startElevatedTerminal(shell string) {
	if !state.canStartElevated() {
		return
	}
	err := state.options.StartElevated(ElevatedTerminalArgs(shell))
	if err != nil && !errors.Is(err, app.ErrElevationDeclined) {
		state.status = fmt.Sprintf(state.messages.StatusElevatedFailedFmt, err)
	}
}

// hitLocalShellPickerElevated is the shield beside a shell in the Local Terminal
// menu, which starts it with administrator rights.
var hitLocalShellPickerElevated = tree.Sub(localShellPickerHits, tree.Name("local-shell-picker-elevated"))

// hitLocalTerminalElevated is the command palette's way to the same, for the
// default shell.
var hitLocalTerminalElevated = tree.ID(shellHits, "local-terminal-elevated")

// paintLocalShellElevated is the shield that starts a shell of the Local Terminal
// menu with administrator rights. It is an icon alone, so its name is its hint.
func (state *State) paintLocalShellElevated(canvas *gfx.Canvas, id gfx.ID, slot gfx.Rect) {
	state.paintIconButton(canvas, id, iconShield,
		gfx.Rect{X: slot.X + (slot.Width-24)/2, Y: slot.Y + (slot.Height-22)/2, Width: 24, Height: 22},
		state.messages.LocalShellElevated, false, iconButtonQuiet, state.pal.surface)
}

// clickLocalShellPickerElevated runs the shield of the Local Terminal menu.
func (state *State) clickLocalShellPickerElevated(id gfx.ID) bool {
	index, ok := id.In(hitLocalShellPickerElevated)
	if !ok || index < 0 || index >= len(state.localShellMenu.choices) {
		return false
	}
	choice := state.localShellMenu.choices[index]
	state.localShellPicker.open = false
	state.startElevatedTerminal(choice.Path)
	return true
}
