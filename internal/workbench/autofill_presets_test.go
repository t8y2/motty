package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/autofill"
)

func TestThePresetPatternsAreTheirPromptsAndNothingElse(t *testing.T) {
	for pattern, cases := range map[string]map[string]bool{
		sudoPromptPattern: {
			"[sudo] password for alice:":             true,
			"[sudo] password for alice: ":            true,
			"[sudo] alice 的密码：":                      true,
			"[sudo: authenticate] Password:":         true,
			"[sudo: authenticate] Password: ":        true,
			"[sudo: authenticate] 密码：":               true,
			"[sudo: authenticate] 密碼：":               true,
			"[sudo: 验证] 密码：":                         true,
			"[sudo: authenticate] password for dev:": true,
			"[sudo files] password for alice:":       false,
			"Password:":                              false,
			"密码：":                                    false,
			"请输入密码:":                                 false,
			"请输入密码：":                                 false,
			"請輸入密碼:":                                 false,
			"请输入口令:":                                 false,
			"echo [sudo] password for x:":            false,
			"enter password for the db:":             false,
			"[sudoku] password for alice:":           false,
			"请输入新密码:":                                false,
			"请输入数据库密码:":                              false,
			"echo 请输入密码:":                            false,
		},
		suPromptPattern: {
			"Password:":                      true,
			"Password: ":                     true,
			"密码：":                            true,
			"alice@host's password:":         false,
			"Enter password:":                false,
			"[sudo] password for alice:":     false,
			"[sudo: authenticate] Password:": false,
			"Password for alice:":            false,
		},
	} {
		rule := &autofill.Rule{Pattern: pattern}
		if err := rule.Compile(); err != nil {
			t.Fatalf("%q does not compile: %v", pattern, err)
		}
		for line, want := range cases {
			if got := rule.Matches(line); got != want {
				t.Errorf("%q matches %q = %v, want %v", pattern, line, got, want)
			}
		}
	}
}

func TestTheSudoPresetFillsTheRuleDialogForTheUserToSave(t *testing.T) {
	w := liveAutofillSession(t)
	state := w.state
	state.Click(hitSettings)

	state.Click(hitSettingsAutofillSudo)
	if state.modal != modalAutofillRule || state.autofillRules.send != autofill.SendPassword ||
		state.autofillRules.pattern.String() != sudoPromptPattern {
		t.Fatalf("sudo preset: modal %d, send %v, pattern %q", state.modal, state.autofillRules.send, state.autofillRules.pattern.String())
	}
	state.Click(hitAutofillSubmit)
	if state.modal != modalNone || len(state.autofillRules.rules) != 1 || state.autofillRules.rules[0].Send != autofill.SendPassword {
		t.Fatalf("the sudo rule was not saved: modal %d, rules %+v", state.modal, state.autofillRules.rules)
	}
}

func TestSudoPresetMatchesSudoRsPromptAndAsksToFill(t *testing.T) {
	w := liveAutofillSession(t)
	state := w.state
	if err := state.secrets.vault.Set(state.passwordName(&state.sessions[0]), "dev-password"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSettings)
	state.Click(hitSettingsAutofillSudo)
	state.Click(hitAutofillSubmit)
	state.Click(hitAutofillToggleList.At(0))
	if !state.autofillRules.rules[0].Enabled {
		t.Fatal("sudo rule was not enabled")
	}

	w.output("$ sudo -i\r\n[sudo: authenticate] Password: ")
	if state.modal != modalAutofillConfirm || w.shell.typed() != "" {
		t.Fatalf("sudo-rs prompt must ask: modal %d, typed %q", state.modal, w.shell.typed())
	}
	state.Click(hitAutofillAllow)
	if got := w.shell.typed(); got != "dev-password\r" {
		t.Fatalf("typed %q, want %q", got, "dev-password\r")
	}
}

