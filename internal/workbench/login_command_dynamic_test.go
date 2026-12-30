package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestMultilineLoginCommandContinuesAfterCustomSSHWrapper(t *testing.T) {
	state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\ncd /opt/app\npwd")
	session := &state.sessions[0]
	token := session.term.folderToken

	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if got := shell.typed(); got != "s 10.8.1.2\r" {
		t.Fatalf("step 1 typed %q, want %q", got, "s 10.8.1.2\r")
	}
	if session.term.login.subshellQuiet || session.term.login.remoteShell {
		t.Fatalf("custom wrapper must not be statically classified as a subshell: quiet=%v remote=%v",
			session.term.login.subshellQuiet, session.term.login.remoteShell)
	}

	// Slow echo of wrapper command must not advance step 2.
	promptMark(shell, token, "C")
	shell.say("s 10.8.1.2")
	state.Wake()
	*now += loginCommandGrace
	state.Wake()
	if got := shell.typed(); got != "s 10.8.1.2\r" {
		t.Fatalf("advanced on echoed wrapper command: %q", got)
	}

	// Wrapper prints banner and opens remote prompt without parent OSC 133 markers.
	shell.say("\r\nGet password suc.\r\nhost: 10.8.1.2, port: 2222\r\nWarning: Permanently added '[10.8.1.2]:2222' (ECDSA) to the list of known hosts.\r\nLast login: Tue Dec 29 08:54:57 2026 from 10.8.1.1\r\n[root@prod-app-01 ~]# ")
	state.Wake()

	// OSC 133 keeps priority during loginCommandQuiet before grace elapses.
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "s 10.8.1.2\r" {
		t.Fatalf("dynamic takeover fired before loginCommandGrace: %q", got)
	}

	var canvas gfx.Canvas
	state.requestLoginCommandFrames(&canvas)
	if delay, ok := canvas.NextFrame(); !ok || delay <= 0 || delay > loginCommandGrace-loginCommandQuiet {
		t.Fatalf("expected grace frame request after remote prompt, got delay=%v ok=%v", delay, ok)
	}

	*now += loginCommandGrace - loginCommandQuiet
	state.Wake()

	wantAfterStep2 := "s 10.8.1.2\rcd /opt/app\r"
	if got := shell.typed(); got != wantAfterStep2 {
		t.Fatalf("step 2 not executed after custom wrapper: typed %q, want %q (aborted=%q)", got, wantAfterStep2, session.LoginCommandAborted())
	}
	if !session.term.login.subshellQuiet || !session.term.login.remoteShell {
		t.Fatalf("expected dynamic takeover to enable subshellQuiet and remoteShell, got quiet=%v remote=%v",
			session.term.login.subshellQuiet, session.term.login.remoteShell)
	}

	// Step 3 uses quiet fallback on the remote shell.
	shell.say("cd /opt/app\r\n[root@prod-app-01 /opt/app]# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()

	wantAfterStep3 := wantAfterStep2 + "pwd\r"
	if got := shell.typed(); got != wantAfterStep3 {
		t.Fatalf("step 3 not executed on remote host: typed %q, want %q (aborted=%q)", got, wantAfterStep3, session.LoginCommandAborted())
	}
	shell.say("pwd\r\n/opt/app\r\n[root@prod-app-01 /opt/app]# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()

	if aborted := session.LoginCommandAborted(); aborted != "" {
		t.Fatalf("unexpected abort: %q", aborted)
	}
	results := session.LoginCommandResults()
	if len(results) != 3 {
		t.Fatalf("got %d login results, want 3: %+v", len(results), results)
	}
	for i, res := range results {
		if !res.Success || res.Aborted != "" {
			t.Fatalf("result %d failed: %+v", i, res)
		}
	}
	if got := results[0].Output; got != "Get password suc.\nhost: 10.8.1.2, port: 2222\nWarning: Permanently added '[10.8.1.2]:2222' (ECDSA) to the list of known hosts.\nLast login: Tue Dec 29 08:54:57 2026 from 10.8.1.1" {
		t.Fatalf("step 1 output = %q, want trailing prompt stripped", got)
	}
}

func TestMultilineLoginCommandDynamicTakeoverDisablesParentActionsUntilOSCReturn(t *testing.T) {
	state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\nsu - root\nsudo -i\ncd /opt/app")
	session := &state.sessions[0]
	if err := state.secrets.vault.Set(hostLoginPasswordName(session.host), "parent-su-pw"); err != nil {
		t.Fatal(err)
	}
	token := session.term.folderToken

	// Seed stale parent actions to confirm dynamic takeover clears them.
	session.term.loginPassword.arm(*now)
	session.term.injection.subshell = subshellInjection{pending: true, targetUser: "root"}

	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()

	promptMark(shell, token, "C")
	shell.say("s 10.8.1.2\r\n[ops@target ~]$ ")
	state.Wake()
	*now += loginCommandGrace
	state.Wake()

	want := "s 10.8.1.2\rsu - root\r"
	if got := shell.typed(); got != want {
		t.Fatalf("step 2 typed %q, want %q", got, want)
	}
	if !session.term.login.remoteShell || !session.term.login.subshellQuiet {
		t.Fatalf("expected remoteShell and subshellQuiet after dynamic takeover, got remote=%v quiet=%v",
			session.term.login.remoteShell, session.term.login.subshellQuiet)
	}
	if session.term.loginPassword.open {
		t.Fatal("dynamic takeover must clear pending parent loginPassword watch and never re-arm it on remote su")
	}
	if session.term.injection.subshell.pending || session.term.injection.subshellActive {
		t.Fatal("dynamic takeover must clear pending parent subshell injection and never re-arm it on remote su")
	}

	shell.say("su - root\r\nPassword: ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != want {
		t.Fatalf("remote su password prompt received parent login password: %q", got)
	}

	shell.say("\r\nroot@target:~# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	want += "sudo -i\r"
	if got := shell.typed(); got != want {
		t.Fatalf("step 3 typed %q, want %q", got, want)
	}
	if session.term.loginPassword.open || session.term.injection.subshell.pending || session.term.injection.subshellActive {
		t.Fatal("sudo -i after dynamic takeover must keep parent loginPassword and subshell injection disabled")
	}

	shell.say("sudo -i\r\nroot@target:~# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	want += "cd /opt/app\r"
	if got := shell.typed(); got != want {
		t.Fatalf("step 4 typed %q, want %q", got, want)
	}

	// Returning to parent shell via token-bound OSC 133 clears fallback state.
	promptMark(shell, token, "D;0")
	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if session.term.login.remoteShell || session.term.login.subshellQuiet {
		t.Fatalf("parent OSC 133 return must clear remoteShell and subshellQuiet, got remote=%v quiet=%v",
			session.term.login.remoteShell, session.term.login.subshellQuiet)
	}
}

func TestMultilineLoginCommandDynamicTakeoverWithExitResumesParentOSC133(t *testing.T) {
	t.Run("exit zero returns to integrated parent", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\nexit\npwd")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()
		want := "s 10.8.1.2\rexit\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}

		// Token-bound OSC 133;D restores parent state immediately before prompt A/B.
		shell.say("exit\r\nlogout\r\n")
		promptMark(shell, token, "D;0")
		state.Wake()
		if session.term.login.remoteShell || session.term.login.subshellQuiet {
			t.Fatalf("OSC 133;D must restore parent state, got remote=%v quiet=%v",
				session.term.login.remoteShell, session.term.login.subshellQuiet)
		}
		if got := shell.typed(); got != want {
			t.Fatalf("must wait for parent OSC 133;A/B after exit: %q", got)
		}
		*now += loginCommandGrace
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("dynamic takeover must not fire after OSC 133;D: %q", got)
		}

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()
		want += "pwd\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 3 not executed on parent shell: %q", got)
		}
	})

	t.Run("non-zero exit aborts under stop policy", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\nexit\npwd")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()

		shell.say("exit\r\n")
		promptMark(shell, token, "D;1")
		state.Wake()
		if got := shell.typed(); got != "s 10.8.1.2\rexit\r" {
			t.Fatalf("step 3 must not run after non-zero exit: %q", got)
		}
		if session.LoginCommandAborted() != "" {
			t.Fatalf("non-zero step failure should report failure, not timeout abort: %q", session.LoginCommandAborted())
		}
		if results := session.LoginCommandResults(); len(results) != 2 || results[1].Success || results[1].ExitCode != 1 {
			t.Fatalf("unexpected results after non-zero exit: %+v", results)
		}
	})
}

