package workbench

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/otp"
	"motty/internal/sshconn"
)

// Testing a connection from the host form dials the host as typed, without
// saving it, and says how far the attempt got. It asks nobody anything and
// changes nothing: an unknown host key is never trusted (nothing, least of all
// a password, is sent to a server the user has not vouched for). A saved or
// typed one-time secret answers a code prompt the same way a real login does.
// A question the form still cannot answer ends the test as unverified.

var hitDialogTest = tree.ID(hostFormHits, "test-connection")

// hostTestLimit bounds a test whose server accepts the connection and then says
// nothing; a refused or unreachable address fails sooner on its own.
const hostTestLimit = 30 * time.Second

type hostTestOutcome uint8

const (
	hostTestIdle hostTestOutcome = iota
	hostTestRunning
	// hostTestConnected: the server accepted the credentials.
	hostTestConnected
	// hostTestReachable: the server answered but the login could not be checked.
	hostTestReachable
	hostTestFailed
)

type hostTest struct {
	conn     Connection
	outcome  hostTestOutcome
	message  string
	version  uint64
	deadline time.Duration
	// skipped counts private keys the test could not unlock, so a refused login
	// is not blamed on the account when a key was never offered.
	skipped int
	// The form's own secrets, held only while the test runs.
	password, passphrase string
	draft                Host
	otpSeed              string
	otpRemoved           bool
	// otpSent records the endpoints that already received a one-time code.
	// A repeated code prompt is a refusal, not a reason to spend another code.
	otpSent map[otpEndpoint]bool
	// signature digests what the test was run against, so a result is shown only
	// while the form still says the same thing.
	signature [sha256.Size]byte
	// pendingOTP is a command-source request owned by the active challenge.
	pendingOTP *pendingHostTestOTP
}

type pendingHostTestOTP struct {
	request        <-chan otp.Result
	status         sshconn.Status
	answers        []string
	otpIndex       int
	passwordIndex  int
	appendPassword bool
	started        time.Duration
}

func (test *hostTest) clear() {
	if test.conn != nil {
		test.conn.Cancel()
	}
	*test = hostTest{}
}

// finish ends the running test with its result and lets go of the connection
// and of the secrets it used.
func (test *hostTest) finish(outcome hostTestOutcome, message string) {
	if test.conn != nil {
		test.conn.Cancel()
	}
	*test = hostTest{outcome: outcome, message: message, signature: test.signature}
}

// hostTestSignature digests the parts of the form that decide a test's result,
// the secrets included, without keeping any of them.
func (state *State) hostTestSignature() [sha256.Size]byte {
	editor := &state.editor
	proxy := ""
	if editor.proxy != nil {
		proxy = fmt.Sprint(editor.proxy.kind, editor.proxy.address, editor.proxy.user)
	}
	username := editor.value(fieldUser)
	if username == "" {
		username = state.hostCredentialUsername()
		if username == "" {
			username = state.newSSHHostDefaultUser()
		}
	}
	return sha256.Sum256([]byte(fmt.Sprint(
		editor.value(fieldAddress), "\x00", editor.value(fieldPort), "\x00", username, "\x00",
		editor.promptUsername, editor.auth, editor.identity, "\x00", editor.credential, "\x00", editor.password.String(), "\x00", editor.passphrase.String(), "\x00",
		proxy, editor.proxyProfile, editor.proxyBypass, editor.proxyPassword, "\x00",
		editor.supportsPasswordTOTP() && editor.appendTOTP, editor.otpRemove, editor.value(fieldOTP))))
}

// draftSecrets answers the secrets typed into the form ahead of the vault's own,
// so a test sees what saving the form would have saved.
type draftSecrets struct {
	base        passwordReader
	name, value string
}

func (secrets draftSecrets) Get(name string) (string, bool, error) {
	if secrets.value != "" && name == secrets.name {
		return secrets.value, true, nil
	}
	if secrets.base == nil {
		return "", false, nil
	}
	return secrets.base.Get(name)
}

// hostTestAvailable reports whether the open form describes something a test can
// dial: an SSH host. Telnet, serial and desktop hosts have no login to check.
func (state *State) hostTestAvailable() bool {
	return state.modal == modalNewHost && state.editor.protocol == protocolSSH
}

// startHostTest dials the host in the form.
func (state *State) startHostTest() {
	state.startHostTestWithUsername("")
}