func TestSudoRuleDoesNotAutoSendToAmbiguousPromptInSameSession(t *testing.T) {
	w := liveAutofillSession(t)
	state := w.state
	if err := state.secrets.vault.Set(state.passwordName(&state.sessions[0]), "dev-password"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSettings)
	state.Click(hitSettingsAutofillSudo)
	state.Click(hitAutofillSubmit)
	state.Click(hitAutofillToggleList.At(0))
	if !state.autofillRules.rules[0].Enabled {
		t.Fatal("sudo rule was not enabled")
	}
	state.activeSection = sectionTerminal

	// Allow the sudo rule once on an identifiable sudo prompt.
	w.output("$ sudo -i\r\n[sudo] password for dev: ")
	if state.modal != modalAutofillConfirm || w.shell.typed() != "" {
		t.Fatalf("sudo prompt must ask: modal %d, typed %q", state.modal, w.shell.typed())
	}
	state.Click(hitAutofillAllow)
	if got := w.shell.typed(); got != "dev-password\r" {
		t.Fatalf("typed %q, want %q", got, "dev-password\r")
	}

	// Another program in the same session prints an unqualified localized prompt.
	// The allowed sudo rule must NOT send the host password automatically; the
	// interactive password picker must require explicit confirmation instead.
	w.output("\r\n$ some-other-tool\r\n请输入密码:")
	if state.modal != modalNone {
		t.Fatalf("ambiguous prompt opened autofill rule modal: %d", state.modal)
	}
	if got := w.shell.typed(); got != "dev-password\r" {
		t.Fatalf("ambiguous prompt auto-sent password in same session: typed %q", got)
	}
	if len(state.autofillRules.pick.candidates) == 0 {
		t.Fatalf("ambiguous prompt did not open password picker for explicit confirmation: pick %+v", state.autofillRules.pick)
	}

	// Only after the user explicitly chooses the saved password is it sent.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got := w.shell.typed(); got != "dev-password\rdev-password\r" {
		t.Fatalf("typed after explicit confirmation = %q", got)
	}
}

func TestRestoreAutofillPreservesSavedSudoRuleWithoutExpanding(t *testing.T) {
	w := liveAutofillSession(t)
	state := w.state
	state.activeSection = sectionTerminal
	if err := state.secrets.vault.Set(state.passwordName(&state.sessions[0]), "dev-password"); err != nil {
		t.Fatal(err)
	}
	legacyPatterns := []string{
		`(?i)^\[sudo\][^\n]*(?:password|密码)[^\n]*[:：]\s*$`,
		`(?i)^\[sudo\][^\n]*(?:password|密码|密碼)[^\n]*[:：]\s*$`,
		`(?i)^\[sudo(?::[^\]]*)?\][^\n]*(?:password|密码|密碼)[^\n]*[:：]\s*$`,
	}
	state.restoreAutofill(savedState{
		Autofill: []savedAutofill{
			{ID: "legacy-v0", Name: "sudo 密码 v0", Pattern: legacyPatterns[0], Send: "password", Enter: true, Enabled: true},
			{ID: "legacy-v1", Name: "sudo 密码 v1", Pattern: legacyPatterns[1], Send: "password", Enter: true, Enabled: true},
			{ID: "legacy-v2", Name: "sudo 密码 v2", Pattern: legacyPatterns[2], Send: "password", Enter: true, Enabled: true},
		},
	})
	for i, want := range legacyPatterns {
		if got := state.autofillRules.rules[i].Pattern; got != want {
			t.Fatalf("saved rule %d pattern changed from %q to %q", i, want, got)
		}
	}

	// Saved sudo rules must not silently expand to match unqualified prompts;
	// explicit confirmation via the password picker is required instead.
	w.output("$ sudo -i\r\n请输入密码:")
	if state.modal != modalNone || w.shell.typed() != "" {
		t.Fatalf("saved sudo rule matched unqualified prompt: modal %d, typed %q", state.modal, w.shell.typed())
	}
	if len(state.autofillRules.pick.candidates) == 0 {
		t.Fatalf("localized prompt did not open password picker: pick %+v", state.autofillRules.pick)
	}
}

func TestPasswordAssistRecognisesLocalizedSudoPrompt(t *testing.T) {
	w := liveAutofillSession(t)
	state := w.state
	state.activeSection = sectionTerminal
	if err := state.secrets.vault.Set(state.passwordName(&state.sessions[0]), "dev-password"); err != nil {
		t.Fatal(err)
	}
	w.output("$ sudo -i\r\n请输入密码:")
	if len(state.autofillRules.pick.candidates) == 0 || state.modal != modalNone || w.shell.typed() != "" {
		t.Fatalf("localized prompt did not open password assist safely: pick %+v, modal %d, typed %q", state.autofillRules.pick, state.modal, w.shell.typed())
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got := w.shell.typed(); got != "dev-password\r" {
		t.Fatalf("typed %q, want %q", got, "dev-password\r")
	}
}