func TestMultilineLoginCommandDynamicTakeoverWithWorkspaceCommand(t *testing.T) {
	state, _, _, shell := liveSession(t)
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	session := &state.sessions[0]
	session.host.LoginCommand = "s 10.8.1.2"
	session.workspaceCommand = WorkspaceCommand{Command: "cd /opt/app"}
	session.term.integrated = true
	session.term.commandReporting = true
	session.term.armInitialization(state, session)
	token := session.term.folderToken

	promptMark(shell, token, "A")
	shell.say("[ops@jump ~]$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if got := shell.typed(); got != "s 10.8.1.2\r" {
		t.Fatalf("step 1 typed %q", got)
	}

	promptMark(shell, token, "C")
	shell.say("s 10.8.1.2\r\n[root@target ~]# ")
	state.Wake()

	var canvas gfx.Canvas
	state.requestLoginCommandFrames(&canvas)
	if delay, ok := canvas.NextFrame(); !ok || delay <= 0 || delay > loginCommandGrace {
		t.Fatalf("expected grace frame request for workspace step after custom wrapper, got delay=%v ok=%v", delay, ok)
	}

	now += loginCommandGrace
	state.Wake()
	want := "s 10.8.1.2\rcd /opt/app\r"
	if got := shell.typed(); got != want {
		t.Fatalf("workspace step not executed after custom wrapper: typed %q, want %q", got, want)
	}
}

