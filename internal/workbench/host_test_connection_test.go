package workbench

import (
	"errors"
	"strings"
	"testing"

	"motty/internal/sshconn"
)

// openTestableHostForm opens the New Host form with an address, an account and a
// password typed in, as a user about to press Test Connection.
func openTestableHostForm(t *testing.T, password string) (*State, *world) {
	t.Helper()
	known, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "new.example.com")
	typeInto(state, hitDialogUser, "ops")
	if password != "" {
		typeInto(state, hitDialogPassword, password)
	}
	return state, known
}

func passwordPrompt(attempt int) func(*sshconn.Status) {
	return func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = attempt
		status.Questions = []sshconn.Question{{Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "new.example.com", Port: 22, User: "ops"}
	}
}

func TestHostTestVerifiesTheTypedLoginWithoutSavingTheHost(t *testing.T) {
	state, known := openTestableHostForm(t, "hunter2")
	hosts := len(state.hosts)

	state.Click(hitDialogTest)
	if len(known.conns) != 1 || known.configs[0].Host != "new.example.com" || known.configs[0].User != "ops" {
		t.Fatalf("test dialed %+v", known.configs)
	}
	conn := known.conns[0]
	conn.set(passwordPrompt(1))
	state.Wake()
	if len(conn.passwords) != 1 || conn.passwords[0] != "hunter2" {
		t.Fatalf("the typed password was not offered: %q", conn.passwords)
	}

	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-OpenSSH_9.6"
	})
	state.Wake()
	if state.hostTest.outcome != hostTestConnected || !strings.Contains(state.hostTest.message, "OpenSSH_9.6") {
		t.Fatalf("outcome = %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if conn.canceled == 0 {
		t.Fatal("the test left its connection open")
	}
	if len(state.hosts) != hosts || state.modal != modalNewHost {
		t.Fatalf("testing saved or closed the form: hosts=%d modal=%v", len(state.hosts), state.modal)
	}
	if _, texts := paintedTexts(state); !contains(texts, "Connected") {
		t.Fatalf("the result was not painted: %q", texts)
	}
}

func TestHostTestNeverTrustsAnUnknownHostKeyOrSendsItTheLogin(t *testing.T) {
	state, known := openTestableHostForm(t, "hunter2")
	state.Click(hitDialogTest)
	conn := known.conns[0]
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseHostKeyPrompt
		status.HostKey = testHostKey
	})
	state.Wake()

	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestHostKey {
		t.Fatalf("outcome = %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if len(conn.trusted) != 0 || len(conn.passwords) != 0 || len(conn.answers) != 0 {
		t.Fatalf("an unverified server was given trust or credentials: trusted=%v answers=%v", conn.trusted, conn.answers)
	}
}

