package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/text"

	"motty/internal/sshconn"
)

// A shell that drops and is reopened is a new shell: its login command asks for
// the host's login command password again, and Motty has to answer it again even
// though the prompt is the same line the old shell showed.
func TestSavedLoginCommandPasswordIsSentAgainAfterReconnect(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	state.hosts[0].LoginCommand = "su"
	host := state.hosts[0]
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(hostLoginPasswordName(host), "rootpw"); err != nil {
		t.Fatal(err)
	}

	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	first := connection.shell(t)
	answerLoginCommandPassword(t, state, first, &now, 0)

	disconnectEstablished(connection, state)
	now += time.Second
	state.Wake()
	if len(world.conns) != 2 {
		t.Fatalf("reconnect dialed %d connections, want 2", len(world.conns))
	}
	retry := world.conns[1]
	retry.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	second := retry.shell(t)
	if second == first {
		t.Fatal("reconnect reused the old shell")
	}
	answerLoginCommandPassword(t, state, second, &now, 1)
}

func answerLoginCommandPassword(t *testing.T, state *State, shell *fakeShell, now *time.Duration, shellIndex int) {
	t.Helper()
	shell.say("deploy@prod:~$ ")
	state.Wake()
	// The test connection has no shell integration prober, so the shell keeps
	// the grace period an integration that never reports is given.
	*now += loginCommandGrace + 100*time.Millisecond
	state.Wake()
	if got := shell.typed(); !strings.Contains(got, "su\r") {
		t.Fatalf("shell %d input = %q, want the login command line", shellIndex, got)
	}
	shell.say("su\r\nPassword: ")
	state.Wake()
	*now += 200 * time.Millisecond
	state.Wake()
	if got := shell.typed(); !strings.Contains(got, "rootpw\r") {
		t.Fatalf("shell %d input = %q, want the login command password", shellIndex, got)
	}
}

// Exercise the host editor and the terminal together. In particular the secret
// must never be a pending command, even when a gateway skips the password.
func TestLoginPasswordAtBastion(t *testing.T) {
	for _, tc := range []struct {
		name, commands string
		prompts        []string
		after          string
		want           string
	}{
		{"account only", "alice", []string{"Username: "}, "Password: ", "alice\rsecret\r"},
		{"nested menus", "prod\nssh\nops\nA\n4\n7\nroot", []string{"Opt> ", "Select asset: ", "Choice: ", "1:abc\r\nuser@gateway:> ", "请选择：", "[Host]> ", "Server login: "}, "密码：", "prod\rssh\rops\rA\r4\r7\rroot\rsecret\r"},
		{"no password", "prod\nalice", []string{"Opt> ", "login: "}, "alice@prod:~$ ", "prod\ralice\r"},
		{"device shell", "alice", []string{"Логин: "}, "[INFO] Welcome\r\nSwitch>", "alice\r"},
		{"target shell", "alice", []string{"Имя пользователя: "}, "admin@prod:~>", "alice\r"},
		{"early password", "prod\nalice", []string{"Opt> "}, "Password: ", "prod\r"},
		{"second factor", "alice", []string{"Login: "}, "2nd Password: ", "alice\r"},
		{"failed", "alice", []string{"Login: "}, "Permission denied\r\nPassword: ", "alice\r"},
		{"early shell", "alice", []string{"login: "}, "/ # \r\nPassword: ", "alice\r"},
		{"ordinary shell", "prod", nil, "user@host:~$ ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, world := otpState(t)
			now := 10 * time.Second
			state.options.Now = func() time.Duration { return now }
			editProduction(t, state)
			state.editor.loginCommand.Insert(tc.commands)
			if !state.editor.loginPasswordShown() {
				t.Fatal("no separate password field")
			}
			state.editor.loginPassword.Insert("secret")
			h := saveLoginHost(t, state)
			if h.LoginCommand != tc.commands {
				t.Fatalf("commands changed: %q", h.LoginCommand)
			}
			state.credentials = []credential{{ID: "other", Name: "Other", User: "alice"}}
			conn := connect(t, state, world)
			conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.Wake()
			sh := conn.shell(t)
			show := func(line string) {
				t.Helper()
				sh.say("\r\n" + line)
				for range 7 {
					state.Wake()
					if len(state.autofillRules.pick.candidates) != 0 || state.modal != modalNone {
						t.Fatal("login interrupted by a picker or confirmation")
					}
					now += 200 * time.Millisecond
				}
			}
			for _, prompt := range tc.prompts {
				show(prompt)
			}
			show(tc.after)
			if strings.HasSuffix(tc.after, ">") && state.status != state.expectText().done {
				t.Fatal("did not complete a passwordless device login", state.status)
			}
			if sh.typed() != tc.want {
				t.Fatalf("unexpected input %q", sh.typed())
			}
			show("Password: ")
			show("alice@prod:~$ ")
			if sh.typed() != tc.want {
				t.Fatalf("unexpected extra input %q", sh.typed())
			}
		})
	}
}