func TestMultilineLoginCommandDynamicTakeoverPromptFormats(t *testing.T) {
	for _, tc := range []struct {
		name        string
		command     string
		global      string
		loginPrompt string
		skipStart   bool
		output      string
	}{
		{name: "zsh percent prompt", command: "mosh ops@prod\npwd", output: "mosh ops@prod\r\nops@prod ~ % "},
		{name: "alpine root slash prompt", command: "docker exec -it alpine sh\npwd", output: "docker exec -it alpine sh\r\n/ # "},
		{name: "alpine user tilde prompt", command: "kubectl exec -it busybox -- sh\npwd", output: "kubectl exec -it busybox -- sh\r\n~ $ "},
		{name: "bare hash with trailing space", command: "s alpine\npwd", output: "s alpine\r\n# "},
		{name: "bare dollar with trailing space", command: "s alpine\npwd", output: "s alpine\r\n$ "},
		{name: "bash versioned root prompt", command: "s rootbox\npwd", output: "s rootbox\r\nbash-5.1# "},
		{name: "bare root hash prompt", command: "s rootbox\npwd", output: "s rootbox\r\nroot# "},
		{name: "windows powershell prompt", command: "s win\npwd", output: "s win\r\nPS C:\\Users\\ops> "},
		{name: "windows cmd prompt", command: "s win\npwd", output: "s win\r\nC:\\Users\\ops> "},
		{name: "two-line p10k prompt", command: "s dev\npwd", output: "s dev\r\n~/dev --- with ops@dev at 10:00:00\r\n> "},
		{name: "identical prompt text on new line", command: "s clone\npwd", output: "s clone\r\n[ops@jump ~]$ "},
		{name: "missing OSC 133 C with new prompt", command: "s broken-trap\npwd", skipStart: true, output: "s broken-trap\r\n[root@target ~]# "},
		{name: "global login command then wrapper to alpine", global: "export FOO=1", command: "s alpine\npwd", output: "s alpine\r\n/ # "},
		{name: "custom login prompt", command: "s device\npwd", loginPrompt: `target:.*#`, output: "s device\r\ntarget:~# "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			state.globalLoginCommand = tc.global
			session := &state.sessions[0]
			session.host.LoginCommand = tc.command
			session.host.LoginPrompt = tc.loginPrompt
			session.term.integrated = true
			session.term.commandReporting = true
			session.term.armInitialization(state, session)
			token := session.term.folderToken

			promptMark(shell, token, "A")
			shell.say("[ops@jump ~]$ ")
			promptMark(shell, token, "B")
			state.Wake()

			want := ""
			if tc.global != "" {
				want += tc.global + "\r"
				promptMark(shell, token, "C")
				promptMark(shell, token, "D;0")
				promptMark(shell, token, "A")
				shell.say("[ops@jump ~]$ ")
				promptMark(shell, token, "B")
				state.Wake()
			}
			firstHostCmd := parseLoginCommands(tc.command)[0]
			want += firstHostCmd + "\r"
			if got := shell.typed(); got != want {
				t.Fatalf("step 1 typed %q, want %q", got, want)
			}

			if !tc.skipStart {
				promptMark(shell, token, "C")
			}
			shell.say(tc.output)
			state.Wake()
			now += loginCommandQuiet
			state.Wake()
			if got := shell.typed(); got != want {
				t.Fatalf("advanced before loginCommandGrace: %q", got)
			}
			now += loginCommandGrace - loginCommandQuiet
			state.Wake()
			want += "pwd\r"
			if got := shell.typed(); got != want {
				t.Fatalf("step 2 not executed: typed %q, want %q (aborted=%q)", got, want, session.LoginCommandAborted())
			}
		})
	}
}

