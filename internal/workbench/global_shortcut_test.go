package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestGlobalTogglePortalConsent(t *testing.T) {
	var reply func(app.GlobalShortcutResult)
	var requested string
	portal := &GlobalShortcutPortal{Request: func(key app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
		requested, reply = key.Key, done
		return nil
	}}
	state := &State{shortcuts: defaultShortcuts()}
	state.options.SetGlobalToggleShortcut = func(_ app.GlobalShortcut, enabled bool) error {
		if enabled {
			t.Fatal("bypassed the portal")
		}
		return nil
	}
	state.restoreGlobalToggleShortcut(nil)
	legacy := state.savedGlobalToggleShortcut()
	if legacy.Key != "m" || legacy.PortalApproved {
		t.Fatal("unexpected non-portal default")
	}
	state.options.GlobalShortcutPortal = portal
	for _, saved := range []*savedGlobalShortcut{nil, {}, legacy} {
		state.restoreGlobalToggleShortcut(saved)
		state.ApplyGlobalToggleShortcut()
		if state.globalToggleShortcut.Valid() || reply != nil {
			t.Fatal("startup requested an unconfirmed shortcut")
		}
	}
	portal.PreviouslyBound = func() (bool, error) { return false, app.ErrUnsupported }
	state.restoreGlobalToggleShortcut(&savedGlobalShortcut{Key: "y", Modifiers: legacy.Modifiers})
	replacement := state.globalToggleShortcut
	if replacement.Char != 'y' {
		t.Fatal("a settings lookup failure discarded an explicit chord")
	}
	portal.PreviouslyBound = func() (bool, error) { return true, nil }
	state.restoreGlobalToggleShortcut(legacy)
	if state.globalToggleShortcut != suggestedGlobalToggleShortcut() {
		t.Fatal("lost the previously approved default")
	}
	state.resetGlobalToggleShortcut()
	portal.PreviouslyBound = nil
	for _, status := range []app.GlobalShortcutStatus{app.GlobalShortcutCanceled, app.GlobalShortcutFailed, app.GlobalShortcutBound} {
		state.openGlobalShortcutCapture()
		state.clickShortcutCapture(hitShortcutCaptureReset)
		if requested != "M" || state.savedGlobalToggleShortcut().Key != "" {
			t.Fatal("saved a pending or rejected shortcut")
		}
		reply(app.GlobalShortcutResult{Status: status})
	}
	saved := state.savedGlobalToggleShortcut()
	if !saved.PortalApproved || saved.Key != "m" {
		t.Fatal("did not save the confirmed shortcut")
	}
	state.restoreGlobalToggleShortcut(saved)
	state.openGlobalShortcutCapture()
	state.captureGlobalShortcut(gfx.KeyEvent{}, replacement)
	if requested != "Y" {
		t.Fatal("replacement was not requested")
	}
	reply(app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled})
	if requested != "M" || *state.savedGlobalToggleShortcut() != *saved {
		t.Fatal("canceling the replacement lost the previous binding")
	}
}
