package workbench

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"motty/internal/autofill"
	"motty/internal/otp"
	"motty/internal/sshconn"
	"motty/internal/vault"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// Autofill rules. The autofill package decides when a rule may answer; this file
// keeps the user's rules, answers from the vault, asks by default before a rule
// first sends in a session, and lists the rules in Settings. A rule's fixed text
// lives in the vault, never in the settings file.

const (
	maxAutofillName  = 80
	maxAutofillText  = 256
	maxAutofillScope = 16
)

var autofillHits = tree.Feature("autofill-rules")

var (
	hitSettingsAutofillAdd  = tree.ID(autofillHits, "settings-autofill-add")
	hitSettingsAutofillSudo = tree.ID(autofillHits, "settings-autofill-sudo")
	hitAutofillName         = tree.ID(autofillHits, "autofill-name")
	hitAutofillPattern      = tree.ID(autofillHits, "autofill-pattern")
	hitAutofillFixed        = tree.ID(autofillHits, "autofill-fixed")
	hitAutofillScope        = tree.ID(autofillHits, "autofill-scope")
	hitAutofillPassword     = tree.ID(autofillHits, "autofill-send-password")
	hitAutofillOTP          = tree.ID(autofillHits, "autofill-send-otp")
	hitAutofillText         = tree.ID(autofillHits, "autofill-send-text")
	hitAutofillWaitForTOTP  = tree.ID(autofillHits, "autofill-wait-totp")
	hitCancelTOTPWait       = tree.Sub(autofillHits, tree.Name("cancel-totp-wait"))
	hitAutofillEnter        = tree.ID(autofillHits, "autofill-enter")
	hitAutofillSkipConfirm  = tree.ID(autofillHits, "autofill-skip-confirm")
	hitAutofillSubmit       = tree.ID(autofillHits, "autofill-submit")
	hitAutofillCancel       = tree.ID(autofillHits, "autofill-cancel")
	hitAutofillClose        = tree.ID(autofillHits, "autofill-close")

	hitAutofillAllow        = tree.ID(autofillHits, "autofill-confirm-allow")
	hitAutofillDeny         = tree.ID(autofillHits, "autofill-confirm-deny")
	hitAutofillConfirmClose = tree.ID(autofillHits, "autofill-confirm-close")
	hitAutofillConfirmAway  = tree.ID(autofillHits, "autofill-confirm-dismiss")
)

var (
	hitAutofillEditList   = tree.Sub(autofillHits, tree.Name("autofill-edit"))   // + rule index
	hitAutofillDeleteList = tree.Sub(autofillHits, tree.Name("autofill-delete")) // + rule index
	hitAutofillToggleList = tree.Sub(autofillHits, tree.Name("autofill-toggle")) // + rule index
)

// autofillUI is the state of the rules, of the dialog that edits one, and of the
// question before one first sends.
type autofillUI struct {
	rules []*autofill.Rule
	// armed is whether any rule is on, so a terminal with none watches nothing.
	armed bool

	// The dialog: the rule it edits (nil adds one) and the fields.
	editing                     *autofill.Rule
	name, pattern, fixed, scope text.Editor
	send                        autofill.Send
	enter                       bool
	skipConfirm                 bool
	waitForTOTP                 bool
	totp                        totpWindows
	dialogError                 string
	dialogErrorSelection        ui.TextSelectionState // what the user selected of dialogError, to copy it
	// The dialog's fields are page fields: a row and a text for each, the text bound to the
	// editor above; fixedShown reveals the fixed text.
	rows        [4]ui.FormFieldState
	texts       [4]ui.Field
	bound       bool
	fixedShown  bool
	sendChoices [3]ui.Box

	ask  autofillAsk
	pick autofillPick
}

// autofillSendKinds are the ways a rule may answer, in the order the dialog
// shows them.
var autofillSendKinds = [...]struct {
	id   gfx.ID
	send autofill.Send
}{{hitAutofillPassword, autofill.SendPassword}, {hitAutofillOTP, autofill.SendOTP}, {hitAutofillText, autofill.SendText}}

// autofillAsk is a rule waiting for the user's word before it answers.
type autofillAsk struct {
	sessionID    uint32
	shell        Shell
	endpoint     sshconn.Endpoint
	row, version uint64
	inputSeq     uint64
	exec         *aiExec
	rule         *autofill.Rule
	line         string
}

