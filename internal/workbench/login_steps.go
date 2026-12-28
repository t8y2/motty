package workbench

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"

	"motty/internal/cmdhistory"
	"motty/internal/otp"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// A plan is specific to one saved SSH host. Keep responses in the vault and
// only a device-local approval for the exact host and plan in the profile.
const maxExpectSteps = 6
const expectTimeout = 30 * time.Second
const expectCodeInterval = 30 * time.Millisecond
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
	Prompt  string `json:",omitempty"`
}

func expectName(host Host) string { return hostSecretName(host.CatalogID, "login-expect") }

// A shared credential can change its login without changing its ID.
func (state *State) expectApproval(h Host, raw string) string {
	b, _ := json.Marshal([]string{h.CatalogID, h.Address, fmt.Sprint(h.Port), state.login(h), h.Credential, h.Identity, fmt.Sprint(h.ViaSSH), raw})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func validStepDelay(ms int) bool { return ms >= 1 && ms <= maxExpectDelayMS }

// Return the field together with the first error so the editor never has
// to infer focus from a localized message or a second validation pass.
func (p expectPlan) validate(m expectLabels) (string, gfx.ID) {
	if len(p.Steps) == 0 || len(p.Steps) > maxExpectSteps {
		return m.invalid, gfx.ID{}
	}
	for i, s := range p.Steps {
		if !validStepDelay(s.DelayMS) {
			return m.invalidDelay, hitExpectField.At(i*2 + 1)
		}
		if !validSingleLineCommand(s.Prompt) {
			return m.invalidPrompt, hitExpectPrompt.At(i)
		}
		if s.TOTP && s.Reply != "" || !s.TOTP && (strings.TrimSpace(s.Reply) == "" || !validSingleLineCommand(s.Reply)) {
			return m.invalid, hitExpectField.At(i * 2)
		}
	}
	return "", gfx.ID{}
}

// Recheck the vault entry before each send. Only decode it on load.
func (state *State) approvedSteps(h Host, key string) (string, bool) {
	if key == "" || !h.isSSH() || h.bootTerminal() {
		return "", false
	}
	raw, result := state.vaultSecret(expectName(h))
	return raw, result == vaultFound && state.expectApproval(h, raw) == key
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
	if json.Unmarshal([]byte(raw), &p) != nil {
		return expectPlan{}, false
	}
	msg, _ := p.validate(state.expectText())
	return p, msg == ""
}

// Stage the plan in the same vault transaction as the host and its OTP secret.
func (state *State) expectChanges(h *Host, previous *Host) ([]vault.Change, string) {
	d := &state.editor.expect
	m := state.expectText()
	if d.issue != 0 && previous != nil {
		// Pausing changes only local approval. Never write an unreadable plan.
		h.loginSteps = previous.loginSteps
		if !d.enabled || !sameEndpoint(*previous, *h) || hasLoginCommand(h.LoginCommand) {
			h.loginSteps = savedLoginSteps{Draft: previous.loginSteps.key()}
		}
		return nil, ""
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
	if msg, field := p.validate(m); msg != "" {
		d.focusField = field
		d.editDraft = !d.enabled
		if _, prompt := field.In(hitExpectPrompt); prompt {
			d.showPrompts = true
		}
		return nil, msg
	}
	if state.secrets.vault == nil {
		return nil, m.locked
	}
	b, _ := json.Marshal(p)
	key := state.expectApproval(*h, string(b))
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
	plan             expectPlan
	step             int
	beforePrompt     string
	deadline, sendAt time.Duration
	rejected         bool
	menu             stepMenu
	row, version     uint64
	waitAccount      *totpAccount
	typing           *expectCode
	wakeAt           time.Duration
	wake             func()
	// A cmd: OTP source may take time; the window thread must not wait for it.
	pendingCode      <-chan otp.Result
	pendingSecret    otp.Secret
	pendingAccount   totpAccount
	pendingCodeUntil time.Time
	pendingPrompt    string
	pendingGitID     uint64
	pendingGitVer    uint64
}

// Regenerate the code in the same window instead of keeping its digits
// or their echo between wakes.
type expectCode struct {
	shell  Shell
	prompt string
	until  time.Time
	next   int
}

// Echo can lag behind writes. Only accept digits already sent or one
// mask per digit. An unchanged prompt has an empty echo.
func matchesCodeEcho(echo, sent string) bool {
	if strings.HasPrefix(sent, echo) {
		return true
	}
	return utf8.RuneCountInString(echo) <= len(sent) &&
		(strings.Trim(echo, "*") == "" || strings.Trim(echo, "•") == "")
}

func (t *terminal) stopExpect() {
	t.expectResult = ""
	if e := t.expect; e != nil {
		if e.wake != nil {
			e.wake()
		}
		t.expect = nil
		t.autofill.Skip()
		t.triggers.ClearPending()
	}
}

func (s *Session) usesLoginSteps() bool {
	return s.dialedStepApproval != ""
}

// Recheck the actual target and resolved account, including names inherited
// from a shared credential. Both the tab and the catalog can change mid-dial.
func (state *State) expectHost(s *Session) (Host, bool) {
	h, ok := state.hostByCatalogID(s.host.CatalogID)
	if !ok || s.dialedStepApproval == "" || h.loginSteps.Approval != s.dialedStepApproval ||
		s.host.loginSteps.Approval != s.dialedStepApproval || !sameEndpoint(h, s.host) {
		return Host{}, false
	}
	target := sshconn.Endpoint{Host: h.Address, Port: port22(h.Port), User: state.login(h)}
	return h, s.role == sshconn.EndpointTarget && s.endpoint == s.dialedTarget && target == s.dialedTarget
}

func (state *State) armExpect(s *Session) {
	t := s.term
	h, ok := state.expectHost(s)
	if !ok {
		state.status = state.expectText().cancelled
		return
	}
	if v := state.secrets.vault; v != nil && !v.KeyLoaded() {
		// Only use an already unlocked keystore on background reconnect.
		_ = v.PrepareIfUnlocked()
	}
	p, ok := state.readExpect(h, s.dialedStepApproval)
	if !ok {
		state.status = state.expectText().locked
		return
	}
	t.expect = &expectRun{plan: p}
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
	e.step, e.rejected, e.waitAccount, e.typing = index, false, nil, nil
	e.menu = stepMenu{}
	e.sendAt = state.now() + time.Duration(e.plan.Steps[index].DelayMS)*time.Millisecond
	e.deadline = e.sendAt + expectTimeout
	e.row, e.version = t.screen.LiveCursorStamp()
	e.schedule(state, e.sendAt)
}

// A timer does not imply that authentication succeeded. Stop on known
// failures, password retries and interactive prompts for a different action.
var expectFailure = regexp.MustCompile(`(?i)\b(?:permission denied|access denied|authentication (?:failed|failure)|invalid (?:otp|code|token|verification code)|incorrect (?:otp|code|password)|try again)\b|(?:验证|驗證|认证|認證|登录|登入|验证码|驗證碼|密码|密碼|令牌|權杖)(?:失败|失敗|错误|錯誤|不匹配|已过期|已過期)`)

// A menu item mentioning OTP is not itself a request for a code.
var codePrompt = regexp.MustCompile(`(?i)^(?:` +
	`(?:(?:please +)?(?:enter|input|provide|type) +(?:your +|the +)?)?(?:(?:authenticator|verification|security|one[- ]time|totp|otp) +)?(?:otp|totp|code|token|passcode|one[- ]time password)` +
	`|(?:请|請)?(?:输入|輸入)? *(?:手机|手機|动态|動態|一次性|身份验证|身份驗證|安全)? *(?:验证码|驗證碼|校验码|校驗碼|动态口令|動態口令|一次性口令|令牌 *(?:otp)?|otp|totp)` +
	`) *[:：]$`)

// Second passwords can be static. Only an exact, host-approved TOTP
// prompt may opt in to these labels.
var secondPassword = regexp.MustCompile(`(?i)^(?:(?:please +)?(?:enter|input|provide|type) +(?:your +|the +)?)?(?:2nd|second|secondary) +password *[:：]$`)

// Only for a host-approved, exact TOTP match. A code qualifier directly
// before the password noun can name one factor. Do not accept a second
// password field or a connector as in "OTP + Password".
func qualifiedCodePassword(line string) bool {
	label := strings.TrimSpace(strings.TrimSuffix(normalizeStepPrompt(line), ":"))
	for _, word := range passwordPromptWords {
		prefix, found := strings.CutSuffix(label, word)
		if !found {
			continue
		}
		prefix = strings.TrimSpace(prefix)
		parts := strings.Fields(prefix)
		if len(parts) == 0 {
			return false
		}
		qualifier := parts[len(parts)-1]
		before := strings.TrimSuffix(prefix, qualifier)
		return otp.IsQuestionWord(qualifier) && !cmdhistory.PasswordPrompt(before) &&
			!looksLikePasswordPrompt(before) && classifyOTPPrompt(before) == noOTPPrompt
	}
	return false
}

// The same ">" can end both menus. Only remember evidence printed since
// the last reply, never the transcript or a previous menu's options.
type stepMenu struct {
	method, asset, listed bool
}

var (
	methodMenu = regexp.MustCompile(`(?i)认证方式|認證方式|验证方式|驗證方式|(?:authentication|verification|mfa) (?:method|option)`)
	menuBusy   = regexp.MustCompile(`(?i)正在(?:验证|驗證|认证|認證|连接|連線)|请稍候|請稍候|\b(?:verifying|authenticating|connecting|please wait)\b`)
	assetMenu  = regexp.MustCompile(`(?i)(?:资产|資產|主机|主機)(?:列表|清单|清單)|(?:选择|選擇)(?:目标|目標)?(?:资产|資產|主机|主機)|(?:asset|host|server) list|select (?:an? )?(?:asset|host|server)\b`)
	menuOption = regexp.MustCompile(`^\s*(?:\[([^\]]+)\]|([0-9]+)[.)、]|([A-Za-z])\))\s*[^\s>]`)
	menuPrompt = regexp.MustCompile(`(?i)^(?:opt>|\[host\]>|(?:(?:please\s+)?(?:select|choose)|choice|option)(?: (?:an? )?(?:option|asset|host|server))?\s*[:：>]|(?:请|請)?(?:选择|選擇|输入|輸入)(?:资产|資產|主机|主機|选项|選項|编号|編號|序号|序號)?\s*[:：>])$`)
	// Only a complete input prompt at the cursor is evidence for these
	// additional forms. A greeting or a search hint may contain the same words.
	assetPrompt = regexp.MustCompile(`(?i)^(?:(?:请|請)?(?:选择|選擇|输入|輸入) *(?:目标|目標)? *(?:资产|資產|主机|主機|服务器|伺服器)(?:编号|編號|序号|序號|ID)?` +
		`|(?:please +)?(?:select|choose|enter|input) +(?:(?:an?|the) +)?(?:target +)?(?:asset|host|server)(?: +(?:id|number))?)\s*[:：>]$`)
	// These menu labels contain "verification" or "code". Only a configured
	// whole-line match can distinguish them from the broader OTP heuristic.
	customMenu = regexp.MustCompile(`(?i)^(?:(?:please +)?(?:select|choose|enter|input) +(?:(?:an?|the) +)?)?(?:verification (?:method|option)|(?:target +)?(?:asset|host|server) code)\s*[:：>]$`)
	// A literal prompt can include a service label such as "[MFA] OTP:".
	// Keep numbered options and single-letter shortcuts out of this exception.
	promptLabel = regexp.MustCompile(`^\[\pL[\pL _-]+\]\s*(.+[:：])$`)
)

func (e *expectRun) observeLine(line string) {
	if expectFailure.MatchString(line) {
		e.rejected = true
		return
	}
	step := e.plan.Steps[e.step]
	if step.TOTP {
		return
	}
	if menuBusy.MatchString(line) {
		e.menu = stepMenu{}
		return
	}
	option := menuOption.FindStringSubmatch(line)
	if methodMenu.MatchString(line) || option != nil && classifyOTPPrompt(line) != noOTPPrompt {
		e.menu.method = true
		if e.step > 0 && e.plan.Steps[e.step-1].TOTP {
			e.rejected = true // back at authentication instead of the asset list
		}
	}
	e.menu.asset = e.menu.asset || assetMenu.MatchString(line)
	if option != nil && strings.TrimSpace(cmp.Or(option[1:]...)) == step.Reply {
		e.menu.listed = true
	}
}

func (e *expectRun) menuReady(line string) bool {
	asset := assetPrompt.MatchString(line)
	if !asset && line != ">" && !menuPrompt.MatchString(line) {
		return false
	}
	asset = asset || e.menu.asset || assetMenu.MatchString(line) || strings.EqualFold(line, "[Host]>")
	if e.step > 0 && e.plan.Steps[e.step-1].TOTP {
		return asset || e.menu.listed
	}
	if e.step+1 < len(e.plan.Steps) && e.plan.Steps[e.step+1].TOTP {
		return !asset && (e.menu.method || e.menu.listed)
	}
	return line != ">" || e.menu.method || asset || e.menu.listed
}

func (e *expectRun) echo(line string) bool {
	if e.step == 0 {
		return false
	}
	prev := e.plan.Steps[e.step-1]
	return !prev.TOTP && isEchoOfLoginLine(line, prev.Reply, e.beforePrompt)
}

func normalizeStepPrompt(line string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(line), "：", ":"))
}

