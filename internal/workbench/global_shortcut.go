package workbench

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/snippetimport"
)

// ErrGlobalShortcutSuperseded indicates that a newer request replaced a pending binding.
var ErrGlobalShortcutSuperseded = errors.New("global shortcut request superseded")

// GlobalShortcutPortal requests a user-selected binding. Request reports
// the desktop's decision on the UI thread after it returns.
type GlobalShortcutPortal struct {
	Request func(app.GlobalShortcut, func(app.GlobalShortcutResult)) error
	// Binding returns a zero chord for an empty registration and false
	// when the desktop's stored shortcuts cannot be queried.
	Binding func() (keymap.Chord, bool)
}

func (portal *GlobalShortcutPortal) hasBinding(chord keymap.Chord, fallback bool) bool {
	if actual, known := portal.Binding(); known {
		return sameGlobalShortcut(actual, chord)
	}
	return fallback
}

// savedGlobalShortcut persists the user's system-wide toggle hotkey on this
// device. A nil pointer in savedState means this device has never recorded a
// choice (so the default applies); a non-nil pointer with an empty Key means
// the user explicitly cleared the binding and wants it to stay unbound.
type savedGlobalShortcut struct {
	Key            string `json:"key"`
	Modifiers      uint8  `json:"modifiers"`
	PortalApproved bool   `json:"portal_approved,omitempty"`
}

// defaultGlobalToggleShortcut is the out-of-the-box system-wide show/hide
// hotkey: Ctrl+Alt+M (M for Motty), chosen to avoid common OS/desktop bindings
// and all built-in Motty shortcuts across Windows, macOS and Linux.
func defaultGlobalToggleShortcut() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'm'}
}

const globalShortcutRequiredModifiers = gfx.ModifierControl | gfx.ModifierAlt | gfx.ModifierMeta
const globalShortcutAllowedModifiers = globalShortcutRequiredModifiers | gfx.ModifierShift

// The digit and punctuation keys of a US keyboard, and what Shift types on each.
const (
	unshiftedKeyChars = "`1234567890-=[]\\;',./"
	shiftedKeyChars   = "~!@#$%^&*()_+{}|:\"<>?"
)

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
		char := chord.Char
		if chord.Modifiers&gfx.ModifierShift != 0 {
			// The event carries the character Shift types; the OS wants the key.
			if at := strings.IndexByte(shiftedKeyChars, char); at >= 0 {
				char = unshiftedKeyChars[at]
			}
		}
		switch {
		case char >= 'a' && char <= 'z':
			return app.GlobalShortcut{Modifiers: chord.Modifiers, Key: string(char - ('a' - 'A'))}, true
		case strings.IndexByte(unshiftedKeyChars, char) >= 0:
			return app.GlobalShortcut{Modifiers: chord.Modifiers, Key: string(char)}, true
		case char == ' ':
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

// sameGlobalShortcut reports whether two chords register the same key. With
// Shift, an event may carry ~ where the desktop names the key `.
func sameGlobalShortcut(a, b keymap.Chord) bool {
	first, ok := chordToGlobalShortcut(a)
	second, valid := chordToGlobalShortcut(b)
	return ok && valid && first == second
}

func (state *State) restoreGlobalToggleShortcut(saved *savedGlobalShortcut) {
	if saved == nil {
		// Fresh install or upgrade from a build before this setting existed:
		// adopt the default unless an existing in-app shortcut or snippet
		// already claims it.
		def := defaultGlobalToggleShortcut()
		if state.options.GlobalShortcutPortal != nil || state.shortcuts.boundAction(def) != shortcutNone || state.snippetNamed(def) != "" {
			state.setGlobalToggleChord(keymap.Chord{})
			return
		}
		state.setGlobalToggleChord(def)
		return
	}
	if saved.Key == "" {
		state.setGlobalToggleChord(keymap.Chord{})
		return
	}
	chord, ok := keymap.Parse(gfx.Modifiers(saved.Modifiers), saved.Key)
	if !ok {
		state.setGlobalToggleChord(keymap.Chord{})
		return
	}
	if _, valid := chordToGlobalShortcut(chord); !valid {
		state.setGlobalToggleChord(keymap.Chord{})
		return
	}
	// Preserve an X11 choice without claiming the portal has accepted it.
	if state.options.GlobalShortcutPortal != nil && !saved.PortalApproved {
		state.setGlobalToggleChord(keymap.Chord{})
		state.globalToggleChoice = chord
		return
	}
	state.setGlobalToggleChord(chord)
	state.globalToggleApproved = saved.PortalApproved
}

// ApplyGlobalToggleShortcut makes the configured system-wide toggle hotkey the
// one the OS holds, or releases it when the state binds none. The first window
// of a run applies it as it opens; a window the application lock started applies
// it again once the profile loads, because the chord the lock hid is the one the
// OS must hold from then on. A suspended binding belongs to the capture dialog
// and is left to it.
func (state *State) ApplyGlobalToggleShortcut() {
	state.applyGlobalToggleShortcut(toggleStartup)
}

func (state *State) applyGlobalToggleShortcut(request toggleRequest) {
	if state == nil || state.options.SetGlobalToggleShortcut == nil || state.globalShortcutSuspended {
		return
	}
	chord := state.globalToggleChoice
	global, bound := chordToGlobalShortcut(chord)
	if portal := state.options.GlobalShortcutPortal; bound && portal != nil {
		if state.appLockCold() {
			// A locked profile cannot save a migration or a refusal.
			bound = state.globalToggleApproved && portal.hasBinding(chord, false)
		} else if !state.globalToggleApproved {
			// Older builds saved even a dismissed Ctrl+Alt+M.
			bound = portal.hasBinding(chord, chord != defaultGlobalToggleShortcut())
		}
	}
	if !bound {
		// A profile that binds nothing releases what a start before it assumed,
		// so the default a locked window registered never outlives it.
		_ = state.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false)
		return
	}
	if err := state.bindGlobalToggleShortcut(chord, global, request); err != nil {
		state.noteGlobalShortcutError(err, request != toggleStartup)
		return
	}
	state.clearGlobalShortcutError()
}

