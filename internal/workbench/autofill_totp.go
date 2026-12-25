package workbench

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/autofill"
	"motty/internal/otp"
	"motty/internal/sshconn"
)

// Two saved hosts can use the same seed under different vault names. Match
// the decoded key and generator settings, not the labels or the current code.
type totpAccount struct {
	endpoint       sshconn.Endpoint
	key            [32]byte
	algorithm      string
	digits, period int
}

// Only the window thread accesses these, including across windows in a Group.
type totpWindows struct {
	salt []byte
	used map[totpAccount]time.Time
}

func (state *State) totpWindows() *totpWindows {
	if group := state.options.Group; group != nil {
		return &group.totp
	}
	return &state.autofillRules.totp
}

func (w *totpWindows) account(endpoint sshconn.Endpoint, secret otp.Secret) totpAccount {
	if w.used == nil {
		w.used = make(map[totpAccount]time.Time)
		w.salt = make([]byte, 32)
		rand.Read(w.salt)
	}
	mac := hmac.New(sha256.New, w.salt)
	mac.Write(secret.Fingerprint())
	a := totpAccount{endpoint: endpoint, algorithm: secret.Algorithm, digits: secret.Digits, period: secret.Period}
	copy(a.key[:], mac.Sum(nil))
	return a
}

type pendingOTPCommand struct {
	request   <-chan otp.Result
	password  string
	ruleID    string
	session   uint32
	secret    otp.Secret
	account   totpAccount
	shell     Shell
	row, ver  uint64
	started   time.Duration
	windowEnd time.Time
}

type totpWait struct {
	rule         *autofill.Rule
	command      *pendingOTPCommand
	shell        Shell
	account      totpAccount
	row, version uint64
	due          time.Duration
	contended    bool
	stop         func()
}

// A settings reload rebuilds every rule. Recheck the approved action and
// its scope against the live configuration, even if only the name changed.
func (state *State) currentTOTPRule(session *Session, original *autofill.Rule) *autofill.Rule {
	for _, rule := range state.autofillRules.rules {
		if rule.ID == original.ID && rule.ApprovalKey() == original.ApprovalKey() &&
			rule.Enabled && rule.AppliesTo(session.host.Label, session.host.Group) &&
			(rule.SkipConfirm || session.term.autofill.Allowed(rule.ApprovalKey())) {
			return rule
		}
	}
	return nil
}

func (state *State) sendTOTP(session *Session, original *autofill.Rule, secret otp.Secret) {
	t := session.term
	rule := state.currentTOTPRule(session, original)
	if rule == nil || t.autofill.HasInput() || t.injection.holding() || t.preedit.Composing ||
		t.transferHoldsInput || t.ended || t.shell == nil {
		state.status = state.messages.Autofill.StatusTOTPCanceled
		return
	}
	account := state.totpWindows().account(session.endpoint, secret)
	if secret.Command != "" {
		state.startAutofillOTPCommand(session, rule, secret, account)
		return
	}
	delay, _ := state.writeFreshTOTP(account, secret, 0, func(code string) bool {
		return state.writeAutofill(session, rule, code)
	})
	if delay > 0 {
		t.cancelTOTPWait()
		row, version := t.screen.LiveCursorStamp()
		t.totpWait = &totpWait{
			rule: rule, shell: t.shell, account: account, row: row, version: version,
			due: state.now() + delay, stop: state.scheduleWake(delay),
		}
	}
}

// startAutofillOTPCommand starts a command source without blocking Wake.
// The helper result is polled from the same per-terminal TOTP wait.
func (state *State) startAutofillOTPCommand(session *Session, rule *autofill.Rule, secret otp.Secret, account totpAccount) {
	t := session.term
	t.cancelTOTPWait()
	row, version := t.screen.LiveCursorStamp()
	wall := state.options.WallNow()
	if until, used := state.totpWindows().used[account]; used && until.After(wall) {
		delay := until.Sub(wall)
		t.totpWait = &totpWait{rule: rule, shell: t.shell, account: account, row: row, version: version, due: state.now() + delay, stop: state.scheduleWake(delay)}
		return
	}
	cmd := &pendingOTPCommand{ruleID: rule.ID, session: session.ID, secret: secret, account: account, shell: t.shell, row: row, ver: version, started: state.now(), windowEnd: wall.Add(secret.Remaining(wall))}
	cmd.request = secret.RequestAsync(wall)
	t.totpWait = &totpWait{rule: rule, command: cmd, shell: t.shell, account: account, row: row, version: version, due: state.now(), stop: state.scheduleWake(time.Millisecond)}
}

// Autofill and timed login steps share one code window. A positive delay
// requests a retry. Only a successful write consumes the current code.
func (state *State) writeFreshTOTP(account totpAccount, secret otp.Secret, minValidity time.Duration, write func(string) bool) (time.Duration, bool) {
	windows := state.totpWindows()
	now := state.options.WallNow().Round(0)
	for key, until := range windows.used {
		if !until.After(now) {
			delete(windows.used, key)
		}
	}
	if until, used := windows.used[account]; used {
		return until.Sub(now), false
	}
	remaining := secret.Remaining(now)
	if remaining <= minValidity {
		return remaining, false
	}
	code, err := secret.CodeWithError(now)
	if err != nil || code == "" {
		return 0, false
	}
	if !write(code) {
		return 0, false
	}
	windows.used[account] = now.Add(remaining)
	return 0, true
}