func autofillSecretName(rule *autofill.Rule) string { return "autofill:" + rule.ID }

func (state *State) refreshAutofillArmed() {
	for i := range state.sessions {
		session := &state.sessions[i]
		if t := session.term; t != nil && t.totpWait != nil && (state.currentTOTPRule(session, t.totpWait.rule) == nil) {
			t.cancelTOTPWait()
			state.status = state.messages.Autofill.StatusTOTPCanceled
		}
	}
	state.autofillRules.armed = false
	for _, rule := range state.autofillRules.rules {
		if rule.Enabled {
			state.autofillRules.armed = true
		}
	}
}

// ---------------------------------------------------------------------------
// Watching a terminal

// scanAutofill looks at the line under the cursor once the shell has gone quiet.
func (state *State) scanAutofill(session *Session) {
	t := session.term
	if t.telnetLogin != nil || t.telnetLoginHandled {
		t.autofill.Skip()
		return
	}
	wait, pending := t.autofill.Pending(state.now())
	if !pending || wait > 0 {
		return
	}
	screen := t.screen
	cursor := screen.Cursor()
	_, rows := screen.Size()
	if screen.Modes().AltScreen || t.scrolledBack() || t.shell == nil || t.ended || cursor.Y < 0 || cursor.Y >= rows {
		t.autofill.Skip()
		return
	}
	line := screen.RowText(cursor.Y)
	if state.answerLoginPassword(session, line) {
		return
	}
	host := session.host
	rule := t.autofill.Scan(line, state.autofillRules.rules, func(rule *autofill.Rule) bool {
		return rule.AppliesTo(host.Label, host.Group)
	})
	if rule == nil {
		state.scanPasswordAssist(session, line)
		return
	}
	// A gateway may start directly at the asset menu. Protect the pending
	// login command even while the user is deciding whether to answer.
	if t.login.hasNext() {
		t.login.autofillPrompt = rule
	}
	if rule.SkipConfirm || t.autofill.Allowed(rule.ApprovalKey()) {
		t.autofill.Fired(rule.ID, line)
		state.sendAutofill(session, rule)
		return
	}
	if state.modal != modalNone {
		t.autofill.Retry(state.now()) // the question waits for the dialog in the way
		return
	}
	t.autofill.Fired(rule.ID, line)
	row, version := screen.LiveCursorStamp()
	state.autofillRules.ask = autofillAsk{
		sessionID: session.ID, shell: t.shell, endpoint: session.endpoint,
		row: row, version: version, inputSeq: t.execInputSeq, exec: t.exec, rule: rule, line: line,
	}
	state.modal = modalAutofillConfirm
	state.modalSession = session.ID
}

// scanPasswordAssist offers choices rather than answering automatically. Its
// prompt identity is separate from the rules' Fired state: a fresh retry prompt
// may reopen the list, but repainting a dismissed prompt must not.
func (state *State) scanPasswordAssist(session *Session, ruleLine string) {
	t := session.term
	if !state.passwordAssistOn() || t.autofill.HasInput() {
		return
	}
	prompt := t.passwordPromptAtCursor()
	if prompt == t.passwordOffered || !isAccountPasswordPrompt(prompt.line) {
		return
	}
	// A configured rule keeps ownership even when its answer was refused or
	// declined; the manual list must not bypass that rule's repeat protection.
	for _, rule := range state.autofillRules.rules {
		if rule.Enabled && rule.AppliesTo(session.host.Label, session.host.Group) && rule.Matches(ruleLine) {
			return
		}
	}
	if state.modal != modalNone || session.ID != state.activeSessionID || state.activeSection != sectionTerminal {
		t.autofill.Retry(state.now()) // no frames until the terminal can show the list
		return
	}
	if state.openPasswordPick(session, prompt) {
		t.passwordOffered = prompt
	}
}

