//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/term"
)

// TestFocusedTerminalKeepsClipboardWhileTakingApplicationShortcuts proves that
// "Send shortcuts to the focused terminal" forwards application bindings but
// not the terminal's own clipboard commands. Turning it on for fzf or Neovim
// must not take away copying a selection or pasting into the shell.
func TestFocusedTerminalKeepsClipboardWhileTakingApplicationShortcuts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pasteCtrlV  bool
		passThrough bool
		borderless  bool
	}{
		{name: "ctrl-v-goes-to-program"},
		{name: "borderless-terminal", borderless: true},
		{name: "ctrl-v-pastes", pasteCtrlV: true},
		{name: "setting-sends-ctrl-v-to-program", pasteCtrlV: true, passThrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := platformPastesOnCtrlV
			platformPastesOnCtrlV = func() bool { return tc.pasteCtrlV }
			t.Cleanup(func() { platformPastesOnCtrlV = saved })

			state, _, _, shell := liveSession(t)
			// Run the same contract on macOS, where Copy and Paste use Command:
			// give them this platform's terminal chords for the test.
			state.shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
			state.shortcuts.chords.Set(shortcutPaste, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'v'})
			state.shortcuts.chords.Set(shortcutNewTab, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 't'})
			state.terminalShortcutPriority = true
			state.terminalCtrlVPasteOff = tc.passThrough
			state.setBorderless(tc.borderless)
			window, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Terminal clipboard shortcuts", Width: 1100, Height: 740,
				Paint: state.Paint, TextInput: state.TerminalInput,
				OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
			}), nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer window.Close()
			if err := window.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
				t.Fatal(err)
			}
			shell.say("hello world\r\n")
			state.Wake()
			if err := window.Frame(); err != nil {
				t.Fatal(err)
			}
			session := &state.sessions[0]
			line0 := session.term.screen.LineNumber(0)
			selectLine := func() {
				session.term.selection = terminalSelection{
					selected: true,
					anchor:   term.Point{Line: line0, Column: 0},
					focus:    term.Point{Line: line0, Column: 4},
				}
			}

			// Copy uses the clipboard the headless window carries.
			state.options.ClipboardText = func() (string, error) { return window.Driver().Clipboard(), nil }

			selectLine()
			window.Driver().SetClipboard("")
			shell.input = nil
			if err := window.Keys("ctrl+c"); err != nil {
				t.Fatal(err)
			}
			if got := window.Driver().Clipboard(); got != "hello" || len(shell.input) != 0 {
				t.Fatalf("Ctrl+C with a selection copied %q, sent %q to the shell; want the selection copied only", got, string(shell.input))
			}

			// Without a selection Ctrl+C is the shell's interrupt again.
			session.term.selection = terminalSelection{}
			shell.input = nil
			if err := window.Keys("ctrl+c"); err != nil {
				t.Fatal(err)
			}
			if got := string(shell.input); got != "\x03" {
				t.Fatalf("Ctrl+C without a selection sent %q, want the terminal's 0x03", got)
			}

			// Ctrl+Shift+C is the terminal's own copy chord.
			selectLine()
			window.Driver().SetClipboard("")
			shell.input = nil
			if err := window.Keys("ctrl+shift+c"); err != nil {
				t.Fatal(err)
			}
			if got := window.Driver().Clipboard(); got != "hello" || len(shell.input) != 0 {
				t.Fatalf("Ctrl+Shift+C copied %q, sent %q to the shell; want the selection copied only", got, string(shell.input))
			}

			// Ctrl+V keeps its terminal meaning; Ctrl+Shift+V pastes everywhere.
			window.Driver().SetClipboard("CLIP")
			session.term.selection = terminalSelection{}
			shell.input = nil
			if err := window.Keys("ctrl+v"); err != nil {
				t.Fatal(err)
			}
			want := "\x16"
			if tc.pasteCtrlV && !tc.passThrough {
				want = "CLIP"
			}
			if got := string(shell.input); got != want {
				t.Fatalf("Ctrl+V sent %q, want %q", got, want)
			}
			shell.input = nil
			if err := window.Keys("ctrl+shift+v"); err != nil {
				t.Fatal(err)
			}
			if got := string(shell.input); got != "CLIP" {
				t.Fatalf("Ctrl+Shift+V sent %q, want the clipboard", got)
			}

			// An ordinary application binding still reaches the terminal.
			shell.input = nil
			if err := window.Keys("ctrl+t"); err != nil {
				t.Fatal(err)
			}
			if got := string(shell.input); got != "\x14" {
				t.Fatalf("Ctrl+T sent %q with the toggle on, want the terminal's 0x14", got)
			}
		})
	}
}

// TestCopyBoundToCtrlCLeavesTheInterruptToTheTerminal covers a restored
// settings file that rebinds Copy to Control+C without enabling terminal
// shortcut priority: an empty selection lets the terminal receive 0x03, while
// a selection still copies.
func TestCopyBoundToCtrlCLeavesTheInterruptToTheTerminal(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
	if state.terminalShortcutPriority {
		t.Fatal("terminal shortcut priority should default to off")
	}
	window, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Copy bound to Ctrl+C", Width: 1100, Height: 740,
		Paint: state.Paint, TextInput: state.TerminalInput,
		OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer window.Close()
	if err := window.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
		t.Fatal(err)
	}
	shell.say("hello world\r\n")
	state.Wake()
	if err := window.Frame(); err != nil {
		t.Fatal(err)
	}
	session := &state.sessions[0]
	line0 := session.term.screen.LineNumber(0)
	session.term.selection = terminalSelection{
		selected: true,
		anchor:   term.Point{Line: line0, Column: 0},
		focus:    term.Point{Line: line0, Column: 4},
	}
	state.options.ClipboardText = func() (string, error) { return window.Driver().Clipboard(), nil }
	window.Driver().SetClipboard("")
	shell.input = nil
	if err := window.Keys("ctrl+c"); err != nil {
		t.Fatal(err)
	}
	if got := window.Driver().Clipboard(); got != "hello" || len(shell.input) != 0 {
		t.Fatalf("Ctrl+C with a selection copied %q, sent %q to the shell; want the selection copied only", got, string(shell.input))
	}
	session.term.selection = terminalSelection{}
	shell.input = nil
	if err := window.Keys("ctrl+c"); err != nil {
		t.Fatal(err)
	}
	if got := string(shell.input); got != "\x03" {
		t.Fatalf("Ctrl+C without a selection sent %q, want the terminal's 0x03", got)
	}
}
