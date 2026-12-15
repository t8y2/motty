package workbench

import (
	"bytes"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// A settling injection hides the shell's output until the ready marker, keeps
// what was typed meanwhile in order, and then releases both. Window-thread
// state only; no connection is involved.
func TestInjectionHidesItsEchoAndReleasesQueuedInput(t *testing.T) {
	const token = "inject-token"
	screen := term.New(80, 24, 0)
	t0 := &terminal{screen: screen, folderToken: token}
	shell := &fakeShell{}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	marker := sshconn.IntegrationReadyMarker(token)
	t0.injection = terminalInjection{phase: injectionSuppressing, marker: marker, probe: shellProbe{directoryOnly: true}}

	if !t0.writeShellInput([]byte("ls\r")) {
		t.Fatal("input typed during the injection was refused")
	}
	if len(shell.input) != 0 {
		t.Fatalf("input reached the shell while the injection was settling: %q", shell.input)
	}
	if rest, applied := state.applyInjection(session, []byte("echo of the script\r\n")); applied || len(rest) != 0 {
		t.Fatalf("output before the marker was released: %q (applied %v)", rest, applied)
	}
	rest, applied := state.applyInjection(session, append([]byte("more\r\n"), append(marker, []byte("prompt$ ")...)...))
	if !applied || string(rest) != "prompt$ " {
		t.Fatalf("marker released %q (applied %v), want only what follows it", rest, applied)
	}
	if got := string(shell.input); got != "ls\r" {
		t.Fatalf("queued input = %q, want it written after the marker", got)
	}
	if t0.injection.phase != injectionDone {
		t.Fatalf("phase = %v, want done", t0.injection.phase)
	}
	if text := screen.Text(); strings.Contains(text, "echo of the script") {
		t.Fatalf("the script's echo reached the screen: %q", text)
	}
}

// The screen never sees the PowerShell activation line's echo, so its cursor is
// still after the old prompt when the console draws the new one from the start
// of the row. The new prompt must replace the old, not follow it.
func TestPowerShellInjectionRedrawsThePromptOverTheOldOne(t *testing.T) {
	const token = "ps-token"
	screen := term.New(80, 24, 0)
	screen.Write([]byte("PS C:\\Users\\me> "))
	t0 := &terminal{screen: screen, folderToken: token}
	t0.shell = &fakeShell{}
	session := &Session{term: t0}
	state := &State{}
	marker := sshconn.IntegrationReadyMarker(token)
	t0.injection = terminalInjection{phase: injectionSuppressing, marker: marker, probe: shellProbe{kind: shellkind.PowerShell}}

	rest, applied := state.applyInjection(session, append(append([]byte("echo of the line\r\n"), marker...), []byte("PS C:\\Users\\me> ")...))
	if !applied {
		t.Fatal("the ready marker was not recognized")
	}
	screen.Write(rest)
	if got := strings.TrimRight(screen.RowText(0), " "); got != "PS C:\\Users\\me>" {
		t.Fatalf("first row = %q, want exactly one prompt", got)
	}
}

// A PowerShell has no $SHELL path to name and no file to upload: the server
// would run it under its execution policy. The line is the script itself.
func TestPowerShellIsIntegratedWithoutAnUploadedFile(t *testing.T) {
	upload := func() (string, error) {
		t.Fatal("a PowerShell's integration must not be uploaded as a file")
		return "", nil
	}
	line, err := activationLine(shellkind.PowerShell, "", "ps-token", "/C:/Users/me", 3, upload)
	if err != nil || !strings.Contains(line, string(sshconn.IntegrationEchoTag("ps-token"))) {
		t.Fatalf("line = %q, err = %v; want the PowerShell activation", line, err)
	}
	uploaded := false
	line, _ = activationLine(shellkind.POSIX, "/bin/bash", "ps-token", "", 0, func() (string, error) { uploaded = true; return "bash line", nil })
	if !uploaded || line != "bash line" {
		t.Fatalf("a Bash shell must keep its uploaded integration, got %q (uploaded %v)", line, uploaded)
	}
}

// A connection that ends while the injection hides its output must not put
// that output on screen. The flush that keeps the shell's last words runs
// around the normal output path, and no ready marker can end the hidden window
// once the shell is gone, so what is still hidden is dropped there too.
func TestAConnectionLostDuringInjectionDoesNotShowItsEcho(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	session := &state.sessions[0]
	t0 := session.term
	const token = "lost-token"
	t0.folderToken = token
	t0.injection = terminalInjection{phase: injectionSuppressing, marker: sshconn.IntegrationReadyMarker(token)}

	shell.say("_motty_hist_on=; set +o history\r\n. '/tmp/motty-shell.x/init'\r\n")
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	if text := screenText(state, 0); strings.Contains(text, "_motty_hist_on") {
		t.Fatalf("the hidden activation echo reached the screen:\n%s", text)
	}
}

// The same flush keeps what the shell said after a ready marker that did
// arrive: that output was never hidden and is the shell's last word.
func TestAConnectionLostAfterTheReadyMarkerKeepsWhatFollowsIt(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	session := &state.sessions[0]
	t0 := session.term
	const token = "kept-token"
	t0.folderToken = token
	t0.injection = terminalInjection{phase: injectionSuppressing, marker: sshconn.IntegrationReadyMarker(token)}

	shell.say("echo of the activation\r\n" + string(sshconn.IntegrationReadyMarker(token)) + "user@host:~$ ")
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	text := screenText(state, 0)
	if strings.Contains(text, "echo of the activation") {
		t.Fatalf("the hidden activation echo reached the screen:\n%s", text)
	}
	if !strings.Contains(text, "user@host:~$") {
		t.Fatalf("the output after the ready marker was lost:\n%s", text)
	}
}

// A connection lost while the assistant's command runs ends that command: the
// next shell's output must not be read as the dead command's capture.
func TestAConnectionLostEndsTheAssistantCommand(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	session := &state.sessions[0]
	term := session.term
	term.shell = kindShell{shell, shellkind.POSIX}
	if _, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"}); err != nil {
		t.Fatalf("beginExec: %v", err)
	}
	fake, ok := session.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T, want *fakeConn", session.conn)
	}
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	if term.exec != nil {
		t.Fatal("the lost connection left the assistant's command running")
	}
}

