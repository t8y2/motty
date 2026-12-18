package workbench

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/vault"
)

func TestAutofillConfirmationPerRule(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	state.options.WallNow = func() time.Time { return time.Unix(59, 0) }
	secrets, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), &memKeys{})
	if err != nil {
		t.Fatal(err)
	}
	state.secrets.vault = secrets
	if err := secrets.Prepare(); err != nil {
		t.Fatal(err)
	}
	var saved savedState
	if err := json.Unmarshal([]byte(`{"autofill_rules":[
		{"id":"otp","name":"Code","pattern":"^Verification code:","send":"otp","enabled":true,"enter":true},
		{"id":"host","name":"Host","pattern":"^Select host ID:","send":"text","enabled":true,"enter":true}
	]}`), &saved); err != nil {
		t.Fatal(err)
	}
	state.restoreAutofill(saved)
	if err := secrets.Set(autofillSecretName(state.autofillRules.rules[1]), "42"); err != nil {
		t.Fatal(err)
	}
	checkSession := func(wantInput, wantAsk string) {
		t.Helper()
		shell := &fakeShell{}
		session := &Session{ID: 1, term: newTerminal(80, 8)}
		session.term.shell = shell
		session.endpoint.Host = "bastion"
		if err := secrets.Set(state.otpSecretName(session), testOTPSeed); err != nil {
			t.Fatal(err)
		}
		prompt := func(line string) {
			session.term.screen.Write([]byte("\r\n" + line))
			session.term.autofill.Retry(0)
			state.scanAutofill(session)
		}
		prompt("Verification code:")
		if state.modal == modalNone {
			prompt("Verification code:") // a rejected code must not be sent again
			prompt("Select host ID:")
		}
		if got := shell.typed(); got != wantInput {
			t.Fatalf("sent %q, want %q", got, wantInput)
		}
		if wantAsk == "" {
			if state.modal != modalNone {
				t.Fatal("unexpected confirmation")
			}
			return
		}
		ask := state.autofillRules.ask
		if state.modal != modalAutofillConfirm || ask.rule == nil || ask.rule.ID != wantAsk {
			t.Fatalf("expected confirmation for %s", wantAsk)
		}
		state.clickAutofillConfirm(hitAutofillDeny)
	}
	toggle := func(index int) {
		state.openAutofillDialog(state.autofillRules.rules[index])
		state.clickAutofillDialog(hitAutofillSkipConfirm)
		state.clickAutofillDialog(hitAutofillSubmit)
		state.restoreAutofill(savedState{Autofill: state.savedAutofillRules()})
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
