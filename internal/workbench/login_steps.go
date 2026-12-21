package workbench

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"motty/internal/cmdhistory"
	"motty/internal/vault"
)

// A plan is specific to one saved SSH host. Keep responses in the vault and
// only a device-local approval for the exact host and plan in the profile.
const maxExpectSteps = 6
const expectTimeout = 30 * time.Second
const maxExpectDelayMS = 60000

type savedLoginSteps struct {
	Approval string `json:"approval,omitempty"`
	Draft    string `json:"draft,omitempty"`
}

func (p savedLoginSteps) key() string { return cmp.Or(p.Approval, p.Draft) }

type expectPlan struct {
	Steps []expectStep
}

type expectStep struct {
	Reply   string
	TOTP    bool
	DelayMS int
}

func expectName(host Host) string { return hostSecretName(host.CatalogID, "login-expect") }

func expectApproval(h Host, raw string) string {
	b, _ := json.Marshal([]string{h.CatalogID, h.Address, fmt.Sprint(h.Port), h.User, h.Credential, h.Identity, fmt.Sprint(h.ViaSSH), raw})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func validStepDelay(ms int) bool { return ms >= 1 && ms <= maxExpectDelayMS }

func (p expectPlan) validate(m expectLabels) string {
	if len(p.Steps) == 0 || len(p.Steps) > maxExpectSteps {
		return m.invalid
	}
	for _, s := range p.Steps {
		if !validStepDelay(s.DelayMS) {
			return m.invalidDelay
		}
		if s.TOTP && s.Reply != "" || !s.TOTP && (strings.TrimSpace(s.Reply) == "" || !validSingleLineCommand(s.Reply)) {
			return m.invalid
		}
	}
	return ""
}

// Recheck the vault entry before each send. Only decode it on load.
func (state *State) approvedSteps(h Host, key string) (string, bool) {
	if key == "" || !h.isSSH() || h.bootTerminal() {
		return "", false
	}
	raw, result := state.vaultSecret(expectName(h))
	return raw, result == vaultFound && expectApproval(h, raw) == key
}

func (state *State) readExpect(h Host, key string) (expectPlan, bool) {
	raw, ok := state.approvedSteps(h, key)
	if !ok {
		return expectPlan{}, false
	}
	return state.decodeExpect(raw)
}

func (state *State) decodeExpect(raw string) (expectPlan, bool) {
	var p expectPlan
	ok := json.Unmarshal([]byte(raw), &p) == nil && p.validate(state.expectText()) == ""
	return p, ok
}

// Stage the plan in the same vault transaction as the host and its OTP secret.
func (state *State) expectChanges(h *Host, previous *Host) ([]vault.Change, string) {
	d := &state.editor.expect
	m := state.expectText()
	if d.unavailable {
		if previous != nil && sameEndpoint(*previous, *h) {
			h.loginSteps = previous.loginSteps
			return nil, ""
		}
		return nil, m.locked
	}
	if !state.editor.showExpect() || len(d.rows) == 0 {
		if previous != nil && previous.loginSteps.key() != "" {
			return []vault.Change{{Name: expectName(*previous), Delete: true}}, ""
		}
		return nil, ""
	}
	if d.enabled && hasLoginCommand(h.LoginCommand) {
		return nil, m.conflict
	}
	p := d.plan()
	if msg := p.validate(m); msg != "" {
		return nil, msg
	}
	if state.secrets.vault == nil {
		return nil, m.locked
	}
	b, _ := json.Marshal(p)
	key := expectApproval(*h, string(b))
	if d.enabled {
		h.loginSteps.Approval = key
	} else {
		h.loginSteps.Draft = key
	}
	if previous != nil && key == d.loadedKey {
		if d.review && !d.enabled {
			h.loginSteps.Draft = previous.loginSteps.key()
		}
		return nil, ""
	}
	return []vault.Change{{Name: expectName(*h), Value: string(b)}}, ""
}

// Only the window thread advances a sequence. No buffered terminal transcript
// or generated code is kept.
type expectRun struct {
	approval         string
	plan             expectPlan
	step             int
	beforePrompt     string
	deadline, sendAt time.Duration
	rejected         bool
	row, version     uint64
	waitAccount      *totpAccount
	wakeAt           time.Duration
	wake             func()
}

func (t *terminal) stopExpect() {
	if e := t.expect; e != nil {
		if e.wake != nil {
			e.wake()
		}
		t.expect = nil
		t.autofill.Skip()
		t.triggers.ClearPending()
	}
}

func (state *State) armExpect(s *Session) {
	t := s.term
	if v := state.secrets.vault; v != nil && !v.KeyLoaded() {
		// Only use an already unlocked keystore on background reconnect.
		_ = v.PrepareIfUnlocked()
	}
	p, ok := state.readExpect(s.host, s.host.loginSteps.Approval)
	if !ok {
		state.status = state.expectText().locked
		return
	}
	t.expect = &expectRun{approval: s.host.loginSteps.Approval, plan: p}
	state.startExpectStep(t, 0)
}

// A delayed write and a wait for a fresh code use the same timer.
func (e *expectRun) schedule(state *State, at time.Duration) {
	if e.wakeAt == at {
		return
	}
	if e.wake != nil {
		e.wake()
	}
	e.wakeAt = at
	e.wake = state.scheduleWake(at - state.now())
}

func (state *State) startExpectStep(t *terminal, index int) {
	e := t.expect
	e.step, e.rejected, e.waitAccount = index, false, nil
	e.sendAt = state.now() + time.Duration(e.plan.Steps[index].DelayMS)*time.Millisecond
	e.deadline = e.sendAt + expectTimeout
	e.row, e.version = t.screen.LiveCursorStamp()
	e.schedule(state, e.sendAt)
}

// A timer does not imply that authentication succeeded. Stop on known
// failures, password retries and interactive prompts for a different action.
var expectFailure = regexp.MustCompile(`(?i)\b(?:permission denied|access denied|authentication (?:failed|failure)|invalid (?:otp|code|token|verification code)|incorrect (?:otp|code|password)|try again)\b|(?:验证|驗證|认证|認證|登录|登入|验证码|驗證碼|密码|密碼)(?:失败|失敗|错误|錯誤|不匹配|已过期|已過期)`)

// A menu item mentioning OTP is not itself a request for a code.
var codePrompt = regexp.MustCompile(`(?i)^(?:` +
	`(?:(?:please +)?(?:enter|input|provide|type) +(?:your +|the +)?)?(?:(?:authenticator|verification|security|one[- ]time|totp|otp) +)?(?:otp|totp|code|token|passcode|one[- ]time password)` +
	`|(?:请|請)?(?:输入|輸入)? *(?:手机|手機|动态|動態|一次性|身份验证|身份驗證|安全)? *(?:验证码|驗證碼|校验码|校驗碼|动态口令|動態口令|一次性口令|令牌 *(?:otp)?|otp|totp)` +
	`) *[:：]$`)

func (e *expectRun) echo(line string) bool {
	if e.step == 0 {
		return false
	}
	prev := e.plan.Steps[e.step-1]
	return !prev.TOTP && isEchoOfLoginLine(line, prev.Reply, e.beforePrompt)
}

// A nonempty status ends the sequence. Otherwise keep waiting for output or a wake.
func (state *State) advanceExpect(s *Session, pending, stopped bool) string {
	t, e := s.term, s.term.expect
	now := state.now()
	m := state.expectText()
	if stopped || e.rejected || t.shell == nil || t.ended || s.disconnected || t.screen.Modes().AltScreen ||
		t.transferHoldsInput || t.preedit.Composing || t.autofill.HasInput() || t.scrolledBack() {
		return m.cancelled
	}
	if now >= e.deadline {
		return fmt.Sprintf(m.timeout, e.step+1)
	}
	current, found := state.hostByCatalogID(s.host.CatalogID)
	if !found || current.loginSteps.Approval != e.approval || !sameEndpoint(current, s.host) {
		return m.cancelled
	}
	id, ver := t.screen.LiveCursorStamp()
	if e.waitAccount != nil && (id != e.row || ver != e.version) {
		return m.cancelled
	}
	if now < e.sendAt {
		return ""
	}
	// A delay is a minimum. Ignore stale output and the echo of our last reply.
	raw, _, ok := t.screen.LiveLineText(4096)
	line := strings.TrimSpace(raw)
	ready := ok && !pending && !t.injection.holding()
	if ready && expectFailure.MatchString(line) {
		return m.cancelled
	}
	stale := e.waitAccount == nil && id == e.row && ver == e.version
	if !ready || line == "" || stale || e.echo(line) {
		e.schedule(state, e.deadline)
		return ""
	}
	step := e.plan.Steps[e.step]
	if step.TOTP && !codePrompt.MatchString(line) {
		if cmdhistory.PasswordPrompt(line) || familiarShellPrompt.MatchString(line) {
			return m.cancelled
		}
		e.schedule(state, e.deadline)
		return ""
	}
	if !step.TOTP && (cmdhistory.PasswordPrompt(line) || classifyOTPPrompt(line) != noOTPPrompt) {
		return m.cancelled
	}
	if _, ok := state.approvedSteps(current, e.approval); !ok {
		return m.locked
	}
	var sent bool
	write := func(value string) bool { return t.sendSecret([]byte(value + "\r")) }
	if step.TOTP {
		secret, found := state.savedPasswordTOTP(otpName(current))
		if !found {
			return m.noCode
		}
		account := state.totpWindows().account(s.endpoint, secret)
		if e.waitAccount != nil && account != *e.waitAccount {
			return m.cancelled
		}
		var delay time.Duration
		delay, sent = state.writeFreshTOTP(account, secret, write)
		if delay > 0 {
			if e.waitAccount == nil {
				e.deadline += delay
			}
			e.row, e.version, e.waitAccount = id, ver, &account
			e.sendAt = min(now+delay, e.deadline)
			e.schedule(state, e.sendAt)
			return ""
		}
	} else {
		sent = write(step.Reply)
	}
	if !sent {
		return m.cancelled
	}
	if e.step+1 == len(e.plan.Steps) {
		return m.done
	}
	e.beforePrompt = line
	state.startExpectStep(t, e.step+1)
	return ""
}
