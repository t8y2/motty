package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sshconn"
)

var ctrlWChord = keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'w'}

func ctrlWKeyEvent(target gfx.ID, release bool) gfx.KeyEvent {
	return gfx.KeyEvent{Target: target, Text: "w", Modifiers: gfx.ModifierControl, Release: release}
}

// Ctrl+W is the shell's word-delete key by default, even when Close tab is
// bound to it. The invariant from the terminal Ctrl+W regression: the press
// and its release both reach the terminal and the tab stays open.
func TestControlWGoesToTerminalByDefault(t *testing.T) {
	for _, test := range []struct{ name, output, want string }{
		{"shell", "", "\x17"},
		{"alternate screen", "\x1b[?1049h", "\x17"},
		{"kitty releases", "\x1b[=3u", "\x1b[119;5:1u\x1b[119;5:3u"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			// Exercise the Windows/Linux close binding on every platform.
			state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
			shell.say(test.output)
			state.Wake()
			target := terminalTestHit(state, &state.sessions[0])
			shell.input = nil
			for _, release := range []bool{false, true} {
				event := ctrlWKeyEvent(target, release)
				if result := state.Shortcut(event); result.Handled {
					t.Fatalf("Ctrl+W release=%v was taken by the application: %+v", release, result)
				}
				state.Key(event)
			}
			if got := string(shell.input); got != test.want {
				t.Fatalf("Ctrl+W sent %q, want %q", got, test.want)
			}
			if state.modal != modalNone || len(state.sessions) != 1 {
				t.Fatalf("Ctrl+W closed the terminal or opened a dialog: modal=%v sessions=%d", state.modal, len(state.sessions))
			}
		})
	}
}

// Turning on "Ctrl+W closes the tab in the terminal" hands the chord to Close
// tab while the terminal owns the keyboard, through the usual close
// confirmation, and keeps the release from reaching the terminal.
func TestControlWClosesTabInTerminalWhenChosen(t *testing.T) {
	t.Run("asks before closing a running remote tab", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
		state.terminalCtrlWCloseTab = true
		target := terminalTestHit(state, &state.sessions[0])
		shell.input = nil

		if result := state.Shortcut(ctrlWKeyEvent(target, false)); !result.Handled {
			t.Fatalf("Ctrl+W was not taken by Close tab: %+v", result)
		}
		if state.modal != modalCloseTabs || len(state.sessions) != 1 {
			t.Fatalf("press did not ask to close the tab: modal=%v sessions=%d", state.modal, len(state.sessions))
		}
		if result := state.Shortcut(ctrlWKeyEvent(target, true)); !result.Handled {
			t.Fatalf("the release of a consumed Ctrl+W was left to the terminal: %+v", result)
		}
		if got := string(shell.input); got != "" {
			t.Fatalf("the shell received %q", got)
		}

		state.Click(hitTabsCloseConfirm)
		if len(state.sessions) != 0 {
			t.Fatalf("confirming left %d sessions open", len(state.sessions))
		}
	})

	t.Run("follows the close confirmation setting", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
		state.terminalCtrlWCloseTab = true
		state.closeConfirmOff = true
		target := terminalTestHit(state, &state.sessions[0])
		shell.input = nil

		if result := state.Shortcut(ctrlWKeyEvent(target, false)); !result.Handled {
			t.Fatalf("Ctrl+W was not taken by Close tab: %+v", result)
		}
		if state.modal != modalNone || len(state.sessions) != 0 {
			t.Fatalf("close with confirmations off left modal=%v sessions=%d", state.modal, len(state.sessions))
		}
		if got := string(shell.input); got != "" {
			t.Fatalf("the shell received %q", got)
		}
	})

	t.Run("still wins while the terminal takes the other shortcuts", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
		state.shortcuts.chords.Set(shortcutNewTab, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 't'})
		state.terminalShortcutPriority = true
		state.terminalCtrlWCloseTab = true
		target := terminalTestHit(state, &state.sessions[0])
		shell.say("\x1b[=3u")
		state.Wake()
		shell.input = nil

		if result := state.Shortcut(ctrlWKeyEvent(target, false)); !result.Handled {
			t.Fatalf("Ctrl+W was not taken by Close tab: %+v", result)
		}
		if state.modal != modalCloseTabs {
			t.Fatalf("Ctrl+W did not ask to close the tab: modal=%v", state.modal)
		}
		state.Click(hitTabsCloseCancel)
		shell.input = nil

		ctrlT := gfx.KeyEvent{Target: target, Text: "t", Modifiers: gfx.ModifierControl}
		for _, release := range []bool{false, true} {
			event := ctrlT
			event.Release = release
			if result := state.Shortcut(event); result.Handled {
				t.Fatalf("Ctrl+T was not left to the terminal: %+v", result)
			}
			state.Key(event)
		}
		if got := string(shell.input); got != "\x1b[116;5:1u\x1b[116;5:3u" {
			t.Fatalf("Ctrl+T sent %q to the terminal", got)
		}
	})
}