// A server that delivers the activation line after the window's deadline
// echoes it later. The tag on the line identifies that echo wherever the line
// editor drew it: the window reopens until its ready marker, so the echo stays
// off the screen while the output around it is shown.
func TestALateEchoReopensTheWindowUntilItsMarker(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	t0 := session.term
	const token = "late-token"
	t0.folderToken = token
	t0.integrated = false
	t0.injection = terminalInjection{
		phase:   injectionFailed,
		token:   token,
		marker:  sshconn.IntegrationReadyMarker(token),
		echoTag: sshconn.IntegrationEchoTag(token),
		started: state.now(),
	}

	shell.say("before$ ")
	shell.say("user@host:~$  : motty-" + token + "; _motty_hist_on=; fi\r\n" +
		string(sshconn.IntegrationReadyMarker(token)) + "user@host:~$ ")
	state.Wake()
	text := screenText(state, 0)
	if !strings.Contains(text, "before$ ") {
		t.Fatalf("output before the echo was hidden:\n%s", text)
	}
	if strings.Contains(text, "_motty_hist_on") || strings.Contains(text, "motty-"+token) {
		t.Fatalf("the late echo reached the screen:\n%s", text)
	}
	if !strings.Contains(text, "user@host:~$ ") {
		t.Fatalf("output after the ready marker was lost:\n%s", text)
	}
	if t0.injection.phase != injectionDone || !t0.integrated {
		t.Fatalf("late echo left phase %v integrated %v", t0.injection.phase, t0.integrated)
	}
}

// The first failure keeps looking for the echo; a window reopened by one that
// then fails must not look again, or it would hide real output forever.
func TestAFailedWindowKeepsLookingForItsEchoOnlyOnce(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	t0 := session.term
	const token = "once-token"
	t0.folderToken = token
	t0.injection = terminalInjection{
		phase:   injectionSuppressing,
		token:   token,
		marker:  sshconn.IntegrationReadyMarker(token),
		echoTag: sshconn.IntegrationEchoTag(token),
		started: state.now(),
	}
	state.advanceInjection(session, state.now()+injectionTimeout)
	if t0.injection.phase != injectionFailed || len(t0.injection.echoTag) == 0 {
		t.Fatalf("the first failure left phase %v tag %q, want a failed window still looking",
			t0.injection.phase, t0.injection.echoTag)
	}

	shell.say("x : motty-" + token + "; still no marker\r\n")
	state.Wake()
	if t0.injection.phase != injectionSuppressing {
		t.Fatalf("the echo did not reopen the window: phase %v", t0.injection.phase)
	}
	state.advanceInjection(session, state.now()+injectionTimeout)
	if t0.injection.phase != injectionFailed || len(t0.injection.echoTag) != 0 {
		t.Fatalf("the reopened window left phase %v tag %q, want it to stop looking",
			t0.injection.phase, t0.injection.echoTag)
	}
	if text := screenText(state, 0); strings.Contains(text, "still no marker") {
		t.Fatalf("the reopened window's output was not released:\n%s", text)
	}
}

// A hidden window that never sees its marker must not keep the shell from
// taking input: it fails open and the shell runs without integration.
func TestInjectionFailsOpenWhenTheMarkerNeverComes(t *testing.T) {
	screen := term.New(80, 24, 0)
	t0 := &terminal{screen: screen, folderToken: "token", integrated: true}
	shell := &fakeShell{}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:  injectionSuppressing,
		marker: sshconn.IntegrationReadyMarker("token"),
	}
	if !t0.writeShellInput([]byte("typed\r")) {
		t.Fatal("input typed during the injection was refused")
	}
	state.applyInjection(session, []byte(strings.Repeat("x", injectionBufferLimit+1)))
	if t0.injection.phase != injectionFailed {
		t.Fatalf("phase = %v, want failed", t0.injection.phase)
	}
	if t0.integrated {
		t.Fatal("a failed injection still claims integration")
	}
	if got := string(shell.input); got != "typed\r" {
		t.Fatalf("queued input = %q, want it released on failure", got)
	}
}

