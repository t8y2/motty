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
				t.Fatal("Enter reached ordinary SSH shell without approval")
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