func TestMultilineLoginCommandDynamicTakeoverIgnoresNonShellStates(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cols        int
		loginPrompt string
		skipStart   bool
		kbFlags     bool
		output      string
		extraMark   string
		expectAbort bool
	}{
		{name: "command output on newline", output: "s 10.8.1.2\r\nLinux target 6.1\r\n"},
		{name: "prompt text followed by newline", output: "s 10.8.1.2\r\n[root@target ~]# \r\n"},
		{name: "status output", output: "s 10.8.1.2\r\nLoading..."},
		{name: "echo of active line", output: "s 10.8.1.2"},
		{name: "prompt plus echoed command", output: "\r\n[ops@jump ~]$ s 10.8.1.2"},
		{name: "bare hash without trailing space", output: "s 10.8.1.2\r\n#"},
		{name: "bare dollar without trailing space", output: "s 10.8.1.2\r\n$"},
		{name: "password prompt aborts safely", output: "s 10.8.1.2\r\nroot@10.8.1.2's password: ", expectAbort: true},
		{name: "ssh host key confirmation single row", output: "s 10.8.1.2\r\nAre you sure you want to continue connecting (yes/no/[fingerprint])? "},
		{name: "ssh host key confirmation wrapped", cols: 55, output: "s 10.8.1.2\r\nThe authenticity of host '10.8.1.2 (10.8.1.2)' can't be established.\r\nAre you sure you want to continue connecting (yes/no/[fingerprint])? "},
		{name: "mysql repl", output: "s 10.8.1.2\r\nmysql> "},
		{name: "postgres repl", output: "s 10.8.1.2\r\npostgres=# "},
		{name: "python repl", output: "s 10.8.1.2\r\n>>> "},
		{name: "sftp prompt", output: "s 10.8.1.2\r\nsftp> "},
		{name: "pager prompt", output: "s 10.8.1.2\r\n--More--"},
		{name: "bastion menu prompt", output: "s 10.8.1.2\r\nOpt> "},
		{name: "ambiguous device hash prompt", output: "s 10.8.1.2\r\nrouter# "},
		{name: "trailing text after cursor", output: "s 10.8.1.2\r\n[root@target ~]# foo\x1b[3D"},
		{name: "alt screen aborts safely", output: "\x1b[?1049h[root@target ~]# ", expectAbort: true},
		{name: "kitty keyboard mode active", kbFlags: true, output: "s 10.8.1.2\r\n\x1b[>1u[root@target ~]# "},
		{name: "parent OSC 133 A in progress", output: "s 10.8.1.2\r\n[root@target ~]# ", extraMark: "A", expectAbort: true},
		{name: "parent OSC 133 D already received", output: "s 10.8.1.2\r\n[root@target ~]# ", extraMark: "D;0"},
		{name: "title update before echo with unchanged cursor stamp", skipStart: true, output: "\x1b]0;connecting\x07"},
		{name: "custom login prompt rejects non-matching shell prompt", loginPrompt: `target:.*#`, output: "s 10.8.1.2\r\nother:~# "},
		{name: "custom login prompt rejects echo of active line", loginPrompt: `s 10\.8`, output: "s 10.8.1.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			session := &state.sessions[0]
			session.host.LoginCommand = "s 10.8.1.2\npwd"
			session.host.LoginPrompt = tc.loginPrompt
			if tc.cols > 0 {
				size := state.viewport
				size.Width += float32(tc.cols-state.layout().cols) * state.cellWidth
				state.Resize(size)
			}
			session.term.integrated = true
			session.term.commandReporting = true
			session.term.armInitialization(state, session)
			token := session.term.folderToken

			promptMark(shell, token, "A")
			shell.say("[ops@jump ~]$ ")
			promptMark(shell, token, "B")
			state.Wake()
			if got := shell.typed(); got != "s 10.8.1.2\r" {
				t.Fatalf("step 1 typed %q", got)
			}

			if !tc.skipStart {
				promptMark(shell, token, "C")
			}
			shell.say(tc.output)
			if tc.extraMark != "" {
				promptMark(shell, token, tc.extraMark)
			}
			state.Wake()
			if tc.kbFlags && session.term.screen.KeyboardFlags() == 0 {
				t.Fatalf("expected kitty keyboard flags to be active")
			}
			now += loginCommandGrace
			state.Wake()

			if got := shell.typed(); got != "s 10.8.1.2\r" {
				t.Fatalf("must not advance on %s: typed %q", tc.name, got)
			}
			if session.term.login.subshellQuiet || session.term.login.remoteShell {
				t.Fatalf("must not enter fallback on %s: quiet=%v remote=%v",
					tc.name, session.term.login.subshellQuiet, session.term.login.remoteShell)
			}
			if tc.expectAbort && session.LoginCommandAborted() == "" {
				t.Fatalf("expected safe abort on %s", tc.name)
			}
			if !tc.expectAbort && session.LoginCommandAborted() != "" {
				t.Fatalf("unexpected abort on %s: %q", tc.name, session.LoginCommandAborted())
			}
		})
	}
}