// The terminal never erases the first prompt line on its own: the shell's next
// prompt clears the line in the same write that draws it. A ready marker that
// arrives alone must leave the screen as it was, and the shell's prefix must
// replace the first prompt exactly once.
func TestTheShellReplacesTheFirstPromptLine(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	t0 := session.term
	const token = "blink-token"
	t0.folderToken = token
	marker := sshconn.IntegrationReadyMarker(token)

	shell.say("user@host:~$ ")
	state.Wake()
	t0.injection = terminalInjection{phase: injectionSuppressing, marker: marker}

	shell.say(string(marker))
	state.Wake()
	if count := strings.Count(screenText(state, 0), "user@host:~$"); count != 1 {
		t.Fatalf("the marker changed the screen (prompt shown %d times):\n%s", count, screenText(state, 0))
	}

	// The one-shot prefix the integration puts before that prompt.
	shell.say("\r\x1b[2Kuser@host:~$ ")
	state.Wake()
	if count := strings.Count(screenText(state, 0), "user@host:~$"); count != 1 {
		t.Fatalf("the redrawn prompt shows %d times, want exactly one:\n%s", count, screenText(state, 0))
	}
}

// A program's query is answered when it is asked. The answer is not typing:
// held behind the injection window it would reach the shell as keystrokes long
// after the program stopped waiting (a multiplexer's startup queries, printed
// at the prompt).
func TestAnswersToQueriesAreNotHeldByTheInjection(t *testing.T) {
	t0 := &terminal{screen: term.New(80, 24, 0), folderToken: "token"}
	shell := &fakeShell{}
	t0.shell = shell
	t0.injection = terminalInjection{phase: injectionWaiting}

	t0.answerQuery([]byte("\x1b[?62;22c"))
	if got := string(shell.input); got != "\x1b[?62;22c" {
		t.Fatalf("answer written = %q, want it sent while the injection waits", got)
	}
	if len(t0.injection.queued) != 0 {
		t.Fatalf("the answer was queued behind the injection: %+v", t0.injection.queued)
	}
	t0.writeShellInput([]byte("ls\r"))
	if len(t0.injection.queued) != 1 {
		t.Fatal("typing during the injection must still wait for it")
	}
}

// A full-screen program owns the terminal, so the line cannot be typed to a
// shell and its marker cannot come back: the shell runs unintegrated at once
// instead of holding input until the window times out.
func TestInjectionIsNotTypedIntoAFullScreenProgram(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("\x1b[?1049h"))
	t0 := &terminal{screen: screen, folderToken: "token", integrated: true}
	shell := &fakeShell{}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:  injectionWaiting,
		probed: true,
		probe:  shellProbe{path: "/bin/bash", kind: shellkind.POSIX, line: " : motty-token\n"},
	}
	t0.injection.queue([]byte("typed\r"))

	state.beginInjection(session)
	if t0.injection.phase != injectionFailed || t0.integrated {
		t.Fatalf("phase = %v integrated = %v, want a failed, unintegrated injection", t0.injection.phase, t0.integrated)
	}
	if got := string(shell.input); got != "typed\r" {
		t.Fatalf("shell received %q, want only the released input and no activation line", got)
	}
}

type setKindShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (shell *setKindShell) Kind() shellkind.Kind     { return shell.kind }
func (shell *setKindShell) SetKind(k shellkind.Kind) { shell.kind = k }

// Non-POSIX shells such as nushell and fish must never upload or inject the
// bash/zsh integration script, even when ProbeShell saw a non-empty $SHELL.
func TestUnsupportedShellsAreNotUploadedOrInjected(t *testing.T) {
	for _, kind := range []shellkind.Kind{shellkind.Nushell, shellkind.Fish, shellkind.Cmd, shellkind.Console} {
		called := false
		line, err := activationLine(kind, "/bin/bash", "tok", "", 0, func() (string, error) {
			called = true
			return "bash line", nil
		})
		if err != nil || line != "" || called {
			t.Fatalf("%v: line=%q err=%v called=%v, want empty without upload", kind, line, err, called)
		}
	}
}

