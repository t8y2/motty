package workbench

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// The interactive shell answers, but its SSH server never answers the
// separate exec request that asks which shell it is.
type stalledShellProbe struct {
	Connection
	release chan struct{}
}

func (p stalledShellProbe) ProbeShellResult(ctx context.Context) (string, shellkind.Kind, error) {
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	return "", shellkind.Unknown, ctx.Err()
}

func (stalledShellProbe) UploadIntegration(context.Context, string, string, string) (string, error) {
	panic("cannot upload without a shell path")
}

func (stalledShellProbe) PtyShellIntegration(string, string) (string, bool) {
	return "install\r", true
}

func TestSplitPaneTypingDoesNotWaitForStalledShellProbe(t *testing.T) {
	state, left, right := twoLivePanes(t)
	session := &state.sessions[1]
	tr := session.term
	tr.integrated = true
	tr.shell = kindShell{fakeShell: right}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		session.conn = stalledShellProbe{session.conn, release}
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		state.startInjection(session, tr.shell)
		state.applyOutput(session, []byte("\r\nuser@host:~$ "))
		synctest.Wait()
		var canvas gfx.Canvas
		state.requestInjectionFrames(&canvas)
		if _, ok := canvas.NextFrame(); ok {
			t.Fatal("an idle probe should wake the window itself")
		}
		state.typed(session, []byte("a"))
		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		state.typed(session, []byte("b"))
		state.requestInjectionFrames(&canvas)
		if delay, ok := canvas.NextFrame(); !ok || delay != injectionQuiet {
			t.Errorf("next wake in %v, want the end of the quiet period", delay)
		}
		state.advanceInjection(session, now+injectionQuiet-time.Millisecond)
		synctest.Wait()
		if len(tr.injection.result) != 0 || right.typed() != "" || left.typed() != "b" {
			t.Fatalf("before the prompt settles: left %q, right %q", left.typed(), right.typed())
		}

		now += injectionQuiet
		state.advanceInjection(session, now)
		synctest.Wait()
		state.advanceInjection(session, now)
		if got := right.typed(); got != "install\r" {
			t.Fatalf("at the quiet prompt wrote %q, want the fallback without waiting for the probe deadline", got)
		}
		state.applyOutput(session, sshconn.IntegrationReadyMarker(tr.folderToken))
		if right.typed() != "install\rab" || left.typed() != "b" || state.activeSessionID != session.ID {
			t.Fatalf("after release: left %q, right %q, focus %d", left.typed(), right.typed(), state.activeSessionID)
		}
	})
}

// Typing held behind the stalled probe must ask the window for a frame itself:
// otherwise the quiet-deadline wake only rides on an unrelated repaint such as
// the cursor blink, and a steady cursor leaves the keystroke stuck until the
// probe's multi-second timeout.
func TestTypingBehindStalledProbeWakesTheWindow(t *testing.T) {
	state, left, right := twoLivePanes(t)
	waitUntil(t, state, "both rz probes", func() bool {
		return state.sessions[0].shellRZ != sshconn.RZNotProbed && state.sessions[1].shellRZ != sshconn.RZNotProbed
	})
	session := &state.sessions[1]
	tr := session.term
	tr.integrated = true
	tr.shell = kindShell{fakeShell: right}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		session.conn = stalledShellProbe{session.conn, release}
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		wakes := 0
		state.options.Invalidate = func() { wakes++ }
		state.startInjection(session, tr.shell)
		state.applyOutput(session, []byte("\r\nuser@host:~$ "))
		synctest.Wait()
		wakes = 0

		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "a"})
		if wakes == 0 {
			t.Fatal("text typed behind the stalled probe did not wake the window")
		}
		wakes = 0
		state.terminalKey(session, gfx.KeyEvent{Key: gfx.KeyEnter})
		if wakes == 0 {
			t.Fatal("key typed behind the stalled probe did not wake the window")
		}

		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		wakes = 0
		other := &state.sessions[0]
		state.terminalText(other.ID, app.TextEvent{Kind: app.TextInsert, Text: "b"})
		if wakes == 0 {
			t.Fatal("typing broadcast to a pane behind the stalled probe did not wake the window")
		}
		if left.typed() != "b" || right.typed() != "" {
			t.Fatalf("while the probe is stalled: left %q, right %q", left.typed(), right.typed())
		}
	})
}

