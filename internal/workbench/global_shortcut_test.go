package workbench

import (
	"errors"
	"fmt"
	"testing"

	"motty/internal/i18n"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func TestGlobalTogglePortalConsent(t *testing.T) {
	var requested string
	var reply func(app.GlobalShortcutResult)
	state := &State{shortcuts: defaultShortcuts()}
	state.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
	state.restoreGlobalToggleShortcut(nil)
	legacy := *state.savedGlobalToggleShortcut()
	custom := savedGlobalShortcut{Key: "y", Modifiers: legacy.Modifiers}
	approved := savedGlobalShortcut{Key: "m", Modifiers: legacy.Modifiers, PortalApproved: true}
	portal := &GlobalShortcutPortal{Request: func(key app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
		requested, reply = key.Key, done
		return nil
	}}
	state.options.GlobalShortcutPortal = portal
	check := func(want string, saved savedGlobalShortcut) {
		t.Helper()
		if got := *state.savedGlobalToggleShortcut(); requested != want || got != saved {
			t.Fatalf("requested %q, saved %+v; want %q, %+v", requested, got, want, saved)
		}
		requested = ""
	}
	desktop, known := keymap.Chord{}, true
	portal.Binding = func() (keymap.Chord, bool) { return desktop, known }
	for _, saved := range []*savedGlobalShortcut{nil, {}, &legacy, &custom} {
		state.restoreGlobalToggleShortcut(saved)
		state.ApplyGlobalToggleShortcut()
		if reply != nil || state.globalToggleShortcut.Valid() || saved != nil && *state.savedGlobalToggleShortcut() != *saved {
			t.Fatal("startup requested, displayed or lost an unconfirmed shortcut")
		}
	}
	replacement := state.globalToggleChoice
	known = false
	for _, status := range []app.GlobalShortcutStatus{app.GlobalShortcutCanceled, app.GlobalShortcutFailed} {
		state.openGlobalShortcutCapture()
		state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
		check("Y", custom)
		reply(app.GlobalShortcutResult{Status: status})
		check("", custom)
	}
	desktop, known = defaultGlobalToggleShortcut(), true
	state.ApplyGlobalToggleShortcut()
	check("", custom) // GNOME registered M, not the saved X11 key Y.
	state.profileDeferred = true
	state.restoreGlobalToggleShortcut(&legacy)
	state.ApplyGlobalToggleShortcut()
	check("", legacy)
	state.restoreGlobalToggleShortcut(&legacy)
	state.profileDeferred = false
	state.ApplyGlobalToggleShortcut()
	check("M", legacy)
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
	if state.globalToggleShortcut != defaultGlobalToggleShortcut() {
		t.Fatal("unlock did not activate the migrated shortcut")
	}
	state.profileDeferred = true
	state.restoreGlobalToggleShortcut(state.savedGlobalToggleShortcut())
	state.ApplyGlobalToggleShortcut()
	check("M", approved)
	known = false
	state.ApplyGlobalToggleShortcut()
	check("", approved)
	state.profileDeferred = false
	state.ApplyGlobalToggleShortcut()
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled})
	check("M", savedGlobalShortcut{})

	state.restoreGlobalToggleShortcut(&custom)
	state.ApplyGlobalToggleShortcut()
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutFailed})
	check("Y", custom)
	state.resetGlobalToggleShortcut()
	state.openGlobalShortcutCapture()
	state.clickShortcutCapture(hitShortcutCaptureReset)
	check("M", savedGlobalShortcut{})
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: "Strg+Alt+M"})
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
	check("Y", approved)
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled})
	check("M", approved)
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: "Press <ctrl><alt>m"})
	check("", approved)

	// Same-key edits also release the original registration during capture.
	for _, status := range []app.GlobalShortcutStatus{app.GlobalShortcutFailed, app.GlobalShortcutCanceled} {
		state.openGlobalShortcutCapture()
		state.clickShortcutCapture(hitShortcutCaptureReset)
		check("M", approved)
		reply(app.GlobalShortcutResult{Status: status})
		check("M", approved)
		reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
		check("", approved)
	}

	// The portal can accept the request but reuse the previous binding.
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: "Ctrl+Alt+M"})
	check("Y", approved)

	// GNOME lets the user choose another key in the confirmation dialog.
	state.clearGlobalToggleShortcut()
	check("", savedGlobalShortcut{})
	known = true
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: "按下 <ctrl><alt>m"})
	check("Y", approved)
	if state.globalToggleLabel() != chordLabel(desktop) {
		t.Fatal("displayed the requested key instead of the desktop binding")
	}
	state.restoreGlobalToggleShortcut(state.savedGlobalToggleShortcut())
	state.ApplyGlobalToggleShortcut()
	check("M", approved)
	desktop = keymap.Chord{}
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
	check("", legacy)
	if state.globalToggleShortcut.Valid() {
		t.Fatal("empty desktop registration is still active")
	}
}