// A login shell whose startup files launch nushell ("exec nu" in .bashrc)
// leaves the non-interactive probe reporting POSIX, while the screen shows
// nushell's startup banner. Injection must stop before typing bash syntax.
func TestInjectionSkipsNushellBanner(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("Welcome to Nushell,\r\nbased on the type of data you love!\r\n~/project> "))
	t0 := &terminal{screen: screen, folderToken: "nu-token", integrated: true}
	shell := &setKindShell{fakeShell: &fakeShell{}}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:  injectionWaiting,
		probed: true,
		probe:  shellProbe{path: "/bin/bash", kind: shellkind.POSIX, line: " : motty-nu-token; _motty_hist_on=\n"},
	}
	t0.injection.queue([]byte("ls\r"))

	state.beginInjection(session)
	if t0.injection.phase != injectionFailed || t0.integrated {
		t.Fatalf("phase = %v integrated = %v, want failed unintegrated injection", t0.injection.phase, t0.integrated)
	}
	if shell.kind != shellkind.Nushell {
		t.Fatalf("shell kind = %v, want nushell", shell.kind)
	}
	if got := string(shell.input); got != "ls\r" {
		t.Fatalf("shell received %q, want only queued input and no bash activation line", got)
	}
}

// When nushell starts with show_banner: false from a POSIX login profile, the
// first hidden parse error reveals nushell so injection keeps the error off the
// screen and settles after injectionQuiet instead of waiting injectionTimeout.
func TestInjectionFailsFastOnNushellParseError(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("~/project> "))
	t0 := &terminal{screen: screen, folderToken: "nu-quiet-token", integrated: true}
	shell := &setKindShell{fakeShell: &fakeShell{}}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:   injectionSuppressing,
		token:   "nu-quiet-token",
		marker:  sshconn.IntegrationReadyMarker("nu-quiet-token"),
		echoTag: sshconn.IntegrationEchoTag("nu-quiet-token"),
		probe:   shellProbe{path: "/bin/bash", kind: shellkind.POSIX},
		started: state.now(),
	}
	if !t0.writeShellInput([]byte("pwd\r")) {
		t.Fatal("input typed during injection was refused")
	}

	if rest, applied := state.applyInjection(session, []byte("Error: nu::parser::parse_mismatch\r\n")); applied || len(rest) != 0 {
		t.Fatalf("unexpected release on nushell error: rest=%q applied=%v", rest, applied)
	}
	if t0.injection.rejectedShell != shellkind.Nushell || shell.kind != shellkind.Nushell {
		t.Fatalf("rejected=%v kind=%v, want nushell detected and recorded", t0.injection.rejectedShell, shell.kind)
	}
	if rest, applied := state.applyInjection(session, []byte("  × Expected keyword\r\n~/project> ")); applied || len(rest) != 0 {
		t.Fatalf("follow-up error chunk was released: rest=%q applied=%v", rest, applied)
	}

	// Still suppressing just before injectionQuiet, then settles cleanly at injectionQuiet.
	state.advanceInjection(session, t0.injection.lastOutput+injectionQuiet-time.Millisecond)
	if t0.injection.phase != injectionSuppressing {
		t.Fatalf("settled early at phase %v", t0.injection.phase)
	}
	state.advanceInjection(session, t0.injection.lastOutput+injectionQuiet)
	if t0.injection.phase != injectionFailed || t0.integrated || len(t0.injection.echoTag) != 0 {
		t.Fatalf("phase=%v integrated=%v echoTag=%q, want failed unintegrated with cleared tag",
			t0.injection.phase, t0.integrated, t0.injection.echoTag)
	}
	if got := string(shell.input); got != "pwd\r" {
		t.Fatalf("queued input = %q, want pwd\\r released on settle", got)
	}
	if text := screen.Text(); strings.Contains(text, "nu::parser::") || strings.Contains(text, "Expected keyword") {
		t.Fatalf("nushell parse error leaked to screen:\n%s", text)
	}
}

