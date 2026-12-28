package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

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
	state.Click(hitDialogOTPSection)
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

func TestSSHOTPFieldStaysWithCredentials(t *testing.T) {
	state, _ := otpState(t)
	if err := state.secrets.vault.Set(prodOTPName, testOTPSeed); err != nil {
		t.Fatal(err)
	}
	editProduction(t, state)
	driver := modalEventDriverSize(t, state, 1000, 1000)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.editor.advancedOpen {
		t.Fatal("a saved OTP secret should not open Advanced")
	}
	field := paintedHit(t, driver, hitDialogOTP).Bounds
	check := paintedHit(t, driver, hitDialogAppendTOTP)
	if check.Role != gfx.RoleCheckbox || check.Checked || check.Bounds.Y < field.Y+field.Height {
		t.Fatal("expected an unchecked append option below the OTP field")
	}
	help := paintedHit(t, driver, hitDialogAppendTOTPHelp)
	if help.Hint == "" || help.Hint != state.messages.Tools.AppendTOTPNote {
		t.Fatal("the append option has no explanation")
	}
	clickPaintedHit(t, driver, hitDialogAppendTOTPHelp)
	if state.editor.appendTOTP {
		t.Fatal("clicking the help icon enabled password appending")
	}
	for _, want := range []bool{true, false, true} {
		clickPaintedHit(t, driver, hitDialogAppendTOTP)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		if got := paintedHit(t, driver, hitDialogAppendTOTP).Checked; got != want {
			t.Fatalf("append checked = %v, want %v", got, want)
		}
		if after := paintedHit(t, driver, hitDialogOTP).Bounds; after != field {
			t.Fatalf("toggling append moved the OTP field from %v to %v", field, after)
		}
	}
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("could not reuse the saved secret: %s", state.dialogError)
	}
	editProduction(t, state)
	if !state.editor.appendTOTP || !state.editor.otpSaved || state.editor.value(fieldOTP) != "" {
		t.Fatal("editing should retain the mode and saved secret without displaying it")
	}
}

func TestSSHOTPWithPrivateKey(t *testing.T) {
	state, _ := otpState(t)
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1000, 1000)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if snapshotHitCount(driver, hitDialogOTP) != 0 {
		t.Fatal("a new host should start with OTP collapsed")
	}
	clickPaintedHit(t, driver, hitDialogOTPSection)
	// The checkbox at the bottom cannot be clicked until the section reveals it.
	if err := driver.Advance(hostFormMotion.Duration); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, testOTPSeed)
	chooseSelectOption(t, state, state.messages.FieldAuthentication, state.messages.AuthPrivateKey)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	paintedHit(t, driver, hitDialogOTP)
	if snapshotHitCount(driver, hitDialogAppendTOTPHelp) != 0 {
		t.Fatal("private-key authentication still shows the append help icon")
	}
	if snapshotHitCount(driver, hitDialogAppendTOTP) != 0 || state.editor.appendTOTP || state.editor.value(fieldOTP) != testOTPSeed {
		t.Fatal("private-key authentication should keep the OTP secret but omit password appending")
	}
}
