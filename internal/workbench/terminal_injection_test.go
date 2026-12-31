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

func (stalledShellProbe) UploadIntegration(context.Context, string, string, string, string) (string, error) {
	panic("cannot upload without a shell path")
}

func (stalledShellProbe) PtyShellIntegration(string, string) (string, bool) {
	return "install\r", true
}

func TestLoginDirectoryHookWithShellContext(t *testing.T) {
	for _, tc := range []struct {
		login, prompt string
		install       bool
	}{
		{"root", "\x1b[32m(base)\x1b[0m [root@kylin ~]# ", true},
		{"alice", "(work env) alice@host:~/src$ ", true},
		{"alice", "(base) [bob@host ~]$ ", false},
		{"alice", "(base) alice2@host:~$ ", false},
		{"", "(base) [root@kylin ~]# ", false},
		{"root", "(base) [usmshell]$ ", false},
		{"root", "(base) [root@ ~]# ", false},
		{"root", "(base) root@host: Continue? [y/N] ", false},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			state, _, conn, shell := liveSession(t)
			s := &state.sessions[0]
			s.endpoint.User = tc.login
			s.term.integrated = true
			s.term.shell = kindShell{fakeShell: shell}
			synctest.Test(t, func(t *testing.T) {
				s.conn = stalledShellProbe{Connection: conn}
				now := time.Second
				state.options.Now = func() time.Duration { return now }
				state.startInjection(s, s.term.shell)
				state.applyOutput(s, []byte("\r\n"+tc.prompt))
				state.typed(s, []byte("x"))
				now += injectionQuiet
				state.advanceInjection(s, now)
				synctest.Wait()
				state.advanceInjection(s, now)
				want := "x"
				if tc.install {
					want = "install\r"
				}
				if got := shell.typed(); got != want {
					t.Fatalf("wrote %q, want %q", got, want)
				}
			})
		})
	}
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

// The shell lookup has already answered when typing tries to cancel it.
// Uploading the integration on a separate command channel is still pending.
type slowIntegrationUpload struct{ Connection }

func (slowIntegrationUpload) ProbeShellResult(context.Context) (string, shellkind.Kind, error) {
	return "/bin/bash", shellkind.POSIX, nil
}

func (slowIntegrationUpload) UploadIntegration(context.Context, string, string, string, string) (string, error) {
	time.Sleep(3 * time.Second)
	return "install\r", nil
}

func (slowIntegrationUpload) PtyShellIntegration(string, string) (string, bool) {
	panic("a successful upload needs no fallback")
}

func TestLoginMenuTypingDoesNotWaitForIntegrationUpload(t *testing.T) {
	state, _, conn, shell := liveSession(t)
	session := &state.sessions[0]
	session.conn = slowIntegrationUpload{conn}
	session.term.integrated = true
	session.term.shell = kindShell{fakeShell: shell}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		state.options.Now = func() time.Duration { return time.Since(start) }
		state.startInjection(session, session.term.shell)
		shell.say("Please Select\r\n(1)正式區:topprd\r\n(2)測試區:toptst\r\n(3)標準區:topstd\r\n(4)Patch:toppth\r\n*)Exit [1]:")
		state.pump(session)
		synctest.Wait()
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "2"})
		time.Sleep(injectionQuiet - time.Millisecond)
		state.advanceInjection(session, state.now())
		if got := shell.typed(); got != "" {
			t.Errorf("before the menu settled wrote %q", got)
		}
		time.Sleep(time.Millisecond)
		state.advanceInjection(session, state.now())
		if got := shell.typed(); got != "2" {
			t.Errorf("at the settled menu wrote %q, want the user's answer", got)
		}
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
		if got := shell.typed(); got != "2x" {
			t.Errorf("after answering the menu wrote %q", got)
		}

		// A later shell prompt must not receive the abandoned activation line.
		state.applyOutput(session, []byte("\r\nuser@host:~$ "))
		time.Sleep(3 * time.Second)
		synctest.Wait()
		state.advanceInjection(session, state.now())
		if got := shell.typed(); got != "2x" {
			t.Fatalf("after the upload finished wrote %q", got)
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

type fixedShellProbe struct {
	Connection
	path      string
	kind      shellkind.Kind
	probeErr  error
	uploadErr error
}

func (p fixedShellProbe) ProbeShellResult(context.Context) (string, shellkind.Kind, error) {
	return p.path, p.kind, p.probeErr
}

func (p fixedShellProbe) UploadIntegration(context.Context, string, string, string, string) (string, error) {
	return "", p.uploadErr
}

func (fixedShellProbe) PtyShellIntegration(string, string) (string, bool) {
	return "pty-fallback\n", true
}

func TestStartInjectionDoesNotFallBackForEmptyUnconfirmedPOSIXProbe(t *testing.T) {
	for _, tc := range []struct {
		name         string
		path         string
		kind         shellkind.Kind
		probeErr     error
		uploadErr    error
		wantFallback bool
	}{
		{name: "empty POSIX path", path: "", kind: shellkind.POSIX, wantFallback: false},
		{name: "empty fish path", path: "", kind: shellkind.Fish, wantFallback: false},
		{name: "empty unknown path", path: "", kind: shellkind.Unknown, wantFallback: false},
		{name: "unsupported POSIX shell", path: "/bin/tcsh", kind: shellkind.POSIX, uploadErr: sshconn.ErrIntegrationUnsupported, wantFallback: false},
		{name: "probe error falls back", path: "", kind: shellkind.Unknown, probeErr: sshconn.ErrIntegrationUnavailable, wantFallback: true},
		{name: "upload error falls back", path: "/bin/bash", kind: shellkind.POSIX, uploadErr: context.DeadlineExceeded, wantFallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, conn, shell := liveSession(t)
			s := &state.sessions[0]
			s.term.integrated = true
			s.term.shell = kindShell{fakeShell: shell}
			synctest.Test(t, func(t *testing.T) {
				s.conn = fixedShellProbe{
					Connection: conn,
					path:       tc.path,
					kind:       tc.kind,
					probeErr:   tc.probeErr,
					uploadErr:  tc.uploadErr,
				}
				state.startInjection(s, s.term.shell)
				synctest.Wait()
				state.advanceInjection(s, state.now())
				got := s.term.injection.probe
				if tc.wantFallback {
					if !got.directoryOnly || got.line != "pty-fallback\n" {
						t.Fatalf("probe = %+v, want directoryOnly pty fallback", got)
					}
				} else if got.line != "" || got.directoryOnly {
					t.Fatalf("probe = %+v, want no fallback", got)
				}
			})
		})
	}
}