func TestLoginPasswordMoveLastLine(t *testing.T) {
	state, _ := otpState(t)
	state.hosts[0].LoginCommand = "prod\n2\nroot\n# synthetic secret\n"
	editProduction(t, state)
	state.Click(hitMoveLoginPassword)
	if state.editor.loginCommand.String() != "prod\n2\nroot" || state.editor.loginPassword.String() != "# synthetic secret" {
		t.Fatal("only the last line should move to the password field")
	}
	h := saveLoginHost(t, state)
	value, result := state.vaultSecret(hostLoginPasswordName(h))
	if h.LoginCommand != "prod\n2\nroot" || result != vaultFound || value != "# synthetic secret" || h.loginSteps.Command == "" {
		t.Fatal("did not save the commands and password separately")
	}
	state.openEditHostID(h.ID)
	state.editor.label.Insert("2")
	if saveLoginHost(t, state).loginSteps.Command != h.loginSteps.Command {
		t.Fatal("renaming the host lost menu automation")
	}
	state.openEditHostID(h.ID)
	for _, cmd := range []string{"", "su"} {
		state.editor.loginCommand = *text.NewEditor(cmd)
		state.Click(hitDialogSubmit)
		if state.dialogError != state.messages.Tools.LoginPasswordPurpose {
			t.Fatal("saved target password must not silently become a privilege password")
		}
	}
}

func TestLoginPasswordPrefilledPrivilegeSecret(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	state.editor.loginCommand.Insert("su")
	state.editor.loginPassword.Insert("privilege")
	h := saveLoginHost(t, state)
	state.openEditHostID(h.ID)
	state.editor.loginCommand = *text.NewEditor("pwd")
	if !state.editor.loginPasswordSaved || saveLoginHost(t, state).loginSteps.Command != "" {
		t.Fatal("a prefilled su password must not enable bastion login")
	}
}

func TestLoginPasswordLegacyTailAfterWrappedAccountPrompt(t *testing.T) {
	state, world := otpState(t)
	now := 10 * time.Second
	state.options.Now = func() time.Duration { return now }
	state.hosts[0].LoginCommand = "alice\nlegacy-secret"
	conn := connect(t, state, world)
	conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	sh := conn.shell(t)
	cols, _ := state.sessions[0].term.screen.Size()
	sh.say(strings.Repeat("x", cols-3) + " login: ")
	state.Wake()
	now += loginCommandGrace + time.Second
	state.Wake()
	sh.say("alice\r\nalice@prod:~$ ")
	state.Wake()
	now += loginCommandGrace + time.Second
	state.Wake()
	if sh.typed() != "alice\r" {
		t.Fatal("passwordless login must discard pending lines after an account prompt")
	}
}

func TestLoginPasswordMigrationSkipsShellCommands(t *testing.T) {
	var editor hostEditor
	for _, lines := range []string{"su - root\npwd", "cd /app\n./start.sh", "pwd\nls", "1\nenable\nshow config"} {
		editor.load(Host{Protocol: protocolSSH, LoginCommand: lines})
		if _, _, ok := editor.splitLoginPassword(); ok {
			t.Fatalf("offered to migrate shell commands %q", lines)
		}
	}
}

