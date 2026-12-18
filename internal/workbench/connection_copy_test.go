package workbench

import (
	"strings"
	"sync"
	"testing"
)

type copyCredentialClipboard struct {
	text           string
	sensitiveCalls int
}

func (clip *copyCredentialClipboard) bind(options *Options) {
	options.SetSensitiveClipboardText = clip.setSensitive
	options.SensitiveClipboard = func() bool { return true }
}

func (clip *copyCredentialClipboard) setSensitive(value string) (func() (bool, error), error) {
	clip.sensitiveCalls++
	clip.text = value
	var once sync.Once
	return func() (bool, error) {
		cleared := false
		once.Do(func() {
			clip.text = ""
			cleared = true
		})
		return cleared, nil
	}, nil
}

func copyCredentialFixture(t *testing.T) (*State, *copyCredentialClipboard, Host) {
	t.Helper()
	clip := &copyCredentialClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, ok := hostPasswordSecretName(target)
	if !ok {
		t.Fatal("default SSH host has no password secret name")
	}
	if err := state.secrets.vault.Set(secretName, "sudo-secret"); err != nil {
		t.Fatal(err)
	}
	return state, clip, target
}

// Copying a saved password asks once; a copy that confirmed with the
// "do not ask again" box on skips the dialog for later copies and remembers the
// choice.
func TestCopyCredentialQuietCheckSkipsLaterDialogs(t *testing.T) {
	state, clip, target := copyCredentialFixture(t)

	state.askCopyCredentialConfirm(target, credentialCopyPassword)
	if state.modal != modalCopyCredentialConfirm || clip.text != "" {
		t.Fatalf("first copy: modal=%v copied=%q, want the confirmation before copying", state.modal, clip.text)
	}
	state.Click(hitCopyCredentialConfirmQuiet)
	if !state.copyCredentialConfirm.quiet || state.modal != modalCopyCredentialConfirm || clip.text != "" {
		t.Fatalf("checking the quiet box: quiet=%v modal=%v copied=%q", state.copyCredentialConfirm.quiet, state.modal, clip.text)
	}
	state.Click(hitCopyCredentialConfirmOK)
	if state.modal != modalNone || clip.text != "sudo-secret" {
		t.Fatalf("confirming: modal=%v copied=%q", state.modal, clip.text)
	}
	if !state.copyCredentialConfirmOff || state.snapshot().CopyCredentialConfirm != "off" {
		t.Fatalf("quiet=%v saved=%q, want the choice kept", state.copyCredentialConfirmOff, state.snapshot().CopyCredentialConfirm)
	}

	clip.text = ""
	calls := clip.sensitiveCalls
	state.askCopyCredentialConfirm(target, credentialCopyPassword)
	if state.modal != modalNone || clip.sensitiveCalls != calls+1 || clip.text != "sudo-secret" {
		t.Fatalf("second copy: modal=%v calls=%d copied=%q, want it copied without asking",
			state.modal, clip.sensitiveCalls-calls, clip.text)
	}

	clip.text = ""
	state.askCopyCredentialConfirm(target, credentialCopyInfo)
	if state.modal != modalNone || !strings.Contains(clip.text, "Password: sudo-secret") {
		t.Fatalf("info copy: modal=%v copied=%q, want it copied without asking", state.modal, clip.text)
	}
}

// The confirmation switch in Settings skips the dialog and brings it back.
func TestCopyCredentialConfirmSettingTogglesPrompt(t *testing.T) {
	state, clip, target := copyCredentialFixture(t)

	state.Click(hitSettingsCopyCredentialConfirmToggle)
	if !state.copyCredentialConfirmOff {
		t.Fatal("the switch did not turn the confirmation off")
	}
	state.askCopyCredentialConfirm(target, credentialCopyPassword)
	if state.modal != modalNone || clip.text != "sudo-secret" {
		t.Fatalf("with the switch off: modal=%v copied=%q, want a direct copy", state.modal, clip.text)
	}

	state.Click(hitSettingsCopyCredentialConfirmToggle)
	if state.copyCredentialConfirmOff {
		t.Fatal("the switch did not turn the confirmation back on")
	}
	clip.text = ""
	state.askCopyCredentialConfirm(target, credentialCopyPassword)
	if state.modal != modalCopyCredentialConfirm || clip.text != "" {
		t.Fatalf("with the switch on: modal=%v copied=%q, want the confirmation back", state.modal, clip.text)
	}
}