// A literal prompt replaces detection for one step, never the checks for
// answering the wrong kind of question.
func (e *expectRun) checkPrompt(line string) (ready, cancel bool) {
	step := e.plan.Steps[e.step]
	custom := step.Prompt != ""
	if custom {
		want, got := normalizeStepPrompt(step.Prompt), normalizeStepPrompt(line)
		// A read can end in the middle of "2nd Password:".
		if len(got) < len(want) && strings.HasPrefix(want, got) && !strings.HasSuffix(got, ":") {
			return false, false
		}
		ready = got == want
	}
	if menuOption.MatchString(line) {
		label := promptLabel.FindStringSubmatch(line)
		if !ready || label == nil {
			return false, false
		}
		line = label[1]
	}
	if ready && customMenu.MatchString(line) {
		return !step.TOTP, step.TOTP
	}
	code := codePrompt.MatchString(line)
	if !step.TOTP {
		if code || cmdhistory.PasswordPrompt(line) || classifyOTPPrompt(line) != noOTPPrompt {
			return false, true
		}
		if !custom {
			ready = e.menuReady(line)
		}
		return ready, false
	}
	if ready {
		if line == ">" || menuPrompt.MatchString(line) || assetPrompt.MatchString(line) || methodMenu.MatchString(line) {
			return false, true
		}
		code = code || secondPassword.MatchString(line) || classifyOTPPrompt(line) == codeOnlyPrompt || qualifiedCodePassword(line)
	}
	if !code && cmdhistory.PasswordPrompt(line) {
		return false, true
	}
	return ready || !custom && code, false
}