// When fish starts from a POSIX login profile ("exec fish" in .bashrc or
// .profile), the non-interactive SSH probe reports POSIX, so the POSIX
// activation line is typed into fish and rejected with a parse error. The first
// error reveals fish so injection keeps the error off the screen and settles
// after injectionQuiet instead of waiting injectionTimeout.
func TestInjectionFailsFastOnFishParseError(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("user@host ~> "))
	t0 := &terminal{screen: screen, folderToken: "fish-token", integrated: true}
	shell := &setKindShell{fakeShell: &fakeShell{}}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:   injectionSuppressing,
		token:   "fish-token",
		marker:  sshconn.IntegrationReadyMarker("fish-token"),
		echoTag: sshconn.IntegrationEchoTag("fish-token"),
		probe:   shellProbe{path: "/bin/bash", kind: shellkind.POSIX},
		started: state.now(),
	}
	if !t0.writeShellInput([]byte("pwd\r")) {
		t.Fatal("input typed during injection was refused")
	}

	fishError := []byte("fish: Unsupported use of '='. In fish, please use 'set _motty_hist_on '.\r\n" +
		" _motty_hist_on=; if [[ -o history ]]; then _motty_hist_on=1; set +o history; fi\r\n" +
		" ^~~~~~~~~~~~~~^\r\n")
	if rest, applied := state.applyInjection(session, fishError); applied || len(rest) != 0 {
		t.Fatalf("unexpected release on fish error: rest=%q applied=%v", rest, applied)
	}
	if t0.injection.rejectedShell != shellkind.Fish || shell.kind != shellkind.Fish {
		t.Fatalf("rejected=%v kind=%v, want fish detected and recorded", t0.injection.rejectedShell, shell.kind)
	}

	// Still suppressing just before injectionQuiet, then settles cleanly at injectionQuiet.
	state.advanceInjection(session, t0.injection.lastOutput+injectionQuiet-time.Millisecond)
	if t0.injection.phase != injectionSuppressing {
		t.Fatalf("settled early at phase %v", t0.injection.phase)
	}
	state.advanceInjection(session, t0.injection.lastOutput+injectionQuiet)
	if t0.injection.phase != injectionFailed || t0.integrated || len(t0.injection.echoTag) != 0 {
		t.Fatalf("phase=%v integrated=%v echoTag=%q, want failed unintegrated with cleared tag",
			t0.injection.phase, t0.integrated, t0.injection.echoTag)
	}
	if got := string(shell.input); got != "pwd\r" {
		t.Fatalf("queued input = %q, want pwd\\r released on settle", got)
	}
	if text := screen.Text(); strings.Contains(text, "Unsupported use of '='") || strings.Contains(text, "_motty_hist_on") {
		t.Fatalf("fish parse error leaked to screen:\n%s", text)
	}
}

// A directoryOnly pty hook must never be typed into a Windows host (even if its
// bastion banner hid the Windows OS name), a Windows PowerShell/cmd prompt, or
// anything but a POSIX shell's own prompt: an appliance that names a standard
// SSH implementation opens on a menu, and no command session reached the host
// to prove otherwise (issues #3020, #2820).
func TestDirectoryOnlyPtyFallbackSkipsWindowsAndGatewayMenus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		hostSystem sshconn.RemoteSystem
		screenText string
		wantKind   shellkind.Kind
	}{
		{name: "configured Windows host", hostSystem: sshconn.SystemWindows, screenText: "user@host:~$ "},
		{name: "PowerShell prompt", screenText: "Windows PowerShell\r\nPS C:\\Users\\admin> ", wantKind: shellkind.PowerShell},
		{name: "cmd prompt", screenText: "Microsoft Windows [Version 10.0.22631]\r\nC:\\Users\\admin>", wantKind: shellkind.Cmd},
		{name: "Sangfor usmshell menu", screenText: "Bastion CLI\r\n[usmshell]$ "},
		{name: "JumpServer asset menu", screenText: "Assets\r\nOpt> "},
		{name: "asset table row under the cursor", screenText: "UsmShell\r\nNUM  NAME   IP:PORT\r\n  1   web-01   10.0.0.1:22   ssh   root   prod"},
		{name: "menu help text under the cursor", screenText: "\"  Quit: Use \":q<Enter>\".\r\n\"  Sorting: Use \"ctrl+s\" to change sorting mode between IP and NAME, and \"s\" to reverse the list."},
		{name: "prompt typed into", screenText: "[root@uos ~]# ls"},
		{name: "command output under the cursor", screenText: "[root@uos ~]# cat /etc/os-release\r\nNAME=\"UOS Server 20\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := term.New(80, 24, 0)
			screen.Write([]byte(tc.screenText))
			t0 := &terminal{screen: screen, folderToken: "dir-token", integrated: true}
			shell := &setKindShell{fakeShell: &fakeShell{}}
			t0.shell = shell
			session := &Session{
				term: t0,
				host: Host{System: tc.hostSystem},
			}
			state := &State{}
			t0.injection = terminalInjection{
				phase:  injectionWaiting,
				probed: true,
				probe: shellProbe{
					kind:          shellkind.POSIX,
					line:          sshconn.PtyDirectoryIntegration("dir-token", ""),
					directoryOnly: true,
				},
			}
			t0.injection.queue([]byte("help\r"))

			state.beginInjection(session)
			if t0.injection.phase != injectionFailed || t0.integrated {
				t.Fatalf("phase=%v integrated=%v, want failed unintegrated injection", t0.injection.phase, t0.integrated)
			}
			if got := string(shell.input); got != "help\r" {
				t.Fatalf("shell received %q, want only queued input without POSIX pty script", got)
			}
			if shell.kind != tc.wantKind {
				t.Fatalf("shell kind=%v, want %v", shell.kind, tc.wantKind)
			}
		})
	}
}