func (state *State) startHostTestWithUsername(user string) {
	test := &state.hostTest
	if !state.hostTestAvailable() || test.outcome == hostTestRunning {
		return
	}
	m := state.messages
	test.clear()
	test.signature = state.hostTestSignature()
	if state.editor.value(fieldAddress) == "" {
		test.finish(hostTestFailed, m.HostTestNoAddress)
		return
	}
	if _, ok := state.editor.portNumber(); !ok {
		test.finish(hostTestFailed, m.ErrPortInvalid)
		return
	}
	if message := state.hostProxyPrecheck(); message != "" {
		test.finish(hostTestFailed, message)
		return
	}
	var draftID uint32
	var catalogID string
	if state.hostDialogMode == hostDialogEdit {
		if index := state.hostIndex(state.hostDialogID); index >= 0 {
			draftID, catalogID = state.hosts[index].ID, state.hosts[index].CatalogID
		}
	}
	state.editor.defaultSSHUsername = state.newSSHHostDefaultUser()
	draft := state.editor.host(draftID)
	draft.CatalogID = catalogID
	// A host that names no login is asked for one when it connects; a test
	// would otherwise sign in as the account of this computer.
	if draft.PromptUsername {
		if user == "" {
			state.sshUsernamePrompt = sshUsernamePrompt{testHost: draft.Address}
			state.modal, state.modalSession = modalSSHUsername, 0
			return
		}
		draft = hostWithAskedUser(draft, user)
	} else if state.sshPromptUsername && state.storedLogin(draft) == "" {
		test.finish(hostTestFailed, m.HostTestNoUser)
		return
	}
	if state.connectionNeedsVaultIdentities(draft) {
		_ = state.loadVaultIdentities()
	}

	env := state.connectionEnv(state.options.Invalidate)
	proxySecrets := draftSecrets{base: env.Passwords}
	if draft.Proxy != nil {
		proxySecrets.name, proxySecrets.value = hostProxyPasswordSecret(draft.CatalogID, draft.Proxy), state.editor.proxyPassword
	}
	env.Passwords = proxySecrets
	config, _, valid := state.hostCatalog.sshConfigFor(draft, draft, env)
	if !valid {
		test.finish(hostTestFailed, m.HostTestBrokenRoute)
		return
	}
	test.password, test.passphrase = state.editor.password.String(), state.editor.passphrase.String()
	if draft.PromptUsername {
		fixed := state.editor.value(fieldUser)
		if fixed != "" && fixed != user || state.hostTakesCredential() {
			test.password = ""
		}
	}
	test.draft = draft
	test.otpSeed = state.editor.value(fieldOTP)
	test.otpRemoved = state.editor.otpRemove && test.otpSeed == ""
	test.conn = state.options.Dial(config)
	test.outcome = hostTestRunning
	test.message = m.HostTestRunning
	test.deadline = state.now() + hostTestLimit
}

// cancelHostTest drops a running test and its result, as the form closes.
func (state *State) cancelHostTest() { state.hostTest.clear() }

// pumpHostTest moves a running test along whenever the connection reports a
// change, and ends it when it has run out of time.
func (state *State) pumpHostTest() {
	test := &state.hostTest
	if test.conn == nil {
		return
	}
	m := state.messages
	if state.now() >= test.deadline {
		test.finish(hostTestFailed, m.HostTestTimeout)
		return
	}
	status := test.conn.Status()
	if test.pendingOTP != nil {
		p := test.pendingOTP
		select {
		case result := <-p.request:
			test.pendingOTP = nil
			if result.Err != nil || result.Code == "" {
				test.finish(hostTestReachable, m.Tools.ErrPasswordTOTPRequired)
				return
			}
			if p.answers != nil {
				if p.appendPassword {
					test.conn.SubmitPassword(string(p.answers[0]) + result.Code)
				} else {
					p.answers[p.otpIndex] = result.Code
					test.conn.SubmitAnswers(p.answers)
				}
			} else {
				test.conn.SubmitPassword(result.Code)
			}
			state.recordHostTestOTP(p.status)
			return
		default:
			if p.started+expectTimeout < state.now() {
				test.pendingOTP = nil
				test.finish(hostTestReachable, m.Tools.ErrPasswordTOTPRequired)
				return
			}
			state.scheduleWake(expectCodeInterval)
		}
	}
	if status.Version == test.version {
		return
	}
	test.version = status.Version
	switch status.Phase {
	case sshconn.PhaseConnected:
		who := formatEndpoint(status.Endpoint)
		if status.ServerVersion != "" {
			who += " · " + status.ServerVersion
		}
		test.finish(hostTestConnected, fmt.Sprintf(m.HostTestConnectedFmt, who))
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		state.finishFailedHostTest(status)
	case sshconn.PhaseHostKeyPrompt:
		test.finish(hostTestReachable, m.HostTestHostKey)
	case sshconn.PhasePasswordPrompt:
		state.answerHostTestPassword(status)
	case sshconn.PhaseKeyPassphrasePrompt:
		state.answerHostTestPassphrase(status)
	}
}