// requestAutofillFrames asks for the one frame that looks at a prompt once the
// output has paused. A terminal that is quiet asks for nothing.
func (state *State) requestAutofillFrames(canvas *gfx.Canvas) {
	now := state.now()
	if !state.autofillRules.armed && !state.passwordAssistOn() && !state.loginPasswordOpen() {
		return
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		t := session.term
		if t == nil || t.shell == nil || t.ended || t.expectGuard || t.telnetLogin != nil || t.telnetLoginHandled {
			continue
		}
		// Only request a frame when a saved password could be offered.
		if !state.autofillRules.armed && !t.loginPassword.open && !state.passwordAssistWantsFrame(session) {
			continue
		}
		if wait, pending := t.autofill.Pending(now); pending && (wait > 0 ||
			state.modal == modalNone && state.activeSection == sectionTerminal && session.ID == state.activeSessionID) {
			canvas.RequestFrameIn(wait)
		}
	}
}

// passwordAssistWantsFrame reports whether the pause frame is worth asking for:
// something saved could be offered. It reads no screen text and makes no vault
// lookup, so an idle paint never pays for the offer. A host with its own saved
// password needs this frame too, even when there are no shared identities.
func (state *State) passwordAssistWantsFrame(session *Session) bool {
	t := session.term
	return t != nil && t.shell != nil && !t.ended && session.ID == state.activeSessionID &&
		state.activeSection == sectionTerminal && (len(state.credentials) > 0 ||
		t.passwordHint != "" && session.endpoint.Host != "" && state.secrets.vault != nil && state.secrets.vault.Len() > 0)
}

// Reloading settings rebuilds the rules. Approval follows the same compiled
// action, including its scope, even if the display name changed.
func (state *State) currentAutofillRule(session *Session, original *autofill.Rule) *autofill.Rule {
	for _, rule := range state.autofillRules.rules {
		if rule.Enabled && rule.ID == original.ID && rule.ApprovalKey() == original.ApprovalKey() &&
			rule.AppliesTo(session.host.Label, session.host.Group) {
			return rule
		}
	}
	return nil
}

// A reconnect or a later prompt can display exactly the same text.
func (ask autofillAsk) stillAtPrompt(session *Session) bool {
	t := session.term
	if t == nil || t.screen == nil || t.shell == nil || t.shell != ask.shell || t.ended ||
		session.disconnected || session.endpoint != ask.endpoint {
		return false
	}
	if t.execInputSeq != ask.inputSeq || t.autofill.HasInput() || t.preedit.Composing || t.injection.holding() ||
		t.expectGuard || t.telnetLogin != nil || t.telnetLoginHandled {
		return false
	}
	if t.transferHoldsInput || session.transfer.ownsRead || session.transferBusy() {
		return false
	}
	// An interrupt ends the watched command without advancing execInputSeq.
	// A past interruption must not block a later, unrelated prompt.
	if t.exec != ask.exec || len(t.rx) != 0 || t.screen.Modes().AltScreen || t.scrolledBack() {
		return false
	}
	select {
	case <-t.shell.Done():
		return false
	default:
	}
	row, version := t.screen.LiveCursorStamp()
	y := t.screen.Cursor().Y
	_, rows := t.screen.Size()
	return row == ask.row && version == ask.version && y >= 0 && y < rows && t.screen.RowText(y) == ask.line
}

func (state *State) clickAutofillConfirm(id gfx.ID) {
	ask := state.autofillRules.ask
	switch id {
	case hitAutofillAllow:
		session, ok := state.sessionByIDPointer(ask.sessionID)
		state.closeModal()
		if ok && ask.rule != nil && !state.appAccessBlocked() && ask.stillAtPrompt(session) {
			if rule := state.currentAutofillRule(session, ask.rule); rule != nil {
				session.term.autofill.Allow(rule.ApprovalKey())
				state.sendAutofill(session, rule)
			}
		}
	case hitAutofillDeny, hitAutofillConfirmClose, hitAutofillConfirmAway:
		state.closeModal()
		state.status = state.messages.Autofill.StatusDeclined
	default:
		return
	}
	state.showNextPrompt()
}