func TestMultilineLoginCommandPrefersParentOSC133BeforeGrace(t *testing.T) {
	for _, loginPrompt := range []string{"", `target:.*#`} {
		name := "default"
		if loginPrompt != "" {
			name = "configured LoginPrompt"
		}
		t.Run(name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			session := &state.sessions[0]
			session.host.LoginCommand = "s 10.8.1.2\npwd"
			session.host.LoginPrompt = loginPrompt
			session.term.integrated = true
			session.term.commandReporting = true
			session.term.armInitialization(state, session)
			token := session.term.folderToken

			promptMark(shell, token, "A")
			shell.say("[ops@jump ~]$ ")
			promptMark(shell, token, "B")
			state.Wake()

			// Transient prompt-like text followed by parent OSC 133 before grace elapses.
			promptMark(shell, token, "C")
			shell.say("s 10.8.1.2\r\ntarget:~# ")
			state.Wake()
			now += loginCommandGrace - time.Millisecond
			state.Wake()
			if got := shell.typed(); got != "s 10.8.1.2\r" {
				t.Fatalf("advanced before grace elapsed: %q", got)
			}

			shell.say("\r\n")
			promptMark(shell, token, "D;0")
			promptMark(shell, token, "A")
			shell.say("[ops@jump ~]$ ")
			promptMark(shell, token, "B")
			state.Wake()
			if session.term.login.subshellQuiet || session.term.login.remoteShell {
				t.Fatalf("expected parent OSC 133 to stay integrated: quiet=%v remote=%v",
					session.term.login.subshellQuiet, session.term.login.remoteShell)
			}
			if got := shell.typed(); got != "s 10.8.1.2\rpwd\r" {
				t.Fatalf("step 2 not executed after parent OSC 133 returned: %q", got)
			}
		})
	}
}

