package workbench

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/vivaui/viva/text"

	"motty/internal/autofill"
	"motty/internal/cmdhistory"
	"motty/internal/vault"
)

// A host can keep one password for its login command: the answer to the
// password prompt a command such as su or enable raises, which is not the
// password the host signs in with. It is kept in the saved-passwords vault under
// the host, like the host's own password, and never becomes part of Host.
//
// Privilege commands use the one-shot watch below. On a bastion the same
// field supplies the final answer to a prompt-driven sequence. The password
// itself is never appended to the commands or saved in the sequence.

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
	// A password typed in a field subsequently hidden is not saved.
	typed := ""
	if state.editor.loginPasswordShown() {
		typed = state.editor.loginPassword.String()
	}
	editing := state.hostDialogMode == hostDialogEdit && source != nil
	switch {
	case host.isSSH() && typed != "":
		if source != nil && source.loginSteps.Command != "" && state.editor.loginPassword.AtSavePoint() && state.menuApproval(host) == "" {
			return nil, state.messages.Tools.LoginPasswordPurpose
		}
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

func (editor *hostEditor) loginPasswordShown() bool {
	if editor.protocol != protocolSSH {
		return false
	}
	if editor.loginPasswordSaved {
		return true
	}
	if editor.bootTerminal() {
		return hasPrivilegeCommand(editor.loginCommand.String())
	}
	return hasLoginCommand(editor.loginCommand.String())
}

func hasPrivilegeCommand(commands string) bool {
	for _, line := range parseLoginCommands(commands) {
		if asksLoginPassword(line) {
			return true
		}
	}
	return false
}

var menuToken = regexp.MustCompile(`^[\pL\pN_.@:-]+$`)

// Move only on an explicit click. Preserve spaces and leading # in the
// password, and discard the command editor's undo history with the old text.
func (editor *hostEditor) splitLoginPassword() (string, string, bool) {
	if editor.protocol != protocolSSH || editor.bootTerminal() || !editor.loginCommand.AtSavePoint() || editor.loginPassword.String() != "" {
		return "", "", false
	}
	raw := strings.TrimRight(editor.loginCommand.String(), "\r\n")
	i := strings.LastIndexAny(raw, "\r\n")
	if i < 0 || !hasLoginCommand(raw[:i]) || !validSingleLineCommand(raw[i+1:]) || strings.TrimSpace(raw[i+1:]) == "" {
		return "", "", false
	}
	// Limit the shortcut to an existing menu-like list. This is only a
	// visibility hint, never a rule for running a sequence or saving a secret.
	menu := false
	for _, line := range parseLoginCommands(raw[:i]) {
		if asksLoginPassword(line) || !menuToken.MatchString(line) {
			return "", "", false
		}
		_, err := netip.ParseAddr(line)
		menu = menu || err == nil || strings.Trim(line, "0123456789") == ""
	}
	if !menu {
		return "", "", false
	}
	return strings.TrimRight(raw[:i], "\r\n"), raw[i+1:], true
}

func (editor *hostEditor) moveLoginPassword() {
	if commands, password, ok := editor.splitLoginPassword(); ok {
		editor.loginCommand = text.Editor{}
		editor.loginCommand.Insert(commands)
		editor.loginPassword.Insert(password)
		editor.form.fieldLoginPassword.shown = false
	}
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

// A paused menu still owns the command list. Clearing the key outright
// would run menu replies as shell commands, or repurpose the vault password.
const pausedMenu = "paused"

func (state *State) pauseChangedMenu(h *Host) {
	if key := h.loginSteps.Command; key != "" && key != state.menuApproval(*h) {
		h.loginSteps.Command = pausedMenu
	}
}

// Commands paired with a separate password describe a menu conversation,
// unless the password already belongs to a privilege command such as su.
func (state *State) menuApproval(h Host) string {
	if !workspaceCommandHost(h) || h.quickConnect || h.linkOrigin != 0 || !hasLoginCommand(h.LoginCommand) {
		return ""
	}
	if hasPrivilegeCommand(h.LoginCommand) {
		return ""
	}
	return state.expectApproval(h, h.LoginPrompt+"\x00"+h.LoginCommand)
}

// Only the public replies are steps. The final empty slot waits for a bare
// password prompt. Read its answer from the vault only at that point.
func (state *State) armMenuCommands(h Host) *expectRun {
	if h.loginSteps.Command == "" || h.loginSteps.Command != state.menuApproval(h) {
		return nil
	}
	e := &expectRun{commands: true, prompt: compileLoginPrompt(h.LoginPrompt)}
	if h.LoginPrompt != "" && e.prompt == nil {
		return nil
	}
	for _, line := range parseLoginCommands(h.LoginCommand) {
		e.plan.Steps = append(e.plan.Steps, expectStep{Reply: line, DelayMS: defaultStepDelay})
	}
	e.plan.Steps = append(e.plan.Steps, expectStep{DelayMS: defaultStepDelay})
	return e
}

// Numbered options followed by a vendor-specific prompt, e.g. user@host:>.
// A trailing '>' alone is also common in ordinary shells.
var numberedMenuOption = regexp.MustCompile(`^(?:[0-9]+[.:：)、]|[A-Za-z]\)|\[(?:[0-9]+|[A-Za-z])\])\s*[^\s>]`)

var russianAccount = regexp.MustCompile(`(?i)^(?:логин|имя пользователя|пользователь)\s*[:：>]$`)

func loginAccountPrompt(line string) bool {
	return telnetLoginIsUsername(line) || russianAccount.MatchString(line)
}

// Device and account prompts can end in '>' just like a gateway menu.
// Only treat them as completion after the last public reply.
var devicePrompt = regexp.MustCompile(`^[\pL\pN_.-]+(?:@[\pL\pN_.-]+(?::[~./\pL\pN_-]*)?)?>$`)

func (e *expectRun) atTargetShell(line string) bool {
	return expectShellPrompt(line) || e.commands && e.step == len(e.plan.Steps)-1 &&
		!e.menu.numbered && devicePrompt.MatchString(line) && !e.menuReady(line) &&
		!loginAccountPrompt(line) && !cmdhistory.PasswordPrompt(line)
}

func (e *expectRun) commandPrompt(line string) (ready, cancel bool) {
	final := e.step == len(e.plan.Steps)-1
	if final && loginPasswordPrompt.MatchString(line) {
		return true, false
	}
	// Use the same narrow exception as literal menu steps. A real OTP
	// prompt cannot match customMenu, even with a permissive host pattern.
	if !final && e.prompt != nil && e.prompt.MatchString(line) && customMenu.MatchString(line) {
		return true, false
	}
	if codePrompt.MatchString(line) || classifyOTPPrompt(line) != noOTPPrompt || cmdhistory.PasswordPrompt(line) || awaitsConfirmationPrompt(line) {
		return false, true
	}
	account := loginAccountPrompt(line)
	menu := e.menuReady(line) || e.menu.numbered && strings.HasSuffix(line, ">")
	if e.prompt != nil {
		menu = e.prompt.MatchString(line)
	}
	if final {
		return false, account || menu
	}
	return account || menu, false
}