func (state *State) finishFailedHostTest(status sshconn.Status) {
	test, m, err := &state.hostTest, state.messages, status.Err
	switch {
	case errors.Is(err, sshconn.ErrHostKeyChanged):
		test.finish(hostTestFailed, m.ConnChangedShort)
	case errors.Is(err, sshconn.ErrTooManyAuthAttempts):
		test.finish(hostTestFailed, m.ConnTooManyAuthAttempts)
	case errors.Is(err, sshconn.ErrAuthFailed) && test.skipped > 0:
		test.finish(hostTestReachable, m.HostTestKeyLocked)
	case errors.Is(err, sshconn.ErrAuthFailed) && status.AgentErr != nil:
		test.finish(hostTestFailed, m.ConnAgentNoKey)
	case errors.Is(err, sshconn.ErrAuthFailed):
		test.finish(hostTestFailed, m.ConnAuthFailed)
	case err == nil:
		test.finish(hostTestFailed, m.ConnCanceled)
	default:
		test.finish(hostTestFailed, fmt.Sprintf(m.HostTestFailedFmt, err))
	}
}

func (state *State) answerHostTestPassword(status sshconn.Status) {
	test, m := &state.hostTest, state.messages
	if isOTPQuestion(status.Questions) {
		state.answerHostTestOTP(status)
		return
	}
	if len(status.Questions) > 1 {
		if secret, ok := state.hostTestOTPSecretParsed(status); ok && secret.Command != "" {
			password := state.hostTestAccountPassword(status)
			if password == "" || state.hostTestSentOTP(status) {
				test.finish(hostTestReachable, m.HostTestNeedsInput)
				return
			}
			answers := make([]string, len(status.Questions))
			otpIndex := otpQuestionIndex(status.Questions)
			if otpQuestionIndex(status.Questions) < 0 || passwordQuestionIndex(status.Questions) < 0 {
				test.finish(hostTestReachable, m.HostTestNeedsInput)
				return
			}
			answers[passwordQuestionIndex(status.Questions)] = password
			test.pendingOTP = &pendingHostTestOTP{request: secret.RequestAsync(state.options.WallNow()), status: status, answers: answers, otpIndex: otpIndex, passwordIndex: passwordQuestionIndex(status.Questions), started: state.now()}
			state.scheduleWake(time.Millisecond)
			return
		}
		if answers, ok := state.hostTestFactorAnswers(status); ok {
			test.conn.SubmitAnswers(answers)
			return
		}
		test.finish(hostTestReachable, m.HostTestNeedsInput)
		return
	}
	name := state.hostCatalog.passwordTOTPSecret(test.draft, status.Endpoint, status.EndpointRole)
	// A later round can be a password change, which this test does not invent.
	// A code prompt is handled above, including the round after the password.
	if status.Round > 1 || !isPasswordQuestion(status.Questions, name != "") {
		test.finish(hostTestReachable, m.HostTestNeedsInput)
		return
	}
	if status.Attempt > 1 {
		test.finish(hostTestFailed, m.ConnAuthFailed)
		return
	}
	password, savedName := "", ""
	if status.EndpointRole == sshconn.EndpointTarget {
		if state.hostCatalog.usesPasswordCredential(test.draft) {
			// A host that takes a saved identity's password ignores any
			// standalone password still held in the form's hidden field.
			savedName = credentialSecretName(test.draft.Credential)
		} else {
			password = test.password
		}
	} else {
		savedName = state.hostCatalog.passwordSecret(test.draft, status.Endpoint, status.EndpointRole)
	}
	if password == "" && savedName != "" && state.secrets.vault != nil {
		if value, found, err := state.secrets.vault.Get(savedName); err == nil && found {
			password = value
		}
	}
	if password == "" {
		test.finish(hostTestReachable, m.HostTestNoPassword)
		return
	}
	if name != "" {
		var ok bool
		var secret otp.Secret
		switch {
		case status.EndpointRole == sshconn.EndpointTarget && test.otpRemoved:
			ok = false
		case status.EndpointRole == sshconn.EndpointTarget && test.otpSeed != "":
			secret, ok = parsePasswordTOTP(test.otpSeed)
		default:
			secret, ok = state.savedPasswordTOTP(name)
		}
		if ok && secret.Command != "" {
			test.pendingOTP = &pendingHostTestOTP{request: secret.RequestAsync(state.options.WallNow()), status: status, answers: []string{password}, appendPassword: true, started: state.now()}
			state.scheduleWake(time.Millisecond)
			return
		}
		if ok {
			// Use the seed parsed above. When the form typed a seed, it must
			// win over any saved vault secret, including a saved cmd: source.
			var codeErr error
			password, codeErr = appendTOTPCode(password, secret, state.options.WallNow())
			ok = codeErr == nil
		}
		if !ok {
			test.finish(hostTestReachable, m.Tools.ErrPasswordTOTPRequired)
			return
		}
	}
	test.conn.SubmitPassword(password)
}

