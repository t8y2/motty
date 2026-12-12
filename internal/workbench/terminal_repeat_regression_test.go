package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// On a default keyboard (without kitty/modifyOtherKeys/win32 key-release
// reporting), the platform never delivers Release events to OnKey. When an
// overlay (completion list, inline suggestion, find bar) notes an accepted key
// to suppress repeats of that single press, the next fresh non-repeat press
// must clear the stale entry so holding Down/Up in full-screen SSH programs
// like nano keeps repeating smoothly instead of staying stuck (#2829).
func TestTerminalAcceptedKeysDoNotSwallowLaterHeldArrowRepeats(t *testing.T) {
	for _, key := range []gfx.Key{gfx.KeyDown, gfx.KeyUp} {
		name := "down"
		wantSeq := "\x1bOB"
		if key == gfx.KeyUp {
			name = "up"
			wantSeq = "\x1bOA"
		}
		t.Run(name, func(t *testing.T) {
			w := newCompletionWorld(t)
			w.type_("git ")
			w.state.openCompletions()
			if !w.state.completion.list.active {
				t.Fatal("completion list did not open")
			}
			target := terminalTestHit(w.state, w.session)

			// Navigate inside the completion list with default keyboard:
			// Release is never delivered when keyReleases() is false.
			if res := w.state.Key(gfx.KeyEvent{Target: target, Key: key}); !res.Handled {
				t.Fatalf("completion %s press was not handled: %+v", name, res)
			}
			w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape})

			// Enter a full-screen editor (alternate screen + DECCKM application cursor keys).
			w.shell.say("\x1b[?1049h\x1b[?1h")
			w.state.Wake()
			w.shell.input = nil

			// Holding the arrow key sends one initial press followed by OS auto-repeats.
			w.state.Key(gfx.KeyEvent{Target: target, Key: key})
			for range 5 {
				w.state.Key(gfx.KeyEvent{Target: target, Key: key, Repeat: true})
			}

			want := strings.Repeat(wantSeq, 6)
			if got := w.shell.typed(); got != want {
				t.Fatalf("held %s repeats after completion = %q, want %q", name, got, want)
			}
		})
	}
}

func TestTerminalGhostAndFindRepeatsRecoverOnFreshPressWithoutRelease(t *testing.T) {
	t.Run("ghost right arrow", func(t *testing.T) {
		h := ghostWorld(t, "git checkout main")
		h.prompt("deploy@prod:~$ ")
		h.type_("git ch")
		if rest, ok := h.ghost(); !ok || rest != "eckout main" {
			t.Fatalf("suggestion = %q, %v", rest, ok)
		}
		h.shell.input = nil

		// Accept the inline suggestion with Right (no Release event arrives on default keyboards).
		h.key(gfx.KeyEvent{Key: gfx.KeyRight})
		if got := h.shell.typed(); got != "eckout main" {
			t.Fatalf("accepting ghost typed %q, want %q", got, "eckout main")
		}
		h.shell.input = nil

		// Immediate repeat of that same Right press stays suppressed.
		h.key(gfx.KeyEvent{Key: gfx.KeyRight, Repeat: true})
		if got := h.shell.typed(); got != "" {
			t.Fatalf("immediate repeat after noted Right leaked %q", got)
		}

		// A fresh Right press clears the stale entry so held Right repeats move.
		h.key(gfx.KeyEvent{Key: gfx.KeyRight})
		for range 3 {
			h.key(gfx.KeyEvent{Key: gfx.KeyRight, Repeat: true})
		}
		if got, want := h.shell.typed(), strings.Repeat("\x1b[C", 4); got != want {
			t.Fatalf("held Right after fresh press = %q, want %q", got, want)
		}
	})

	t.Run("find escape without release", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		session, find := openFindForTest(t, state)
		typeTerminalFind(t, state, "needle")
		shell.input = nil
		target := terminalTestHit(state, session)

		state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape})
		state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape, Repeat: true})
		if find.open {
			t.Fatal("Escape did not close the find bar")
		}
		if got := shell.typed(); got != "" {
			t.Fatalf("immediate Escape repeat leaked %q", got)
		}

		// No Release arrives on default keyboards; the next fresh Escape + repeats pass through.
		state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape})
		state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape, Repeat: true})
		if got := shell.typed(); got != "\x1b\x1b" {
			t.Fatalf("fresh Escape + repeat = %q, want %q", got, "\x1b\x1b")
		}
	})
}

func TestTerminalAcceptedKeyFreshPressAlsoRestoresKittyRelease(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git ")
	w.state.openCompletions()
	target := terminalTestHit(w.state, w.session)
	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyDown})
	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape})

	// Switch into a program that enables kitty event-type/release reporting after
	// completion closed with keyReleases() == false.
	w.shell.say("\x1b[=3u")
	w.state.Wake()
	w.shell.input = nil

	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyDown})
	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyDown, Repeat: true})
	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyDown, Release: true})

	wantDown := "\x1b[1;1:1B\x1b[1;1:2B\x1b[1;1:3B"
	if got := w.shell.typed(); got != wantDown {
		t.Fatalf("kitty Down press/repeat/release = %q, want %q", got, wantDown)
	}

	w.shell.input = nil
	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape})
	w.state.Key(gfx.KeyEvent{Target: target, Key: gfx.KeyEscape, Release: true})
	wantEsc := "\x1b[27;1:1u\x1b[27;1:3u"
	if got := w.shell.typed(); got != wantEsc {
		t.Fatalf("kitty Escape press/release = %q, want %q", got, wantEsc)
	}
	if len(w.session.term.acceptedKeys) != 0 {
		t.Fatalf("acceptedKeys still holds stale entries: %+v", w.session.term.acceptedKeys)
	}
}

func TestTerminalReconnectClearsAcceptedKeys(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	session := &state.sessions[0]
	session.term.noteAcceptedKey(gfx.KeyEvent{Key: gfx.KeyDown})
	if len(session.term.acceptedKeys) == 0 {
		t.Fatal("setup: acceptedKeys was not populated")
	}

	shell.Close()
	session.term.shell = nil
	state.openShell(session)
	_ = fake.shell(t)

	if len(session.term.acceptedKeys) != 0 {
		t.Fatalf("acceptedKeys survived reconnect: %+v", session.term.acceptedKeys)
	}
}