// Schedule from the actual write. A late wake must not bunch up digits.
func (e *expectRun) scheduleNextDigit(state *State) {
	e.sendAt = state.now() + expectCodeInterval
	e.schedule(state, e.sendAt)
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
	// The deadline bounds the wait for a prompt. Once typing starts,
	// the original TOTP window limits how long we can finish the code.
	if e.typing == nil && now >= e.deadline {
		return fmt.Sprintf(m.timeout, e.step+1)
	}
	current, found := state.expectHost(s)
	if !found {
		return m.cancelled
	}
	if e.pendingCode != nil {
		return state.advancePendingExpectCode(s, current, pending, now)
	}
	id, ver := t.screen.LiveCursorStamp()
	if e.waitAccount != nil && (id != e.row || e.typing == nil && ver != e.version) {
		return m.cancelled
	}
	if now < e.sendAt {
		return ""
	}
	// A delay is a minimum. Ignore stale output and the echo of our last reply.
	raw, _, ok := t.screen.LiveLineText(4096)
	line := strings.TrimSpace(raw)
	ready := ok && !pending && !t.injection.holding()
	var echo string
	if c := e.typing; c != nil {
		if pending {
			return ""
		}
		suffix, samePrompt := strings.CutPrefix(line, c.prompt)
		if !ready || t.shell != c.shell || !samePrompt {
			return m.cancelled
		}
		// Check the echo against the current code only after revalidating the account.
		line, echo = c.prompt, strings.TrimSpace(suffix)
	}
	if ready && expectFailure.MatchString(line) {
		return m.cancelled
	}
	stale := e.waitAccount == nil && id == e.row && ver == e.version
	if !ready || line == "" || stale || e.echo(line) {
		e.schedule(state, e.deadline)
		return ""
	}
	step := e.plan.Steps[e.step]
	if familiarShellPrompt.MatchString(line) || windowsPowerShellPrompt.MatchString(line) || windowsCmdPrompt.MatchString(line) {
		return m.cancelled
	}
	if menuBusy.MatchString(line) {
		e.schedule(state, e.deadline)
		return ""
	}
	matched, cancel := e.checkPrompt(line)
	if cancel {
		return m.cancelled
	}
	if !matched {
		e.schedule(state, e.deadline)
		return ""
	}
	if _, ok := state.approvedSteps(current, s.dialedStepApproval); !ok {
		return m.locked
	}
	if step.TOTP {
		return state.advanceExpectCode(s, current, line, echo)
	}
	// Some bastion menus ignore a selection and Enter in the same SSH write.
	if !t.sendSecret([]byte(step.Reply)) || !t.sendSecret([]byte("\r")) {
		return m.cancelled
	}
	return state.finishExpectStep(t, line)
}