// answerHostTestOTP submits the current code once. The password prompt that
// came before it already used a round, so a later code question is not itself
// a refused password.
func (state *State) answerHostTestOTP(status sshconn.Status) {
	test, m := &state.hostTest, state.messages
	if state.hostTestSentOTP(status) {
		test.finish(hostTestFailed, m.ConnAuthFailed)
		return
	}
	if secret, ok := state.hostTestOTPSecretParsed(status); ok && secret.Command != "" {
		test.pendingOTP = &pendingHostTestOTP{request: secret.RequestAsync(state.options.WallNow()), status: status, started: state.now()}
		state.scheduleWake(time.Millisecond)
		return
	}
	code, ok := state.hostTestOTPCode(status)
	if !ok {
		test.finish(hostTestReachable, m.HostTestNeedsInput)
		return
	}
	state.recordHostTestOTP(status)
	test.conn.SubmitPassword(code)
}

// hostTestFactorAnswers fills one round that asks for the password and the
// code as separate fields. The code is not also appended to the password.
// Any other question in that round is left for the user.
func (state *State) hostTestFactorAnswers(status sshconn.Status) ([]string, bool) {
	questions := status.Questions
	passwordIndex := passwordQuestionIndex(questions)
	otpIndex := otpQuestionIndex(questions)
	if otpIndex < 0 || state.hostTestSentOTP(status) {
		return nil, false
	}
	code, ok := state.hostTestOTPCode(status)
	if !ok {
		return nil, false
	}
	answers := make([]string, len(questions))
	for index := range questions {
		switch index {
		case otpIndex:
			answers[index] = code
		case passwordIndex:
			password := state.hostTestAccountPassword(status)
			if password == "" {
				return nil, false
			}
			answers[index] = password
		default:
			return nil, false
		}
	}
	state.recordHostTestOTP(status)
	return answers, true
}

// hostTestAccountPassword is the password typed for the host being tested.
// A jump host has no field, so only its saved secret is used.
func (state *State) hostTestAccountPassword(status sshconn.Status) string {
	if status.EndpointRole == sshconn.EndpointTarget {
		if state.hostCatalog.usesPasswordCredential(state.hostTest.draft) {
			if state.secrets.vault == nil {
				return ""
			}
			value, found, err := state.secrets.vault.Get(credentialSecretName(state.hostTest.draft.Credential))
			if err != nil || !found {
				return ""
			}
			return value
		}
		return state.hostTest.password
	}
	if state.secrets.vault == nil {
		return ""
	}
	savedName := state.hostCatalog.passwordSecret(state.hostTest.draft, status.Endpoint, status.EndpointRole)
	if savedName == "" {
		return ""
	}
	value, found, err := state.secrets.vault.Get(savedName)
	if err != nil || !found {
		return ""
	}
	return value
}

// hostTestOTPCode is the current time-based code from the secret typed in the
// form, or from the one already saved when that field was left blank. Remove
// leaves nothing to send. A counter-based secret is left alone, because
// spending it here would move the counter without logging in.
func (state *State) hostTestOTPSecretParsed(status sshconn.Status) (otp.Secret, bool) {
	raw, ok := state.hostTestOTPSecret(status)
	if !ok {
		return otp.Secret{}, false
	}
	return parsePasswordTOTP(raw)
}

func (state *State) hostTestOTPCode(status sshconn.Status) (string, bool) {
	raw, ok := state.hostTestOTPSecret(status)
	if !ok {
		return "", false
	}
	secret, parsed := parsePasswordTOTP(raw)
	if !parsed {
		return "", false
	}
	now := time.Now()
	if state.options.WallNow != nil {
		now = state.options.WallNow()
	}
	code, err := secret.CodeWithError(now)
	if err != nil {
		return "", false
	}
	return code, true
}