// The other way round: the same blind hook still reaches a POSIX login shell
// at its prompt, which is what a bastion that permits only the interactive
// shell leaves on the pty (#2752, #2844). A fail-closed check that kept every
// screen would fix the menus by dropping this.
func TestDirectoryOnlyPtyFallbackTypesIntoPOSIXPrompts(t *testing.T) {
	for _, prompt := range []string{
		"$ ", "# ", "bash-5.1$ ", "sh-4.4# ", "uos-server% ",
		"user@host:~$ ", "root@uos:~# ", "user@host:/var/log$ ",
		"[root@uos ~]# ", "[user@host ~]$ ", "user@host ~ $ ", "~/project $ ", "/var/log # ",
		"[中文用户@主机 ~]$ ",
	} {
		t.Run(prompt, func(t *testing.T) {
			screen := term.New(80, 24, 0)
			screen.Write([]byte("Welcome to UOS Server 20\r\n" + prompt))
			t0 := &terminal{screen: screen, folderToken: "dir-token", integrated: true}
			shell := &setKindShell{fakeShell: &fakeShell{}}
			t0.shell = shell
			session := &Session{term: t0, host: Host{System: sshconn.SystemLinux}}
			state := &State{}
			line := sshconn.PtyDirectoryIntegration("dir-token", "")
			t0.injection = terminalInjection{
				phase: injectionWaiting, probed: true,
				probe: shellProbe{kind: shellkind.POSIX, line: line, directoryOnly: true},
			}
			t0.injection.queue([]byte("help\r"))

			state.beginInjection(session)
			if t0.injection.phase != injectionSuppressing {
				t.Fatalf("phase=%v, want the hook typed into prompt %q", t0.injection.phase, prompt)
			}
			if got := string(shell.input); got != line {
				t.Fatalf("shell received %d bytes, want only the %d-byte hook", len(got), len(line))
			}
		})
	}
}

// End-to-end workbench injection against a real loopback SSH server with banner
// SSH-2.0-OsmSSH (issue #2844): env and exec requests abort the connection if
// sent, yet the workbench skips probes, types the self-contained PTY directory
// hook once the prompt settles, hides its echo, and updates followPath from
// OSC 7 without marking the shell prompt-reporting.
func TestWorkbenchOsmSSHBastionInstallsPtyHookAndFollowsDirectory(t *testing.T) {
	_, options := newWorld(t)
	now := time.Duration(0)
	options.Now = func() time.Duration { return now }
	options.Dial = func(config sshconn.Config) Connection { return realConn{sshconn.Dial(config)} }
	options.Invalidate = func() {}

	_, private, err := newTestEd25519()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-OsmSSH",
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) == "secret" {
				return nil, nil
			}
			return nil, io.EOF
		},
	}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	var mu sync.Mutex
	var envOrExecSeen []string
	var injectedBuf bytes.Buffer
	injectedSeen := make(chan struct{}, 1)

	go func() {
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		conn, channels, requests, err := ssh.NewServerConn(raw, serverConfig)
		if err != nil {
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		for newCh := range channels {
			if newCh.ChannelType() != "session" {
				_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
				continue
			}
			ch, reqs, err := newCh.Accept()
			if err != nil {
				continue
			}
			go func(ch ssh.Channel, reqs <-chan *ssh.Request) {
				defer ch.Close()
				for req := range reqs {
					switch req.Type {
					case "env", "exec":
						mu.Lock()
						envOrExecSeen = append(envOrExecSeen, req.Type)
						mu.Unlock()
						_ = req.Reply(false, nil)
						_ = conn.Close()
						return
					case "pty-req":
						_ = req.Reply(true, nil)
					case "shell":
						_ = req.Reply(true, nil)
						_, _ = io.WriteString(ch, "O & M session login successful\r\nWelcome to UOS Server 20\r\n[root@uos ~]# ")
						buf := make([]byte, 4096)
						var acc []byte
						for {
							n, readErr := ch.Read(buf)
							if n > 0 {
								mu.Lock()
								injectedBuf.Write(buf[:n])
								acc = append(acc, buf[:n]...)
								mu.Unlock()
								if bytes.Contains(acc, []byte("motty-ready;")) && bytes.Contains(acc, []byte("\n")) {
									// Extract the token from motty-ready;<token> and emit ready + OSC 7.
									if idx := bytes.Index(acc, []byte("motty-ready;")); idx >= 0 {
										rest := acc[idx+len("motty-ready;"):]
										if end := bytes.IndexAny(rest, "\\\x07'"); end >= 0 {
											token := string(rest[:end])
											_, _ = io.WriteString(ch, string(acc)+"\r\n"+
												string(sshconn.IntegrationReadyMarker(token))+
												"\x1b]7;file://uos/var/log\x07"+
												"\r\x1b[2K[root@uos log]# ")
											select {
											case injectedSeen <- struct{}{}:
											default:
											}
										}
									}
								}
							}
							if readErr != nil {
								return
							}
						}
					default:
						_ = req.Reply(false, nil)
					}
				}
			}(ch, reqs)
		}
	}()

	state := newTestState(t, options)
	host := addStreamHost(state, Host{
		Label: "OsmSSH Bastion", Address: "127.0.0.1", Port: uint16(listener.Addr().(*net.TCPAddr).Port),
		User: "root", Protocol: protocolSSH, Auth: authPassword,
	})
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "secret"); err != nil {
		t.Fatal(err)
	}

	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "host key prompt", func() bool { return state.modal == modalHostKey || session.failed() })
	if session.failed() {
		t.Fatalf("connection failed before host key: %v", session.err)
	}
	state.Click(hitHostKeyTrust)

	waitUntil(t, state, "shell welcome and prompt", func() bool {
		return session.term != nil && session.term.injection.probed &&
			strings.Contains(session.term.screen.Text(), "[root@uos ~]#")
	})
	now += injectionQuiet + 10*time.Millisecond
	state.Wake()

	select {
	case <-injectedSeen:
	case <-time.After(5 * time.Second):
		t.Fatal("OsmSSH shell never received the pty directory hook")
	}

	waitUntil(t, state, "OSC 7 directory report from OsmSSH pty hook", func() bool {
		return session.term.reportedDirectory.Path == "/var/log"
	})

	mu.Lock()
	unexpected := append([]string(nil), envOrExecSeen...)
	sent := injectedBuf.String()
	mu.Unlock()
	if len(unexpected) != 0 {
		t.Fatalf("OsmSSH received forbidden env/exec requests: %v", unexpected)
	}
	if !strings.Contains(sent, "__motty_oscdir") {
		t.Fatalf("injected line missing __motty_oscdir: %q", sent)
	}
	if session.term.integrated {
		t.Fatal("directory-only OsmSSH pty hook must not mark shell as OSC-133 prompt-reporting")
	}
	if session.term.followPath != "/var/log" {
		t.Fatalf("followPath = %q, want /var/log", session.term.followPath)
	}
	if screen := session.term.screen.Text(); strings.Contains(screen, "_motty_hist_on") {
		t.Fatalf("injected hook echo leaked to screen:\n%s", screen)
	}
}