func TestApplyInjectionHandlesUnavailableMarker(t *testing.T) {
	const token = "tok4674"
	t.Run("initial shell fails open immediately", func(t *testing.T) {
		screen := term.New(80, 24, 0)
		shell := &fakeShell{}
		tr := &terminal{screen: screen, folderToken: token, shell: shell, integrated: true}
		tr.injection = terminalInjection{
			phase:             injectionSuppressing,
			token:             token,
			marker:            sshconn.IntegrationReadyMarker(token),
			unavailableMarker: sshconn.IntegrationUnavailableMarker(token),
			echoTag:           sshconn.IntegrationEchoTag(token),
			queued:            []injectionInput{{kind: injectionInputBytes, bytes: []byte("ls\r")}},
		}
		state := &State{}
		session := &Session{term: tr}

		// The literal escape text in the echoed activation line must not match.
		if _, applied := state.applyInjection(session, []byte(`printf '\033]7777;motty-unavailable;`+token+`\007'`)); applied {
			t.Fatal("echoed literal text prematurely ended injection")
		}
		marker := sshconn.IntegrationUnavailableMarker(token)
		rest, applied := state.applyInjection(session, append(append([]byte(nil), marker...), "PROMPT$ "...))
		if !applied {
			t.Fatal("unavailable marker was not recognized")
		}
		if string(rest) != "PROMPT$ " {
			t.Fatalf("rest = %q, want %q", rest, "PROMPT$ ")
		}
		if tr.injection.phase != injectionFailed || tr.integrated || tr.injection.awaitPrompt {
			t.Fatalf("state after unavailable: phase=%v integrated=%v awaitPrompt=%v", tr.injection.phase, tr.integrated, tr.injection.awaitPrompt)
		}
		if got := shell.typed(); got != "ls\r" {
			t.Fatalf("queued input = %q, want %q", got, "ls\r")
		}
	})

	t.Run("subshell preserves parent probe", func(t *testing.T) {
		screen := term.New(80, 24, 0)
		shell := &fakeShell{}
		parent := shellProbe{path: "/bin/bash", kind: shellkind.POSIX, line: "parent-line"}
		tr := &terminal{screen: screen, folderToken: token, shell: shell, integrated: true}
		tr.injection = terminalInjection{
			phase:             injectionSuppressing,
			token:             token,
			marker:            sshconn.IntegrationReadyMarker(token),
			unavailableMarker: sshconn.IntegrationUnavailableMarker(token),
			echoTag:           sshconn.IntegrationEchoTag(token),
			subshellActive:    true,
			parentProbe:       parent,
			queued:            []injectionInput{{kind: injectionInputBytes, bytes: []byte("pwd\r")}},
		}
		state := &State{}
		session := &Session{term: tr}

		_, applied := state.applyInjection(session, sshconn.IntegrationUnavailableMarker(token))
		if !applied {
			t.Fatal("unavailable marker was not recognized")
		}
		if tr.injection.phase != injectionFailed || tr.injection.subshellActive || !tr.integrated {
			t.Fatalf("subshell state: phase=%v subshellActive=%v integrated=%v", tr.injection.phase, tr.injection.subshellActive, tr.integrated)
		}
		if tr.injection.probe.path != parent.path || tr.injection.probe.line != parent.line {
			t.Fatalf("parent probe not restored: %+v", tr.injection.probe)
		}
		if got := shell.typed(); got != "pwd\r" {
			t.Fatalf("queued input = %q, want %q", got, "pwd\r")
		}
	})
}
