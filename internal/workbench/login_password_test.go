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
	editProduction(t, state)
	state.editor.loginCommand.Insert("prod\nroot\n# synthetic secret\n")
	state.Click(hitMoveLoginPassword)
	if state.editor.loginCommand.String() != "prod\nroot" || state.editor.loginPassword.String() != "# synthetic secret" {
		t.Fatal("only the last line should move to the password field")
	}
	h := saveLoginHost(t, state)
	value, result := state.vaultSecret(hostLoginPasswordName(h))
	if h.LoginCommand != "prod\nroot" || result != vaultFound || value != "# synthetic secret" || h.loginSteps.Command == "" {
		t.Fatal("did not save the commands and password separately")
	}
	state.openEditHostID(h.ID)
	if saveLoginHost(t, state).loginSteps.Command != h.loginSteps.Command {
		t.Fatal("reopening the host lost menu automation")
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