// sendAutofill answers the prompt with what the rule sends. The answer goes to
// the shell only, never to the broadcast peers, and is never recorded.
func (state *State) sendAutofill(session *Session, rule *autofill.Rule) {
	m := state.messages.Autofill
	var value string
	var result vaultResult
	switch rule.Send {
	case autofill.SendPassword:
		if session.endpoint.Host == "" {
			result = vaultMissing
		} else {
			value, result = state.vaultSecret(state.passwordName(session))
		}
	case autofill.SendOTP:
		if session.endpoint.Host == "" {
			result = vaultMissing
		} else {
			var secret otp.Secret
			secret, result = state.autofillSecret(session)
			if result == vaultFound {
				if secret.Command != "" {
					if session.term == nil || session.term.ended || session.term.shell == nil {
						state.status = m.StatusTOTPCanceled
						return
					}
					account := state.totpWindows().account(session.endpoint, secret)
					state.startAutofillOTPCommand(session, rule, secret, account)
					return
				}
				if secret.Kind == otp.TOTP && rule.WaitForTOTP {
					session.term.autofill.HoldPrompt(rule.ID)
					state.sendTOTP(session, rule, secret)
					return
				}
				var err error
				if value, err = secret.CodeWithError(state.options.WallNow()); err != nil {
					state.status = m.StatusTOTPCanceled
					return
				}
			}
		}
	case autofill.SendText:
		value, result = state.vaultSecret(autofillSecretName(rule))
	}
	switch result {
	case vaultFound:
	case vaultLocked:
		state.status = fmt.Sprintf(m.StatusLockedFmt, rule.Name)
		return
	default:
		state.status = fmt.Sprintf(m.StatusNoSecret, rule.Name)
		return
	}
	state.writeAutofill(session, rule, value)
}

func (state *State) writeAutofill(session *Session, rule *autofill.Rule, value string) bool {
	payload := []byte(value)
	if rule.Enter {
		payload = append(payload, '\r')
	}
	if session.term.sendSecret(payload) {
		state.status = fmt.Sprintf(state.messages.Autofill.StatusFiredFmt, rule.Name)
		return true
	}
	return false
}

type vaultResult uint8

const (
	vaultMissing vaultResult = iota
	vaultFound
	vaultLocked
)

// vaultSecret reads a secret without asking the user to unlock: an answer that
// needs the vault open waits for the user to open it.
func (state *State) vaultSecret(name string) (string, vaultResult) {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 {
		return "", vaultMissing
	}
	if vaultFile.NeedsConversion() || !vaultFile.KeyLoaded() {
		return "", vaultLocked
	}
	value, found, err := vaultFile.GetIfKeyLoaded(name)
	switch {
	case errors.Is(err, vault.ErrNeedsConversion):
		return "", vaultLocked
	case err != nil || !found:
		return "", vaultMissing
	}
	return value, vaultFound
}

// autofillSecret reads the OTP settings. A counter-based secret
// moves on with every code used, or the next one would repeat.
func (state *State) autofillSecret(session *Session) (otp.Secret, vaultResult) {
	name := state.otpSecretName(session)
	value, result := state.vaultSecret(name)
	if result != vaultFound {
		return otp.Secret{}, result
	}
	secret, err := otp.Parse(value)
	if err != nil {
		return otp.Secret{}, vaultMissing
	}
	if secret.Kind == otp.HOTP {
		if err := state.secrets.vault.Set(name, secret.Next().String()); err != nil {
			state.status = fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
		}
	}
	return secret, vaultFound
}

// ---------------------------------------------------------------------------
// The rule dialog

func (state *State) openAutofillDialog(rule *autofill.Rule) {
	form := &state.autofillRules
	form.editing = rule
	form.name, form.pattern, form.fixed, form.scope = text.Editor{}, text.Editor{}, text.Editor{}, text.Editor{}
	form.send, form.enter, form.skipConfirm = autofill.SendPassword, true, false
	form.waitForTOTP = rule != nil && rule.WaitForTOTP
	form.dialogError, form.fixedShown = "", false
	if rule != nil {
		form.name.Insert(rule.Name)
		form.pattern.Insert(rule.Pattern)
		form.scope.Insert(strings.Join(rule.Scope, ", "))
		form.send, form.enter, form.skipConfirm = rule.Send, rule.Enter, rule.SkipConfirm
	}
	state.modal = modalAutofillRule
}

// The prompts of the two commands that ask for a password after login. sudo
// tags its prompt, and the answer is the account's own password. su prints a bare
// Password: line, and the answer is root's, which is not saved anywhere else, so
// that preset sends a fixed text. Both are anchored at the start of the line, so
// a program that only mentions a password is not taken for the prompt.
const (
	sudoPromptPattern = autofill.SudoPromptPattern
	suPromptPattern   = autofill.SuPromptPattern
)

