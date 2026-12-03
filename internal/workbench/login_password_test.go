package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/autofill"
)

// loginPasswordSession connects a host whose login command runs su, with the
// login command password saved for it.
func loginPasswordSession(t *testing.T, secret string) (*State, *fakeShell, *time.Duration) {
	t.Helper()
	state, shell, now := loginCommandSession(t, "su - root\nid -un")
	if secret != "" {
		if err := state.secrets.vault.Set(hostLoginPasswordName(state.sessions[0].host), secret); err != nil {
			t.Fatal(err)
		}
	}
	token := state.sessions[0].term.folderToken
	shell.say("\x1b]133;A;motty=" + token + "\x07$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	if shell.typed() != "su - root\r" {
		t.Fatalf("login command not typed: %q", shell.typed())
	}
	return state, shell, now
}

func pause(state *State, now *time.Duration) {
	*now += 2 * autofill.Pause
	state.Wake()
}

func TestTheLoginCommandPasswordAnswersSusPromptOnceAndSkipsTheList(t *testing.T) {
	state, shell, now := loginPasswordSession(t, "rootpw")

	shell.say("su - root\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); got != "su - root\rrootpw\r" {
		t.Fatalf("typed %q", got)
	}
	if state.modal != modalNone || state.autofillRules.pick.open {
		t.Fatal("the saved passwords list opened over a prompt that was answered")
	}

	// A refused answer brings the prompt back: it must not be sent again.
	shell.say("\r\nsu: Authentication failure\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); strings.Count(got, "rootpw") != 1 {
		t.Fatalf("the password was sent more than once: %q", got)
	}
}

func TestTheLoginCommandPasswordOnlyAnswersSusPromptWithinTheCommandWindow(t *testing.T) {
	state, shell, now := loginPasswordSession(t, "rootpw")

	// sudo names an account whose password is not this one.
	shell.say("[sudo] password for tester: ")
	state.Wake()
	pause(state, now)
	if strings.Contains(shell.typed(), "rootpw") {
		t.Fatalf("answered a sudo prompt: %q", shell.typed())
	}

	// Long after the command, a program that asks for a password is the
	// person's to answer.
	*now += loginPasswordWindow + time.Second
	shell.say("\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if strings.Contains(shell.typed(), "rootpw") {
		t.Fatalf("answered a prompt after the login command's window: %q", shell.typed())
	}
}

func TestWithoutASavedLoginCommandPasswordTheSuPromptIsLeftToThePerson(t *testing.T) {
	state, shell, now := loginPasswordSession(t, "")
	shell.say("Password: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); got != "su - root\r" {
		t.Fatalf("typed %q with nothing saved", got)
	}
}

// enableSession connects a host whose login command runs enable, like a
// network device's CLI that reports no shell integration, with the enable
// password saved for it.
func enableSession(t *testing.T, secret string) (*State, *fakeShell, *time.Duration) {
	t.Helper()
	state, shell, now := loginCommandSession(t, "enable\nterminal length 0")
	if secret != "" {
		if err := state.secrets.vault.Set(hostLoginPasswordName(state.sessions[0].host), secret); err != nil {
			t.Fatal(err)
		}
	}
	shell.say("\r\nfw> ")
	state.Wake()
	*now += state.loginQuiet(&state.sessions[0])
	state.Wake()
	if got := shell.typed(); got != "enable\r" {
		t.Fatalf("login command not typed: %q", got)
	}
	return state, shell, now
}

func TestTheLoginCommandPasswordAnswersEnablesPromptWithoutOpeningTheList(t *testing.T) {
	state, shell, now := enableSession(t, "enablepw")

	shell.say("enable\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); got != "enable\renablepw\r" {
		t.Fatalf("typed %q", got)
	}
	if state.modal != modalNone || state.autofillRules.pick.open {
		t.Fatal("the saved passwords list opened over enable's prompt instead of the saved enable password")
	}

	// The privileged prompt ends the step; the next line runs in it.
	shell.say("\r\nfw# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "enable\renablepw\rterminal length 0\r" {
		t.Fatalf("typed %q", got)
	}
	session := &state.sessions[0]
	if session.LoginCommandAborted() != "" || len(session.LoginCommandResults()) != 1 {
		t.Fatalf("aborted %q, results %+v", session.LoginCommandAborted(), session.LoginCommandResults())
	}
}

