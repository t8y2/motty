//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
)

// TestControlVFollowsThePlatformsTerminal proves Control+V in a focused terminal
// does what this platform's terminal does with it. Where Control+V reaches the
// foreground program (Linux, and macOS where paste is Command+V), the shell gets
// 0x16, which vim reads as blockwise visual mode and readline as quoted-insert.
// Windows Terminal pastes on Control+V, so there the terminal pastes too. Paste
// keeps its own Control+Shift+V chord everywhere, so nothing is lost.
func TestControlVFollowsThePlatformsTerminal(t *testing.T) {
	cases := []struct {
		name   string
		pastes bool
		kitty  bool
	}{
		{name: "program", pastes: false},
		{name: "program/kitty", pastes: false, kitty: true},
		{name: "paste", pastes: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			saved := terminalPastesOnCtrlV
			terminalPastesOnCtrlV = func() bool { return tc.pastes }
			t.Cleanup(func() { terminalPastesOnCtrlV = saved })

			state, _, _, shell := liveSession(t)
			// Run the same contract on macOS, where Paste is Command+V by default.
			state.shortcuts.chords.Set(shortcutPaste, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'v'})
			if tc.kitty {
				shell.say("\x1b[=1u")
				state.Wake()
			}
			window, err := headless.Open(app.Config{
				Title: "terminal ctrl v", Width: 1400, Height: 900,
				Paint: state.Paint, TextInput: state.TerminalInput,
				OnPointer: state.Pointer, OnKey: state.Key,
				OnShortcut: state.Shortcut, OnResize: state.Resize,
			}, nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer window.Close()
			if err := window.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
				t.Fatal(err)
			}
			want := "\x16"
			switch {
			case tc.pastes:
				state.options.ClipboardText = func() (string, error) { return "echo hi", nil }
				want = "echo hi"
			case tc.kitty:
				want = "\x1b[118;5u"
			}
			shell.input = nil
			if err := window.Keys("ctrl+v"); err != nil {
				t.Fatal(err)
			}
			if got := string(shell.input); got != want {
				t.Fatalf("Ctrl+V sent %q, want %q", got, want)
			}
			if state.modal != modalNone || len(state.sessions) != 1 {
				t.Fatalf("Ctrl+V left the terminal: modal=%v sessions=%d", state.modal, len(state.sessions))
			}
		})
	}
}

// TestTerminalPasteChordOnlyShowsAChordThatPastes guards the terminal's own menu:
// the Paste row must name a chord that pastes here. Where Control+V goes to the
// program the menu cannot keep advertising it, so it shows Control+Shift+V.
func TestTerminalPasteChordOnlyShowsAChordThatPastes(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.shortcuts.chords.Set(shortcutPaste, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'v'})
	saved := terminalPastesOnCtrlV
	t.Cleanup(func() { terminalPastesOnCtrlV = saved })

	ctrlV := keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'v'}
	ctrlShiftV := keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'v'}

	terminalPastesOnCtrlV = func() bool { return true }
	if got := state.terminalPasteChord(); got != ctrlV {
		t.Fatalf("Windows terminal paste chord = %v, want %v (Ctrl+V pastes there)", got, ctrlV)
	}

	terminalPastesOnCtrlV = func() bool { return false }
	if got := state.terminalPasteChord(); got != ctrlShiftV {
		t.Fatalf("Linux terminal paste chord = %v, want %v (Ctrl+V goes to the program)", got, ctrlShiftV)
	}
}

// TestControlShiftVPastesIntoTheTerminal keeps Paste reachable in a running
// terminal on every platform.
func TestControlShiftVPastesIntoTheTerminal(t *testing.T) {
	state, _, _, shell := liveSession(t)
	window, err := headless.Open(app.Config{
		Title: "terminal ctrl shift v", Width: 1400, Height: 900,
		Paint: state.Paint, TextInput: state.TerminalInput,
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnResize: state.Resize,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer window.Close()
	if err := window.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardText = func() (string, error) { return "echo hi", nil }
	shell.input = nil
	if err := window.Keys("ctrl+shift+v"); err != nil {
		t.Fatal(err)
	}
	if got := string(shell.input); got != "echo hi" {
		t.Fatalf("Ctrl+Shift+V sent %q, want the clipboard text", got)
	}
}