// openAutofillSudoPreset opens the rule dialog filled in for sudo's prompt.
func (state *State) openAutofillSudoPreset() {
	state.openAutofillDialog(nil)
	form := &state.autofillRules
	form.name.Insert(state.messages.Autofill.PresetSudoName)
	form.pattern.Insert(sudoPromptPattern)
	form.send = autofill.SendPassword
}

func (state *State) clickAutofillDialog(id gfx.ID) {
	form := &state.autofillRules
	switch id {
	case hitAutofillSubmit:
		state.submitAutofillRule()
	case hitAutofillCancel, hitAutofillClose:
		state.closeModal()
	case hitAutofillPassword:
		form.send = autofill.SendPassword
	case hitAutofillOTP:
		form.send = autofill.SendOTP
	case hitAutofillText:
		form.send = autofill.SendText
	case hitAutofillEnter:
		form.enter = !form.enter
	case hitAutofillWaitForTOTP:
		form.waitForTOTP = !form.waitForTOTP
	case hitAutofillSkipConfirm:
		form.skipConfirm = !form.skipConfirm
	}
}

func (state *State) submitAutofillRule() {
	form, m := &state.autofillRules, state.messages.Autofill
	fail := func(message string) { form.dialogError = message }
	name := cleanSnippetText(form.name.String(), maxAutofillName)
	pattern := strings.TrimSpace(form.pattern.String())
	if name == "" {
		fail(m.ErrorName)
		return
	}
	if _, err := autofill.Validate(pattern); err != nil {
		switch syntaxMessage, isSyntax := autofill.IsSyntax(err); {
		case errors.Is(err, autofill.ErrEmpty):
			fail(m.ErrorPattern)
		case errors.Is(err, autofill.ErrTooLong):
			fail(m.ErrorTooLong)
		case errors.Is(err, autofill.ErrMatchesEmpty):
			fail(m.ErrorMatchesAll)
		case isSyntax:
			fail(fmt.Sprintf(m.ErrorInvalidFmt, syntaxMessage))
		default:
			fail(fmt.Sprintf(m.ErrorInvalidFmt, err))
		}
		return
	}
	if form.editing == nil && len(form.rules) >= autofill.MaxRules {
		fail(m.ErrorTooMany)
		return
	}
	scope, unknown := state.parseAutofillScope(form.scope.String())
	if unknown != "" {
		fail(fmt.Sprintf(m.ErrorScopeFmt, unknown))
		return
	}
	fixed := strings.TrimRight(form.fixed.String(), "\r\n")
	if utf8.RuneCountInString(fixed) > maxAutofillText {
		fixed = string([]rune(fixed)[:maxAutofillText])
	}
	rule := &autofill.Rule{
		Name: name, Pattern: pattern, Send: form.send, Scope: scope,
		Enter: form.enter, SkipConfirm: form.skipConfirm, WaitForTOTP: form.send == autofill.SendOTP && form.waitForTOTP,
	}
	if edited := form.editing; edited != nil {
		rule.ID, rule.Enabled = edited.ID, edited.Enabled
	} else {
		rule.ID = state.nextAutofillID()
	}
	hadText := form.editing != nil && form.editing.Send == autofill.SendText
	if rule.Send == autofill.SendText && (fixed != "" || !hadText) {
		if fixed == "" {
			fail(m.ErrorFixedText)
			return
		}
		if message := state.storeAutofillText(rule, fixed); message != "" {
			fail(message)
			return
		}
	}
	if hadText && rule.Send != autofill.SendText && state.secrets.vault != nil {
		_ = state.secrets.vault.Delete(autofillSecretName(rule))
	}
	_ = rule.Compile()
	if form.editing != nil {
		for index, existing := range form.rules {
			if existing == form.editing {
				form.rules[index] = rule
			}
		}
	} else {
		form.rules = append(form.rules, rule)
	}
	state.closeModal()
	state.refreshAutofillArmed()
	state.save()
}

