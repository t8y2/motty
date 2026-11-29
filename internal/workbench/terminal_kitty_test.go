package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/term"
)

func TestTerminalUsesTheKittyKeyboardProtocolTheProgramAsksFor(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[=1u")
	state.Wake()
	shell.input = nil

	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEscape})
	key(state, 0, gfx.KeyEvent{Modifiers: gfx.ModifierAlt, Text: "x"})
	want := "\x1b[27u" + "\x1b[120;3u"
	if got := string(shell.input); got != want {
		t.Fatalf("kitty input = %q, want %q", got, want)
	}

	hit := terminalHit(state, 0)
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || !input.KeyReleases {
		t.Fatalf("terminal input does not ask for raw keys: %+v", input)
	}

	shell.say("\x1b[=0u")
	state.Wake()
	shell.input = nil
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEscape})
	key(state, 0, gfx.KeyEvent{Modifiers: gfx.ModifierAlt, Text: "x"})
	if got := string(shell.input); got != "\x1b\x1bx" {
		t.Fatalf("legacy input = %q", got)
	}
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || input.KeyReleases {
		t.Fatalf("terminal input still asks for raw keys: %+v", input)
	}
}

func TestShiftPageScrollsOncePerPressWhenKeyReleasesEnabled(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup string
		check func(t *testing.T, terminal *terminal)
	}{
		{
			name:  "kitty",
			setup: "\x1b[=3u",
			check: func(t *testing.T, terminal *terminal) {
				if terminal.screen.KeyboardFlags() == 0 {
					t.Fatal("kitty flags were not enabled")
				}
			},
		},
		{
			name:  "win32",
			setup: "\x1b[?9001h",
			check: func(t *testing.T, terminal *terminal) {
				if !terminal.screen.Modes().Win32Input {
					t.Skip("win32 input mode is only enabled on Windows")
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			var out strings.Builder
			for i := 1; i <= 200; i++ {
				fmt.Fprintf(&out, "line %d\r\n", i)
			}
			out.WriteString(tc.setup)
			shell.say(out.String())
			state.Wake()

			t0 := state.sessions[0].term
			tc.check(t, t0)

			size := gfx.Size{Width: 1000, Height: 600}
			view, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Motty", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
				Paint: state.Paint, OnKey: state.Key, OnShortcut: state.Shortcut, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
			}), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(view.Close)
			driver := view.Driver()

			_, rows := t0.screen.Size()
			page := rows - 1
			typed := len(shell.typed())

			// Press and release PageUp while Shift stays held: only the press scrolls.
			if err := driver.KeyDown(gfx.KeyShiftLeft, ""); err != nil {
				t.Fatal(err)
			}
			if err := driver.KeyDown(gfx.KeyPageUp, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != page {
				t.Fatalf("after Shift+PageUp press: offset = %d, want %d", got, page)
			}
			// Auto-repeat while Shift+PageUp is held continues paging.
			if err := driver.KeyDown(gfx.KeyPageUp, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != 2*page {
				t.Fatalf("after Shift+PageUp repeat: offset = %d, want %d", got, 2*page)
			}
			if err := driver.KeyUp(gfx.KeyPageUp, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != 2*page {
				t.Fatalf("after Shift+PageUp release: offset = %d, want %d (must not scroll again)", got, 2*page)
			}

			// Press and release PageDown while Shift stays held: only the press scrolls.
			if err := driver.KeyDown(gfx.KeyPageDown, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != page {
				t.Fatalf("after Shift+PageDown press: offset = %d, want %d", got, page)
			}
			if err := driver.KeyUp(gfx.KeyPageDown, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != page {
				t.Fatalf("after Shift+PageDown release: offset = %d, want %d (must not scroll again)", got, page)
			}
			if err := driver.KeyUp(gfx.KeyShiftLeft, ""); err != nil {
				t.Fatal(err)
			}

			// Releasing Shift before PageUp must neither scroll on release nor leak a PageUp release to the shell.
			if err := driver.KeyDown(gfx.KeyShiftLeft, ""); err != nil {
				t.Fatal(err)
			}
			if err := driver.KeyDown(gfx.KeyPageUp, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != 2*page {
				t.Fatalf("second Shift+PageUp press: offset = %d, want %d", got, 2*page)
			}
			if err := driver.KeyUp(gfx.KeyShiftLeft, ""); err != nil {
				t.Fatal(err)
			}
			if err := driver.KeyUp(gfx.KeyPageUp, ""); err != nil {
				t.Fatal(err)
			}
			if got := t0.screen.ViewOffset(); got != 2*page {
				t.Fatalf("after early Shift release + PageUp release: offset = %d, want %d", got, 2*page)
			}
			if got := shell.typed()[typed:]; got != "" {
				t.Fatalf("Shift+PageUp/PageDown leaked %q to the shell", got)
			}
			if len(t0.acceptedKeys) != 0 {
				t.Fatalf("acceptedKeys not cleared: %+v", t0.acceptedKeys)
			}
		})
	}
}

func TestCtrlShiftCCopiesOnceAndSuppressesReleaseAndRepeat(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup string
		check func(t *testing.T, terminal *terminal)
	}{
		{
			name:  "kitty",
			setup: "\x1b[=3u",
			check: func(t *testing.T, terminal *terminal) {
				if terminal.screen.KeyboardFlags() == 0 {
					t.Fatal("kitty flags were not enabled")
				}
			},
		},
		{
			name:  "win32",
			setup: "\x1b[?9001h",
			check: func(t *testing.T, terminal *terminal) {
				if !terminal.screen.Modes().Win32Input {
					t.Skip("win32 input mode is only enabled on Windows")
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			shell.say("hello world\r\n" + tc.setup)
			state.Wake()

			t0 := state.sessions[0].term
			tc.check(t, t0)
			line0 := t0.screen.LineNumber(0)
			t0.selection = terminalSelection{
				selected: true,
				anchor:   term.Point{Line: line0, Column: 0},
				focus:    term.Point{Line: line0, Column: 4},
			}
			typed := len(shell.typed())
			mods := gfx.ModifierControl | gfx.ModifierShift

			// Initial press copies once.
			if res := key(state, 0, gfx.KeyEvent{Modifiers: mods, Text: "c"}); !res.Handled || res.ClipboardText != "hello" {
				t.Fatalf("Ctrl+Shift+C press = %+v, want ClipboardText %q", res, "hello")
			}
			// Repeat with Ctrl+Shift held must not re-copy or forward to shell.
			if res := key(state, 0, gfx.KeyEvent{Modifiers: mods, Text: "c", Repeat: true}); !res.Handled || res.ClipboardText != "" {
				t.Fatalf("Ctrl+Shift+C repeat = %+v, want Handled without ClipboardText", res)
			}
			// Repeat after releasing Shift must not leak Ctrl+c repeat to shell.
			if res := key(state, 0, gfx.KeyEvent{Modifiers: gfx.ModifierControl, Text: "c", Repeat: true}); !res.Handled || res.ClipboardText != "" {
				t.Fatalf("Ctrl+c repeat after early Shift release = %+v", res)
			}
			// Release after releasing Shift/Ctrl must not copy or leak release to shell.
			if res := key(state, 0, gfx.KeyEvent{Modifiers: gfx.ModifierControl, Text: "c", Release: true}); !res.Handled || res.ClipboardText != "" {
				t.Fatalf("Ctrl+c release = %+v", res)
			}
			// Release while Ctrl+Shift still held must also not re-copy.
			if res := key(state, 0, gfx.KeyEvent{Modifiers: mods, Text: "c"}); !res.Handled || res.ClipboardText != "hello" {
				t.Fatalf("second Ctrl+Shift+C press = %+v", res)
			}
			if res := key(state, 0, gfx.KeyEvent{Modifiers: mods, Text: "c", Release: true}); !res.Handled || res.ClipboardText != "" {
				t.Fatalf("Ctrl+Shift+C release = %+v, want Handled without ClipboardText", res)
			}
			if got := shell.typed()[typed:]; got != "" {
				t.Fatalf("Ctrl+Shift+C leaked %q to the shell", got)
			}
			if len(t0.acceptedKeys) != 0 {
				t.Fatalf("acceptedKeys not cleared: %+v", t0.acceptedKeys)
			}
		})
	}
}