func TestMultilineLoginCommandRemoteShellClearsSubmittedLinesAfterBatchEnds(t *testing.T) {
	t.Run("multiline batch ends on remote shell", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\ncd /opt/app\npwd")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()

		shell.say("cd /opt/app\r\n[root@target app]# ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()

		shell.say("pwd\r\n/opt/app\r\n[root@target app]# ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()

		if session.term.login.running || session.term.login.hasNext() {
			t.Fatalf("expected login batch to be finished, got running=%v next=%v",
				session.term.login.running, session.term.login.hasNext())
		}
		if !session.term.login.remoteShell {
			t.Fatal("expected remoteShell to stay set after batch ended on remote host")
		}

		// User later exits the remote shell manually and parent OSC 133 returns.
		shell.say("exit\r\nlogout\r\n")
		promptMark(shell, token, "D;0")
		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		if session.term.login.remoteShell || session.term.login.subshellQuiet {
			t.Fatalf("OSC 133 return must clear remoteShell and subshellQuiet, got remote=%v quiet=%v",
				session.term.login.remoteShell, session.term.login.subshellQuiet)
		}
		if session.term.submittedLines != 0 || !session.term.promptReady {
			t.Fatalf("parent prompt must be ready after leaving remote shell: submittedLines=%d promptReady=%v",
				session.term.submittedLines, session.term.promptReady)
		}
	})

	t.Run("wrapper followed by workspace command", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		session.host.LoginCommand = "s 10.8.1.2"
		session.workspaceCommand = WorkspaceCommand{Command: "cd /opt/app"}
		session.term.integrated = true
		session.term.commandReporting = true
		session.term.armInitialization(state, session)
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		now += loginCommandGrace
		state.Wake()
		if got := shell.typed(); got != "s 10.8.1.2\rcd /opt/app\r" {
			t.Fatalf("typed %q, want workspace command after wrapper", got)
		}
		if !session.term.login.remoteShell {
			t.Fatal("expected remoteShell to be preserved after workspace step cleared login queue")
		}

		shell.say("cd /opt/app\r\n[root@target app]# exit\r\n")
		promptMark(shell, token, "D;0")
		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		if session.term.login.remoteShell || session.term.submittedLines != 0 || !session.term.promptReady {
			t.Fatalf("parent prompt not restored after workspace remote shell exit: remote=%v submittedLines=%d promptReady=%v",
				session.term.login.remoteShell, session.term.submittedLines, session.term.promptReady)
		}
	})

	t.Run("single-line static ssh", func(t *testing.T) {
		state, shell, _ := loginCommandTestSession(t, "ssh root@10.0.0.1")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()
		if !session.term.login.remoteShell {
			t.Fatal("expected remoteShell to be preserved after single-line ssh")
		}

		promptMark(shell, token, "C")
		shell.say("ssh root@10.0.0.1\r\ntarget:~# ")
		state.Wake()
		// Simulate manual commands typed in the remote session without parent OSC 133;C.
		session.term.submittedLines += 2
		promptMark(shell, token, "D;0")
		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		if session.term.login.remoteShell || session.term.submittedLines != 0 || !session.term.promptReady {
			t.Fatalf("parent prompt not restored after single-line ssh exit: remote=%v submittedLines=%d promptReady=%v",
				session.term.login.remoteShell, session.term.submittedLines, session.term.promptReady)
		}
	})
}

func TestMultilineLoginCommandDynamicTakeoverSchedulesSilentStepDeadline(t *testing.T) {
	for _, tc := range []struct {
		name      string
		next      string
		wantAbort bool
	}{
		{name: "queued command", next: "\necho queued", wantAbort: true},
		{name: "final command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, shell, now := loginCommandTestSession(t, "s target\nread -rs reply"+tc.next)
			session := &state.sessions[0]
			token := session.term.folderToken

			promptMark(shell, token, "A")
			shell.say("[ops@jump ~]$ ")
			promptMark(shell, token, "B")
			state.Wake()

			promptMark(shell, token, "C")
			shell.say("s target\r\n[root@target ~]# ")
			state.Wake()
			*now += loginCommandGrace
			state.Wake()

			const sent = "s target\rread -rs reply\r"
			if got := shell.typed(); got != sent {
				t.Fatalf("typed %q, want %q", got, sent)
			}
			if login := &session.term.login; !login.dynamicTakeover || !login.running || login.seen {
				t.Fatalf("expected a silent step after takeover, got takeover=%v running=%v output=%v", login.dynamicTakeover, login.running, login.seen)
			}

			var canvas gfx.Canvas
			state.requestLoginCommandFrames(&canvas)
			delay, scheduled := canvas.NextFrame()
			if !scheduled || delay != loginCommandExecTimeout {
				t.Fatalf("silent step scheduled a frame at %v (%v), want %v", delay, scheduled, loginCommandExecTimeout)
			}
			*now += delay
			state.Wake()

			if session.term.initializing() {
				t.Fatal("silent step still initializing after its deadline")
			}
			if got := session.LoginCommandAborted() != ""; got != tc.wantAbort {
				t.Fatalf("abort reported = %v, want %v", got, tc.wantAbort)
			}
			if got := shell.typed(); got != sent {
				t.Fatalf("typed %q after deadline, want %q", got, sent)
			}
		})
	}
}

