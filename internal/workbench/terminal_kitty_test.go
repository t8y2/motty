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

func TestTerminalUsesModifyOtherKeysProtocolTheProgramAsksFor(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.terminalOption = terminalOptionMeta
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate

	size := gfx.Size{Width: 1000, Height: 600}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
		Invalidator: &invalidator, OnWake: state.Wake, Paint: state.Paint,
		TextInput: state.TerminalInput, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	driver := view.Driver()

	if err := view.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
		t.Fatal(err)
	}
	hit := terminalHit(state, 0)
	pressChord := func(modifiers []gfx.Key, target gfx.Key, ch string) {
		t.Helper()
		for _, mod := range modifiers {
			if err := driver.KeyDown(mod, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := driver.KeyDown(target, ch); err != nil {
			t.Fatal(err)
		}
		if err := driver.KeyUp(target, ch); err != nil {
			t.Fatal(err)
		}
		for i := len(modifiers) - 1; i >= 0; i-- {
			if err := driver.KeyUp(modifiers[i], ""); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Before negotiation: legacy mode, no raw-key request, Shift+Enter stays CR.
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || input.KeyReleases {
		t.Fatalf("legacy terminal input unexpectedly requested raw keys: %+v", input)
	}
	if driver.HoldsKeys() {
		t.Fatal("driver unexpectedly holds raw keys before modifyOtherKeys negotiation")
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	if got := string(shell.input); got != "\r" {
		t.Fatalf("legacy Shift+Enter = %q, want %q", got, "\r")
	}

	// Negotiate modifyOtherKeys level 2 and query it.
	shell.input = nil
	shell.say("\x1b[>4;2m\x1b[?4m")
	state.Wake()
	if got := string(shell.input); got != "\x1b[>4;2m" {
		t.Fatalf("modifyOtherKeys query reply = %q, want %q", got, "\x1b[>4;2m")
	}
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || !input.KeyReleases {
		t.Fatalf("modifyOtherKeys=2 did not request raw keys: %+v", input)
	}
	if !driver.HoldsKeys() {
		t.Fatal("driver did not switch to raw key delivery after modifyOtherKeys=2")
	}

	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeySpace, "")    // Linux named-key path
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyUnknown, " ") // Windows/macOS text-key path
	pressChord([]gfx.Key{gfx.KeyControlLeft, gfx.KeyShiftLeft}, gfx.KeyUnknown, "u")
	pressChord([]gfx.Key{gfx.KeyAltLeft}, gfx.KeyUnknown, "x")
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyUnknown, "a")
	pressChord(nil, gfx.KeyUnknown, "a")
	want := "\x1b[27;2;13~" + "\x1b[27;2;32~" + "\x1b[27;2;32~" + "\x1b[27;6;85~" + "\x1b[27;3;120~" + "A" + "a"
	if got := string(shell.input); got != want {
		t.Fatalf("modifyOtherKeys=2 input = %q, want %q", got, want)
	}

	// Entering the alternate screen keeps modifyOtherKeys active; disabling it
	// with CSI > 4 n on the alternate screen keeps it disabled on return to main.
	shell.say("\x1b[?1049h")
	state.Wake()
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if !driver.HoldsKeys() {
		t.Fatal("entering alternate screen dropped raw-key delivery for modifyOtherKeys")
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	if got := string(shell.input); got != "\x1b[27;2;13~" {
		t.Fatalf("alt-screen Shift+Enter = %q, want %q", got, "\x1b[27;2;13~")
	}
	shell.say("\x1b[>4n\x1b[?1049l")
	state.Wake()
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || input.KeyReleases {
		t.Fatalf("CSI > 4 n on alt screen left main screen requesting raw keys: %+v", input)
	}
	if driver.HoldsKeys() {
		t.Fatal("driver still holds raw keys on main screen after alt-screen CSI > 4 n")
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	if got := string(shell.input); got != "\r" {
		t.Fatalf("main-screen Shift+Enter after alt disable = %q, want %q", got, "\r")
	}

	// Switch to modifyOtherKeys level 1: Shift+Enter stays CSI 27;2;13~, Alt+x stays legacy.
	shell.say("\x1b[>4;1m")
	state.Wake()
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || !input.KeyReleases {
		t.Fatalf("modifyOtherKeys=1 did not keep raw keys enabled: %+v", input)
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	pressChord([]gfx.Key{gfx.KeyAltLeft}, gfx.KeyUnknown, "x")
	want = "\x1b[27;2;13~" + "\x1bx"
	if got := string(shell.input); got != want {
		t.Fatalf("modifyOtherKeys=1 input = %q, want %q", got, want)
	}

	// Reset modifyOtherKeys: raw-key delivery turns off and Shift+Enter returns to CR.
	shell.say("\x1b[>4m")
	state.Wake()
	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true}); input == nil || input.KeyReleases {
		t.Fatalf("reset modifyOtherKeys still asks for raw keys: %+v", input)
	}
	if driver.HoldsKeys() {
		t.Fatal("driver still holds raw keys after modifyOtherKeys reset")
	}
	shell.input = nil
	pressChord([]gfx.Key{gfx.KeyShiftLeft}, gfx.KeyEnter, "")
	if got := string(shell.input); got != "\r" {
		t.Fatalf("post-reset Shift+Enter = %q, want %q", got, "\r")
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
			name:  "modifyOtherKeys",
			setup: "\x1b[>4;2m",
			check: func(t *testing.T, terminal *terminal) {
				if terminal.screen.ModifyOtherKeys() != 2 {
					t.Fatal("modifyOtherKeys was not enabled")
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
			name:  "modifyOtherKeys",
			setup: "\x1b[>4;2m",
			check: func(t *testing.T, terminal *terminal) {
				if terminal.screen.ModifyOtherKeys() != 2 {
					t.Fatal("modifyOtherKeys was not enabled")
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
