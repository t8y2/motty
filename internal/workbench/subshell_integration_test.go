package workbench

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

type subshellProberConn struct {
	*fakeConn
	mu           sync.Mutex
	probedUsers  []string
	uploaded     []struct{ shellPath, token, dir string }
	userShell    string
	uploadLine   string
	uploadErr    error
	probeCalled  chan struct{}
}

func (c *subshellProberConn) ProbeUserShell(_ context.Context, user string) string {
	c.mu.Lock()
	c.probedUsers = append(c.probedUsers, user)
	shell := c.userShell
	ch := c.probeCalled
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return shell
}

func (c *subshellProberConn) UploadIntegration(_ context.Context, shellPath, token, directory string) (string, error) {
	c.mu.Lock()
	c.uploaded = append(c.uploaded, struct{ shellPath, token, dir string }{shellPath, token, directory})
	line, err := c.uploadLine, c.uploadErr
	c.mu.Unlock()
	if line == "" && err == nil {
		line = " : motty-" + token + "; . '/tmp/motty-subshell/init'; printf '\\033]7777;motty-ready;" + token + "\\007'\n"
	}
	return line, err
}

func (c *subshellProberConn) snapshot() (probed []string, uploaded []struct{ shellPath, token, dir string }) {
	c.mu.Lock()
	defer c.mu.Unlock()
	probed = append([]string(nil), c.probedUsers...)
	uploaded = append([]struct{ shellPath, token, dir string }(nil), c.uploaded...)
	return probed, uploaded
}