func TestMultilineLoginCommandDynamicTakeoverDoesNotSendNextStepIntoREPL(t *testing.T) {
	t.Run("second step opens python REPL", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\npython3\necho should-not-run")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()

		want := "s 10.8.1.2\rpython3\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}
		if !session.term.login.dynamicTakeover {
			t.Fatal("expected dynamicTakeover=true after dynamic takeover")
		}

		// Second step enters Python REPL; neither quiet nor grace may advance step 3.
		shell.say("python3\r\nPython 3.12.0\r\n>>> ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("typed step 3 into python REPL after quiet delay: %q", got)
		}
		*now += loginCommandGrace
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("typed step 3 into python REPL after grace delay: %q", got)
		}
		if !session.term.login.running {
			t.Fatal("step 2 must stay running while waiting at python REPL")
		}

		// Timeout aborts remaining commands safely without typing into the REPL.
		*now += loginCommandExecTimeout
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("typed step 3 into python REPL on timeout: %q", got)
		}
		if aborted := session.LoginCommandAborted(); aborted == "" {
			t.Fatal("expected timeout abort when REPL never returned to a shell prompt")
		}
	})

	t.Run("wait-only send gate rejects REPL prompt", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\npython3\necho should-not-run")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()

		want := "s 10.8.1.2\rpython3\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}

		// Even if step 2 already completed, the wait-only send gate must refuse >>>.
		session.term.login.running = false
		shell.say("python3\r\n>>> ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("wait-only send gate typed step 3 into REPL: %q", got)
		}
		*now += loginCommandExecTimeout
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("wait-only send gate typed step 3 into REPL on timeout: %q", got)
		}
		if aborted := session.LoginCommandAborted(); aborted == "" {
			t.Fatal("expected timeout abort on wait-only send gate stuck at REPL")
		}
	})

	t.Run("resumes when REPL exits back to shell prompt", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\npython3\necho after-repl")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()

		shell.say("python3\r\n>>> ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()
		if got := shell.typed(); got != "s 10.8.1.2\rpython3\r" {
			t.Fatalf("typed step 3 into python REPL: %q", got)
		}

		// Once the user exits the REPL back to the remote shell prompt, step 3 proceeds.
		shell.say("exit()\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()
		want := "s 10.8.1.2\rpython3\recho after-repl\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 3 did not resume after leaving REPL: got %q, want %q", got, want)
		}
	})

	t.Run("no-echo command updating title does not reuse previous prompt", func(t *testing.T) {
		state, shell, now := loginCommandTestSession(t, "s 10.8.1.2\nnoecho-cmd\necho should-wait")
		session := &state.sessions[0]
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandGrace
		state.Wake()

		want := "s 10.8.1.2\rnoecho-cmd\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}

		// Step 2 only updates the window title while the previous prompt stays on screen.
		shell.say("\x1b]0;running noecho-cmd\x07")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("advanced on title update with previous prompt still on screen: %q", got)
		}
		*now += loginCommandGrace
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("advanced after grace on unchanged cursor stamp: %q", got)
		}

		// Once the command actually prints a new prompt line, step 3 proceeds.
		shell.say("\r\n[root@target ~]# ")
		state.Wake()
		*now += loginCommandQuiet
		state.Wake()
		want += "echo should-wait\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 3 did not run after new prompt appeared: got %q, want %q", got, want)
		}
	})

	t.Run("running python REPL before workspace command times out cleanly", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		session.host.LoginCommand = "s 10.8.1.2\npython3"
		session.workspaceCommand = WorkspaceCommand{Command: "cd /opt/app"}
		session.term.integrated = true
		session.term.commandReporting = true
		session.term.armInitialization(state, session)
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		now += loginCommandGrace
		state.Wake()

		want := "s 10.8.1.2\rpython3\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}
		if !session.term.login.running || !session.term.login.isWorkspaceStep {
			t.Fatalf("expected running login step followed by workspace step, got running=%v isWorkspaceStep=%v",
				session.term.login.running, session.term.login.isWorkspaceStep)
		}

		shell.say("python3\r\nPython 3.12.0\r\n>>> ")
		state.Wake()
		now += loginCommandQuiet
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("typed workspace command into python REPL: %q", got)
		}

		now += loginCommandExecTimeout
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("typed workspace command into python REPL on timeout: %q", got)
		}
		if session.term.initializing() {
			t.Fatal("session stayed in initialization past loginCommandExecTimeout with queued workspace command")
		}
		if aborted := session.LoginCommandAborted(); aborted == "" {
			t.Fatal("expected timeout abort when running login step stopped at REPL before workspace command")
		}
	})

	t.Run("configured LoginPrompt ignores title update on previous prompt", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		session.host.LoginCommand = "s 10.8.1.2\nnoecho-cmd\necho should-wait"
		session.host.LoginPrompt = `target:.*#`
		session.term.integrated = true
		session.term.commandReporting = true
		session.term.armInitialization(state, session)
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\ntarget:~# ")
		state.Wake()
		now += loginCommandGrace
		state.Wake()

		want := "s 10.8.1.2\rnoecho-cmd\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}
		if !session.term.login.dynamicTakeover {
			t.Fatal("expected dynamicTakeover=true after configured LoginPrompt takeover")
		}

		// No-echo step updates only the window title while target:~# stays on screen.
		shell.say("\x1b]0;running noecho-cmd\x07")
		state.Wake()
		now += loginCommandQuiet
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("configured LoginPrompt advanced on title update with old prompt: %q", got)
		}
		now += loginCommandGrace
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("configured LoginPrompt advanced after grace on unchanged cursor stamp: %q", got)
		}

		// Once the step prints a fresh matching prompt line, step 3 proceeds.
		shell.say("\r\ntarget:~# ")
		state.Wake()
		now += loginCommandQuiet
		state.Wake()
		want += "echo should-wait\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 3 did not run after new configured prompt appeared: got %q, want %q", got, want)
		}
	})

	t.Run("alternate screen before queued workspace command aborts cleanly", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		session.host.LoginCommand = "s 10.8.1.2\nless /etc/hosts"
		session.workspaceCommand = WorkspaceCommand{Command: "cd /opt/app"}
		session.term.integrated = true
		session.term.commandReporting = true
		session.term.armInitialization(state, session)
		token := session.term.folderToken

		promptMark(shell, token, "A")
		shell.say("[ops@jump ~]$ ")
		promptMark(shell, token, "B")
		state.Wake()

		promptMark(shell, token, "C")
		shell.say("s 10.8.1.2\r\n[root@target ~]# ")
		state.Wake()
		now += loginCommandGrace
		state.Wake()

		want := "s 10.8.1.2\rless /etc/hosts\r"
		if got := shell.typed(); got != want {
			t.Fatalf("step 2 typed %q, want %q", got, want)
		}
		if !session.term.login.running || !session.term.login.isWorkspaceStep {
			t.Fatalf("expected running login step followed by workspace step, got running=%v isWorkspaceStep=%v",
				session.term.login.running, session.term.login.isWorkspaceStep)
		}

		shell.say("\x1b[?1049h127.0.0.1 localhost")
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("typed workspace command into alternate screen: %q", got)
		}
		if session.term.initializing() {
			t.Fatal("session stayed in initialization after alternate screen with queued workspace command")
		}
		if aborted := session.LoginCommandAborted(); aborted == "" {
			t.Fatal("expected abnormal prompt abort when running login step entered alternate screen before workspace command")
		}
	})
}
