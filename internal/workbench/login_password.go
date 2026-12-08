package workbench

import (
	"fmt"
	"regexp"
	"time"

	"motty/internal/autofill"
	"motty/internal/vault"
)

// A host can keep one password for its login command: the answer to the
// password prompt a command such as su or enable raises, which is not the
// password the host signs in with. It is kept in the saved-passwords vault under
// the host, like the host's own password, and never becomes part of Host.
//
// The answer is given only to the prompt of a command the login command itself
// typed that asks for a privilege password rather than an account's: su, Cisco's
// enable and Huawei/H3C's super. It is given once per command line, and only when
// the prompt is the bare "Password:" of those commands. sudo and nested ssh
// prompts name an account whose password is not this one, so they keep going
// through the password list.

// hostLoginPasswordName is where the login command password of a host is kept.
func hostLoginPasswordName(host Host) string {
	return hostSecretName(host.CatalogID, hostLoginPasswordPart)
}

// hostLoginPasswordChanges plans what the form's login command password
// field does to the vault, with the semantics of the password field next to it:
// the text in the field is the secret, and a field that showed the saved one and
// was emptied takes it away. A vault that could not be read left the field empty
// without showing the secret, which saving reads as "keep what is saved".
func (state *State) hostLoginPasswordChanges(host Host, source *Host) (changes []vault.Change, failure string) {
	// A password typed while the field was shown and kept after the su line was
	// edited away is not saved: the form no longer shows it.
	typed := ""
	if state.editor.loginPasswordShown() {
		typed = state.editor.loginPassword.String()
	}
	editing := state.hostDialogMode == hostDialogEdit && source != nil
	switch {
	case host.isSSH() && typed != "":
		if state.secrets.vault == nil {
			return nil, state.hostPasswordSaveError(vault.ErrUnavailable)
		}
		changes = append(changes, vault.Change{Name: hostLoginPasswordName(host), Value: typed})
	case editing && state.editor.loginPasswordSaved && state.secrets.vault != nil:
		changes = append(changes, vault.Change{Name: hostLoginPasswordName(*source), Delete: true})
	}
	return changes, ""
}

// loginPasswordCommand matches a command line that asks for a bare "Password:"
// which is the login command password: su, possibly behind the shell builtins
// that only forward to it, and the network operating systems' commands that
// enter a privileged level, Cisco's enable and Huawei/H3C's super. `sum`,
// `suspend` and `sudo` are not among them: sudo names an account.
var loginPasswordCommand = regexp.MustCompile(`^\s*(?:(?:builtin|command)\s+)?(?:su|enable|super)(?:\s|$)`)

// asksLoginPassword reports whether a login command line raises the prompt the
// login command password answers.
func asksLoginPassword(line string) bool { return loginPasswordCommand.MatchString(line) }

// loginPasswordShown says whether the host form offers the login command
// password: when a line of the login command asks for it, which is the only
// prompt the password answers, or when the host already has one saved, so that
// it can still be seen and taken away after the command was edited.
func (editor *hostEditor) loginPasswordShown() bool {
	if editor.protocol != protocolSSH {
		return false
	}
	if editor.loginPasswordSaved {
		return true
	}
	asks := false
	forEachLoginCommand(editor.loginCommand.String(), func(line string) bool {
		if asksLoginPassword(line) {
			asks = true
			return false
		}
		return true
	})
	return asks
}

// loginPasswordPrompt is the prompt the login command password answers.
var loginPasswordPrompt = regexp.MustCompile(autofill.SuPromptPattern)

// loginPasswordRule is the autofill rule the login command password is
// answered through, so that the answer has the same protection as any other: it
// is never given to what the user typed, and never twice to the same prompt.
var loginPasswordRule = func() *autofill.Rule {
	rule := &autofill.Rule{ID: "login-command-password", Pattern: autofill.SuPromptPattern, Send: autofill.SendPassword, Enter: true, Enabled: true}
	if err := rule.Compile(); err != nil {
		panic(err)
	}
	return rule
}()

// loginPasswordWindow is how long after a login command line was typed its
// password prompt is still answered.
const loginPasswordWindow = loginCommandExecTimeout

// loginPasswordWatch is the terminal's state for the login command password: it
// is open from the moment a login command line is typed until that line's
// prompt was answered or the window ran out.
type loginPasswordWatch struct {
	open  bool
	until time.Duration
}

func (watch *loginPasswordWatch) arm(now time.Duration) {
	watch.open, watch.until = true, now+loginPasswordWindow
}

// answerLoginPassword gives the host's login command password to the password
// prompt under the cursor, when a login command line is waiting for one. It
// reports whether it took the line, which keeps the manual password list and
// the autofill rules from answering the same prompt.
func (state *State) answerLoginPassword(session *Session, line string) bool {
	t := session.term
	if !t.loginPassword.open {
		return false
	}
	now := state.now()
	if now >= t.loginPassword.until {
		t.loginPassword = loginPasswordWatch{}
		return false
	}
	if !loginPasswordPrompt.MatchString(line) {
		return false
	}
	rules := [...]*autofill.Rule{loginPasswordRule}
	if t.autofill.Scan(line, rules[:], func(*autofill.Rule) bool { return true }) == nil {
		return false
	}
	t.autofill.Fired(loginPasswordRule.ID, line)
	value, result := state.vaultSecret(hostLoginPasswordName(session.host))
	switch result {
	case vaultFound:
	case vaultLocked:
		t.loginPassword = loginPasswordWatch{}
		state.status = fmt.Sprintf(state.messages.Autofill.StatusLockedFmt, state.messages.Tools.LoginPasswordField)
		return true
	default:
		// Nothing is saved for this host: the prompt is the person's to answer.
		t.loginPassword = loginPasswordWatch{}
		return false
	}
	payload := append([]byte(value), '\r')
	sent := t.sendAssistant(payload)
	clear(payload)
	t.loginPassword = loginPasswordWatch{}
	if sent {
		t.login.notePasswordSent()
		if t.injection.subshell.pending {
			t.injection.subshell.outputSeen = false
		}
		state.status = fmt.Sprintf(state.messages.Autofill.StatusFiredFmt, state.messages.Tools.LoginPasswordField)
	}
	return true
}

// loginPasswordOpen reports whether any terminal waits for a login command's
// password prompt, which is what makes the pause frame worth asking for.
func (state *State) loginPasswordOpen() bool {
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil && t.loginPassword.open {
			return true
		}
	}
	return false
}