func TestParseInteractiveShellSwitch(t *testing.T) {
	cases := []struct {
		line     string
		wantOK   bool
		wantUser string
		wantSh   string
		wantPres bool
	}{
		{line: "sudo su", wantOK: true, wantUser: "root"},
		{line: "sudo su -", wantOK: true, wantUser: "root"},
		{line: "sudo su - root", wantOK: true, wantUser: "root"},
		{line: "sudo su -s /bin/zsh", wantOK: true, wantUser: "root", wantSh: "/bin/zsh"},
		{line: "sudo su --shell=/bin/bash -", wantOK: true, wantUser: "root", wantSh: "/bin/bash"},
		{line: "sudo su -p", wantOK: true, wantUser: "root", wantPres: true},
		{line: "sudo su - bob", wantOK: true, wantUser: "bob"},
		{line: "sudo -i", wantOK: true, wantUser: "root"},
		{line: "sudo --login", wantOK: true, wantUser: "root"},
		{line: "sudo -s", wantOK: true, wantUser: "root", wantPres: true},
		{line: "sudo --shell", wantOK: true, wantUser: "root", wantPres: true},
		{line: "sudo -E -s", wantOK: true, wantUser: "root", wantPres: true},
		{line: "sudo -u root -i", wantOK: true, wantUser: "root"},
		{line: "sudo -u bob -i", wantOK: true, wantUser: "bob"},
		{line: "sudo --user=ops -s", wantOK: true, wantUser: "ops", wantPres: true},
		{line: "su", wantOK: true, wantUser: "root"},
		{line: "su -", wantOK: true, wantUser: "root"},
		{line: "su - root", wantOK: true, wantUser: "root"},
		{line: "su - bob", wantOK: true, wantUser: "bob"},
		{line: "command sudo su", wantOK: true, wantUser: "root"},
		{line: "sudo -i ls", wantOK: false},
		{line: "sudo su -c id", wantOK: false},
		{line: "su -c whoami", wantOK: false},
		{line: "cd /opt/app", wantOK: false},
	}
	for _, tc := range cases {
		got, ok := parseInteractiveShellSwitch(tc.line)
		if ok != tc.wantOK {
			t.Errorf("parseInteractiveShellSwitch(%q) ok = %v, want %v", tc.line, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got.targetUser != tc.wantUser || got.explicitShell != tc.wantSh || got.preserveEnvShell != tc.wantPres {
			t.Errorf("parseInteractiveShellSwitch(%q) = %+v, want user=%q shell=%q preserve=%v",
				tc.line, got, tc.wantUser, tc.wantSh, tc.wantPres)
		}
	}
}

func subshellLoginSession(t *testing.T, loginCmd, userShell string) (*State, *Session, *subshellProberConn, *fakeShell, *time.Duration) {
	t.Helper()
	state, shell, now := loginCommandSession(t, loginCmd)
	session := &state.sessions[0]
	session.host.User = "alice"
	prober := &subshellProberConn{
		fakeConn:  session.conn.(*fakeConn),
		userShell: userShell,
	}
	session.conn = prober
	session.term.injection = terminalInjection{
		phase: injectionDone,
		token: session.term.folderToken,
		probe: shellProbe{path: "/bin/bash", kind: shellkind.POSIX},
	}
	return state, session, prober, shell, now
}

func waitForSubshellProbe(t *testing.T, state *State, session *Session) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if session.term.injection.phase == injectionSuppressing || session.term.injection.phase == injectionFailed {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for subshell injection to begin (phase=%v)", session.term.injection.phase)
}

// Regression test for issue #2619: after a host login command runs "sudo su",
// the root shell inherits none of the parent shell's OSC 133 hooks. Re-injecting
// integration once the root prompt settles restores OSC 133;B/C and click-to-move
// input cursor.
func TestLoginCommandSudoSuReinjectsIntegrationAndRestoresInputClick(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo su", "/bin/bash")
	token := session.term.folderToken

	// Initial integrated parent prompt arrives; login command sends "sudo su\r".
	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	if got := shell.typed(); got != "sudo su\r" {
		t.Fatalf("typed = %q, want %q", got, "sudo su\r")
	}

	// Parent shell reports command start (133;C), clearing inputStartSet.
	// Root shell starts without integration and draws its prompt.
	shell.say("sudo su\r\n\x1b]133;C;motty=" + token + "\x07root@host:/home/alice# echo hello")
	state.Wake()

	// Before re-injection settles, click-to-move-cursor does not work because
	// 133;C cleared inputStartSet and root has not emitted 133;B yet.
	if _, ok := session.term.screen.InputMove(term.Position{Row: 1, Column: 25}); ok {
		t.Fatal("InputMove succeeded before root shell integration was installed")
	}

	// Reset screen to clean root prompt and let output settle past injectionQuiet.
	shell.say("\r\x1b[2Kroot@host:/home/alice# ")
	state.Wake()
	*now += injectionQuiet
	waitForSubshellProbe(t, state, session)

	probed, uploaded := prober.snapshot()
	if len(probed) != 1 || probed[0] != "root" {
		t.Fatalf("probed users = %q, want [root]", probed)
	}
	if len(uploaded) != 1 || uploaded[0].shellPath != "/bin/bash" || uploaded[0].token != token || uploaded[0].dir != "" {
		t.Fatalf("uploaded = %+v, want bash with empty start directory", uploaded)
	}
	if !strings.Contains(shell.typed(), ": motty-"+token) {
		t.Fatalf("activation line was not written to root shell: %q", shell.typed())
	}

	// Root shell echoes activation line (hidden), emits 133;C + motty-ready,
	// then redraws its prompt with OSC 133;A and 133;B.
	ready := string(sshconn.IntegrationReadyMarker(token))
	shell.say("activation echo\r\n" +
		"\x1b]133;C;motty=" + token + "\x07" +
		ready +
		"\x1b]133;A;motty=" + token + "\x07\x1b]7777;motty-first-prompt\x07\r\x1b[2Kroot@host:/home/alice# \x1b]133;B;motty=" + token + "\x07echo hello")
	state.Wake()

	if session.term.injection.phase != injectionDone {
		t.Fatalf("injection phase = %v, want done", session.term.injection.phase)
	}
	if !session.term.commandReporting {
		t.Fatal("commandReporting = false after subshell injection")
	}

	// Clicking on "echo" in "root@host:/home/alice# echo hello" now moves the cursor left!
	cursor := session.term.screen.Cursor()
	targetCol := cursor.X - 6 // 6 chars left of end of "echo hello"
	beforeTyped := len(shell.typed())
	if !state.moveInputCursor(session, term.Position{Row: cursor.Y, Column: targetCol}) {
		t.Fatal("moveInputCursor returned false in integrated root shell")
	}
	if got := shell.typed()[beforeTyped:]; got != strings.Repeat("\x1b[D", 6) {
		t.Fatalf("click sent %q, want 6 left-arrow keys", got)
	}
}

func TestLoginCommandSudoSuWaitsForPasswordPromptBeforeReinjecting(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo su", "/bin/bash")
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	// sudo asks for a password.
	shell.say("sudo su\r\n\x1b]133;C;motty=" + token + "\x07[sudo] password for alice: ")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()

	probed, uploaded := prober.snapshot()
	if len(probed) != 0 || len(uploaded) != 0 {
		t.Fatalf("injected into password prompt: probed=%q uploaded=%+v", probed, uploaded)
	}
	if !session.term.injection.subshell.pending {
		t.Fatal("subshell injection should remain pending at password prompt")
	}

	// User types password and presses Enter; this must NOT cancel re-injection.
	session.term.send([]byte("secret\r"))
	if !session.term.injection.subshell.pending {
		t.Fatal("typing password at password prompt cancelled subshell injection")
	}

	// Root prompt arrives after password succeeds.
	shell.say("\r\nroot@host:~# ")
	state.Wake()
	*now += injectionQuiet
	waitForSubshellProbe(t, state, session)

	ready := string(sshconn.IntegrationReadyMarker(token))
	shell.say("\x1b]133;C;motty=" + token + "\x07" + ready +
		"\x1b]133;A;motty=" + token + "\x07\r\x1b[2Kroot@host:~# \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	if !session.term.promptReady {
		t.Fatalf("promptReady = false after password-authenticated subshell injection (submittedLines=%d, dirty=%v)",
			session.term.submittedLines, session.term.promptDirty)
	}
}

func TestLoginCommandSudoSuSkipsReinjectionWhenParentPromptReturns(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo su", "/bin/bash")
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	// sudo fails and returns to alice's already-integrated shell.
	shell.say("sudo su\r\n\x1b]133;C;motty=" + token + "\x07sudo: a password is required\r\n\x1b]133;D;1;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()

	probed, uploaded := prober.snapshot()
	if len(probed) != 0 || len(uploaded) != 0 {
		t.Fatalf("re-injected after returning to parent shell: probed=%q uploaded=%+v", probed, uploaded)
	}
}

func TestLoginCommandSudoSuCancelsReinjectionOnUserTyping(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo su", "/bin/bash")
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	shell.say("sudo su\r\n\x1b]133;C;motty=" + token + "\x07root@host:~# ")
	state.Wake()

	// User starts typing a command before injectionQuiet elapses.
	session.term.send([]byte("ls"))
	*now += injectionQuiet + time.Second
	state.Wake()

	probed, uploaded := prober.snapshot()
	if len(probed) != 0 || len(uploaded) != 0 {
		t.Fatalf("injected on top of user typing: probed=%q uploaded=%+v", probed, uploaded)
	}
}

func TestLoginCommandSudoSUsesParentShellWithoutProbingAccountDB(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo -s", "/bin/sh")
	token := session.term.folderToken
	session.term.injection.probe.path = "/bin/zsh"

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	shell.say("sudo -s\r\n\x1b]133;C;motty=" + token + "\x07root@host:~# ")
	state.Wake()
	*now += injectionQuiet
	waitForSubshellProbe(t, state, session)

	probed, uploaded := prober.snapshot()
	if len(probed) != 0 {
		t.Fatalf("sudo -s should reuse parent $SHELL instead of probing account db, probed=%q", probed)
	}
	if len(uploaded) != 1 || uploaded[0].shellPath != "/bin/zsh" {
		t.Fatalf("uploaded = %+v, want /bin/zsh", uploaded)
	}
}

func TestLoginCommandSudoOtherNonRootUserSkipsReinjection(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo -u bob -i", "/bin/bash")
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	shell.say("sudo -u bob -i\r\n\x1b]133;C;motty=" + token + "\x07bob@host:~$ ")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()

	probed, uploaded := prober.snapshot()
	if len(probed) != 0 || len(uploaded) != 0 {
		t.Fatalf("must not upload chmod-700 script for another non-root user: probed=%q uploaded=%+v", probed, uploaded)
	}
}

func TestMultiLineLoginCommandWithSudoIReinjectsBeforeNextStep(t *testing.T) {
	state, session, _, shell, now := subshellLoginSession(t, "sudo -i\ncd /opt/app", "/bin/bash")
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	if got := shell.typed(); got != "sudo -i\r" {
		t.Fatalf("step 1 typed = %q, want sudo -i", got)
	}

	shell.say("sudo -i\r\n\x1b]133;C;motty=" + token + "\x07root@host:~# ")
	state.Wake()
	*now += injectionQuiet
	waitForSubshellProbe(t, state, session)

	// While subshell injection is suppressing, the second login command must wait.
	if strings.Contains(shell.typed(), "cd /opt/app") {
		t.Fatalf("second login command ran before subshell injection finished: %q", shell.typed())
	}

	ready := string(sshconn.IntegrationReadyMarker(token))
	shell.say("\x1b]133;C;motty=" + token + "\x07" + ready +
		"\x1b]133;A;motty=" + token + "\x07\r\x1b[2Kroot@host:~# \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	if !strings.Contains(shell.typed(), "cd /opt/app\r") {
		t.Fatalf("second login command did not run after subshell injection finished: %q", shell.typed())
	}
}

func TestSubshellReinjectionFailurePreservesParentIntegrationState(t *testing.T) {
	cases := []struct {
		name      string
		userShell string
		uploadErr error
	}{
		{name: "empty probe", userShell: ""},
		{name: "dash target shell", userShell: "/bin/dash", uploadErr: errors.New("sshconn: shell does not support integration")},
		{name: "fish target shell", userShell: "/usr/bin/fish", uploadErr: errors.New("sshconn: shell does not support integration")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, session, prober, shell, now := subshellLoginSession(t, "sudo su", tc.userShell)
			prober.uploadErr = tc.uploadErr
			token := session.term.folderToken

			shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
			state.Wake()
			if got := shell.typed(); got != "sudo su\r" {
				t.Fatalf("typed = %q, want sudo su", got)
			}

			shell.say("sudo su\r\n\x1b]133;C;motty=" + token + "\x07# ")
			state.Wake()
			*now += injectionQuiet
			waitForSubshellProbe(t, state, session)

			if session.term.injection.phase != injectionFailed {
				t.Fatalf("injection phase = %v, want failed", session.term.injection.phase)
			}
			if got := shell.typed(); got != "sudo su\r" {
				t.Fatalf("failed subshell re-injection typed into unsupported shell: %q", got)
			}
			if !session.term.integrated || !session.term.folderIntegrationSeen || !session.term.commandReporting {
				t.Fatalf("parent integration state clobbered: integrated=%v folderSeen=%v commandReporting=%v",
					session.term.integrated, session.term.folderIntegrationSeen, session.term.commandReporting)
			}
			if session.term.injection.probe.path != "/bin/bash" {
				t.Fatalf("parent shell probe path = %q, want /bin/bash preserved", session.term.injection.probe.path)
			}
			// Inside the unintegrated subshell, input click safely does nothing.
			shell.say("echo hi")
			state.Wake()
			cursor := session.term.screen.Cursor()
			if state.moveInputCursor(session, term.Position{Row: cursor.Y, Column: cursor.X - 2}) {
				t.Fatal("moveInputCursor must not fire inside an unintegrated subshell")
			}
		})
	}
}

func TestParentShellIntegrationRemainsWorkingAfterFailedSubshellExit(t *testing.T) {
	state, session, prober, shell, now := subshellLoginSession(t, "sudo su", "/bin/dash")
	prober.uploadErr = errors.New("sshconn: shell does not support integration")
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07alice@host:~$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()

	// Enter unsupported root shell (/bin/dash); re-injection fails without clearing parent integration.
	shell.say("sudo su\r\n\x1b]133;C;motty=" + token + "\x07# ")
	state.Wake()
	*now += injectionQuiet
	waitForSubshellProbe(t, state, session)

	if !session.term.integrated {
		t.Fatal("parent t.integrated was cleared when subshell re-injection failed")
	}

	// Exit dash back to the integrated parent shell, which reports 133;D, 133;A, OSC 7, and 133;B.
	shell.say("exit\r\n" +
		"\x1b]133;D;0;motty=" + token + "\x07" +
		"\x1b]133;A;motty=" + token + "\x07" +
		"\x1b]7;file://host/srv/app\x07" +
		"alice@host:/srv/app$ " +
		"\x1b]133;B;motty=" + token + "\x07echo back")
	state.Wake()

	if !session.term.integrated || !session.term.promptReady || !session.term.commandReporting {
		t.Fatalf("parent integration broken after subshell exit: integrated=%v promptReady=%v commandReporting=%v",
			session.term.integrated, session.term.promptReady, session.term.commandReporting)
	}
	if session.term.reportedDirectory.Path != "/srv/app" {
		t.Fatalf("reportedDirectory = %q, want /srv/app", session.term.reportedDirectory.Path)
	}
	cursor := session.term.screen.Cursor()
	beforeTyped := len(shell.typed())
	if !state.moveInputCursor(session, term.Position{Row: cursor.Y, Column: cursor.X - 4}) {
		t.Fatal("moveInputCursor returned false after returning to integrated parent shell")
	}
	if got := shell.typed()[beforeTyped:]; got != strings.Repeat("\x1b[D", 4) {
		t.Fatalf("click in parent shell sent %q, want 4 left-arrow keys", got)
	}
}
