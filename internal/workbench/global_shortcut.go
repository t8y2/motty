package workbench

import (
	"errors"
	"fmt"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// savedGlobalShortcut persists the user's system-wide toggle hotkey on this
// device. An absent value means no global hotkey is registered.
type savedGlobalShortcut struct {
	Key       string `json:"key"`
	Modifiers uint8  `json:"modifiers"`
}

const globalShortcutRequiredModifiers = gfx.ModifierControl | gfx.ModifierAlt | gfx.ModifierMeta
const globalShortcutAllowedModifiers = globalShortcutRequiredModifiers | gfx.ModifierShift

// chordToGlobalShortcut converts a keymap.Chord into an app.GlobalShortcut that
// Viva's system-wide hotkey backends accept. It requires at least one of
// Control, Alt or Command (Shift may be combined with them) so a global binding
// cannot hijack plain typing across other applications.
func chordToGlobalShortcut(chord keymap.Chord) (app.GlobalShortcut, bool) {
	if !chord.Valid() || chord.Button != gfx.PointerButtonNone {
		return app.GlobalShortcut{}, false
	}
	if chord.Modifiers&globalShortcutRequiredModifiers == 0 || chord.Modifiers&^globalShortcutAllowedModifiers != 0 {
		return app.GlobalShortcut{}, false
	}
	if chord.Key == gfx.KeyUnknown {
		switch {
		case chord.Char >= 'a' && chord.Char <= 'z':
			return app.GlobalShortcut{Modifiers: chord.Modifiers, Key: string(chord.Char - ('a' - 'A'))}, true
		case chord.Char >= '0' && chord.Char <= '9':
			return app.GlobalShortcut{Modifiers: chord.Modifiers, Key: string(chord.Char)}, true
		case chord.Char == ' ':
			return app.GlobalShortcut{Modifiers: chord.Modifiers, Key: "SPACE"}, true
		default:
			return app.GlobalShortcut{}, false
		}
	}
	var name string
	switch chord.Key {
	case gfx.KeyF1:
		name = "F1"
	case gfx.KeyF2:
		name = "F2"
	case gfx.KeyF3:
		name = "F3"
	case gfx.KeyF4:
		name = "F4"
	case gfx.KeyF5:
		name = "F5"
	case gfx.KeyF6:
		name = "F6"
	case gfx.KeyF7:
		name = "F7"
	case gfx.KeyF8:
		name = "F8"
	case gfx.KeyF9:
		name = "F9"
	case gfx.KeyF10:
		name = "F10"
	case gfx.KeyF11:
		name = "F11"
	case gfx.KeyF12:
		name = "F12"
	case gfx.KeyEnter:
		name = "ENTER"
	case gfx.KeyEscape:
		name = "ESCAPE"
	case gfx.KeyTab:
		name = "TAB"
	default:
		return app.GlobalShortcut{}, false
	}
	return app.GlobalShortcut{Modifiers: chord.Modifiers, Key: name}, true
}

func restoreGlobalToggleShortcut(saved *savedGlobalShortcut) keymap.Chord {
	if saved == nil || saved.Key == "" {
		return keymap.Chord{}
	}
	chord, ok := keymap.Parse(gfx.Modifiers(saved.Modifiers), saved.Key)
	if !ok {
		return keymap.Chord{}
	}
	if _, valid := chordToGlobalShortcut(chord); !valid {
		return keymap.Chord{}
	}
	return chord
}

func savedGlobalToggleShortcut(chord keymap.Chord) *savedGlobalShortcut {
	if _, ok := chordToGlobalShortcut(chord); !ok {
		return nil
	}
	return &savedGlobalShortcut{Key: chord.Name(), Modifiers: uint8(chord.Modifiers)}
}

// GlobalToggleShortcut returns the configured system-wide show/hide hotkey, if
// one is bound.
func (state *State) GlobalToggleShortcut() (app.GlobalShortcut, bool) {
	if state == nil {
		return app.GlobalShortcut{}, false
	}
	return chordToGlobalShortcut(state.globalToggleShortcut)
}

func (state *State) globalToggleLabel() string {
	if state.globalToggleText == "" {
		return "—"
	}
	return state.globalToggleText
}

func (state *State) setGlobalToggleChord(chord keymap.Chord) {
	if _, ok := chordToGlobalShortcut(chord); !ok {
		state.globalToggleShortcut = keymap.Chord{}
		state.globalToggleText = "—"
		return
	}
	state.globalToggleShortcut = chord
	state.globalToggleText = chordLabel(chord)
}

func (state *State) openGlobalShortcutCapture() {
	if state.options.SetGlobalToggleShortcut == nil {
		return
	}
	state.globalShortcutCapture = true
	state.shortcutCapture = shortcutNone
	state.shortcutError = ""
	state.modal = modalShortcutCapture
	// Temporarily release the active OS hotkey while recording so pressing the
	// existing binding does not hide the window instead of being captured.
	if _, ok := chordToGlobalShortcut(state.globalToggleShortcut); ok && !state.globalShortcutSuspended {
		_ = state.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false)
		state.globalShortcutSuspended = true
	}
}

func (state *State) captureGlobalShortcut(event gfx.KeyEvent, chord keymap.Chord) gfx.EventResult {
	if event.Repeat {
		return gfx.EventResult{Handled: true}
	}
	global, ok := chordToGlobalShortcut(chord)
	if !ok {
		state.shortcutError = state.messages.ShortcutsGlobalInvalid
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if conflict := state.shortcuts.boundAction(chord); conflict != shortcutNone {
		state.shortcutError = fmt.Sprintf(state.messages.ShortcutsConflictFmt, state.shortcutActionLabel(conflict))
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if owner := state.snippetNamed(chord); owner != "" {
		state.shortcutError = fmt.Sprintf(state.messages.ShortcutsConflictFmt, owner)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.options.SetGlobalToggleShortcut != nil {
		if err := state.options.SetGlobalToggleShortcut(global, true); err != nil {
			if errors.Is(err, app.ErrUnsupported) {
				state.shortcutError = state.messages.ShortcutsGlobalUnsupported
			} else {
				state.shortcutError = fmt.Sprintf(state.messages.ShortcutsGlobalRegisterFailedFmt, err)
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	state.setGlobalToggleChord(chord)
	state.globalShortcutSuspended = false
	state.globalShortcutCapture = false
	state.modal = modalNone
	state.shortcutError = ""
	state.save()
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) clearGlobalToggleShortcut() {
	state.unbindGlobalToggleShortcut()
	state.globalShortcutSuspended = false
	state.globalShortcutCapture = false
	state.modal = modalNone
	state.shortcutError = ""
	state.save()
}

func (state *State) unbindGlobalToggleShortcut() {
	if state.options.SetGlobalToggleShortcut != nil && (state.globalToggleShortcut.Valid() || state.globalShortcutSuspended) {
		_ = state.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false)
	}
	state.globalShortcutSuspended = false
	state.setGlobalToggleChord(keymap.Chord{})
}

func (state *State) cancelShortcutCapture() {
	state.resumeSuspendedGlobalShortcut()
	state.modal = modalNone
	state.shortcutCapture = shortcutNone
	state.globalShortcutCapture = false
	state.shortcutError = ""
}

func (state *State) resumeSuspendedGlobalShortcut() {
	if !state.globalShortcutSuspended {
		return
	}
	state.globalShortcutSuspended = false
	if global, ok := chordToGlobalShortcut(state.globalToggleShortcut); ok && state.options.SetGlobalToggleShortcut != nil {
		_ = state.options.SetGlobalToggleShortcut(global, true)
	}
}