// storeAutofillText keeps a rule's fixed text in the vault, and says what went
// wrong in words if it cannot.
func (state *State) storeAutofillText(rule *autofill.Rule, value string) string {
	m := state.messages.Autofill
	vaultFile := state.secrets.vault
	switch {
	case vaultFile == nil:
		return fmt.Sprintf(m.ErrorVaultFmt, "—")
	case vaultFile.NeedsConversion():
		return m.ErrorVaultLocked
	default:
		if err := vaultFile.Prepare(); err != nil {
			return fmt.Sprintf(m.ErrorVaultFmt, state.vaultErrorText(err))
		}
	}
	if err := vaultFile.Set(autofillSecretName(rule), value); err != nil {
		return fmt.Sprintf(m.ErrorVaultFmt, state.vaultErrorText(err))
	}
	return ""
}

// parseAutofillScope splits the scope field into host and group names. It
// returns the first name that matches no host or group.
func (state *State) parseAutofillScope(value string) (scope []string, unknown string) {
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		known := false
		for _, host := range state.hosts {
			if strings.EqualFold(host.Label, part) || strings.EqualFold(host.Group, part) {
				known = true
				break
			}
		}
		if !known {
			return nil, part
		}
		if len(scope) < maxAutofillScope {
			scope = append(scope, part)
		}
	}
	return scope, ""
}

// nextAutofillID is an id no other device will pick for a rule of its own.
func (state *State) nextAutofillID() string {
	var raw [4]byte
	_, _ = rand.Read(raw[:])
	return "r" + hex.EncodeToString(raw[:])
}

func (state *State) toggleAutofillRule(index int) {
	rules := state.autofillRules.rules
	if index < 0 || index >= len(rules) {
		return
	}
	rules[index].Enabled = !rules[index].Enabled
	state.refreshAutofillArmed()
	state.save()
}

func (state *State) deleteAutofillRule(index int) {
	rules := state.autofillRules.rules
	if index < 0 || index >= len(rules) {
		return
	}
	if rules[index].Send == autofill.SendText && state.secrets.vault != nil {
		_ = state.secrets.vault.Delete(autofillSecretName(rules[index]))
	}
	state.autofillRules.rules = append(rules[:index:index], rules[index+1:]...)
	state.refreshAutofillArmed()
	state.save()
}

func (state *State) sendKindName(send autofill.Send) string {
	m := state.messages.Autofill
	switch send {
	case autofill.SendOTP:
		return m.SendOTP
	case autofill.SendText:
		return m.SendText
	}
	return m.SendPassword
}

// ---------------------------------------------------------------------------
// Painting

func (state *State) declareAutofillDialog() {
	m := state.messages.Autofill
	form := &state.autofillRules
	title := m.DialogAddTitle
	if form.editing != nil {
		title = m.DialogEditTitle
	}
	row := dialogRowHeight(ui.PageTheme())
	body := 3*row + 58 + 2*dialogCheckRowHeight // name, pattern and scope; the sending choice; two boxes
	if form.send == autofill.SendText {
		body += row
	} else if form.send == autofill.SendOTP {
		body += dialogCheckRowHeight
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 600, "", withError(body, form.dialogError))
	// No scrim dismiss: a press beside the form must not discard its input.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 600, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitAutofillClose, InitialFocusID: hitAutofillName,
	})
	dialog.Body(func() { state.declareAutofillBody() })
	dialog.Footer(func() {
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickAutofillDialog(hitAutofillCancel) })
		}
		if dialogButton(m.Save, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickAutofillDialog(hitAutofillSubmit) })
		}
	})
}

