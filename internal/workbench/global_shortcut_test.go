package workbench

import (
	"errors"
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

func TestGlobalToggleAcceptsPunctuation(t *testing.T) {
	const hyper = gfx.ModifierControl | gfx.ModifierAlt | gfx.ModifierShift | gfx.ModifierMeta
	for _, test := range []struct {
		modifiers gfx.Modifiers
		text, key string
	}{
		{gfx.ModifierMeta, "`", "`"}, {gfx.ModifierMeta, "-", "-"}, {gfx.ModifierMeta, "=", "="},
		{gfx.ModifierMeta, "[", "["}, {gfx.ModifierMeta, "]", "]"}, {gfx.ModifierMeta, "\\", "\\"},
		{gfx.ModifierMeta, ";", ";"}, {gfx.ModifierMeta, "'", "'"}, {gfx.ModifierMeta, ",", ","},
		{gfx.ModifierMeta, ".", "."}, {gfx.ModifierMeta, "/", "/"},
		// Shift changes the character the event carries, not the key.
		{hyper, "~", "`"}, {hyper, "`", "`"}, {hyper, "|", "\\"}, {hyper, "?", "/"}, {hyper, "!", "1"}, {hyper, ")", "0"},
		// Without Shift these characters name no key; without a modifier they are typing.
		{gfx.ModifierMeta, "|", ""}, {gfx.ModifierShift, "|", ""}, {0, "\\", ""},
	} {
		chord, _ := keymap.FromEvent(gfx.KeyEvent{Modifiers: test.modifiers, Text: test.text})
		global, ok := chordToGlobalShortcut(chord)
		if ok != (test.key != "") || global.Key != test.key {
			t.Errorf("%v+%s = %+v, %v, want key %q", test.modifiers, test.text, global, ok, test.key)
		}
	}

	// The recorded chord registers, is shown, and survives a restart.
	var registered app.GlobalShortcut
	state := &State{shortcuts: defaultShortcuts(), messages: i18n.EnglishMessages}
	state.options.SetGlobalToggleShortcut = func(key app.GlobalShortcut, _ bool) error { registered = key; return nil }
	state.openGlobalShortcutCapture()
	chord := keymap.Chord{Modifiers: gfx.ModifierMeta, Char: '\\'}
	state.captureGlobalShortcut(gfx.KeyEvent{}, chord)
	if state.shortcutError != "" || registered != (app.GlobalShortcut{Modifiers: gfx.ModifierMeta, Key: "\\"}) {
		t.Fatalf("capture registered %+v, error %q", registered, state.shortcutError)
	}
	state.restoreGlobalToggleShortcut(state.savedGlobalToggleShortcut())
	if state.globalToggleShortcut != chord {
		t.Fatalf("restored %+v, want %+v", state.globalToggleShortcut, chord)
	}
}

// Shift with Alt alone types ~ on Linux, while the desktop names the key `.
func TestGlobalTogglePortalMatchesShiftedKey(t *testing.T) {
	const modifiers = gfx.ModifierAlt | gfx.ModifierShift
	recorded := keymap.Chord{Modifiers: modifiers, Char: '~'}
	desktop := keymap.Chord{Modifiers: modifiers, Char: '`'}
	for _, known := range []bool{true, false} {
		var reply func(app.GlobalShortcutResult)
		state := newTestState(t, roundTripOptions(t))
		state.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
		portal := &GlobalShortcutPortal{
			Request: func(_ app.GlobalShortcut, done func(app.GlobalShortcutResult)) error { reply = done; return nil },
			Binding: func() (keymap.Chord, bool) { return desktop, known },
		}
		state.options.GlobalShortcutPortal = portal
		global, _ := chordToGlobalShortcut(recorded)
		accepted := false
		// An AI edit is refused unless the desktop bound the requested key.
		if err := bindGlobalToggleShortcutChecked(state, recorded, global, toggleEdit, func() bool { return true }, func(ok bool) { accepted = ok }); err != nil {
			t.Fatal(err)
		}
		reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: "Alt+Shift+`"})
		if !accepted || state.globalToggleShortcut != recorded {
			t.Errorf("known %v: accepted %v, bound %+v, want %+v", known, accepted, state.globalToggleShortcut, recorded)
		}
		if !portal.hasBinding(recorded, true) {
			t.Errorf("known %v: the desktop's binding was not recognized", known)
		}
	}
	other := &GlobalShortcutPortal{Binding: func() (keymap.Chord, bool) { return keymap.Chord{Modifiers: modifiers, Char: '1'}, true }}
	if other.hasBinding(recorded, true) {
		t.Error("a different key matched")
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