func (state *State) advanceExpectCode(s *Session, current Host, line, echo string) string {
	t, e := s.term, s.term.expect
	m := state.expectText()
	secret, found := state.savedPasswordTOTP(otpName(current))
	if !found {
		return m.noCode
	}
	account := state.totpWindows().account(s.endpoint, secret)
	if e.waitAccount != nil && account != *e.waitAccount {
		return m.cancelled
	}
	if c := e.typing; c != nil {
		wall := state.options.WallNow()
		if !wall.Add(secret.Remaining(wall)).Equal(c.until) {
			return m.cancelled
		}
		code := ""
		if secret.Command != "" {
			if completed, _ := secret.TryResult(wall); completed != nil {
				code = completed.Code
			} else {
				e.schedule(state, state.now()+expectCodeInterval)
				return ""
			}
		} else {
			var codeErr error
			code, codeErr = secret.CodeWithError(wall)
			if codeErr != nil {
				code = ""
			}
		}
		if len(code) == 0 {
			return m.noCode
		}
		if !matchesCodeEcho(echo, code[:c.next]) {
			return m.cancelled
		}
		if c.next == len(code) {
			if !t.sendSecret([]byte("\r")) {
				return m.cancelled
			}
			return state.finishExpectStep(t, line)
		}
		if !t.sendSecret([]byte{code[c.next]}) {
			return m.cancelled
		}
		c.next++
		e.scheduleNextDigit(state)
		return ""
	}

	// A command source runs off the window thread. Start it and let Wake
	// continue once its result is ready; never wait here.
	if secret.Command != "" {
		wall := state.options.WallNow()
		if until, used := state.totpWindows().used[account]; used && until.After(wall) {
			e.sendAt = state.now() + until.Sub(wall)
			e.schedule(state, e.sendAt)
			return ""
		}
		id, ver := t.screen.LiveCursorStamp()
		e.pendingSecret = secret
		e.pendingAccount = account
		e.pendingPrompt = line
		e.pendingGitID, e.pendingGitVer = id, ver
		e.pendingCodeUntil = wall.Add(secret.Remaining(wall))
		e.pendingCode = secret.RequestAsync(wall)
		e.schedule(state, state.now()+expectCodeInterval)
		return ""
	}
	// Reserve the window on the first accepted digit so another terminal
	// cannot start using the same code while we type.
	duration := time.Duration(secret.Digits) * expectCodeInterval
	delay, started, err := state.writeFreshTOTPWithError(account, secret, duration, func(code string) bool {
		return t.sendSecret([]byte{code[0]})
	})
	if err != nil {
		return m.noCode
	}
	if delay > 0 && e.waitAccount == nil {
		e.deadline += delay
	}
	e.row, e.version = t.screen.LiveCursorStamp()
	e.waitAccount = &account
	if delay > 0 {
		e.sendAt = min(state.now()+delay, e.deadline)
		e.schedule(state, e.sendAt)
		return ""
	}
	if !started {
		return m.cancelled
	}
	e.typing = &expectCode{shell: t.shell, prompt: line, until: state.totpWindows().used[account], next: 1}
	e.scheduleNextDigit(state)
	return ""
}