func TestWithoutASavedEnablePasswordThePromptIsLeftToThePerson(t *testing.T) {
	state, shell, now := enableSession(t, "")
	shell.say("enable\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); got != "enable\r" {
		t.Fatalf("typed %q with nothing saved", got)
	}
}

func TestTheHostFormKeepsTheLoginCommandPasswordInTheVaultAndShowsItAgain(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitAddHost)
	typeInto(state, hitDialogLabel, "Edge")
	typeInto(state, hitDialogAddress, "edge.example.com")
	typeInto(state, hitDialogUser, "ops")
	typeInto(state, hitDialogLoginCommand, "su - root")
	typeInto(state, hitDialogLoginPassword, "rootpw")
	state.Click(hitDialogSubmit)
	if state.modal == modalNewHost {
		t.Fatalf("form refused: %q", state.dialogError)
	}
	added := state.hosts[len(state.hosts)-1]
	value, found, err := state.secrets.vault.Get(hostLoginPasswordName(added))
	if err != nil || !found || value != "rootpw" {
		t.Fatalf("vault holds %q, %v, %v", value, found, err)
	}
	if strings.Contains(readFile(t, options.StatePath), "rootpw") {
		t.Fatal("the password reached the state file")
	}

	state.openEditHostID(added.ID)
	if got := state.editor.value(fieldLoginPassword); got != "rootpw" || !state.editor.loginPasswordSaved {
		t.Fatalf("edit shows %q (saved %v)", got, state.editor.loginPasswordSaved)
	}
	// Emptying the field takes the saved password away.
	state.editor.loginPassword = text.Editor{}
	state.Click(hitDialogSubmit)
	if state.modal == modalNewHost {
		t.Fatalf("form refused: %q", state.dialogError)
	}
	if _, found, _ := state.secrets.vault.Get(hostLoginPasswordName(added)); found {
		t.Fatal("an emptied field left the password behind")
	}
}