func TestHostTestReportsARefusedPasswordAndNeverRetriesIt(t *testing.T) {
	state, known := openTestableHostForm(t, "hunter2")
	state.Click(hitDialogTest)
	conn := known.conns[0]
	conn.set(passwordPrompt(1))
	state.Wake()
	conn.set(passwordPrompt(2))
	state.Wake()

	if state.hostTest.outcome != hostTestFailed || state.hostTest.message != state.messages.ConnAuthFailed {
		t.Fatalf("outcome = %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if len(conn.passwords) != 1 {
		t.Fatalf("the refused password was sent again: %q", conn.passwords)
	}
}

func TestHostTestBlamesTheAgentWhenItSuppliedNoKey(t *testing.T) {
	state, known := openTestableHostForm(t, "")
	state.Click(hitDialogTest)
	known.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = sshconn.ErrAuthFailed
		status.AgentErr = errors.New("no ssh-agent is running")
	})
	state.Wake()

	if state.hostTest.outcome != hostTestFailed || state.hostTest.message != state.messages.ConnAgentNoKey {
		t.Fatalf("outcome = %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	// The hint wraps, so only its first sentence is painted whole.
	headline, _, _ := strings.Cut(state.messages.ConnAgentNoKey, ". ")
	if _, texts := paintedTexts(state); !contains(texts, headline) {
		t.Fatalf("the agent, not the server, was not blamed: %q", texts)
	}
}

// The connection page names the agent too, so the card and the terminal do not
// disagree about why the login failed.
func TestConnectionPageBlamesTheAgentWhenItSuppliedNoKey(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	session := &Session{err: sshconn.ErrAuthFailed, agentErr: errors.New("the ssh-agent holds no keys")}
	if got := state.failureLine(session); got != state.messages.ConnAgentNoKey {
		t.Fatalf("failure line = %q, want the agent", got)
	}
	session.agentErr = nil
	if got := state.failureLine(session); got != state.messages.ConnAuthFailed {
		t.Fatalf("failure line = %q, want the server's refusal", got)
	}
}

func TestHostTestWithoutAPasswordIsUnverifiedNotFailed(t *testing.T) {
	state, known := openTestableHostForm(t, "")
	state.Click(hitDialogTest)
	known.conns[0].set(passwordPrompt(1))
	state.Wake()

	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNoPassword {
		t.Fatalf("outcome = %v %q", state.hostTest.outcome, state.hostTest.message)
	}
}

func TestClosingTheHostFormEndsARunningTest(t *testing.T) {
	state, known := openTestableHostForm(t, "hunter2")
	state.Click(hitDialogTest)
	state.Click(hitDialogCancel)

	if known.conns[0].canceled == 0 || state.hostTest.outcome != hostTestIdle {
		t.Fatalf("a test outlived its form: canceled=%d outcome=%v", known.conns[0].canceled, state.hostTest.outcome)
	}
}

func TestHostTestResultIsHiddenOnceTheFormChanges(t *testing.T) {
	state, known := openTestableHostForm(t, "hunter2")
	state.Click(hitDialogTest)
	known.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = sshconn.ErrAuthFailed
	})
	state.Wake()
	// The result wraps to the dialog's width, so its lines are read together:
	// where the line breaks depends on the platform's font.
	shown := func() bool {
		_, texts := paintedTexts(state)
		return strings.Contains(strings.Join(texts, " "), state.messages.ConnAuthFailed)
	}
	if !shown() {
		_, texts := paintedTexts(state)
		t.Fatalf("the failure was not painted: %q", texts)
	}

	typeInto(state, hitDialogAddress, "x")
	if shown() {
		t.Fatal("a result for the old address is still shown")
	}
}

// A host whose password comes from a saved identity has no password of its own
// in the form. Testing its connection must look where the connection would,
// not report that nothing was entered.
func TestHostTestUsesTheIdentityTheFormNames(t *testing.T) {
	state, known := otpState(t)
	entry := addCredentialWithUser(t, state, "FP-jms", "deploy", "shared-password")
	useCredential(t, state, hostLabeled(t, state, "Production"), entry)
	editProduction(t, state)

	state.Click(hitDialogTest)
	conn := known.conns[len(known.conns)-1]
	conn.set(passwordPrompt(1))
	state.Wake()

	if len(conn.passwords) != 1 || conn.passwords[0] != "shared-password" {
		t.Fatalf("the identity's password was not offered: %q", conn.passwords)
	}
	if state.hostTest.outcome != hostTestRunning {
		t.Fatalf("outcome = %v %q", state.hostTest.outcome, state.hostTest.message)
	}
}

