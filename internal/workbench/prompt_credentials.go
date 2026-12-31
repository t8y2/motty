package workbench

import (
	"fmt"
	"strings"

	"motty/internal/ftpclient"
	"motty/internal/sshconn"
)

// The Windows account has to be known before the desktop handshake. Keep
// its base password only for a retry of another account or a resize redial.
// Neither value belongs to the saved host, a sibling tab or the SSH gateway.
type rdpLogin struct {
	user, password string
	answered       bool
}

func loginQuestions() []sshconn.Question {
	return []sshconn.Question{{}, {Secret: true}}
}

// Standalone FTP tabs keep a copy of the host. Look up a changed prompt
// setting only for the next dial to the same destination.
func (state *State) promptCredentialsOnDial(s *Session) bool {
	if s.host.Protocol == protocolFTP && s.HostID != 0 {
		if current, ok := state.hostByID(s.HostID); ok && current.CatalogID == s.host.CatalogID && sameDestination(current, s.host) {
			return current.PromptCredentials
		}
	}
	return s.host.PromptCredentials
}

func (s *Session) asksCredentials() bool {
	return s != nil && s.promptCredentials && s.role == sshconn.EndpointTarget
}

func (s *Session) ownRDPLogin() bool {
	return s.rdpLogin.user != "" && s.endpoint.User == rdpAccountPrefix+s.rdpLogin.user
}

// Only the original Windows account may reuse its own answer. Recompute
// any configured code at the server's question, after certificate checks.
func (state *State) resumeRDPLogin(s *Session) autofillResult {
	if !s.ownRDPLogin() || s.attempt != 1 || !s.rdpLogin.answered {
		return autofillNone
	}
	password, ok := state.passwordWithTOTP(s.rdpLogin.password, state.promptPasswordTOTP(s, s.questions))
	if !ok {
		return autofillNone
	}
	s.conn.SubmitPassword(password)
	s.answered = promptKey(s.phase, s.prompt)
	return autofillSent
}

// These prompts start empty even when the host has a saved identity. The
// protocol chooses the fields: password-only VNC never needs a user.
func (state *State) prepareConnectionCredentials(s *Session) {
	state.secrets.canSave, state.secrets.save = false, false
	state.passwordVerificationOnly = false
	state.passwordBaseIndex = passwordQuestionIndex(state.passwordQuestions)
	if len(state.passwordQuestions) == 2 {
		state.passwordQuestions = loginQuestions()
	}
	state.credentialErrorLabel = nil
	if s.attempt > 1 {
		if s.ownRDPLogin() {
			s.rdpLogin.password, s.rdpLogin.answered = "", false
		}
		state.credentialErrorLabel = &state.messages.PasswordRetryFactor
	}
	state.refreshConnectionCredentialText(s)
}

// A language change in another window must leave the editors and the
// authentication attempt intact. Only the app's own questions are relabelled.
func (state *State) refreshConnectionCredentialText(s *Session) {
	m := &state.messages
	if len(state.passwordQuestions) == 2 {
		state.passwordQuestions[0].Text = m.FieldUser
		if s.dialedProtocol == protocolVNC {
			state.passwordQuestions[0].Text = m.Desktop.FieldVNCUser
		}
	}
	target := state.hostProtocolChoiceLabel(s.dialedProtocol) + " " + s.Address
	if s.dialedProtocol == protocolRDP {
		target = fmt.Sprintf("RDP %s@%s", strings.TrimPrefix(s.endpoint.User, rdpAccountPrefix), s.Address)
	} else if s.dialedProtocol == protocolFTP {
		target = strings.ToUpper(s.host.ftpProtocol()) + " " + s.Address
	}
	state.passwordDescription = fmt.Sprintf(m.CredentialsOnceFmt, target)
	switch s.dialedProtocol {
	case protocolTelnet:
		state.passwordDescription += "\n" + m.Tools.TelnetPlaintext
	case protocolFTP:
		if s.host.FTPMode == ftpclient.TLSOff {
			state.passwordDescription += "\n" + m.Tools.FTPPlaintext
		}
	}
	if state.promptPasswordTOTP(s, s.questions) != "" {
		state.passwordDescription += "\n" + m.Tools.PasswordTOTPInputHint
	}
	if state.credentialErrorLabel != nil {
		state.passwordError = *state.credentialErrorLabel
	}
}

func (state *State) setCredentialError(label *string) {
	state.credentialErrorLabel = label
	state.passwordError = *label
}

func (state *State) submitConnectionCredentials(s *Session, answers []string) {
	m := &state.messages
	for _, answer := range answers {
		if strings.ContainsAny(answer, "\x00\r\n") {
			state.setCredentialError(&m.ErrCredentialsSingleLine)
			return
		}
	}
	if len(answers) == 2 {
		answers[0] = strings.TrimSpace(answers[0])
		if s.dialedProtocol == protocolFTP && answers[0] == "" {
			state.setCredentialError(&m.ErrFTPUsernameRequired)
			return
		}
	}
	if s.dialedProtocol == protocolVNC && answers[len(answers)-1] == "" {
		state.setCredentialError(&m.Desktop.ErrVNCPassword)
		return
	}
	if s.ownRDPLogin() {
		base := answers[0]
		password, ok := state.passwordWithTOTP(base, state.promptPasswordTOTP(s, s.questions))
		if !ok {
			state.setCredentialError(&m.Tools.ErrPasswordTOTPRequired)
			return
		}
		s.rdpLogin.password, s.rdpLogin.answered = base, true
		answers[0] = password
	}
	s.conn.SubmitAnswers(answers)
	state.answered(s)
}