// declareAutofillBody lays out the rule editor: the name and pattern fields, the
// sending choice, the fixed text when it sends one, the scope and the checkboxes.
func (state *State) declareAutofillBody() {
	m, pal := state.messages.Autofill, state.pal
	form := &state.autofillRules
	column := ui.Column().Fill().PadSides(2, 4, 0, 4)
	column.Children(func() {
		state.declareAutofillField(0, hitAutofillName, m.Name, m.NamePlaceholder, false)
		state.declareAutofillField(1, hitAutofillPattern, m.Pattern, m.PatternPlaceholder, false)
		ui.Text(m.Send).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(18).MarginSides(0, 0, 4, 2)
		ui.Row().Gap(8).Height(30).MarginSides(0, 0, 8, 0).Children(func() {
			for index, kind := range autofillSendKinds {
				border, width := withAlpha(pal.line, 0.9), float32(1)
				if form.send == kind.send {
					border, width = pal.accent, 2
				}
				form.sendChoices[index] = ui.Row().Grow(1).Height(30).Items(ui.Center).PadX(12).Background(pal.terminal).
					Radius(radius.control).Border(width, border).Children(func() {
					ui.Text(state.sendKindName(kind.send)).FontSize(metrics.FontSizeM).Color(pal.text)
				})
			}
		})
		if form.send == autofill.SendText {
			placeholder := ""
			if form.editing != nil && form.editing.Send == autofill.SendText {
				placeholder = m.FixedTextHint
			}
			state.declareAutofillField(2, hitAutofillFixed, m.FixedText, placeholder, true)
		}
		state.declareAutofillField(3, hitAutofillScope, m.Scope, m.ScopePlaceholder, false)
		state.declareDialogCheck(hitAutofillEnter, m.Enter, form.enter, dialogCheckGapAbove, dialogCheckGapBelow)
		if form.send == autofill.SendOTP {
			state.declareDialogCheck(hitAutofillWaitForTOTP, m.WaitForTOTP, form.waitForTOTP, dialogCheckGapAbove, dialogCheckGapBelow)
		}
		state.declareDialogCheck(hitAutofillSkipConfirm, m.SkipConfirm, form.skipConfirm, dialogCheckGapAbove, dialogCheckGapBelow)
		if form.dialogError != "" {
			ui.TextSelectionArea(&form.dialogErrorSelection).Children(func() {
				ui.Text(form.dialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.danger).LineHeight(18).MarginSides(15, 0, 0, 0)
			})
		}
	})
	column.DrawOver(func(d *ui.DrawContext) {
		canvas := d.Canvas
		for index, kind := range autofillSendKinds {
			canvas.HitWithOptions(kind.id, form.sendChoices[index].Rect(), state.sendKindName(kind.send), gfx.HitOptions{Role: gfx.RoleButton, Selected: form.send == kind.send})
		}
	})
}

// declareAutofillField declares field i of the rule dialog: a labelled row around a page text
// bound to the rule's editor, in the invalid look while the dialog shows an error. A secret one has a
// button that reveals it.
func (state *State) declareAutofillField(i int, id gfx.ID, label, placeholder string, secret bool) {
	form, m := &state.autofillRules, state.messages
	if !form.bound {
		form.texts[0].Bind(&form.name)
		form.texts[1].Bind(&form.pattern)
		form.texts[2].Bind(&form.fixed)
		form.texts[3].Bind(&form.scope)
		form.bound = true
	}
	field := &form.texts[i]
	field.Invalid = form.dialogError != ""
	field.Secure = secret && !form.fixedShown
	ui.FormField(&form.rows[i], label).FillWidth().Height(dialogRowHeight(ui.PageTheme())).Children(func() {
		box := ui.TextField(field, label, placeholder, ui.WithID(id))
		if secret {
			icon, name := lucideIcons[iconEye], m.ShowSecret
			if form.fixedShown {
				icon, name = lucideIcons[iconEyeOff], m.HideSecret
			}
			box.Action(icon, name)
			if box.ActionClicked() {
				form.fixedShown = !form.fixedShown
			}
		}
	})
}

func (state *State) declareAutofillConfirm() {
	m := state.messages.Autofill
	ask := state.autofillRules.ask
	address := ""
	if session, ok := state.sessionByIDPointer(ask.sessionID); ok {
		address = session.Address
	}
	name := ""
	if ask.rule != nil {
		name = ask.rule.Name
	}
	description := fmt.Sprintf(m.ConfirmFmt, name, address)
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 560, description, 92)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.ConfirmTitle, Description: description, Width: 560, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitAutofillConfirmAway, CloseID: hitAutofillConfirmClose, InitialFocusID: hitAutofillDeny,
	})
	dialog.Body(func() { state.declareAutofillConfirmBody() })
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitAutofillDeny, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitAutofillAllow, Label: m.ConfirmAllow},
		)
	})
}

