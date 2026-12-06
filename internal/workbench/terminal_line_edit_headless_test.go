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

// Command+Left, Command+Right and Command+Backspace used to be swallowed as
// application chords, so a Mac user could not jump to either end of the command
// line or clear it. On macOS they reach a shell that negotiated no keyboard
// protocol as the Control chords they stand for (Ctrl+A, Ctrl+E, Ctrl+U). A
// full-screen program does not read Ctrl+A and Ctrl+E as line ends (vim does
// not), so it gets Home and End, and nothing for the delete. A program that
// negotiated a keyboard protocol gets the real Super chord, which it can bind.
// Other Command chords use Super encoding only after kitty negotiation,
// including on non-macOS platforms.
func TestTerminalCommandLineEditKeysReachTheProgram(t *testing.T) {
	const alternateScreen = "\x1b[?1049h"
	legacy := [3]string{"\x01", "\x05", "\x15"}
	home := [3]string{"\x1b[H", "\x1b[F", ""}
	applicationHome := [3]string{"\x1bOH", "\x1bOF", ""}
	super := [3]string{"\x1b[1;9D", "\x1b[1;9C", "\x1b[127;9u"}
	superPress := [3]string{"\x1b[1;9:1D", "\x1b[1;9:1C", "\x1b[127;9:1u"}
	for _, test := range []struct {
		name   string
		say    string // what the program asks of the terminal before the keys
		screen bool   // whether that leaves the alternate screen active
		flags  uint32 // the kitty keyboard flags that leaves active
		want   [3]string
	}{
		{"shell with the legacy keyboard", "", false, 0, legacy},
		{"shell with kitty disambiguation", "\x1b[=1u", false, 1, super},
		{"shell with kitty event types", "\x1b[=3u", false, 3, superPress},
		{"full-screen program with the legacy keyboard", alternateScreen, true, 0, home},
		{"full-screen program with application cursor keys", alternateScreen + "\x1b[?1h", true, 0, applicationHome},
		{"full-screen program with kitty disambiguation", alternateScreen + "\x1b[=1u", true, 1, super},
		{"full-screen program that reports every key", alternateScreen + "\x1b[=8u", true, 8, super},
		{"full-screen program that reports every key and its event types", alternateScreen + "\x1b[=11u", true, 11, superPress},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			if test.say != "" {
				shell.say(test.say)
				state.Wake()
			}
			screen := state.sessions[0].term.screen
			if screen.Modes().AltScreen != test.screen || screen.KeyboardFlags() != test.flags {
				t.Fatalf("alternate screen = %v, keyboard flags = %d; want %v and %d", screen.Modes().AltScreen, screen.KeyboardFlags(), test.screen, test.flags)
			}
			session, err := headless.Open(app.Config{
				Title: "terminal line edit", Width: 1400, Height: 900,
				Paint: state.Paint, TextInput: state.TerminalInput,
				OnPointer: state.Pointer, OnKey: state.Key,
				OnShortcut: state.Shortcut, OnResize: state.Resize,
			}, nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if err := session.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
				t.Fatal(err)
			}
			want := test.want
			eventType := ""
			if test.flags&2 != 0 {
				eventType = ":1"
			}
			if keymap.Primary != gfx.ModifierMeta {
				// Only macOS has a Command key; elsewhere Meta is the Super key,
				// which a program receives only after negotiating kitty.
				want = [3]string{}
				if test.flags != 0 {
					want = super
					if test.flags&2 != 0 {
						want = superPress
					}
				}
			}
			for i, chord := range []string{"cmd+left", "cmd+right", "cmd+backspace"} {
				shell.input = nil
				if err := session.Keys(chord); err != nil {
					t.Fatalf("%s: %v", chord, err)
				}
				if got := string(shell.input); got != want[i] {
					t.Errorf("%s sent %q, want %q", chord, got, want[i])
				}
			}
			// These are not line edits; kitty receives the original Super chords.
			for _, key := range []struct{ chord, kitty string }{
				{"cmd+shift+left", "\x1b[1;10%sD"},
				{"cmd+alt+backspace", "\x1b[127;11%su"},
				{"cmd+up", "\x1b[1;9%sA"},
				{"cmd+delete", "\x1b[3;9%s~"},
			} {
				shell.input = nil
				if err := session.Keys(key.chord); err != nil {
					t.Fatalf("%s: %v", key.chord, err)
				}
				want := ""
				if test.flags != 0 {
					want = fmt.Sprintf(key.kitty, eventType)
				}
				if got := string(shell.input); got != want {
					t.Errorf("%s sent %q, want %q", key.chord, got, want)
				}
			}
		})
	}
}
