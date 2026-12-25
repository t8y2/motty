package workbench

import (
	"time"

	"motty/internal/otp"
	"motty/internal/sshconn"
)

// wireOTPCommandNotify lets otp package request a Wake after background result.
func (state *State) wireOTPCommandNotify() {
	otp.SetCommandNotify(func() { state.postWake() })
}

// pumpSessionCommandOTP completes a command-source OTP started for a prompt.
// It never waits for the helper; the result arrives later and a wake retries.
func (state *State) pumpSessionCommandOTP(session *Session) {
	p := session.pendingCommandOTP
	if p == nil || p.request == nil {
		return
	}
	select {
	case result := <-p.request:
		session.pendingCommandOTP = nil
		if result.Err != nil || result.Code == "" {
			return
		}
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
			return
		}
		state.scheduleWake(expectCodeInterval)
	}
}

type pendingDialogOTP struct {
	request         <-chan otp.Result
	session         *Session
	index           int
	password        string
	submit          bool
	answers         []string
	totpName        string
	usingCredential bool
	passwordIndex   int
	started         time.Duration
}

func (state *State) startDialogOTPRequest(session *Session, secret otp.Secret, index int, password string, submit bool, answers []string, totpName string, usingCredential bool, passwordIndex int) {
	state.pendingDialogOTP = &pendingDialogOTP{request: secret.RequestAsync(state.options.WallNow()), session: session, index: index, password: password, submit: submit, answers: answers, totpName: totpName, usingCredential: usingCredential, passwordIndex: passwordIndex, started: state.now()}
	state.scheduleWake(time.Millisecond)
}

// pumpDialogOTP completes a dialog command-source OTP without blocking Wake.
func (state *State) pumpDialogOTP() {
	p := state.pendingDialogOTP
	if p == nil || p.request == nil {
		return
	}
	select {
	case result := <-p.request:
		state.pendingDialogOTP = nil
		if result.Err != nil || result.Code == "" {
			return
		}
		if !p.submit {
			if state.modal == modalPassword && state.modalSession == p.session.ID && p.index >= 0 && p.index < len(state.passwordFields) {
				state.passwordFields[p.index].Insert(result.Code)
			}
			return
		}
		if p.session == nil || p.session.conn == nil || p.passwordIndex < 0 || p.passwordIndex >= len(p.answers) {
			return
		}
		password := p.password + result.Code
		p.answers[p.passwordIndex] = password
		p.session.conn.SubmitAnswers(p.answers)
		if p.passwordIndex >= 0 && p.passwordIndex < len(p.answers) {
			p.session.passwordSaveChoice = passwordSaveChoice{
				endpoint: p.session.endpoint, role: p.session.role, attempt: p.session.attempt, exchange: p.session.exchange,
				set: state.secrets.canSave && !p.usingCredential, save: state.secrets.save,
				password: false,
			}
			if p.usingCredential {
				state.stageCredentialBinding(p.session, state.passwordBindableHostID(p.session), state.passwordCredential)
			} else {
				state.stageSecret(p.session, state.passwordName(p.session), p.password)
			}
			if _, redirected := rdpRedirectAccount(p.session.host, p.session.endpoint); !redirected {
				p.session.typedPendingName, p.session.typedPendingValue = state.passwordName(p.session), p.password
			}
		}
		if p.totpName != "" || isCombinedOTPQuestion(state.passwordQuestions) {
			p.session.recordOTPSent()
		}
		state.answered(p.session)
	default:
		if p.started+expectTimeout < state.now() {
			state.pendingDialogOTP = nil
			return
		}
		state.scheduleWake(expectCodeInterval)
	}
}