// advancePendingExpectCode polls a command-source OTP without blocking. The
// helper runs on its own goroutine; Wake checks its result through the event
// loop and advances the login steps once it arrives.
func (state *State) advancePendingExpectCode(s *Session, current Host, promptPending bool, nowDuration time.Duration) string {
	t, e := s.term, s.term.expect
	m := state.expectText()
	select {
	case result, ok := <-e.pendingCode:
		e.pendingCode = nil
		if !ok || result.Err != nil || result.Code == "" {
			return m.noCode
		}
		if e.pendingAccount != state.totpWindows().account(s.endpoint, e.pendingSecret) {
			return m.cancelled
		}
		wall := state.options.WallNow()
		if !wall.Before(e.pendingCodeUntil) {
			// The result was for the previous code window. Wait for the next
			// wake, which issues a fresh request in the new window.
			e.sendAt = state.now()
			e.schedule(state, e.sendAt)
			return ""
		}
		if until, used := state.totpWindows().used[e.pendingAccount]; used && until.After(wall) {
			e.sendAt = state.now() + until.Sub(wall)
			e.schedule(state, e.sendAt)
			return ""
		}
		typing := time.Duration(len(result.Code)) * expectCodeInterval
		if e.pendingCodeUntil.Sub(wall) <= typing {
			// The code is real but there is no room to finish typing it.
			e.sendAt = state.now() + e.pendingCodeUntil.Sub(wall)
			e.schedule(state, e.sendAt)
			return ""
		}
		id, ver := t.screen.LiveCursorStamp()
		if id != e.pendingGitID || ver != e.pendingGitVer {
			return m.cancelled
		}
		until := e.pendingCodeUntil
		state.totpWindows().used[e.pendingAccount] = until
		if !t.sendSecret([]byte{result.Code[0]}) {
			return m.cancelled
		}
		e.row, e.version = id, ver
		e.waitAccount = &e.pendingAccount
		e.typing = &expectCode{shell: t.shell, prompt: e.pendingPrompt, until: until, next: 1}
		e.scheduleNextDigit(state)
		return ""
	default:
	}
	if nowDuration >= e.deadline {
		return fmt.Sprintf(m.timeout, e.step+1)
	}
	// A timer wakes the loop; it never synchronously waits for the helper.
	if e.wakeAt <= nowDuration {
		e.schedule(state, state.now()+expectCodeInterval)
	}
	return ""
}

func (state *State) finishExpectStep(t *terminal, line string) string {
	e := t.expect
	if e.step+1 == len(e.plan.Steps) {
		return state.expectText().done
	}
	e.beforePrompt = line
	state.startExpectStep(t, e.step+1)
	return ""
}
