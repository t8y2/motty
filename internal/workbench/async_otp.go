package workbench

import (
	"fmt"
	"time"

	"motty/internal/otp"
	"motty/internal/sshconn"
)

// startPendingPromptOTP starts a command-source lookup for one connection
// prompt. The pending record carries the prompt identity and the code window it
// was requested for, so a late result cannot answer another challenge.
func (state *State) startPendingPromptOTP(session *Session, secret otp.Secret, password string) {
	wall := state.options.WallNow()
	session.pendingCommandOTP = &pendingPromptOTP{
		request:   secret.RequestAsync(wall),
		secret:    secret,
		password:  password,
		started:   state.now(),
		windowEnd: wall.Add(secret.Remaining(wall)),
		prompt:    session.prompt,
		phase:     session.phase,
		attempt:   session.attempt,
		round:     session.round,
	}
	state.scheduleWake(time.Millisecond)
}

func (session *Session) commandOTPFailed() bool {
	return session.otpCommandFailPrompt != 0 && session.otpCommandFailPrompt == session.prompt &&
		session.otpCommandFailPhase == session.phase
}

func (session *Session) markCommandOTPFailure() {
	session.otpCommandFailPrompt = session.prompt
	session.otpCommandFailPhase = session.phase
}

func (session *Session) clearCommandOTPFailure() {
	session.otpCommandFailPrompt = 0
	session.otpCommandFailPhase = 0
}

// dropStalePendingPromptOTP clears a request whose prompt the connection has
// already left. It runs on the window thread when a new status arrives.
func (session *Session) dropStalePendingPromptOTP(status sshconn.Status) {
	p := session.pendingCommandOTP
	if p != nil && (p.phase != status.Phase || p.prompt != status.Prompt ||
		p.attempt != status.Attempt || p.round != status.Round) {
		session.pendingCommandOTP = nil
	}
}

// pumpSessionCommandOTP completes a command-source OTP started for a prompt.
// It never waits for the helper; the result arrives later and a wake retries.
func (state *State) pumpSessionCommandOTP(session *Session) {
	p := session.pendingCommandOTP
	if p == nil || p.request == nil {
		return
	}
	if p.phase != session.phase || p.prompt != session.prompt ||
		p.attempt != session.attempt || p.round != session.round {
		session.pendingCommandOTP = nil
		return
	}
	select {
	case result := <-p.request:
		session.pendingCommandOTP = nil
		wall := state.options.WallNow()
		if !wall.Before(p.windowEnd) {
			// The helper answered after the code window moved on. Starting a
			// fresh request for the new window is safe; submitting this result
			// is not. showNextPrompt re-runs autofill in this same wake.
			state.scheduleWake(time.Millisecond)
			return
		}
		if result.Err != nil || result.Code == "" {
			session.markCommandOTPFailure()
			state.status = fmt.Sprintf(state.messages.Tools.ErrOTPCheckFmt, result.Err)
			return
		}
		session.clearCommandOTPFailure()
		if session.phase == sshconn.PhasePasswordPrompt && isOTPQuestion(session.questions) {
			session.conn.SubmitPassword(result.Code)
			session.recordOTPSent()
			session.answered = promptKey(session.phase, session.prompt)
			return
		}
		if p.password != "" {
			session.conn.SubmitPassword(p.password + result.Code)
			session.recordOTPSent()
			session.answered = promptKey(session.phase, session.prompt)
		}
	default:
		if p.started+expectTimeout < state.now() {
			session.pendingCommandOTP = nil
			session.markCommandOTPFailure()
			state.status = fmt.Sprintf(state.messages.Tools.ErrOTPCheckFmt, "one-time code helper timed out")
			return
		}
		state.scheduleWake(expectCodeInterval)
	}
}

type pendingDialogOTP struct {
	request         <-chan otp.Result
	sessionID       uint32
	prompt          uint64
	phase           sshconn.Phase
	attempt         int
	round           int
	password        string
	answers         []string
	totpName        string
	usingCredential bool
	passwordIndex   int
	started         time.Duration
	windowEnd       time.Time
}

func (state *State) startDialogOTPRequest(session *Session, secret otp.Secret, password string, answers []string, totpName string, usingCredential bool, passwordIndex int) {
	wall := state.options.WallNow()
	state.pendingDialogOTP = &pendingDialogOTP{
		request:         secret.RequestAsync(wall),
		sessionID:       session.ID,
		prompt:          session.prompt,
		phase:           session.phase,
		attempt:         session.attempt,
		round:           session.round,
		password:        password,
		answers:         answers,
		totpName:        totpName,
		usingCredential: usingCredential,
		passwordIndex:   passwordIndex,
		started:         state.now(),
		windowEnd:       wall.Add(secret.Remaining(wall)),
	}
	state.scheduleWake(time.Millisecond)
}

// pumpDialogOTP completes a command-source OTP from the password dialog. It
// re-resolves the session by ID and rechecks the prompt before answering.
func (state *State) pumpDialogOTP() {
	p := state.pendingDialogOTP
	if p == nil || p.request == nil {
		return
	}
	fail := func(reason any) {
		state.pendingDialogOTP = nil
		state.passwordError = fmt.Sprintf(state.messages.Tools.ErrOTPCheckFmt, reason)
	}
	select {
	case result := <-p.request:
		state.pendingDialogOTP = nil
		if result.Err != nil || result.Code == "" {
			fail(result.Err)
			return
		}
		if !state.options.WallNow().Before(p.windowEnd) {
			fail("one-time code expired; submit again")
			return
		}
		if state.modal != modalPassword || state.modalSession != p.sessionID {
			return
		}
		session, ok := state.sessionByIDPointer(p.sessionID)
		if !ok || session.phase != p.phase || session.prompt != p.prompt ||
			session.attempt != p.attempt || session.round != p.round || session.conn == nil {
			return
		}
		if p.passwordIndex < 0 || p.passwordIndex >= len(p.answers) {
			return
		}
		p.answers[p.passwordIndex] = p.password + result.Code
		session.conn.SubmitAnswers(p.answers)
		session.passwordSaveChoice = passwordSaveChoice{
			endpoint: session.endpoint, role: session.role, attempt: session.attempt, exchange: session.exchange,
			set: state.secrets.canSave && !p.usingCredential, save: state.secrets.save,
			password: false,
		}
		if p.usingCredential {
			state.stageCredentialBinding(session, state.passwordBindableHostID(session), state.passwordCredential)
		} else {
			state.stageSecret(session, state.passwordName(session), p.password)
		}
		if _, redirected := rdpRedirectAccount(session.host, session.endpoint); !redirected {
			session.typedPendingName, session.typedPendingValue = state.passwordName(session), p.password
		}
		if p.totpName != "" || isCombinedOTPQuestion(state.passwordQuestions) {
			session.recordOTPSent()
		}
		state.answered(session)
	default:
		if p.started+expectTimeout < state.now() {
			fail("one-time code helper timed out")
			return
		}
		state.scheduleWake(expectCodeInterval)
	}
}
