package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestSafetyPlainShellDraft(t *testing.T) {
	for _, draft := range []string{"  rm -rf /", "rm " + strings.Repeat("x", 18000)} {
		t.Run(draft[:8], func(t *testing.T) {
			state, _, _, shell := safetyLiveSession(t)
			s := &state.sessions[0]
			now := state.now()
			state.options.Now = func() time.Duration { return now }
			if state.now() != now {
				t.Fatal("wrong clock")
			}
			shell.say("\r\nuser@host:~$ ")
			state.Wake()
			now += time.Second
			for _, ch := range draft {
				state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: string(ch)})
			}
			shell.say(draft)
			state.Wake()
			if s.term.inputGuard.active {
				t.Fatal("fixture unexpectedly uses shell integration")
			}
			if shell.typed() != draft {
				t.Fatal("fixture did not type complete draft")
			}
			key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
			if state.modal != modalCommandSafety || shell.typed() != draft {
				t.Fatalf("Enter reached ordinary SSH shell without approval: modal=%v written=%d preview=%d known=%v", state.modal, len(shell.typed()), len(state.commandSafety.pending.preview), state.commandSafety.pending.previewKnown)
			}
		})
	}
}

func TestSafetyPlainShellEmptyEnterAfterInput(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	const prompt = "\r\nuser@host:~$ "
	shell.say(prompt)
	state.Wake()
	now += time.Second
	state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: "echo ok"})
	shell.say("echo ok")
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	shell.say("\r\nok" + prompt)
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal == modalCommandSafety || shell.typed() != "echo ok\r\r" {
		t.Fatalf("empty Enter after a command: modal=%v wire=%q", state.modal, shell.typed())
	}
	shell.say(prompt)
	state.Wake()
	now += time.Second
	state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: "rm sample.txt"})
	shell.say("rm sample.txt")
	state.Wake()
	state.typedKey(s, []byte{0x15}) // Ctrl+U: the remote line editor clears its draft.
	shell.say("\r\x1b[2Kuser@host:~$ ")
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal == modalCommandSafety || shell.typed() != "echo ok\r\rrm sample.txt\x15\r" {
		t.Fatalf("empty Enter after clearing the draft: modal=%v wire=%q", state.modal, shell.typed())
	}
}

func TestSafetyPlainShellEnterInMainScreenProgram(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	shell.say("\r\nuser@host:~$ ")
	state.Wake()
	state.typed(s, []byte("cat\r"))
	shell.say("cat\r\n")
	state.Wake()
	state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: "hello"})
	shell.say("hello")
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal == modalCommandSafety || shell.typed() != "cat\rhello\r" {
		t.Fatalf("program input held: modal=%v wire=%q", state.modal, shell.typed())
	}
}

func TestSafetyPlainShellWithoutHistoryTracksFirstKey(t *testing.T) {
	for _, command := range []string{"rm -rf /", "echo ok"} {
		state, _, _, shell := safetyLiveSession(t)
		s := &state.sessions[0]
		s.host.NoHistory = true
		s.term.historyOn = func() bool { return false }
		now := state.now()
		shell.say("\r\nuser@host:~$ ")
		state.options.Now = func() time.Duration { return now }
		state.Wake()
		now += time.Second
		// Deliberately no silence wait between the first key and prompt.
		for i, r := range command {
			state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: string(r)})
			if len([]rune(shell.typed())) == i+1 {
				state.Wake()
				now += time.Millisecond
				shell.say(string(r))
				state.Wake()
				now += time.Millisecond
			}
		}
		if shell.typed() != command {
			t.Fatalf("not sent: %q", shell.typed())
		}
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
		if want := command == "rm -rf /"; want {
			if state.modal != modalCommandSafety || state.commandSafety.pending.rule != "rm" {
				t.Fatalf("not reviewed: modal %v rule %q", state.modal, state.commandSafety.pending.rule)
			}
			paintedTexts(state)
			typeInto(state, hitSafetyPhrase, state.messages.CommandSafety.Confirm)
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != command+"\r" {
				t.Fatalf("approval did not send: %q", shell.typed())
			}
		} else if state.modal != modalNone || shell.typed() != command+"\r" {
			t.Fatalf("safe input was held: %q", shell.typed())
		}
	}
}

func TestSafetyPlainShellFirstKeyBeforeQuietPeriodEnds(t *testing.T) {
	for _, command := range []string{"rm -rf /", "  rm -rf /", "echo ok", ""} {
		state, _, _, shell := safetyLiveSession(t)
		s := &state.sessions[0]
		s.host.NoHistory = true
		s.host.NoShellIntegration = true
		now := state.now()
		state.options.Now = func() time.Duration { return now }
		shell.say("\r\nuser@host:$ ")
		state.Wake()
		for i, ch := range command {
			if i == 0 {
				now += 5 * time.Millisecond
			}
			state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: string(ch)})
			state.Wake()
			now += time.Millisecond
			shell.say(string(ch))
			state.Wake()
		}
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
		if command == "echo ok" {
			if state.modal != modalNone || shell.typed() != command+"\r" {
				t.Fatalf("normal input was blocked %q: %v", command, state.modal)
			}
			continue
		}
		if command == "" {
			if shell.typed() != "\r" || state.modal != modalNone {
				t.Fatalf("empty prompt submitted a command: modal=%v wire=%q rule=%q", state.modal, shell.typed(), state.commandSafety.pending.rule)
			}
			continue
		}
		if state.modal != modalCommandSafety || shell.typed() != command {
			t.Fatal("first key during output bypassed review")
		}
	}
}
