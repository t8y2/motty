package workbench

import (
	"runtime"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// Ctrl+V pastes in the terminal by default on Windows and Linux, where Motty's
// users rely on it, and reaches the foreground program on macOS, where Paste is
// Command+V.
func TestCtrlVPastePlatformDefault(t *testing.T) {
	want := runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "js" && keymap.Primary == gfx.ModifierControl
	if got := defaultPlatformPastesOnCtrlV(); got != want {
		t.Fatalf("default Ctrl+V paste on %s = %v, want %v", runtime.GOOS, got, want)
	}
}

// The Settings → Terminal switch hands Ctrl+V back to the foreground program
// for vim's blockwise visual mode, moves the terminal's Paste hint to
// Ctrl+Shift+V, and persists across restarts and Restore defaults.
func TestCtrlVPasteSettingSendsCtrlVToProgramAndPersists(t *testing.T) {
	saved := platformPastesOnCtrlV
	platformPastesOnCtrlV = func() bool { return true }
	t.Cleanup(func() { platformPastesOnCtrlV = saved })

	options := freshOptions(t)
	state := newTestState(t, options)
	ctrlV := keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'v'}
	state.shortcuts.chords.Set(shortcutPaste, ctrlV)
	if !state.terminalPastesOnCtrlV() || state.terminalPasteChord() != ctrlV {
		t.Fatalf("default: pastes=%v chord=%+v, want paste on Ctrl+V", state.terminalPastesOnCtrlV(), state.terminalPasteChord())
	}
	found := false
	state.eachSettingsEntry(func(entry settingsEntry) {
		if entry.category == settingsTerminal && entry.label == state.messages.Tools.CtrlVPasteRow {
			found = true
		}
	})
	if !found {
		t.Fatal("Ctrl+V paste setting is missing from settings search")
	}
	state.Click(hitSettingsCtrlVPaste)
	if !state.terminalCtrlVPasteOff || state.terminalPastesOnCtrlV() {
		t.Fatalf("press: off=%v pastes=%v, want Ctrl+V sent to the program", state.terminalCtrlVPasteOff, state.terminalPastesOnCtrlV())
	}
	wantChord := keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'v'}
	if got := state.terminalPasteChord(); got != wantChord {
		t.Fatalf("menu paste chord = %+v, want %+v", got, wantChord)
	}
	restored := newTestState(t, options)
	if !restored.terminalCtrlVPasteOff {
		t.Fatal("Ctrl+V paste setting was not saved")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalInput)
	if restored.terminalCtrlVPasteOff {
		t.Fatal("restore defaults left Ctrl+V sent to the program")
	}
}
