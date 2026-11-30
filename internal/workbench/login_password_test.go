package workbench

import (
	"strings"
	"testing"
	"time"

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

func TestTheHostFormOffersTheLoginCommandPasswordForAnSuLineOrASavedOne(t *testing.T) {
	editor := &hostEditor{protocol: protocolSSH}
	if editor.loginPasswordShown() {
		t.Fatal("offered with no login command")
	}
	for _, command := range []string{"cd /srv\n# su - root", "sudo -i", "sum", "mysql -p"} {
		editor.loginCommand = text.Editor{}
		editor.loginCommand.Insert(command)
		if editor.loginPasswordShown() {
			t.Fatalf("offered for %q", command)
		}
	}
	for _, command := range []string{"su - root", "cd /srv\n  su", "command su -c id", "builtin su root"} {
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
