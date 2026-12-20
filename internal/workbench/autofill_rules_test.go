package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/vault"
)

func TestAutofillConfirmationPerRule(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	state.options.WallNow = func() time.Time { return time.Unix(59, 0) }
	state.restoreAutofill(savedState{Autofill: []savedAutofill{
		{ID: "otp", Name: "Code", Pattern: "^Verification code:", Send: "otp", Enabled: true, Enter: true},
		{ID: "host", Name: "Host", Pattern: ":", Send: "text", Enabled: true, Enter: true},
	}})
	secrets, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), &memKeys{})
	if err != nil {
		t.Fatal(err)
	}
	state.secrets.vault = secrets
	session := &Session{ID: 1}
	session.endpoint.Host = "bastion"
	if err := secrets.Apply([]vault.Change{
		{Name: state.otpSecretName(session), Value: testOTPSeed},
		{Name: autofillSecretName(state.autofillRules.rules[1]), Value: "42"},
	}); err != nil {
		t.Fatal(err)
	}

	checkSession := func(wantInput, wantAsk string) {
		t.Helper()
		shell := &fakeShell{}
		session.term = newTerminal(80, 8)
		session.term.shell = shell
		prompt := func(line string) {
			session.term.screen.Write([]byte("\r\n" + line))
			session.term.autofill.Retry(0)
			state.scanAutofill(session)
		}
		prompt("Verification code:")
		prompt("Verification code:") // a redraw must not fall through to the host rule
		if state.modal == modalNone {
			prompt("Select host ID:")
		}
		asked := ""
		if state.modal == modalAutofillConfirm {
			asked = state.autofillRules.ask.rule.ID
			state.clickAutofillConfirm(hitAutofillDeny)
		}
		if got := shell.typed(); got != wantInput || asked != wantAsk {
			t.Fatalf("sent %q, asked for %q; want %q, %q", got, asked, wantInput, wantAsk)
		}
	}
	toggle := func(index int) {
		state.openAutofillDialog(state.autofillRules.rules[index])
		state.clickAutofillDialog(hitAutofillSkipConfirm)
		state.clickAutofillDialog(hitAutofillSubmit)
	}
	checkSession("", "otp")
	toggle(0)
	checkSession(testOTPCode+"\r", "host")
	toggle(1)
	checkSession(testOTPCode+"\r42\r", "")
	checkSession(testOTPCode+"\r42\r", "")
	toggle(0)
	checkSession("", "otp")
}

func TestAutofillApprovalStaysLocal(t *testing.T) {
	state := &State{}
	state.restoreAutofill(savedState{Autofill: []savedAutofill{
		{ID: "r1", Name: "Code", Pattern: "^Code:", Send: "otp", Enabled: true, Scope: []string{"prod"}},
	}})
	state.autofillRules.rules[0].SkipConfirm = true
	var saved savedState
	state.saveAutofillRules(&saved)
	entries, local, _, err := splitState(saved, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(device []byte, want bool, edit func(*savedAutofill)) {
		t.Helper()
		loaded, _, err := joinState(entries, device)
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			edit(&loaded.Autofill[0])
		}
		state.restoreAutofill(loaded)
		if got := state.autofillRules.rules[0].SkipConfirm; got != want {
			t.Fatalf("SkipConfirm = %v, want %v for %+v", got, want, loaded.Autofill[0])
		}
	}
	check(nil, false, nil)
	check(local, true, nil)
	check(local, true, func(r *savedAutofill) { r.Name, r.Enabled = "Renamed", false })
	check(local, false, func(r *savedAutofill) { r.ID = "r2" })
	check(local, false, func(r *savedAutofill) { r.Pattern = "Code:" })
	check(local, false, func(r *savedAutofill) { r.Send = "password" })
	check(local, false, func(r *savedAutofill) { r.Enter = true })
	check(local, false, func(r *savedAutofill) { r.Scope = nil })
	check(local, false, func(r *savedAutofill) { r.WaitForTOTP = true })
}