func TestGlobalToggleReservesDormantKey(t *testing.T) {
	state := &State{shortcuts: defaultShortcuts(), messages: i18n.EnglishMessages}
	state.options.GlobalShortcutPortal = &GlobalShortcutPortal{}
	state.restoreGlobalToggleShortcut(&savedGlobalShortcut{Key: "5", Modifiers: uint8(gfx.ModifierAlt)})
	key := state.globalToggleChoice
	if state.chordOwner(key, -1) != state.messages.ShortcutGlobalToggle || state.setTabNumberModifier(hitSettingsTabNumbersAlt) {
		t.Fatal("snippet or tab numbers could take the saved key")
	}
	state.openShortcutCapture(shortcutTabNumber)
	state.captureShortcut(gfx.KeyEvent{}, keymap.Chord{Modifiers: gfx.ModifierAlt, Char: '1'})
	if state.shortcutError == "" || state.bindAcceptSuggestion(key) {
		t.Fatal("shortcut capture or suggestion menu could take the saved key")
	}
	state.clearGlobalToggleShortcut()
	if !state.setTabNumberModifier(hitSettingsTabNumbersAlt) {
		t.Fatal("clearing the saved key did not free the digit row")
	}
}

// TestGlobalToggleStartupFailureStaysInSettings keeps a hotkey another
// application already holds from raising a startup error notice while the
// Settings row still explains why the shortcut is not registered. Trying a
// binding the user asked for keeps its own visible feedback.
func TestGlobalToggleStartupFailureStaysInSettings(t *testing.T) {
	conflict := errors.New("windows: register global shortcut: Hot key is already registered.")
	state := &State{shortcuts: defaultShortcuts(), messages: i18n.EnglishMessages}
	state.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return conflict }
	state.restoreGlobalToggleShortcut(nil)
	state.ApplyGlobalToggleShortcut()
	if state.globalToggleErr != conflict || state.globalToggleError != state.globalShortcutErrorText(conflict) {
		t.Fatalf("startup conflict not explained in settings: err=%v text=%q", state.globalToggleErr, state.globalToggleError)
	}
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("startup conflict raised a notice: %+v", state.fileNotices.items)
	}

	// An edit the user asks for reports the refused key inside the capture dialog.
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt | gfx.ModifierShift, Key: gfx.KeyF12})
	if state.shortcutError != state.globalShortcutErrorText(conflict) || !state.globalShortcutCapture || state.modal != modalShortcutCapture {
		t.Fatalf("capture conflict: error=%q capture=%v modal=%v", state.shortcutError, state.globalShortcutCapture, state.modal)
	}
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("capture conflict raised a notice: %+v", state.fileNotices.items)
	}

	// Resetting the shortcut the user asked for still raises its failure notice.
	state.resetGlobalToggleShortcut()
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastError {
		t.Fatalf("reset conflict notice = %+v", state.fileNotices.items)
	}
}

func TestGlobalTogglePortalStartupFailureStaysInSettings(t *testing.T) {
	conflict := errors.New("portal: BindShortcuts failed")
	state := &State{shortcuts: defaultShortcuts(), messages: i18n.EnglishMessages}
	var reply func(app.GlobalShortcutResult)
	state.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
	state.options.GlobalShortcutPortal = &GlobalShortcutPortal{
		// A saved, approved binding requested at startup completes asynchronously.
		Request: func(_ app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
			reply = done
			return nil
		},
		Binding: func() (keymap.Chord, bool) { return defaultGlobalToggleShortcut(), true },
	}
	state.restoreGlobalToggleShortcut(&savedGlobalShortcut{Key: "m", Modifiers: uint8(gfx.ModifierControl | gfx.ModifierAlt), PortalApproved: true})
	state.ApplyGlobalToggleShortcut()
	if reply == nil {
		t.Fatal("startup did not request the approved binding")
	}
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutFailed, Err: conflict})
	if state.globalToggleErr != conflict || state.globalToggleError != state.globalShortcutErrorText(conflict) {
		t.Fatalf("portal startup failure not explained in settings: err=%v text=%q", state.globalToggleErr, state.globalToggleError)
	}
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("portal startup failure raised a notice: %+v", state.fileNotices.items)
	}
}