// shellAwaitsAnswer is the classification the injection trigger relies on. A
// shell command prompt and an unanswered question both leave text after the
// cursor, but only the question must keep the activation line away.
func TestShellAwaitsAnswerClassifiesPrompts(t *testing.T) {
	for _, test := range []struct {
		row  string
		want bool
	}{
		{"[Oh My Zsh] Would you like to check for updates? [Y/n]: ", true}, // issue #3067
		{"Do you want to continue? ", true},
		{"[sudo] password for me: ", true},
		{"Continue? [y/N] ", true},
		{"Enter the value: ", true},
		{">>> ", true}, // python REPL
		{"user@host:~$ ", false},
		{"root@host:/etc# ", false},
		{"simzsh$ ", false},
		{"% ", false},
		{"❯ ", false},
		// A directory named after a secret word is still an ordinary prompt:
		// the classifier must not treat "secret"/"token" in a path as a question.
		{"user@host:~/secret-project$ ", false},
		{"user@host:~/tokens$ ", false},
		{"", false},
		{"   ", false},
	} {
		if got := shellAwaitsAnswer(test.row); got != test.want {
			t.Errorf("shellAwaitsAnswer(%q) = %v, want %v", test.row, got, test.want)
		}
	}
}

// A startup file that blocks on a prompt (oh-my-zsh's update check asks
// "[Oh My Zsh] Would you like to check for updates? [Y/n]: " before the shell is
// interactive) must not receive the activation line: the shell would read it as
// the answer and the question — which the user has to answer — would be erased.
// The injection fails open and leaves the shell to the user (issue #3067).
func TestInjectionLeavesAStartupQuestionToTheUser(t *testing.T) {
	const token = "omz-token"
	screen := term.New(80, 24, 0)
	screen.Write([]byte("[Oh My Zsh] Would you like to check for updates? [Y/n]: "))
	t0 := &terminal{screen: screen, folderToken: token, integrated: true}
	shell := &fakeShell{}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:      injectionWaiting,
		probed:     true,
		probe:      shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-omz-token; ready\n"},
		outputSeen: true,
		lastOutput: 0,
	}

	state.advanceInjection(session, 5*time.Second)

	if len(shell.input) != 0 {
		t.Fatalf("the activation line was typed into the update prompt: %q", shell.input)
	}
	if t0.injection.phase != injectionFailed || t0.integrated {
		t.Fatalf("phase = %v integrated = %v, want the injection failed open so the user keeps the prompt", t0.injection.phase, t0.integrated)
	}
}

