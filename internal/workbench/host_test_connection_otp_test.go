package workbench

import (
	"runtime"
	"testing"
	"time"

	"motty/internal/sshconn"
)

func verificationCodePrompt(attempt, round int) func(*sshconn.Status) {
	return func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = attempt
		status.Round = round
		status.Questions = []sshconn.Question{{Text: "Verification code: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	}
}

func saveProductionOTP(t *testing.T, state *State) {
	t.Helper()
	editProduction(t, state)
	state.Click(hitDialogOTPSection)
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("could not save the one-time secret: %s", state.dialogError)
	}
}

// A host with a saved time-based secret can answer a verification-code prompt
// the same way a real login does. Stopping the test as unverified leaves a
// reachable login unchecked even though the form already holds the secret.
func TestHostTestAnswersASavedOneTimeCode(t *testing.T) {
	state, known := otpState(t)
	saveProductionOTP(t, state)
	editProduction(t, state)
	if !state.editor.otpSaved || state.editor.value(fieldOTP) != "" {
		t.Fatal("the reopened form should say the secret is saved and show nothing")
	}

	state.Click(hitDialogTest)
	if len(known.conns) != 1 {
		t.Fatalf("test dials = %d", len(known.conns))
	}
	conn := known.conns[0]
	conn.set(verificationCodePrompt(1, 1))
	state.Wake()
	if state.hostTest.outcome != hostTestRunning || len(conn.passwords) != 1 || conn.passwords[0] != testOTPCode {
		t.Fatalf("outcome %v %q sent %q", state.hostTest.outcome, state.hostTest.message, conn.passwords)
	}

	conn.set(verificationCodePrompt(2, 2))
	state.Wake()
	if state.hostTest.outcome != hostTestFailed || state.hostTest.message != state.messages.ConnAuthFailed || len(conn.passwords) != 1 {
		t.Fatalf("a second code was sent: outcome %v %q sent %q", state.hostTest.outcome, state.hostTest.message, conn.passwords)
	}
}

func TestHostTestAnswersThePasswordAndThenTheSavedCode(t *testing.T) {
	state, known := otpState(t)
	saveProductionOTP(t, state)
	editProduction(t, state)
	typeInto(state, hitDialogPassword, "hunter2")

	state.Click(hitDialogTest)
	conn := known.conns[0]
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Round = 1
		status.Questions = []sshconn.Question{{Text: "Password: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
	conn.set(verificationCodePrompt(1, 2))
	state.Wake()
	if state.hostTest.outcome != hostTestRunning || len(conn.passwords) != 2 ||
		conn.passwords[0] != "hunter2" || conn.passwords[1] != testOTPCode {
		t.Fatalf("outcome %v sent %q", state.hostTest.outcome, conn.passwords)
	}
}

func TestHostTestAnswersATypedOneTimeCode(t *testing.T) {
	state, known := otpState(t)
	state.Click(hitAddHost)
	chooseNewHostType(state, connectionSSH)
	typeInto(state, hitDialogAddress, "new.example.com")
	typeInto(state, hitDialogUser, "ops")
	typeInto(state, hitDialogPassword, "hunter2")
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogTest)
	if len(known.conns) != 1 {
		t.Fatalf("test dials = %d", len(known.conns))
	}
	conn := known.conns[0]
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Round = 2
		status.Questions = []sshconn.Question{{Text: "Verification code: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "new.example.com", Port: 22, User: "ops"}
	})
	state.Wake()
	if state.hostTest.outcome != hostTestRunning || len(conn.passwords) != 1 || conn.passwords[0] != testOTPCode {
		t.Fatalf("outcome %v sent %q", state.hostTest.outcome, conn.passwords)
	}
}

func TestHostTestAnswersPasswordAndCodeInOneRound(t *testing.T) {
	state, known := otpState(t)
	saveProductionOTP(t, state)
	editProduction(t, state)
	typeInto(state, hitDialogPassword, "hunter2")
	state.Click(hitDialogTest)
	conn := known.conns[0]
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Round = 1
		status.Questions = []sshconn.Question{
			{Text: "Password: ", Secret: true},
			{Text: "Verification code: ", Secret: true},
		}
		status.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
	if state.hostTest.outcome != hostTestRunning || len(conn.answers) != 1 || len(conn.answers[0]) != 2 ||
		conn.answers[0][0] != "hunter2" || conn.answers[0][1] != testOTPCode {
		t.Fatalf("outcome %v answers %q", state.hostTest.outcome, conn.answers)
	}
}

func TestHostTestStillStopsWhenNoOneTimeSecretCanAnswer(t *testing.T) {
	state, known := otpState(t)
	state.Click(hitAddHost)
	chooseNewHostType(state, connectionSSH)
	typeInto(state, hitDialogAddress, "new.example.com")
	typeInto(state, hitDialogUser, "ops")
	typeInto(state, hitDialogPassword, "hunter2")
	state.Click(hitDialogTest)
	known.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Round = 1
		status.Questions = []sshconn.Question{{Text: "Verification code: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "new.example.com", Port: 22, User: "ops"}
	})
	state.Wake()
	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNeedsInput {
		t.Fatalf("outcome %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if len(known.conns[0].passwords) != 0 {
		t.Fatalf("a code was sent with no secret: %q", known.conns[0].passwords)
	}
}

func TestHostTestIgnoresARemovedOneTimeSecret(t *testing.T) {
	state, known := otpState(t)
	saveProductionOTP(t, state)
	editProduction(t, state)
	state.Click(hitDialogOTPRemove)
	state.Click(hitDialogTest)
	known.conns[0].set(verificationCodePrompt(1, 1))
	state.Wake()
	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNeedsInput {
		t.Fatalf("outcome %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if len(known.conns[0].passwords) != 0 {
		t.Fatalf("a removed secret was still used: %q", known.conns[0].passwords)
	}
}

func TestHostTestDoesNotSpendACounterBasedSecret(t *testing.T) {
	state, known := otpState(t)
	hotp := "otpauth://hotp/test?counter=1&secret=" + testOTPSeed
	if err := state.secrets.vault.Set(prodOTPName, hotp); err != nil {
		t.Fatal(err)
	}
	editProduction(t, state)
	state.Click(hitDialogTest)
	known.conns[0].set(verificationCodePrompt(1, 1))
	state.Wake()
	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNeedsInput {
		t.Fatalf("outcome %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if len(known.conns[0].passwords) != 0 {
		t.Fatalf("a counter-based code was sent: %q", known.conns[0].passwords)
	}
	saved, found, err := state.secrets.vault.Get(prodOTPName)
	if err != nil || !found || saved != hotp {
		t.Fatalf("the counter moved: found=%v value=%q err=%v", found, saved, err)
	}
}

func TestHostTestDoesNotSendTheTargetCodeToAJumpHost(t *testing.T) {
	state, known := otpState(t)
	saveProductionOTP(t, state)
	editProduction(t, state)
	state.Click(hitDialogTest)
	known.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Round = 1
		status.EndpointRole = sshconn.EndpointProxyJump
		status.Questions = []sshconn.Question{{Text: "Verification code: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "jump.example.com", Port: 22, User: "jump"}
	})
	state.Wake()
	if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNeedsInput {
		t.Fatalf("outcome %v %q", state.hostTest.outcome, state.hostTest.message)
	}
	if len(known.conns[0].passwords) != 0 {
		t.Fatalf("the target host's code was sent to the jump: %q", known.conns[0].passwords)
	}
}

// A TOTP seed typed in the form must win over a saved vault secret. The saved
// cmd: source here sleeps whenever it runs, so reloading it instead of using
// the typed seed either blocks the window thread or sends the wrong answer.
func TestHostTestTypedSeedWinsOverSavedCommandSecret(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX sleep command")
	}
	state, known := otpState(t)
	if err := state.secrets.vault.Set(prodOTPName, "cmd:sleep 5"); err != nil {
		t.Fatal(err)
	}
	editProduction(t, state)
	state.Click(hitDialogOTPSection)
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	typeInto(state, hitDialogPassword, "hunter2")
	state.Click(hitDialogTest)
	conn := known.conns[0]
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Round = 1
		status.Questions = []sshconn.Question{{Text: "Password: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	start := time.Now()
	state.Wake()
	if time.Since(start) > time.Second {
		t.Fatalf("host test blocked for %s while the saved command secret should not have run", time.Since(start))
	}
	if len(conn.passwords) != 1 || conn.passwords[0] != "hunter2"+testOTPCode {
		t.Fatalf("typed seed password+code = %q, want %q", conn.passwords, "hunter2"+testOTPCode)
	}
}