func (state *State) savedGlobalToggleShortcut() *savedGlobalShortcut {
	chord := state.globalToggleChoice
	if _, ok := chordToGlobalShortcut(chord); !ok {
		// Record an explicit empty key so deleting the global shortcut stays
		// unbound across restarts instead of taking the default back.
		return &savedGlobalShortcut{}
	}
	return &savedGlobalShortcut{Key: chord.Name(), Modifiers: uint8(chord.Modifiers), PortalApproved: state.globalToggleApproved}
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
	state.globalToggleChoice = chord
	if _, ok := chordToGlobalShortcut(chord); !ok {
		if state.globalToggleShortcut.Valid() {
			state.clearGlobalShortcutError()
		}
		state.globalToggleShortcut = keymap.Chord{}
		state.globalToggleApproved = false
		state.globalToggleText = "—"
		return
	}
	if state.globalToggleShortcut != chord {
		state.globalToggleApproved = false
		state.clearGlobalShortcutError()
	}
	state.globalToggleShortcut = chord
	state.globalToggleText = chordLabel(chord)
}

func (state *State) globalShortcutErrorText(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, app.ErrUnsupported) {
		return state.messages.ShortcutsGlobalUnsupported
	}
	return fmt.Sprintf(state.messages.ShortcutsGlobalRegisterFailedFmt, err)
}

func (state *State) clearGlobalShortcutError() {
	state.globalToggleErr = nil
	state.globalToggleError = ""
}

func (state *State) refreshGlobalShortcutError() {
	if state.globalToggleErr == nil {
		state.globalToggleError = ""
		return
	}
	state.globalToggleError = state.globalShortcutErrorText(state.globalToggleErr)
}

// NoteGlobalShortcutError records a registration failure the user asked for,
// such as a reset or restoring a binding after an edit, so it is shown on the
// Settings row and raised as a failure notice until a valid binding succeeds
// or the shortcut is cleared.
func (state *State) NoteGlobalShortcutError(err error) {
	state.noteGlobalShortcutError(err, true)
}

// noteGlobalShortcutError records a registration failure so it is shown on
// the Settings row until a valid binding succeeds or the shortcut is cleared.
// notify raises it as a failure notice as well. Startup failures do not, on
// any platform: a hotkey another application or the system already holds (or
// a desktop session without global shortcut support) would otherwise pop up
// an error on every launch, while Settings still explains it.
func (state *State) noteGlobalShortcutError(err error, notify bool) {
	if state == nil || err == nil {
		return
	}
	detail := state.globalShortcutErrorText(err)
	state.globalToggleErr = err
	state.globalToggleError = detail
	if errors.Is(err, app.ErrUnsupported) {
		return
	}
	if !notify {
		log.Printf("motty: %s: %v", state.messages.ShortcutGlobalToggle, err)
		return
	}
	state.showActionFailure(state.messages.ShortcutGlobalToggle, err, detail)
}