// Before the shell draws its prompt its cursor line is empty (the last output
// ended in a newline). The activation line typed then would sit in the pty as
// typeahead for a startup read to consume, so the injection waits for the
// prompt instead of writing, and gives up (fail open) if none comes in time.
func TestInjectionWaitsForAShellPromptThatHasNotBeenDrawn(t *testing.T) {
	const token = "wait-token"
	screen := term.New(80, 24, 0) // nothing drawn yet
	t0 := &terminal{screen: screen, folderToken: token, integrated: true}
	shell := &fakeShell{}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	t0.injection = terminalInjection{
		phase:      injectionWaiting,
		probed:     true,
		probe:      shellProbe{path: "/bin/zsh", kind: shellkind.POSIX, line: " : motty-wait-token; ready\n"},
		outputSeen: true,
		lastOutput: 0,
	}

	state.advanceInjection(session, 5*time.Second)
	if len(shell.input) != 0 {
		t.Fatalf("the activation line was typed before the shell drew a prompt: %q", shell.input)
	}
	if t0.injection.phase != injectionWaiting {
		t.Fatalf("phase = %v, want the injection still waiting for the prompt", t0.injection.phase)
	}
	if t0.injection.promptWaitAt != 5*time.Second {
		t.Fatalf("promptWaitAt = %v, want the wait to start at 5s", t0.injection.promptWaitAt)
	}

	state.advanceInjection(session, 5*time.Second+injectionTimeout+time.Second)
	if len(shell.input) != 0 {
		t.Fatalf("the activation line was typed while waiting for a prompt that never came: %q", shell.input)
	}
	if t0.injection.phase != injectionFailed || t0.integrated {
		t.Fatalf("phase = %v integrated = %v, want the injection failed open", t0.injection.phase, t0.integrated)
	}
}

// A shell that has drawn an ordinary prompt (no question) still gets the
// activation line, so the guard against startup questions does not turn off
// integration for the common case. A fancy prompt that ends in a symbol must
// keep integrating too.
func TestQueuedInputIsReleasedWhenTheIntegratedPromptNeverReports(t *testing.T) {
	screen := term.New(80, 24, 0)
	t0 := &terminal{screen: screen, folderToken: "token", integrated: true}
	shell := &fakeShell{}
	t0.shell = shell
	session := &Session{term: t0}
	state := &State{}
	marker := sshconn.IntegrationReadyMarker("token")
	t0.injection = terminalInjection{phase: injectionSuppressing, marker: marker}
	if !t0.writeShellInput([]byte("pwd\r")) {
		t.Fatal("input typed during the injection was refused")
	}
	rest, applied := state.applyInjection(session, append(append([]byte(nil), marker...), []byte("prompt$ ")...))
	if !applied || string(rest) != "prompt$ " {
		t.Fatalf("marker released %q (applied %v)", rest, applied)
	}
	if len(shell.input) != 0 {
		t.Fatalf("queued input was released before the integrated prompt reported it: %q", shell.input)
	}
	state.advanceInjection(session, t0.injection.awaitSince+injectionTimeout-time.Millisecond)
	if len(shell.input) != 0 {
		t.Fatalf("queued input was released before the timeout: %q", shell.input)
	}
	state.advanceInjection(session, t0.injection.awaitSince+injectionTimeout)
	if got := string(shell.input); got != "pwd\r" {
		t.Fatalf("queued input = %q, want it released after the timeout", got)
	}
}

// A shell that has drawn an ordinary prompt (no question) still gets the
// activation line, so the guard against startup questions does not turn off
// integration for the common case. A fancy prompt that ends in a symbol must
// keep integrating too.
func TestInjectionTypesOnceTheShellDrewAnOrdinaryPrompt(t *testing.T) {
	for _, prompt := range []string{"user@host:~$ ", "❯ "} {
		const token = "ok-token"
		line := " : motty-ok-token; ready\n"
		screen := term.New(80, 24, 0)
		screen.Write([]byte(prompt))
		t0 := &terminal{screen: screen, folderToken: token, integrated: true}
		shell := &fakeShell{}
		t0.shell = shell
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
			t.Fatalf("prompt %q: phase = %v, want the activation line typed", prompt, t0.injection.phase)
		}
		if got := string(shell.input); got != line {
			t.Fatalf("prompt %q: shell received %q, want the activation line", prompt, got)
		}
	}
}

// Waiting for a prompt must not cost a shell that is merely slow: once a slow
// startup finally draws an ordinary prompt, the activation line is typed and
// integration proceeds (the wait is not a failure on its own).
func TestInjectionTypesAfterASlowStartupDrawsItsPrompt(t *testing.T) {
	const token = "slow-token"
	line := " : motty-slow-token; ready\n"
	screen := term.New(80, 24, 0) // still starting up: no prompt drawn
	t0 := &terminal{screen: screen, folderToken: token, integrated: true}
	shell := &fakeShell{}
	t0.shell = shell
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
	if len(shell.input) != 0 {
		t.Fatalf("typed before the prompt was drawn: %q", shell.input)
	}

	// The slow startup ends and draws an ordinary prompt.
	screen.Write([]byte("user@host:~$ "))
	t0.injection.lastOutput = 5 * time.Second
	t0.injection.outputSeen = true
	state.advanceInjection(session, 5*time.Second+injectionQuiet+time.Millisecond)

	if t0.injection.phase != injectionSuppressing {
		t.Fatalf("phase = %v, want the activation line typed once the prompt appeared", t0.injection.phase)
	}
	if got := string(shell.input); got != line {
		t.Fatalf("shell received %q, want the activation line", got)
	}
}