// hostTestOTPSecret is the time-based secret that can answer this prompt.
// The form's own secret belongs to the target host. A jump host uses only
// the secret already saved for that jump.
func (state *State) hostTestOTPSecret(status sshconn.Status) (string, bool) {
	test := &state.hostTest
	if status.EndpointRole == sshconn.EndpointTarget {
		if test.otpRemoved {
			return "", false
		}
		if test.otpSeed != "" {
			return test.otpSeed, true
		}
		return state.hostTestSavedPart(hostOTPPart)
	}
	if state.secrets.vault == nil {
		return "", false
	}
	owner := state.secretOwner(Host{}, status.Endpoint, status.EndpointRole)
	value, found, err := state.secrets.vault.Get(hostSecretName(owner, hostOTPPart))
	if err != nil || !found {
		return "", false
	}
	return value, true
}

func (state *State) hostTestSentOTP(status sshconn.Status) bool {
	return state.hostTest.otpSent[otpEndpoint{status.Endpoint, status.EndpointRole}]
}

func (state *State) recordHostTestOTP(status sshconn.Status) {
	if state.hostTest.otpSent == nil {
		state.hostTest.otpSent = make(map[otpEndpoint]bool)
	}
	state.hostTest.otpSent[otpEndpoint{status.Endpoint, status.EndpointRole}] = true
}

// hostTestSavedPart reads one saved secret of the host this form is editing.
// A new host has nothing saved yet.
func (state *State) hostTestSavedPart(part string) (string, bool) {
	if state.hostDialogMode != hostDialogEdit {
		return "", false
	}
	index := state.hostIndex(state.hostDialogID)
	if index < 0 {
		return "", false
	}
	id := state.hosts[index].CatalogID
	if id == "" || state.secrets.vault == nil {
		return "", false
	}
	value, found, err := state.secrets.vault.Get(hostSecretName(id, part))
	if err != nil || !found {
		return "", false
	}
	return value, true
}

func (state *State) answerHostTestPassphrase(status sshconn.Status) {
	test := &state.hostTest
	passphrase := ""
	if status.Attempt == 1 && status.IdentityPath != "" {
		if identity, ok := state.identityForFingerprint(state.editor.identity); ok && identity.Path == status.IdentityPath {
			passphrase = test.passphrase
		}
		if passphrase == "" && state.secrets.vault != nil {
			if value, found, err := state.secrets.vault.Get(passphraseSecretName(status.IdentityPath)); err == nil && found {
				passphrase = value
			}
		}
	}
	if passphrase == "" {
		test.skipped++
		test.conn.SkipIdentity()
		return
	}
	test.conn.SubmitKeyPassphrase(passphrase)
}

// requestHostTestFrame asks for the frame that lets a test run out of time.
func (state *State) requestHostTestFrame(canvas *gfx.Canvas) {
	if state.hostTest.outcome == hostTestRunning {
		canvas.RequestFrameIn(max(state.hostTest.deadline-state.now(), time.Millisecond))
	}
}

// paintHostTestMessage paints what the last test found in the footer's message
// slot, beside the Test connection button the page declares.
func (state *State) paintHostTestMessage(canvas *gfx.Canvas, bounds gfx.Rect) {
	if !state.hostTestAvailable() {
		return
	}
	test := &state.hostTest
	state.requestHostTestFrame(canvas)
	if test.message == "" || test.outcome != hostTestRunning && test.signature != state.hostTestSignature() {
		return
	}
	width := bounds.Width
	if width < 60 {
		return
	}
	color := state.pal.muted
	switch test.outcome {
	case hostTestConnected:
		color = state.pal.success
	case hostTestReachable:
		color = state.pal.warning
	case hostTestFailed:
		color = state.pal.danger
	}
	size := state.Theme().Metrics.FontSizeS
	const lineHeight = 16
	var scratch [2]string
	lines := canvas.WrapLines(scratch[:0], strings.TrimSpace(test.message), size, gfx.WeightMedium, width, len(scratch))
	top := bounds.Y + (bounds.Height-float32(len(lines))*lineHeight)/2
	for index, line := range lines {
		canvas.Label(line, gfx.Rect{X: bounds.X, Y: top + float32(index)*lineHeight, Width: width, Height: lineHeight},
			gfx.TextStyle{Size: size, Weight: gfx.WeightMedium, Color: color})
	}
}

// appendTOTPCode appends the current code from one parsed secret. It never
// reloads the saved vault secret, so a typed form seed is authoritative.
func appendTOTPCode(password string, secret otp.Secret, now time.Time) (string, error) {
	code, err := secret.CodeWithError(now)
	if err != nil {
		return "", err
	}
	return password + code, nil
}
