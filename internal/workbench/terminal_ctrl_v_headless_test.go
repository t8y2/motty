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

// TestControlVReachesTheTerminalProgram proves a running terminal hands Ctrl+V
// to the foreground program instead of pasting the clipboard: the shell gets
// 0x16, which vim reads as blockwise visual mode and readline as quoted-insert.
// Paste keeps its Ctrl+Shift+V chord (and Shift+Insert) so nothing is lost.
func TestControlVReachesTheTerminalProgram(t *testing.T) {
	for _, kitty := range []bool{false, true} {
		t.Run(fmt.Sprintf("kitty=%v", kitty), func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			// Run the same contract on macOS, where Paste is Command+V by default.
			state.shortcuts.chords.Set(shortcutPaste, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'v'})
			if kitty {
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
			shell.input = nil
			if err := window.Keys("ctrl+v"); err != nil {
				t.Fatal(err)
			}
			want := "\x16"
			if kitty {
				want = "\x1b[118;5u"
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

// TestControlShiftVPastesIntoTheTerminal keeps Paste reachable in a running
// terminal now that Ctrl+V is the program's key.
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