// declareAutofillConfirmBody lays out what would be sent and the line that
// prompted it.
func (state *State) declareAutofillConfirmBody() {
	m, pal := state.messages.Autofill, state.pal
	ask := state.autofillRules.ask
	kind := ""
	if ask.rule != nil {
		kind = state.sendKindName(ask.rule.Send)
	}
	ui.Column().Fill().Children(func() {
		ui.Textf(m.ConfirmSendsFmt, kind).FontSize(metrics.FontSizeM).Color(pal.text).LineHeight(20)
		ui.Row().Height(58).Shrink(0).Items(ui.Center).PadX(11).MarginSides(8, 0, 0, 0).
			Border(1, pal.line).Background(pal.surface).Radius(radius.control).Children(func() {
			ui.Text(m.ConfirmLine + ": " + clipboardPreview(ask.line)).FontSize(metrics.FontSizeS).Color(pal.text)
		})
	})
}

// paintAutofillSettings is the Autofill rules group of Settings.
func (state *State) paintAutofillSettings(page *settingsPage) {
	m := state.messages.Autofill
	rules := state.autofillRules.rules
	page.group(m.Group, func() {
		page.actionRow(m.Row, fmt.Sprintf(state.messages.RuleManagement.CountFmt, len(rules)), false,
			components.ButtonAction{ID: hitSettingsAutofillManage, Label: state.messages.RuleManagement.Manage, Variant: components.ButtonDefault})
		full := len(rules) >= autofill.MaxRules
		page.actionRow(m.Row, m.RowDescription, full,
			components.ButtonAction{ID: hitSettingsAutofillSudo, Label: m.PresetSudo, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitSettingsAutofillAdd, Label: m.Add, Variant: components.ButtonDefault})
		// Saved passwords offered at a prompt are filling in too, by choice.
		page.demoToggleRow(settingsDemoPasswordHint, state.messages.Tools.PasswordHintRow, state.messages.Tools.PasswordHintDescription, !state.passwordHintOff, hitSettingsPasswordHintToggle)
	})
}

// ---------------------------------------------------------------------------
// The state file

type savedAutofill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Pattern     string   `json:"pattern"`
	Send        string   `json:"send"`
	Enter       bool     `json:"enter,omitempty"`
	Enabled     bool     `json:"enabled,omitempty"`
	Scope       []string `json:"scope,omitempty"`
	WaitForTOTP bool     `json:"wait_for_totp,omitempty"`
}

func (state *State) saveAutofillRules(saved *savedState) {
	for _, rule := range state.autofillRules.rules {
		saved.Autofill = append(saved.Autofill, savedAutofill{
			ID: rule.ID, Name: rule.Name, Pattern: rule.Pattern, Send: rule.Send.String(),
			Enter: rule.Enter, Enabled: rule.Enabled, Scope: rule.Scope, WaitForTOTP: rule.WaitForTOTP,
		})
		if rule.SkipConfirm {
			if saved.AutofillApprovals == nil {
				saved.AutofillApprovals = make(map[string]string)
			}
			saved.AutofillApprovals[rule.ID] = rule.ApprovalKey()
		}
	}
}

// restoreAutofill loads the rules of a saved state. A rule that is damaged, or
// whose pattern would not be accepted today, is dropped: it could answer a
// prompt it was never meant to.
func (state *State) restoreAutofill(saved savedState) {
	clear(state.autofillRules.rules)
	state.autofillRules.rules = state.autofillRules.rules[:0]
	seen := map[string]bool{}
	for _, entry := range saved.Autofill {
		rule := &autofill.Rule{
			ID: entry.ID, Name: cleanSnippetText(entry.Name, maxAutofillName), Pattern: entry.Pattern,
			Send: autofill.SendFromString(entry.Send), Enter: entry.Enter, Enabled: entry.Enabled, Scope: entry.Scope, WaitForTOTP: entry.Send == "otp" && entry.WaitForTOTP,
		}
		if rule.ID == "" || seen[rule.ID] || rule.Name == "" || rule.Send == 0 ||
			len(state.autofillRules.rules) >= autofill.MaxRules || rule.Compile() != nil {
			continue
		}
		rule.SkipConfirm = saved.AutofillApprovals[rule.ID] == rule.ApprovalKey()
		seen[rule.ID] = true
		state.autofillRules.rules = append(state.autofillRules.rules, rule)
	}
	state.refreshAutofillArmed()
}