func TestGlobalTogglePermissionDeniedShowsDistinctMessage(t *testing.T) {
	denied := errors.Join(app.ErrPermissionDenied, errors.New("org.freedesktop.portal.Error.NotAllowed: An app id is required"))
	state := &State{shortcuts: defaultShortcuts(), messages: i18n.EnglishMessages}
	state.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return denied }
	state.options.GlobalShortcutPortal = &GlobalShortcutPortal{
		Request: func(app.GlobalShortcut, func(app.GlobalShortcutResult)) error { return denied },
		Binding: func() (keymap.Chord, bool) { return keymap.Chord{}, false },
	}

	want := fmt.Sprintf(state.messages.ShortcutsGlobalDeniedFmt, denied)
	if got := state.globalShortcutErrorText(denied); got != want || got == fmt.Sprintf(state.messages.ShortcutsGlobalRegisterFailedFmt, denied) {
		t.Fatalf("globalShortcutErrorText(denied) = %q, want %q", got, want)
	}
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'm'})
	if state.shortcutError != want {
		t.Fatalf("capture shortcutError = %q, want %q", state.shortcutError, want)
	}
	state.NoteGlobalShortcutError(denied)
	if state.globalToggleError != want {
		t.Fatalf("settings globalToggleError = %q, want %q", state.globalToggleError, want)
	}
}

func TestGlobalTogglePortalEmptyTriggerShowsManualBindHint(t *testing.T) {
	var reply func(app.GlobalShortcutResult)
	known := false
	desktop := keymap.Chord{}
	state := &State{shortcuts: defaultShortcuts(), messages: i18n.EnglishMessages}
	state.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
	state.options.GlobalShortcutPortal = &GlobalShortcutPortal{
		Request: func(_ app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
			reply = done
			return nil
		},
		Binding: func() (keymap.Chord, bool) { return desktop, known },
	}

	// Startup registration with empty trigger sets the Settings hint without raising a toast.
	state.restoreGlobalToggleShortcut(&savedGlobalShortcut{Key: "m", Modifiers: uint8(gfx.ModifierControl | gfx.ModifierAlt), PortalApproved: true})
	state.ApplyGlobalToggleShortcut()
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: ""})
	if !state.globalToggleTriggerUnset || !state.globalToggleApproved {
		t.Fatalf("startup empty trigger: unset=%v approved=%v", state.globalToggleTriggerUnset, state.globalToggleApproved)
	}
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("startup empty trigger raised a notice: %+v", state.fileNotices.items)
	}

	// User-initiated capture with empty trigger raises an info notice and keeps the hint.
	state.fileNotices.items = nil
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, defaultGlobalToggleShortcut())
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: ""})
	if !state.globalToggleTriggerUnset {
		t.Fatal("expected globalToggleTriggerUnset after empty trigger capture")
	}
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastInfo {
		t.Fatalf("empty trigger notice = %+v, want single info toast", state.fileNotices.items)
	}

	// A non-empty localized trigger clears the hint.
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, defaultGlobalToggleShortcut())
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: "Strg+Alt+M"})
	if state.globalToggleTriggerUnset {
		t.Fatal("non-empty localized trigger must clear globalToggleTriggerUnset")
	}

	// When the desktop binding is already known (e.g. GNOME gsettings), an empty trigger string does not trigger the hint.
	known, desktop = true, defaultGlobalToggleShortcut()
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, defaultGlobalToggleShortcut())
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: ""})
	if state.globalToggleTriggerUnset {
		t.Fatal("known desktop binding must clear globalToggleTriggerUnset")
	}

	// Clearing the shortcut resets the hint.
	known = false
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, defaultGlobalToggleShortcut())
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: ""})
	state.clearGlobalToggleShortcut()
	if state.globalToggleTriggerUnset {
		t.Fatal("clearing shortcut must reset globalToggleTriggerUnset")
	}
}
