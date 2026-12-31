package workbench

import (
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// The zero value preserves the traditional behavior, including existing profiles
// that have no setting yet. The protected modes consume the first Ctrl+C and
// send one normal terminal chord on a deliberate second unselected press.
type terminalCtrlCMode string

const (
	ctrlCClassic terminalCtrlCMode = ""
	ctrlCLocal   terminalCtrlCMode = "local"
	ctrlCAll     terminalCtrlCMode = "all"

	ctrlCDoublePress = 500 * time.Millisecond
)

var terminalCtrlCChoices = [...]terminalCtrlCMode{ctrlCClassic, ctrlCLocal, ctrlCAll}

func normalizeTerminalCtrlCMode(mode terminalCtrlCMode) terminalCtrlCMode {
	switch mode {
	case ctrlCLocal, ctrlCAll:
		return mode
	default:
		return ctrlCClassic
	}
}

func (state *State) terminalCtrlCLabel(mode terminalCtrlCMode) string {
	switch mode {
	case ctrlCLocal:
		return state.messages.SettingsTerminalCtrlCLocal
	case ctrlCAll:
		return state.messages.SettingsTerminalCtrlCAll
	default:
		return state.messages.SettingsTerminalCtrlCClassic
	}
}

// The gesture belongs to a pane's current shell, not just its session number.
// A successful copy never arms an interrupt: repeated copying is safe.
type ctrlCGuard struct {
	armed                *terminal
	armedAt, armedOpened time.Duration
}

func (state *State) cancelCtrlCArm() {
	state.ctrlCGuard.armed = nil
}

// An ordinary key or mouse/IME input between presses starts a new gesture.
// Modifier presses/releases (including letting go of Control) do not count.
func (state *State) observeCtrlCKey(event gfx.KeyEvent) {
	if state.ctrlCGuard.armed == nil || event.Release || event.Key.IsModifier() {
		return
	}
	if !event.Repeat && !(event.Modifiers == gfx.ModifierControl && strings.EqualFold(event.Text, "c")) {
		state.cancelCtrlCArm()
	}
}

func (state *State) ctrlCProtected(session *Session) bool {
	return state.terminalCtrlCMode == ctrlCAll ||
		state.terminalCtrlCMode == ctrlCLocal && session.isLocal()
}

// ctrlCShortcut protects Copy and any Ctrl+C left to the terminal.
func (state *State) ctrlCShortcut(event gfx.KeyEvent, chord keymap.Chord) (gfx.EventResult, bool) {
	session := state.runningTerminalSession(event.Target)
	if session == nil || !state.ctrlCProtected(session) ||
		state.terminalMenu.open || state.openMenuScroll() != nil ||
		state.notesOverlayOpen() || state.monitorProcessDetailsOpen() {
		state.cancelCtrlCArm()
		return gfx.EventResult{}, false
	}

	guard := &state.ctrlCGuard
	terminal := session.term
	handled := gfx.EventResult{Handled: true}
	if event.Release {
		terminal.consumeAcceptedKey(event)
		return handled, true
	}
	// A held C never becomes a second press, or repeatedly interrupts after
	// a completed gesture. Legacy terminals need not deliver key-up at all.
	if event.Repeat {
		return handled, true
	}
	// The shortcut router leaves Accept suggestion to the terminal UI. Give
	// it the chord before protecting a Ctrl+C that would reach the shell.
	if chord == state.shortcuts.chords.Chord(shortcutAcceptSuggestion) {
		if state.completion.list.sessionID == session.ID {
			if result, handled := state.completionKey(event); handled {
				state.cancelCtrlCArm()
				return result, true
			}
		}
		if state.ghostKey(session, event) {
			state.cancelCtrlCArm()
			return handled, true
		}
	}
	if terminal.selection.selected {
		state.cancelCtrlCArm()
		terminal.noteAcceptedKey(event)
		return state.copySelection(session), true
	}
	now := state.now()
	if guard.armed == terminal && guard.armedOpened == terminal.shellOpened &&
		now >= guard.armedAt && now-guard.armedAt <= ctrlCDoublePress {
		guard.armed = nil
		// OnShortcut consumes the physical press before the framework records
		// it as held. Send a complete logical press/release here so negotiated
		// keyboard protocols never see a key stuck down. The gesture belongs
		// to this pane even when its tab is broadcasting to other shells.
		result := state.terminalKeyWithBroadcast(session, event, false)
		release := event
		release.Release = true
		state.terminalKeyWithBroadcast(session, release, false)
		terminal.noteAcceptedKey(event)
		return result, true
	}
	guard.armed, guard.armedAt, guard.armedOpened = terminal, now, terminal.shellOpened
	terminal.noteAcceptedKey(event)
	return handled, true
}
