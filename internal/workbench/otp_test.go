package workbench

import (
	"testing"
	"time"

	"motty/internal/sshconn"
)

// The seed of RFC 6238's test key, "12345678901234567890", and the code it gives
// at Unix time 59.
const (
	testOTPSeed = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	testOTPCode = "287082"
)

var prodOTPName = hostSecretName(prodCatalogID, hostOTPPart)

func otpState(t *testing.T) (*State, *world) {
	t.Helper()
	world, options := newWorld(t)
	options.WallNow = func() time.Time { return time.Unix(59, 0) }
	return newTestState(t, options), world
}

func editProduction(t *testing.T, state *State) {
	t.Helper()
	for _, host := range state.hosts {
		if host.Label == "Production" {
			state.selectedHostID = host.ID
		}
	}
	state.hostSelections = nil
	state.openEditHost()
	if state.modal != modalNewHost {
		t.Fatal("the edit dialog did not open")
	}
}

func askForCode(state *State, fake *fakeConn, attempt int, question string) {
	fake.set(func(s *sshconn.Status) {
		s.Phase, s.Attempt = sshconn.PhasePasswordPrompt, attempt
		s.Questions = []sshconn.Question{{Text: question, Secret: true}}
		s.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
}

func TestPasswordAndCodePromptWording(t *testing.T) {
	for _, tc := range []struct {
		wording                          string
		secret, password, combined, code bool
	}{
		{wording: "Password:", secret: true, password: true, combined: true},
		{wording: "One-time password:", secret: true, code: true},
		{wording: "Verification code:", code: true},
		{wording: "Password + OTP:", secret: true, combined: true},
		{wording: "PASSWORD and one-time password:", secret: true, combined: true},
		{wording: "密码＋验证码：", secret: true, combined: true},
		{wording: "Password & verification code: ", secret: true, combined: true},
		{wording: "Password ＆ OTP:", secret: true, combined: true},
		{wording: "OTP + Password:", secret: true},
		{wording: "Verification code & Password:", secret: true},
		{wording: "Password or OTP:", secret: true},
	} {
		t.Run(tc.wording, func(t *testing.T) {
			questions := []sshconn.Question{{Text: tc.wording, Secret: tc.secret}}
			if isPasswordQuestion(questions, false) != tc.password ||
				isPasswordQuestion(questions, true) != tc.combined ||
				isOTPQuestion(questions) != tc.code {
				t.Fatal("incorrect credential selection for this challenge")
			}
		})
	}
}

func TestSavedPasswordAndTOTPAnswerAmpersandPrompt(t *testing.T) {
	state, world := otpState(t)
	editProduction(t, state)
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("could not save the host: %s", state.dialogError)
	}
	conn := connect(t, state, world)
	askForCode(state, conn, 1, "Password & verification code: ")
	if state.passwordTitle() != state.messages.VerificationTitle {
		t.Fatal("a combined challenge should keep its verification title")
	}
	state.Click(hitPasswordSave)
	typeInto(state, hitPasswordField, "original")
	state.Click(hitPasswordSubmit)
	if len(conn.passwords) != 1 || conn.passwords[0] != "original"+testOTPCode {
		t.Fatalf("the combined answer was not submitted: %q", conn.passwords)
	}
	conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()

	state.Click(hitHosts)
	state.startupReuse = false
	conn = connect(t, state, world)
	state.options.WallNow = func() time.Time { return time.Unix(60, 0) }
	askForCode(state, conn, 1, "Password & verification code: ")
	secret, ok := state.savedPasswordTOTP(prodOTPName)
	if !ok {
		t.Fatal("the saved TOTP seed was not found")
	}
	want := "original" + secret.Code(time.Unix(60, 0))
	if state.modal != modalNone || len(conn.passwords) != 1 || conn.passwords[0] != want {
		t.Fatalf("saved password and TOTP were not autofilled: modal=%d passwords=%q want %q", state.modal, conn.passwords, want)
	}
}
