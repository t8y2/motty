package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// The macOS File menu shows each action's chord. Rebinding one must rebuild the
// menu, or it keeps showing and running the old chord.
func TestRebindingAShortcutRebuildsTheMenuBar(t *testing.T) {
	options := testOptions(t)
	var menus [][]app.Menu
	options.SetMenuBar = func(menu []app.Menu) error {
		menus = append(menus, menu)
		return nil
	}
	state := newTestState(t, options)
	state.SyncMenuBar()
	if len(menus) != 1 {
		t.Fatalf("initial menu installs = %d, want 1", len(menus))
	}

	chord := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt | gfx.ModifierShift, Char: 'q'}
	if conflict, ok := state.shortcuts.bind(shortcutSettings, chord); !ok {
		t.Fatalf("rebinding Settings conflicted with %v", conflict)
	}
	state.SyncMenuBar()
	if len(menus) != 2 {
		t.Fatalf("menu installs after rebinding = %d, want a rebuild", len(menus))
	}
	found := false
	for _, menu := range menus[1] {
		for _, item := range menu.Items {
			if item.Shortcut == chord {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the rebuilt menu does not carry the new Settings chord %v", chord)
	}
}

func TestFocusedTerminalKeepsNativeMenuActionsClickable(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.terminalShortcutPriority = true
	var menus []app.Menu
	state.setMenuBar = func(items []app.Menu) error { menus = items; return nil }
	menuItem := func(action shortcutAction) app.MenuBarItem {
		t.Helper()
		for _, menu := range menus {
			for _, item := range menu.Items {
				if item.Title == state.shortcutActionLabel(action) {
					return item
				}
			}
		}
		t.Fatalf("missing menu action %s", state.shortcutActionLabel(action))
		return app.MenuBarItem{}
	}
	var canvas gfx.Canvas
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, terminalTestHit(state, &state.sessions[0]), true)
	state.Paint(&canvas, gfx.Size{Width: 1100, Height: 740})
	newTab := menuItem(shortcutNewTab)
	if newTab.Shortcut.Valid() || newTab.Disabled || !menuItem(shortcutCommandPalette).Shortcut.Valid() {
		t.Fatal("the focused terminal lost the palette or left the native new-tab shortcut active")
	}
	if !newTab.OnSelect().Handled || !state.commandPalette.connect {
		t.Fatal("selecting New tab in the menu did not open the connection picker")
	}
	state.WindowConfig(app.Config{}).OnDeactivate()
	if menuItem(shortcutNewTab).Shortcut != state.shortcuts.chords.Chord(shortcutNewTab) {
		t.Fatal("the next window did not regain the native new-tab shortcut")
	}
}

func TestNativeMenuFollowsTheActiveWindowAfterTerminalFocus(t *testing.T) {
	var menus []app.Menu
	install := func(items []app.Menu) error { menus = items; return nil }
	a, _, _, _ := liveSession(t)
	b, _, _, _ := liveSession(t)
	a.setMenuBar, b.setMenuBar = install, install
	a.terminalShortcutPriority = true
	first, second := a.WindowConfig(app.Config{}), b.WindowConfig(app.Config{})
	b.SyncMenuBar() // B already has a cached signature before it regains focus.
	a.setMenuBarTerminalInput(true)
	first.OnDeactivate()
	second.OnActivate()
	// A settings update received by the background window also changes its
	// menu signature. Its next Wake must leave the foreground menu in place.
	a.shortcuts.bind(shortcutSettings, keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt | gfx.ModifierShift, Char: 'q'})
	a.SyncMenuBar()
	for _, menu := range menus {
		for _, item := range menu.Items {
			if item.Title == b.shortcutActionLabel(shortcutNewTab) {
				item.OnSelect()
				if !b.commandPalette.connect || a.commandPalette.connect {
					t.Fatal("the native menu opened New tab in the background window")
				}
				return
			}
		}
	}
	t.Fatal("the active window has no New tab menu entry")
}