// Two-line ASCII prompt themes such as Powerlevel10k lean end with a bare "> "
// on the cursor line beneath a shell header row. cmdhistory.ProgramPrompt still
// treats "> " as a REPL/PS2 prompt for completion callers, while initial
// integration of a confirmed POSIX shell proceeds when the row above matches a
// shell prompt header and no REPL banner is present (issue #4046).
func TestInjectionAllowsPOSIXBareGTPrompt(t *testing.T) {
	const token = "p10k-gt-token"
	line := " : motty-p10k-gt-token; ready\n"
	for _, prompt := range []string{
		"~ ------------------------------------ with root@Fedora-Yui | at 18:54:03\r\n> ",
		"~ \r\n> ",
		"/etc\r\n> ",
		"root@host:~/app\r\n> ",
		"[root@host ~]\r\n> ",
	} {
		screen := term.New(100, 30, 0)
		screen.Write([]byte(prompt))
		shell := &fakeShell{}
		t0 := &terminal{screen: screen, folderToken: token, shell: shell}
		session := &Session{term: t0}
		state := &State{}
		t0.injection = terminalInjection{
			phase:      injectionWaiting,
			probed:     true,
			probe:      shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: line},
			outputSeen: true,
			lastOutput: 0,
		}

		state.advanceInjection(session, 5*time.Second)

		if t0.injection.phase != injectionSuppressing {
			t.Fatalf("prompt %q: phase = %v, want injectionSuppressing", prompt, t0.injection.phase)
		}
		if got := shell.typed(); got != line {
			t.Fatalf("prompt %q: shell received %q, want %q", prompt, got, line)
		}
	}

	// Narrow window where the prompt header soft-wraps across multiple rows.
	screen := term.New(40, 24, 0)
	screen.Write([]byte("~ ------------------------------------ with root@Fedora-Yui | at 18:54:03\r\n> "))
	shell := &fakeShell{}
	t0 := &terminal{screen: screen, folderToken: token, shell: shell}
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:      injectionWaiting,
		probed:     true,
		probe:      shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: line},
		outputSeen: true,
		lastOutput: 0,
	}
	state.advanceInjection(session, 5*time.Second)
	if t0.injection.phase != injectionSuppressing {
		t.Fatalf("wrapped header: phase = %v, want injectionSuppressing", t0.injection.phase)
	}
	if got := shell.typed(); got != line {
		t.Fatalf("wrapped header: shell received %q, want %q", got, line)
	}
}

// Bare "> " prompts without a shell header above them (other REPLs, startup
// read prompts), known REPL banners (Node.js, Deno, Lua), directoryOnly probes,
// and multi-">" prompts must still fail open.
func TestInjectionStillSkipsREPLAndBareGTPrompts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		screen string
		probe  shellProbe
	}{
		{
			name:   "node repl banner",
			screen: "Welcome to Node.js v22.0.0.\r\nType \".help\" for more information.\r\n> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
		{
			name:   "deno repl banner",
			screen: "Deno 2.0.0\r\nexit using ctrl+d, ctrl+c, or close()\r\n> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
		{
			name:   "lua repl banner",
			screen: "Lua 5.4.6  Copyright (C) 1994-2023 Lua.org, PUC-Rio\r\n> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
		{
			name:   "bare gt without header",
			screen: "> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
		{
			name:   "startup read prompt",
			screen: "Select an environment\r\n> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
		{
			name:   "startup question above gt",
			screen: "Continue? [y/N]\r\n> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
		{
			name:   "directoryOnly bare gt",
			screen: "~ \r\n> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n", directoryOnly: true},
		},
		{
			name:   "python triple gt",
			screen: "Python 3.13\r\n>>> ",
			probe:  shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-tok; ready\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := term.New(80, 24, 0)
			screen.Write([]byte(tc.screen))
			shell := &fakeShell{}
			t0 := &terminal{screen: screen, folderToken: "tok", shell: shell}
			session := &Session{term: t0}
			state := &State{}
			t0.injection = terminalInjection{
				phase:      injectionWaiting,
				probed:     true,
				probe:      tc.probe,
				outputSeen: true,
				lastOutput: 0,
			}

			state.advanceInjection(session, 5*time.Second)

			if got := shell.typed(); got != "" {
				t.Fatalf("typed activation line into %s: %q", tc.name, got)
			}
			if t0.injection.phase != injectionFailed {
				t.Fatalf("phase = %v, want injectionFailed", t0.injection.phase)
			}
		})
	}
}
