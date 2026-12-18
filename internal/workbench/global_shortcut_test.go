package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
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
	known := false
	portal.HasBinding = func(bool) bool { return known }
	for _, saved := range []*savedGlobalShortcut{nil, {}, &legacy, &custom} {
		state.restoreGlobalToggleShortcut(saved)
		state.ApplyGlobalToggleShortcut()
		if reply != nil || state.globalToggleShortcut.Valid() || saved != nil && *state.savedGlobalToggleShortcut() != *saved {
			t.Fatal("startup requested, displayed or lost an unconfirmed shortcut")
		}
	}
	replacement := state.globalToggleChoice
	for _, status := range []app.GlobalShortcutStatus{app.GlobalShortcutCanceled, app.GlobalShortcutFailed} {
		state.openGlobalShortcutCapture()
		state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
		reply(app.GlobalShortcutResult{Status: status})
		check("Y", custom)
	}
	state.clearGlobalToggleShortcut()
	check("", savedGlobalShortcut{})

	state.profileDeferred, known = true, true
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
	portal.HasBinding = func(fallback bool) bool { return fallback }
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
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
	check("Y", approved)
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled})
	check("M", approved)
}