// writeFreshTOTPWithError is writeFreshTOTP with external-source failures
// surfaced. A prompt handler calls it directly instead of preflighting Code()
// before the validity check, which would run a command for a code that is
// about to be skipped at the end of a window.
func (state *State) writeFreshTOTPWithError(account totpAccount, secret otp.Secret, minValidity time.Duration, write func(string) bool) (time.Duration, bool, error) {
	windows := state.totpWindows()
	now := state.options.WallNow().Round(0)
	for key, until := range windows.used {
		if !until.After(now) {
			delete(windows.used, key)
		}
	}
	if until, used := windows.used[account]; used {
		return until.Sub(now), false, nil
	}
	remaining := secret.Remaining(now)
	if remaining <= minValidity {
		return remaining, false, nil
	}
	code, err := secret.CodeWithError(now)
	if err != nil {
		return 0, false, err
	}
	if !write(code) {
		return 0, false, nil
	}
	windows.used[account] = now.Add(remaining)
	return 0, true, nil
}

// Only resume after pumping the shell. A timer wakes the window; it never
// writes to a shell captured before the wait.
func (state *State) advanceTOTPWait(session *Session) {
	t := session.term
	wait := t.totpWait
	row, version := t.screen.LiveCursorStamp()
	if t.shell != wait.shell || row != wait.row || version != wait.version || t.screen.Modes().AltScreen ||
		t.preedit.Composing || t.autofill.HasInput() || t.ended || session.disconnected {
		t.cancelTOTPWait()
		state.status = state.messages.Autofill.StatusTOTPCanceled
		return
	}
	if wait.command != nil {
		state.advanceAutofillOTPCommand(session, wait)
		return
	}
	if state.now() < wait.due {
		return
	}
	t.cancelTOTPWait()
	// An approved wait follows the live prompt even when reading history.
	_, line, live := t.screen.LiveCursorRow()
	if !live || !wait.rule.Matches(line) {
		state.status = state.messages.Autofill.StatusTOTPCanceled
		return
	}
	value, result := state.vaultSecret(state.otpSecretName(session))
	if result != vaultFound {
		state.status = state.messages.Autofill.StatusTOTPCanceled
		return
	}
	secret, ok := parsePasswordTOTP(value)
	if !ok || state.totpWindows().account(session.endpoint, secret) != wait.account {
		state.status = state.messages.Autofill.StatusTOTPCanceled
		return
	}
	// Another tab may have claimed the new period in this same wake.
	state.sendTOTP(session, wait.rule, secret)
	if t.totpWait != nil {
		t.totpWait.contended = true
	}
}

func (state *State) advanceAutofillOTPCommand(session *Session, wait *totpWait) {
	t, cmd := session.term, wait.command
	if cmd == nil || cmd.request == nil {
		t.cancelTOTPWait()
		return
	}
	select {
	case result := <-cmd.request:
		t.cancelTOTPWait()
		wall := state.options.WallNow()
		if !wall.Before(cmd.windowEnd) {
			// A result from the previous window must not be typed now.
			state.sendTOTP(session, wait.rule, cmd.secret)
			return
		}
		if result.Err != nil || result.Code == "" {
			state.status = state.messages.Autofill.StatusTOTPCanceled
			return
		}
		_, line, live := t.screen.LiveCursorRow()
		rule := state.currentTOTPRule(session, wait.rule)
		if !live || rule == nil || !wait.rule.Matches(line) {
			state.status = state.messages.Autofill.StatusTOTPCanceled
			return
		}
		if until, used := state.totpWindows().used[cmd.account]; used && until.After(wall) {
			state.sendTOTP(session, wait.rule, cmd.secret)
			return
		}
		if !state.writeAutofill(session, rule, result.Code) {
			state.status = state.messages.Autofill.StatusTOTPCanceled
			return
		}
		state.totpWindows().used[cmd.account] = cmd.windowEnd
	default:
		if cmd.started+expectTimeout < state.now() {
			t.cancelTOTPWait()
			state.status = state.messages.Autofill.StatusTOTPCanceled
			return
		}
		wait.stop = state.scheduleWake(expectCodeInterval)
	}
}

func (t *terminal) cancelTOTPWait() {
	if t.totpWait != nil {
		if t.totpWait.stop != nil {
			t.totpWait.stop()
		}
		t.totpWait = nil
	}
}

func (state *State) totpWaitLabel(wait *totpWait, remaining time.Duration) string {
	format := state.messages.Autofill.CancelTOTPWaitFmt
	if wait.contended {
		format = state.messages.Autofill.TOTPInUseFmt
	}
	return fmt.Sprintf(format, int((remaining+time.Second-1)/time.Second))
}

func (state *State) declareTOTPWait(session *Session, width, top float32) {
	wait := session.term.totpWait
	if wait == nil {
		return
	}
	remaining := max(0, wait.due-state.now())
	label := state.totpWaitLabel(wait, remaining)
	ui.Button(label).XSmall().Secondary().Hit(hitCancelTOTPWait.At(int(session.ID)), label).
		Absolute().Top(top + 6).Right(12).MaxWidth(max(0, width-18))
	ui.Canvas().RequestFrameIn(min(remaining, time.Second))
}

func (state *State) clickCancelTOTPWait(id gfx.ID) bool {
	index, ok := id.In(hitCancelTOTPWait)
	if !ok {
		return false
	}
	if session, found := state.sessionByIDPointer(uint32(index)); found && session.term != nil && session.term.totpWait != nil {
		session.term.cancelTOTPWait()
		state.status = state.messages.Autofill.StatusTOTPCanceled
		state.pendingFocus = state.activeTerminalFocusHit()
	}
	return true
}