// Editing a host that kept an old standalone password in the vault prefills the
// hidden password field so switching back to "own password" does not lose it.
// Testing the connection while a password identity is selected must offer the
// identity's password, not the hidden standalone one.
func TestHostTestIgnoresHiddenSavedStandalonePasswordWhenUsingIdentity(t *testing.T) {
	state, known := otpState(t)
	prod := hostLabeled(t, state, "Production")
	ownSecret, ok := hostPasswordSecretName(prod)
	if !ok {
		t.Fatal("production host has no password secret name")
	}
	if err := state.secrets.vault.Set(ownSecret, "old-standalone"); err != nil {
		t.Fatalf("seed old standalone password: %v", err)
	}
	entry := addCredentialWithUser(t, state, "FP-jms", "deploy", "shared-password")
	useCredential(t, state, prod, entry)
	editProduction(t, state)
	if got := state.editor.password.String(); got != "old-standalone" {
		t.Fatalf("precondition failed: hidden password field = %q, want old-standalone", got)
	}

	state.Click(hitDialogTest)
	conn := known.conns[len(known.conns)-1]
	conn.set(passwordPrompt(1))
	state.Wake()

	if len(conn.passwords) != 1 || conn.passwords[0] != "shared-password" {
		t.Fatalf("offered %q, want the shared identity password", conn.passwords)
	}
}

// Typing a password in the form and then choosing a password identity must test
// the chosen identity, and must not fall back to the hidden typed password when
// the identity has no secret stored in the vault.
func TestHostTestIgnoresTypedPasswordAfterChoosingIdentity(t *testing.T) {
	state, known := otpState(t)
	entry := addCredential(t, state, "Shared", "shared-password")

	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "new.example.com")
	typeInto(state, hitDialogUser, "ops")
	typeInto(state, hitDialogPassword, "wrong-typed")
	state.Click(hitDialogCredential)
	state.Click(hitDialogCredentialItemList.At(0))
	if state.editor.credential != entry.ID {
		t.Fatalf("precondition failed: credential = %q, want %q", state.editor.credential, entry.ID)
	}

	state.Click(hitDialogTest)
	conn := known.conns[len(known.conns)-1]
	conn.set(passwordPrompt(1))
	state.Wake()
	if len(conn.passwords) != 1 || conn.passwords[0] != "shared-password" {
		t.Fatalf("offered %q, want shared-password", conn.passwords)
	}

	// If the chosen identity's secret is absent from the vault, the test must
	// report no password rather than sending the hidden typed password.
	state.cancelHostTest()
	if err := state.secrets.vault.Delete(credentialSecretName(entry.ID)); err != nil {
		t.Fatalf("delete identity secret: %v", err)
	}
	state.Click(hitDialogTest)
	conn = known.conns[len(known.conns)-1]
	conn.set(passwordPrompt(1))
	state.Wake()
	if len(conn.passwords) != 0 {
		t.Fatalf("fell back to hidden typed password: %q", conn.passwords)
	}
	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNoPassword {
		t.Fatalf("outcome = %v %q, want unverified no-password", state.hostTest.outcome, state.hostTest.message)
	}
}

func TestHostTestResultIsHiddenWhenSwitchingSharedCredential(t *testing.T) {
	state, known := otpState(t)
	first := addCredential(t, state, "First", "pw-one")
	second := addCredential(t, state, "Second", "pw-two")

	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "new.example.com")
	typeInto(state, hitDialogUser, "ops")
	state.Click(hitDialogCredential)
	state.Click(hitDialogCredentialItemList.At(0))
	if state.editor.credential != first.ID {
		t.Fatalf("precondition failed: credential = %q, want %q", state.editor.credential, first.ID)
	}

	state.Click(hitDialogTest)
	conn := known.conns[len(known.conns)-1]
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = sshconn.ErrAuthFailed
	})
	state.Wake()

	shown := func() bool {
		_, texts := paintedTexts(state)
		return strings.Contains(strings.Join(texts, " "), state.messages.ConnAuthFailed)
	}
	if !shown() {
		_, texts := paintedTexts(state)
		t.Fatalf("the failure was not painted: %q", texts)
	}

	state.Click(hitDialogCredential)
	state.Click(hitDialogCredentialItemList.At(1))
	if state.editor.credential != second.ID {
		t.Fatalf("precondition failed: credential = %q, want %q", state.editor.credential, second.ID)
	}
	if shown() {
		t.Fatal("a stale test result for the previous shared credential is still shown")
	}
}