func TestOnlyAnSuLineOpensTheWindowForTheLoginCommandPassword(t *testing.T) {
	state, shell, now := loginCommandSession(t, "mysql -p")
	if err := state.secrets.vault.Set(hostLoginPasswordName(state.sessions[0].host), "rootpw"); err != nil {
		t.Fatal(err)
	}
	token := state.sessions[0].term.folderToken
	shell.say("\x1b]133;A;motty=" + token + "\x07$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	shell.say("mysql -p\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if strings.Contains(shell.typed(), "rootpw") {
		t.Fatalf("a database prompt got the su password: %q", shell.typed())
	}
}

func TestTheHostFormOffersTheLoginCommandPasswordForACommandThatAsksForOneOrASavedOne(t *testing.T) {
	editor := &hostEditor{protocol: protocolSSH}
	if editor.loginPasswordShown() {
		t.Fatal("offered with no login command")
	}
	for _, command := range []string{"cd /srv\n# su - root", "sudo -i", "sum", "mysql -p", "enabler", "enable_secret"} {
		editor.loginCommand = text.Editor{}
		editor.loginCommand.Insert(command)
		if editor.loginPasswordShown() {
			t.Fatalf("offered for %q", command)
		}
	}
	for _, command := range []string{"su - root", "cd /srv\n  su", "command su -c id", "builtin su root", "enable", "enable 15", "cd /tmp\nsuper 3"} {
		editor.loginCommand = text.Editor{}
		editor.loginCommand.Insert(command)
		if !editor.loginPasswordShown() {
			t.Fatalf("not offered for %q", command)
		}
	}
	editor.loginCommand = text.Editor{}
	editor.loginPasswordSaved = true
	if !editor.loginPasswordShown() {
		t.Fatal("a saved password was hidden, so it could not be taken away")
	}
}

func TestMultilineLoginCommandContinuesAfterSuSwitchesToUnintegratedShell(t *testing.T) {
	state, shell, now := loginCommandSession(t, "su - root\nls -l /root\nwhoami")
	if err := state.secrets.vault.Set(hostLoginPasswordName(state.sessions[0].host), "rootpw"); err != nil {
		t.Fatal(err)
	}
	token := state.sessions[0].term.folderToken

	// Initial ordinary user shell reports OSC 133 shell integration.
	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07[ops@edge ~]$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	if got := shell.typed(); got != "su - root\r" {
		t.Fatalf("step 1 typed %q, want %q", got, "su - root\r")
	}

	// Ordinary user shell starts su - root and prompts for the root password.
	shell.say("\x1b]133;C;motty=" + token + "\x07su - root\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); got != "su - root\rrootpw\r" {
		t.Fatalf("after password prompt typed %q", got)
	}

	// su - root enters a fresh root login shell without OSC 133 hooks.
	shell.say("\r\nLast login: Wed Dec  2 12:00:00 2026\r\n[root@edge ~]# ")
	state.Wake()
	var canvas gfx.Canvas
	state.requestLoginCommandFrames(&canvas)
	if delay, ok := canvas.NextFrame(); !ok || delay <= 0 || delay > loginCommandQuiet {
		t.Fatalf("expected quiet frame request after root prompt, got delay=%v ok=%v", delay, ok)
	}
	*now += loginCommandQuiet
	state.Wake()
	wantAfterStep2 := "su - root\rrootpw\rls -l /root\r"
	if got := shell.typed(); got != wantAfterStep2 {
		t.Fatalf("step 2 not executed after su - root: typed %q, want %q", got, wantAfterStep2)
	}

	// Step 2 completes in the unintegrated root shell -> step 3 must also run.
	shell.say("ls -l /root\r\ntotal 0\r\n[root@edge ~]# ")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	wantAfterStep3 := wantAfterStep2 + "whoami\r"
	if got := shell.typed(); got != wantAfterStep3 {
		t.Fatalf("step 3 not executed in root shell: typed %q, want %q", got, wantAfterStep3)
	}
}

func TestMultilineLoginCommandWaitsPastSuEchoAndAuthDelayAndStopsOnAuthFailure(t *testing.T) {
	state, shell, now := loginCommandSession(t, "su - root\nls -l /root")
	session := &state.sessions[0]
	if err := state.secrets.vault.Set(hostLoginPasswordName(session.host), "wrongpw"); err != nil {
		t.Fatal(err)
	}
	token := session.term.folderToken

	shell.say("\x1b]133;C;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07[ops@edge ~]$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	if got := shell.typed(); got != "su - root\r" {
		t.Fatalf("step 1 typed %q", got)
	}

	// Slow echo of the su line before newline/Password prompt must not advance step 2.
	shell.say("\x1b]133;C;motty=" + token + "\x07su - root")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "su - root\r" {
		t.Fatalf("advanced on echoed su command: %q", got)
	}

	// Password prompt arrives and the saved password is sent.
	shell.say("\r\nPassword: ")
	state.Wake()
	pause(state, now)
	if got := shell.typed(); got != "su - root\rwrongpw\r" {
		t.Fatalf("password not sent: %q", got)
	}

	// While PAM authenticates silently after password submission, step 2 must wait.
	*now += loginCommandQuiet * 2
	state.Wake()
	if got := shell.typed(); got != "su - root\rwrongpw\r" {
		t.Fatalf("advanced during silent PAM delay: %q", got)
	}

	// Authentication fails and control returns to the ordinary user shell with exit code 1.
	shell.say("\r\nsu: Authentication failure\r\n\x1b]133;D;1;motty=" + token + "\x07\x1b]133;A;motty=" + token + "\x07[ops@edge ~]$ \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	*now += loginCommandQuiet
	state.Wake()
	if got := shell.typed(); got != "su - root\rwrongpw\r" {
		t.Fatalf("executed step 2 after su authentication failure: %q", got)
	}
	results := session.LoginCommandResults()
	if len(results) != 1 || results[0].Success || results[0].ExitCode != 1 {
		t.Fatalf("unexpected results after auth failure: %+v", results)
	}
}

func TestSwitchesInteractiveShellClassification(t *testing.T) {
	for _, cmd := range []string{"su", "su -", "su - root", "command su - root", "builtin su root", "sudo -i", "sudo -s", "sudo --login", "sudo -u root -i", "sudo -u root su -", "sudo -is", "sudo -u root -s", "sudo -i -u root"} {
		if !switchesInteractiveShell(cmd) {
			t.Fatalf("switchesInteractiveShell(%q) = false, want true", cmd)
		}
	}
	for _, cmd := range []string{"su -c id", "su - root -c 'ls /root'", "su --command=whoami", "sudo ls -la", "sudo -u root su -c id", "sudo -i ls", "sudo -s id -u", "sudo --login whoami", "sudo -usam ls", "sudo -i -- ls", "cd /srv", "echo su"} {
		if switchesInteractiveShell(cmd) {
			t.Fatalf("switchesInteractiveShell(%q) = true, want false", cmd)
		}
	}
}