func TestLoginPasswordCustomMenuDoesNotAnswerOTP(t *testing.T) {
	e := expectRun{commands: true, prompt: compileLoginPrompt(`[:>]$`), plan: expectPlan{Steps: []expectStep{{Reply: "1"}, {}}}}
	for _, line := range []string{"Select verification method:", "Enter asset code:"} {
		if ok, stop := e.checkPrompt(line); !ok || stop {
			t.Fatalf("did not recognize %q", line)
		}
	}
	for _, line := range []string{"Verification code:", "OTP:", "Password:"} {
		if ok, stop := e.checkPrompt(line); ok || !stop {
			t.Fatalf("would answer %q with a menu choice", line)
		}
	}
}

func TestLoginPasswordMenuApprovalInHostEditor(t *testing.T) {
	for _, edit := range []string{"address", "account"} {
		t.Run(edit, func(t *testing.T) {
			state, world := otpState(t)
			var now time.Duration
			state.options.Now = func() time.Duration { return now }
			editProduction(t, state)
			state.editor.loginCommand.Insert("alice")
			state.editor.loginPassword.Insert("target")
			h := saveLoginHost(t, state)
			state.openEditHostID(h.ID)
			if edit == "address" {
				state.editor.address = *text.NewEditor("other.example.com")
			} else {
				state.editor.user.Insert("2")
			}
			updated := saveLoginHost(t, state)
			if updated.loginSteps.Command != pausedMenu {
				t.Fatal("saving the host authorized the prefilled password for a new destination")
			}
			conn := connect(t, state, world)
			conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.Wake()
			shell := conn.shell(t)
			for _, prompt := range []string{"Login: ", "Password: "} {
				shell.say("\r\n" + prompt)
				state.Wake()
				now += loginCommandGrace + time.Second
				state.Wake()
			}
			if shell.typed() != "" {
				t.Fatal("sent login input after changing the destination")
			}
		})
	}
}

func TestLoginPasswordMenuApprovalAfterEdits(t *testing.T) {
	state, _ := otpState(t)
	editProduction(t, state)
	state.editor.loginCommand.Insert("prod\nalice")
	state.editor.loginPassword.Insert("target")
	h := saveLoginHost(t, state)
	updated := h
	updated.Port++
	updated = state.replaceHost(0, h, updated)
	if updated.loginSteps.Command != pausedMenu || state.armMenuCommands(updated) != nil || updated.relayPrelude() != "" {
		t.Fatal("changed endpoint did not pause the menu")
	}
	state.openEditHostID(updated.ID)
	state.editor.label.Insert("2")
	h = saveLoginHost(t, state)
	if h.loginSteps.Command != pausedMenu {
		t.Fatal("saving an unrelated edit resumed a paused menu")
	}
	state.openEditHostID(h.ID)
	password := &state.editor.loginPassword
	if password.String() != "target" {
		t.Fatal("pausing lost the saved password")
	}
	password.SetSelection(text.Range{End: password.RuneCount()})
	typeInto(state, hitDialogLoginPassword, "target")
	h = saveLoginHost(t, state)
	if state.armMenuCommands(h) == nil {
		t.Fatal("re-entering the password did not resume login")
	}
	state.secrets.vault = nil
	state.openEditHostID(h.ID)
	state.editor.loginPrompt.Insert(">$")
	state.Click(hitDialogSubmit)
	if state.dialogError != state.expectText().unreadable || state.hosts[0].LoginPrompt != "" {
		t.Fatal("changed the login pattern without access to the saved password")
	}
}

func TestLoginPasswordLegacyTailKeepsWorkspaceStep(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := &state.sessions[0]
	s.host.LoginCommand = "alice\nlegacy-secret"
	s.workspaceCommand = WorkspaceCommand{Command: "pwd"}
	s.term.armInitialization(state, s)
	s.term.commandReporting = true
	token := s.term.folderToken
	promptMark(shell, token, "A")
	shell.say("Логин: ")
	promptMark(shell, token, "B")
	state.Wake()
	promptMark(shell, token, "C")
	shell.say("\r\n")
	promptMark(shell, token, "D;0")
	promptMark(shell, token, "A")
	shell.say("alice@prod:~$ ")
	promptMark(shell, token, "B")
	state.Wake()
	if shell.typed() != "alice\rpwd\r" {
		t.Fatalf("unexpected input %q", shell.typed())
	}
}