// The terminal exception only applies to a running terminal that owns the
// keyboard, and a rebound Close tab chord still closes from the terminal.
func TestControlWCloseShortcutInvariants(t *testing.T) {
	t.Run("rebound close still closes the terminal", func(t *testing.T) {
		state, _, _, _ := liveSession(t)
		state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'w'})
		result := state.Shortcut(gfx.KeyEvent{Target: terminalTestHit(state, &state.sessions[0]), Text: "w", Modifiers: gfx.ModifierControl | gfx.ModifierShift})
		if !result.Handled || state.modal != modalCloseTabs {
			t.Fatalf("the rebound close shortcut did not ask to close: result=%+v modal=%v", result, state.modal)
		}
	})

	for _, test := range []struct {
		name     string
		target   func(*State) gfx.ID
		ended    bool
		modifier gfx.Modifiers
	}{
		{"no focus", func(*State) gfx.ID { return gfx.ID{} }, false, gfx.ModifierControl},
		{"tab focus", func(s *State) gfx.ID { return hitTabList.At(int(s.workspaceTabs[0].ID)) }, false, gfx.ModifierControl},
		{"ended terminal", func(s *State) gfx.ID { return terminalTestHit(s, &s.sessions[0]) }, true, gfx.ModifierControl},
		{"Command W", func(s *State) gfx.ID { return terminalTestHit(s, &s.sessions[0]) }, false, gfx.ModifierMeta},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: test.modifier, Char: 'w'})
			state.sessions[0].term.ended = test.ended
			shell.input = nil
			result := state.Shortcut(gfx.KeyEvent{Target: test.target(state), Text: "w", Modifiers: test.modifier})
			if !result.Handled {
				t.Fatalf("Ctrl+W/Command+W was left unhandled")
			}
			if got := string(shell.input); got != "" {
				t.Fatalf("the terminal received %q", got)
			}
		})
	}

	t.Run("connection page after the shell opens", func(t *testing.T) {
		for _, staleTarget := range []bool{false, true} {
			world, options := newClockedWorld(t)
			state := newTestState(t, options)
			fake := connect(t, state, world.world)
			fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.Wake()
			shell := fake.shell(t)
			session := &state.sessions[0]
			if session.term.shell == nil || !state.showsProgress(session) {
				t.Fatal("setup: a silent open shell must still show the connection page")
			}
			state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
			var target gfx.ID
			if staleTarget {
				target = terminalTestHit(state, session)
			}
			result := state.Shortcut(gfx.KeyEvent{Target: target, Text: "w", Modifiers: gfx.ModifierControl})
			if !result.Handled || state.modal != modalCloseTabs {
				t.Fatalf("Ctrl+W did not ask to close the connection page: result=%+v modal=%v", result, state.modal)
			}
			if len(shell.input) != 0 {
				t.Fatalf("the hidden shell received %q", shell.input)
			}
		}
	})
}

// The setting appears only while Close tab is bound to Ctrl+W, is persisted,
// is searchable, and Restore defaults turns it off again.
func TestCtrlWCloseTabSettingUIAndPersistence(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
	state.shortcuts.refreshLabels()
	if !state.closeTabCtrlW() {
		t.Fatal("Ctrl+W is not recognised as the Close tab chord")
	}
	hasEntry := func() bool {
		found := false
		state.eachSettingsEntry(func(entry settingsEntry) {
			if entry.category == settingsShortcuts && entry.label == state.messages.ShortcutsCtrlWCloseTab {
				found = true
			}
		})
		return found
	}
	if !hasEntry() {
		t.Fatal("the Ctrl+W close-tab setting is missing from settings search")
	}

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsShortcuts)
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 5000})
		return &canvas
	}
	if _, ok := hitByID(paint(), hitShortcutCtrlWCloseTab); !ok {
		t.Fatal("the Ctrl+W close-tab switch is not painted on the Keyboard shortcuts page")
	}

	state.Click(hitShortcutCtrlWCloseTab)
	if !state.terminalCtrlWCloseTab {
		t.Fatal("pressing the switch did not turn the setting on")
	}
	restored := newTestState(t, options)
	if !restored.terminalCtrlWCloseTab {
		t.Fatal("the Ctrl+W close-tab setting was not saved")
	}
	restored.Click(hitShortcutReset)
	afterReset := newTestState(t, options)
	if afterReset.terminalCtrlWCloseTab {
		t.Fatal("Restore defaults left Ctrl+W closing tabs in the terminal")
	}

	state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'w'})
	state.shortcuts.refreshLabels()
	if _, ok := hitByID(paint(), hitShortcutCtrlWCloseTab); ok {
		t.Fatal("the Ctrl+W switch is still shown after Close tab moved off Ctrl+W")
	}
	if hasEntry() {
		t.Fatal("the Ctrl+W close-tab setting is still searchable after Close tab moved off Ctrl+W")
	}
}
