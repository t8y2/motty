package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func loginCommandTestSession(t *testing.T, command string) (*State, *fakeShell, *time.Duration) {
	t.Helper()
	state, _, _, shell := liveSession(t)
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	session := &state.sessions[0]
	session.host.LoginCommand = command
	session.term.integrated = true
	session.term.commandReporting = true
	session.term.armInitialization(state, session)
	return state, shell, &now
}

func TestMultilineLoginCommandContinuesAfterSSHIntoUnintegratedHost(t *testing.T) {
	state, shell, now := loginCommandTestSession(t, "ssh root@10.0.0.1\ncd /usr/local/\npwd")
	session := &state.sessions[0]
	token := session.term.folderToken

	// Jump host reports OSC 133 shell integration.
	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if got := shell.typed(); got != "ssh root@10.0.0.1\r" {
		t.Fatalf("step 1 typed %q, want %q", got, "ssh root@10.0.0.1\r")
	}
	if session.term.loginPassword.open {
		t.Fatal("nested ssh must not arm the host login command password watch")
	}
	if session.term.injection.subshell.pending || session.term.injection.subshellActive {
		t.Fatal("nested ssh must not arm parent-host subshell shell-integration injection")
	}

	// Slow echo of ssh before the remote prompt arrives must not advance step 2.
	promptMark(shell, token, "C")
	shell.say("ssh root@10.0.0.1")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "ssh root@10.0.0.1\r" {
		t.Fatalf("advanced on echoed ssh command: %q", got)
	}

	// Target host responds without OSC 133 markers.
	shell.say("\r\nLast login: Mon Dec 28 10:00:00 2026\r\ntarget:~# ")
	state.Wake()

	var canvas gfx.Canvas
	state.requestLoginCommandFrames(&canvas)
	if delay, ok := canvas.NextFrame(); !ok || delay <= 0 || delay > loginCommandQuiet {
		t.Fatalf("expected quiet frame request after target prompt, got delay=%v ok=%v", delay, ok)
	}
	*now += loginCommandQuiet
	state.Wake()

	wantAfterStep2 := "ssh root@10.0.0.1\rcd /usr/local/\r"
	if got := shell.typed(); got != wantAfterStep2 {
		t.Fatalf("step 2 not executed after ssh: typed %q, want %q (aborted=%q)", got, wantAfterStep2, session.LoginCommandAborted())
	}

	// Step 3 also runs on the unintegrated target host.
	shell.say("cd /usr/local/\r\ntarget:/usr/local# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()

	wantAfterStep3 := wantAfterStep2 + "pwd\r"
	if got := shell.typed(); got != wantAfterStep3 {
		t.Fatalf("step 3 not executed on target host: typed %q, want %q (aborted=%q)", got, wantAfterStep3, session.LoginCommandAborted())
	}
	if aborted := session.LoginCommandAborted(); aborted != "" {
		t.Fatalf("unexpected abort: %q", aborted)
	}
	shell.say("pwd\r\n/usr/local\r\ntarget:/usr/local# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	results := session.LoginCommandResults()
	if len(results) != 3 {
		t.Fatalf("got %d login results, want 3: %+v", len(results), results)
	}
	for i, res := range results {
		if !res.Success || res.Aborted != "" {
			t.Fatalf("result %d failed: %+v", i, res)
		}
	}
}

func TestMultilineLoginCommandContinuesAfterSSHWithWorkspaceCommand(t *testing.T) {
	state, _, _, shell := liveSession(t)
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	session := &state.sessions[0]
	session.host.LoginCommand = "ssh -p 2222 root@10.0.0.1"
	session.workspaceCommand = WorkspaceCommand{Command: "cd /usr/local/"}
	session.term.integrated = true
	session.term.commandReporting = true
	session.term.armInitialization(state, session)
	token := session.term.folderToken

	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if got := shell.typed(); got != "ssh -p 2222 root@10.0.0.1\r" {
		t.Fatalf("step 1 typed %q", got)
	}

	promptMark(shell, token, "C")
	shell.say("ssh -p 2222 root@10.0.0.1\r\ntarget:~# ")
	state.Wake()
	var canvas gfx.Canvas
	state.requestLoginCommandFrames(&canvas)
	if delay, ok := canvas.NextFrame(); !ok || delay <= 0 || delay > loginCommandQuiet {
		t.Fatalf("expected quiet frame request for workspace step after ssh, got delay=%v ok=%v", delay, ok)
	}
	now += loginCommandQuiet
	state.Wake()

	want := "ssh -p 2222 root@10.0.0.1\rcd /usr/local/\r"
	if got := shell.typed(); got != want {
		t.Fatalf("workspace step not executed after ssh: typed %q, want %q", got, want)
	}
}

func TestMultilineLoginCommandSSHPasswordPromptDoesNotUseLoginPassword(t *testing.T) {
	state, shell, now := loginCommandTestSession(t, "ssh root@10.0.0.1\ncd /usr/local/")
	session := &state.sessions[0]
	if err := state.secrets.vault.Set(hostLoginPasswordName(session.host), "parent-su-pw"); err != nil {
		t.Fatal(err)
	}
	token := session.term.folderToken

	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()

	promptMark(shell, token, "C")
	shell.say("ssh root@10.0.0.1\r\nroot@10.0.0.1's password: ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "ssh root@10.0.0.1\r" {
		t.Fatalf("must not send login password or next step into ssh password prompt: %q", got)
	}
}

func TestSwitchesInteractiveShellSSHClassification(t *testing.T) {
	for _, cmd := range []string{
		"ssh root@10.0.0.1",
		"ssh -p 2222 root@10.0.0.1",
		"ssh -p2222 -lroot 10.0.0.1",
		"ssh -tp 2222 root@10.0.0.1",
		"ssh -i ~/.ssh/id_ed25519 -o StrictHostKeyChecking=no root@10.0.0.1",
		"ssh -o \"StrictHostKeyChecking no\" root@10.0.0.1",
		"ssh -o 'ProxyCommand ssh -W %h:%p jump' root@10.0.0.1",
		"ssh -o ProxyCommand=\"ssh -W %h:%p jump\" -J bastion root@10.0.0.1",
		"ssh -oNoHostAuthenticationForLocalhost=yes root@10.0.0.1",
		"ssh -P mytag -Z -4 -A -t root@10.0.0.1",
		"ssh -L 8080:127.0.0.1:80 root@10.0.0.1",
		"ssh -- root@10.0.0.1",
		"command ssh -p 2222 root@10.0.0.1",
		"builtin ssh root@10.0.0.1",
		"sudo ssh -i /root/.ssh/id_ed25519 root@10.0.0.1",
		"sudo -u ops ssh root@10.0.0.1",
	} {
		sw, ok := parseInteractiveShellSwitch(cmd)
		if !ok || !sw.remote {
			t.Fatalf("parseInteractiveShellSwitch(%q) = (%+v, %v), want remote=true ok=true", cmd, sw, ok)
		}
		if !switchesInteractiveShell(cmd) {
			t.Fatalf("switchesInteractiveShell(%q) = false, want true", cmd)
		}
		if asksLoginPassword(cmd) {
			t.Fatalf("asksLoginPassword(%q) = true, want false", cmd)
		}
	}

	for _, cmd := range []string{
		"ssh",
		"ssh -p",
		"ssh -l root",
		"ssh -V",
		"ssh -G root@10.0.0.1",
		"ssh -N -L 8080:127.0.0.1:80 root@10.0.0.1",
		"ssh -fN root@10.0.0.1",
		"ssh -O check root@10.0.0.1",
		"ssh -Q cipher",
		"ssh -W 10.0.0.1:22 jump",
		"ssh root@10.0.0.1 uname -a",
		"ssh -p 2222 -- root@10.0.0.1 ls /usr/local",
		"ssh root@10.0.0.1 -t",
		"ssh root@10.0.0.1 --",
		"ssh -o \"unterminated root@10.0.0.1",
		"sudo ssh root@10.0.0.1 uname -a",
		"sshd",
		"ssh-add ~/.ssh/id_ed25519",
	} {
		if switchesInteractiveShell(cmd) {
			t.Fatalf("switchesInteractiveShell(%q) = true, want false", cmd)
		}
	}
}

func TestMultilineLoginCommandNonInteractiveSSHStaysIntegrated(t *testing.T) {
	state, shell, now := loginCommandTestSession(t, "ssh root@10.0.0.1 uname -a\npwd")
	session := &state.sessions[0]
	token := session.term.folderToken

	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if session.term.login.subshellQuiet {
		t.Fatal("non-interactive ssh command must not switch login tracking to subshellQuiet")
	}

	// Non-interactive ssh runs and returns to parent shell's OSC 133 prompt.
	promptMark(shell, token, "C")
	shell.say("ssh root@10.0.0.1 uname -a\r\nLinux target 6.1\r\n")
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "ssh root@10.0.0.1 uname -a\r" {
		t.Fatalf("must wait for parent OSC 133 prompt after non-interactive ssh: %q", got)
	}
	promptMark(shell, token, "D;0")
	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if got := shell.typed(); got != "ssh root@10.0.0.1 uname -a\rpwd\r" {
		t.Fatalf("step 2 not executed after parent OSC 133 prompt returned: %q", got)
	}
}

func TestParseManualShellSwitchRejectsSSH(t *testing.T) {
	for _, cmd := range []string{"ssh root@10.0.0.1", "command ssh root@10.0.0.1", "sudo ssh root@10.0.0.1"} {
		if _, ok := parseManualShellSwitch(cmd); ok {
			t.Fatalf("parseManualShellSwitch(%q) = true, want false (must never inject into remote host)", cmd)
		}
	}
}