func (state *State) openGlobalShortcutCapture() {
	if state.options.SetGlobalToggleShortcut == nil {
		return
	}
	state.globalShortcutCapture = true
	state.shortcutCapture = shortcutNone
	state.shortcutError = ""
	state.modal = modalShortcutCapture
	// Temporarily release an active OS hotkey while recording so pressing the
	// existing binding does not hide the window instead of being captured.
	// A portal request may still be in flight even without a saved chord.
	active := state.globalToggleErr == nil && state.globalToggleShortcut.Valid() && !state.globalShortcutSuspended
	if state.options.GlobalShortcutPortal != nil || active {
		_ = state.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false)
		state.globalShortcutSuspended = state.globalToggleShortcut.Valid()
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
		if err := state.bindGlobalToggleShortcut(chord, global, toggleEdit); err != nil {
			state.shortcutError = state.globalShortcutErrorText(err)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	state.globalShortcutSuspended = false
	state.globalShortcutCapture = false
	state.modal = modalNone
	state.shortcutError = ""
	if state.options.GlobalShortcutPortal == nil {
		state.setGlobalToggleChord(chord)
		state.clearGlobalShortcutError()
		state.save()
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

type toggleRequest uint8

const (
	toggleStartup toggleRequest = iota
	toggleEdit
	toggleResume
)

func (state *State) bindGlobalToggleShortcut(chord keymap.Chord, global app.GlobalShortcut, request toggleRequest) error {
	return bindGlobalToggleShortcutChecked(state, chord, global, request, nil, nil)
}

// bindGlobalToggleShortcutChecked optionally checks an asynchronous edit before accepting it.
func bindGlobalToggleShortcutChecked(state *State, chord keymap.Chord, global app.GlobalShortcut, request toggleRequest, accept func() bool, complete func(bool)) error {
	portal := state.options.GlobalShortcutPortal
	if portal == nil {
		return state.options.SetGlobalToggleShortcut(global, true)
	}
	origin := state
	return portal.Request(global, func(result app.GlobalShortcutResult) {
		if errors.Is(result.Err, ErrGlobalShortcutSuperseded) {
			if complete != nil {
				complete(false)
			}
			return
		}
		if state.closed && state.options.Group != nil {
			state = state.options.Group.first()
		}
		if state == nil || state.closed {
			if result.Status == app.GlobalShortcutBound && accept != nil && origin.options.SetGlobalToggleShortcut != nil {
				_ = origin.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false)
			}
			if complete != nil {
				complete(false)
			}
			return
		}
		var actual keymap.Chord
		if result.Status == app.GlobalShortcutBound {
			var known bool
			actual, known = portal.Binding()
			if !known {
				// A localized or missing description cannot confirm an AI edit.
				actual, _ = snippetimport.ParseChord(result.Trigger)
				if _, ok := chordToGlobalShortcut(actual); !ok {
					actual = keymap.Chord{}
					if accept == nil {
						actual = chord
					}
				}
			}
			if sameGlobalShortcut(actual, chord) {
				// Keep the recorded form, which in-app conflict checks compare.
				actual = chord
			}
		}
		if accept != nil && (result.Status != app.GlobalShortcutBound || actual != chord || !accept()) {
			// Restore the previous binding without accepting another remapping.
			restoreRequested := false
			var restoreErr error
			if request != toggleResume && state.globalToggleShortcut.Valid() {
				previous := state.globalToggleShortcut
				if global, ok := chordToGlobalShortcut(previous); ok {
					restoreErr = bindGlobalToggleShortcutChecked(state, previous, global, toggleResume, func() bool { return !state.closed }, func(bool) {})
					restoreRequested = restoreErr == nil
				} else {
					restoreErr = fmt.Errorf("previous global shortcut cannot be restored")
				}
			} else if request == toggleResume {
				restoreErr = result.Err
				if restoreErr == nil {
					restoreErr = fmt.Errorf("previous global shortcut could not be restored")
				}
			}
			if !restoreRequested {
				if err := state.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false); restoreErr == nil {
					restoreErr = err
				}
				if restoreErr != nil {
					state.NoteGlobalShortcutError(restoreErr)
					state.invalidateWindow()
				}
			}
			if complete != nil {
				complete(false)
			}
			return
		}
		accepted := false
		if result.Status == app.GlobalShortcutBound {
			accepted = state.acceptGlobalToggleShortcut(chord, actual)
			if request == toggleResume && accept != nil && !accepted {
				state.NoteGlobalShortcutError(fmt.Errorf("previous global shortcut could not be restored"))
			}
		} else if request == toggleEdit && state.globalToggleShortcut.Valid() {
			// Resume the suspended key once, even for a same-key edit.
			state.applyGlobalToggleShortcut(toggleResume)
		} else if request == toggleStartup && (result.Status == app.GlobalShortcutCanceled || !portal.hasBinding(chord, true)) {
			state.unbindGlobalToggleShortcut()
			state.save()
		}
		if result.Status == app.GlobalShortcutFailed || request == toggleResume && result.Status == app.GlobalShortcutCanceled {
			state.noteGlobalShortcutError(result.Err, request != toggleStartup)
		}
		state.invalidateWindow()
		if complete != nil {
			complete(accepted && state.globalToggleShortcut == chord)
		}
	})
}

func (state *State) acceptGlobalToggleShortcut(requested, actual keymap.Chord) bool {
	if _, ok := chordToGlobalShortcut(actual); !ok || state.shortcuts.boundAction(actual) != shortcutNone || state.snippetNamed(actual) != "" {
		// Release a binding we cannot represent safely. Keep any dormant
		// X11 choice, but do not present it as active on Wayland.
		choice, approved := state.globalToggleChoice, state.globalToggleApproved
		state.unbindGlobalToggleShortcut()
		state.globalToggleChoice = choice
		if approved {
			state.save()
		}
		state.showActionWarning(state.messages.ShortcutGlobalToggle, state.messages.ShortcutsGlobalUnverified)
		return false
	}
	state.clearGlobalShortcutError()
	if state.globalToggleShortcut != actual || !state.globalToggleApproved {
		state.setGlobalToggleChord(actual)
		state.globalToggleApproved = true
		if !state.saveResult() {
			return false
		}
	}
	if actual != requested {
		state.showActionInfo(state.messages.ShortcutGlobalToggle, fmt.Sprintf(state.messages.ShortcutsGlobalRemappedFmt, chordLabel(actual)))
	}
	return true
}

func (state *State) clearGlobalToggleShortcut() {
	state.unbindGlobalToggleShortcut()
	state.globalShortcutSuspended = false
	state.globalShortcutCapture = false
	state.modal = modalNone
	state.shortcutError = ""
	state.save()
}

func (state *State) unbindGlobalToggleShortcut() bool {
	if state.options.SetGlobalToggleShortcut != nil {
		if err := state.options.SetGlobalToggleShortcut(app.GlobalShortcut{}, false); err != nil {
			return false
		}
	}
	state.globalShortcutSuspended = false
	state.clearGlobalShortcutError()
	state.setGlobalToggleChord(keymap.Chord{})
	return true
}

func (state *State) resetGlobalToggleShortcut() {
	if state.options.GlobalShortcutPortal != nil {
		state.unbindGlobalToggleShortcut()
		return
	}
	def := defaultGlobalToggleShortcut()
	state.globalShortcutSuspended = false
	if global, ok := chordToGlobalShortcut(def); ok && state.options.SetGlobalToggleShortcut != nil {
		if err := state.options.SetGlobalToggleShortcut(global, true); err != nil {
			// Registration failed: keep the previous active binding intact (do
			// not overwrite the displayed chord or unregister the working
			// shortcut), ensure the freshly reset in-app table does not collide
			// with the preserved binding, and surface the error to the user.
			if state.globalToggleShortcut.Valid() {
				if conflict := state.shortcuts.boundAction(state.globalToggleShortcut); conflict != shortcutNone {
					state.shortcuts.unbind(conflict)
				}
			}
			state.showActionFailure(state.messages.ShortcutGlobalToggle, err, state.globalShortcutErrorText(err))
			return
		}
	}
	state.setGlobalToggleChord(def)
	state.clearGlobalShortcutError()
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
	state.applyGlobalToggleShortcut(toggleResume)
}
