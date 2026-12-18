package workbench

import (
	"testing"
	"time"
)

func nestedKeepAliveSession(t *testing.T) (*State, *Session, *fakeShell) {
	t.Helper()
	host := Host{Protocol: protocolSSH, IdleKeepAlive: time.Minute}
	state := newTestState(t, testOptions(t))
	shell := &fakeShell{done: make(chan struct{})}
	term := newTerminal(80, 24)
	term.shell = shell
	term.screen.SetPromptToken("t")
	session := &Session{HostID: 1, host: host, term: term}
	term.configureIdleKeepAlive(session)
	term.commandReporting = true
	term.folderIntegrationSeen = true
	mark := func(kind string) {
		term.screen.Write([]byte("\x1b]133;" + kind + ";motty=t\a"))
	}
	mark("A")
	term.screen.Write([]byte("alice@host:~$ "))
	mark("B")
	return state, session, shell
}

// An integrated shell that su'd to another user stops reporting its own
// markers: the child shell has no hooks, so its prompt is proven from the
// screen, as for a shell that never reported (#3232).
func TestIdleKeepAliveProbesThePromptOfASubshellWithoutMarkers(t *testing.T) {
	state, session, shell := nestedKeepAliveSession(t)
	term := session.term
	term.screen.Write([]byte("\x1b]133;C;motty=t\a"))
	term.screen.Write([]byte("su - bob\r\nPassword: "))
	term.screen.Write([]byte("\r\nbob@host:~$ "))
	state.runIdleKeepAlive(session, time.Minute)
	if got := shell.typed(); got != "\x00" {
		t.Fatalf("typed %q at the subshell prompt, want the NUL probe", got)
	}
	if term.idleLastInput != time.Minute {
		t.Fatalf("last input = %v, want %v", term.idleLastInput, time.Minute)
	}
}

// The subshell prompt must be settled output, not a line printed just before
// the probe: a program that drew it a moment ago may still own the line.
func TestIdleKeepAliveWaitsForASubshellPromptToSettle(t *testing.T) {
	state, session, shell := nestedKeepAliveSession(t)
	term := session.term
	term.screen.Write([]byte("\x1b]133;C;motty=t\a"))
	term.screen.Write([]byte("su - bob\r\nbob@host:~$ "))
	term.lastShellOutput = time.Minute - 100*time.Millisecond
	state.runIdleKeepAlive(session, time.Minute)
	if got := shell.typed(); got != "" {
		t.Fatalf("typed %q before the prompt settled", got)
	}
	state.runIdleKeepAlive(session, 2*time.Minute)
	if got := shell.typed(); got != "\x00" {
		t.Fatalf("typed %q once the prompt settled, want the NUL probe", got)
	}
}

// An armed subshell re-injection or a login command step is still typing into
// the terminal; the probe must not race it.
func TestIdleKeepAliveSkipsASubshellWhileInjectionOrLoginIsPending(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*terminal)
	}{
		{name: "subshell injection pending", apply: func(t *terminal) { t.injection.subshell.pending = true }},
		{name: "injection holding input", apply: func(t *terminal) { t.injection.phase = injectionWaiting }},
		{name: "login command running", apply: func(t *terminal) { t.login.running = true }},
		{name: "login command waiting", apply: func(t *terminal) { t.login.line = "su - bob" }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			state, session, shell := nestedKeepAliveSession(t)
			term := session.term
			term.screen.Write([]byte("\x1b]133;C;motty=t\a"))
			term.screen.Write([]byte("su - bob\r\nbob@host:~$ "))
			test.apply(term)
			state.runIdleKeepAlive(session, time.Minute)
			if got := shell.typed(); got != "" {
				t.Fatalf("typed %q while %s", got, test.name)
			}
		})
	}
}

// While a command runs inside the integrated shell the markers are still
// authoritative: ordinary output is not a prompt (#3081).
func TestIdleKeepAliveSkipsOutputOfARunningCommand(t *testing.T) {
	state, session, shell := nestedKeepAliveSession(t)
	term := session.term
	term.screen.Write([]byte("\x1b]133;C;motty=t\a"))
	term.screen.Write([]byte("tail -f app.log\r\nline one\r\nline two\r\n"))
	state.runIdleKeepAlive(session, time.Minute)
	if got := shell.typed(); got != "" {
		t.Fatalf("typed %q into a running command", got)
	}
}
