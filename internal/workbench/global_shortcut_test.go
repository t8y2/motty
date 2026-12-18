package workbench

import (
	"testing"

	"motty/internal/i18n"

	"github.com/vivaui/viva/app"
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
