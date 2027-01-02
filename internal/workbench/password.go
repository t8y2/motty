package workbench

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/ftpclient"
	"motty/internal/otp"
	"motty/internal/sshconn"
)

// passwordSaveChoice belongs to one account in an authentication sequence.
// An explicit unchecked choice must survive a retry just like a checked one.
type passwordSaveChoice struct {
	endpoint sshconn.Endpoint
	role     sshconn.EndpointRole
	attempt  int
	exchange int
	set      bool
	save     bool
	password bool
}

// The password dialog answers one keyboard-interactive round. A round is one
// question for the plain password method and for most keyboard-interactive
// servers, but a PAM stack may ask the account password and a one-time code
// together, so the dialog holds one field per question, in the server's order.

// preparePassword lays out the questions the open prompt waits for. It runs
// before autofill, which may answer a single question on its own.
func (state *State) preparePassword(session *Session) {
	questions := session.questions
	if len(questions) == 0 {
		// The plain password method carries no Server Question; it is one
		// secret prompt with the default label.
		questions = []sshconn.Question{{Secret: true}}
	}
	state.passwordQuestions = questions
	vncCredentials := isVNCCredentialsQuestion(session)
	if vncCredentials {
		state.passwordQuestions = append([]sshconn.Question(nil), questions...)
		state.passwordQuestions[0].Text = state.messages.Desktop.VNCSystemUser
		state.passwordQuestions[1].Text = state.messages.Desktop.VNCSystemPassword
	} else if isVNCPasswordPrompt(session) && strings.HasPrefix(session.endpoint.User, vncAccountPrefix) && len(questions) == 1 {
		state.passwordQuestions = append([]sshconn.Question(nil), questions...)
		state.passwordQuestions[0].Text = state.messages.Desktop.VNCSystemPassword
	} else if isVNCPasswordPrompt(session) && session.endpoint.User == vncAccount && len(questions) == 1 {
		state.passwordQuestions = append([]sshconn.Question(nil), questions...)
		state.passwordQuestions[0].Text = state.messages.Desktop.VNCPassword
	}
	state.passwordFields = make([]text.Editor, len(questions))
	passwordName := state.passwordName(session)
	var accountError error
	if vncCredentials {
		owner := state.secretOwner(session.host, session.endpoint, session.role)
		username := strings.TrimPrefix(session.endpoint.User, vncAccountPrefix)
		if username == "" && session.attempt == 1 {
			saved, ok, err := state.singleSavedVNCAccount(owner)
			accountError = err
			if ok {
				username = saved
			} else if !state.passwordShared(session) {
				passwordName = "" // no unique account to prefill, including an empty one
			}
		}
		state.passwordFields[0].Insert(username)
		if passwordName != "" {
			endpoint := session.endpoint
			endpoint.User = vncAccountPrefix + username
			passwordName = state.passwordSecret(session.host, endpoint, session.role)
		}
	}
	state.passwordInputs = nil
	state.passwordError = ""
	state.passwordCredential = ""
	state.passwordCredentialOpen = false
	state.passwordCredentialAnchor = gfx.Rect{}
	state.offerToSave()
	totpName := state.promptPasswordTOTP(session, questions)
	state.passwordVerificationOnly = passwordQuestionIndex(questions) < 0
	passwordIndex := basePasswordInputIndex(questions, totpName)
	state.passwordBaseIndex = passwordIndex
	state.updatePasswordCanSave(session)
	if session.exchange != session.seenExchange {
		if session.seenExchange != 0 && session.attempt <= 1 {
			// The server accepted the previous factor and opened another
			// exchange. A refusal here belongs to the new factor.
			session.filledSecret = ""
			session.factorAccepted = true
		}
		session.seenExchange = session.exchange
	}
	if session.round > 1 {
		// A later round is no longer asking about the autofilled password.
		session.filledSecret = ""
	}
	choice := session.passwordSaveChoice
	sameExchange := session.round > 1 && session.attempt == choice.attempt && session.exchange == choice.exchange
	accountPassword := isAccountPasswordInput(questions, passwordIndex, totpName)
	sshPassword := session.host.Protocol.usesSSH() && session.round <= 1 && !session.factorAccepted && accountPassword
	sshRetry := sshPassword && choice.password && session.attempt > choice.attempt
	if choice.set && choice.endpoint == session.endpoint && choice.role == session.role && (sameExchange || sshRetry) {
		state.secrets.save = state.secrets.canSave && choice.save
	} else {
		session.passwordSaveChoice = passwordSaveChoice{}
		state.secrets.save = state.secrets.canSave && state.sshSavePasswordByDefault && sshPassword
	}
	switch {
	case session.attempt > 1 && session.round <= 1 && passwordIndex >= 0 && otpQuestionIndex(questions) < 0 && totpName == "" && !session.factorAccepted:
		// A later success with a different answer must not bind a refused identity.
		session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
		state.passwordError = state.messages.PasswordRetry
		if session.takeFilledSecret(passwordName) {
			// SSH can fall back to another method after a disconnect. A second
			// prompt alone does not mean the saved password was wrong.
			if state.passwordShared(session) {
				state.status = state.messages.Credentials.StatusRefused
			} else {
				state.passwordError = state.messages.PasswordRetryAutofill
			}
		}
	case session.attempt > 1 && session.round <= 1 && passwordIndex >= 0:
		// A round that only asks for a later factor keeps the dialog quiet: the
		// server moved on, and the password was not what it refused.
		state.passwordError = state.messages.PasswordRetryFactor
	}
	if accountError != nil {
		state.passwordError = state.vaultErrorText(accountError)
	}
	if totpName != "" {
		if _, ok := state.savedPasswordTOTP(totpName); !ok {
			state.passwordError = state.messages.Tools.ErrPasswordTOTPRequired
		}
	}
	state.updatePasswordDescription(session, totpName)
	state.prefillPasswordAnswers(session, passwordName)
}

func (state *State) updatePasswordDescription(session *Session, totpName string) {
	endpoint := session.endpoint
	if entry, ok := state.credentialByID(state.passwordCredential); ok && state.shouldRedialSSHLogin(session, entry, totpName) {
		endpoint.User = entry.User
	}
	state.passwordDescription = passwordDialogAddress(state, session, endpoint)
	if session.host.Protocol == protocolFTP && session.host.FTPMode == ftpclient.TLSOff {
		state.passwordDescription += "\n" + state.messages.Tools.FTPPlaintext
	}
	if totpName != "" {
		state.passwordDescription += "\n" + state.messages.Tools.PasswordTOTPInputHint
	}
}

// singleSavedVNCAccount recovers an account entered only at login. Multiple
// system accounts remain ambiguous; legacy passwords are never candidates.
func (state *State) singleSavedVNCAccount(owner string) (string, bool, error) {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() || !vaultFile.KeyLoaded() {
		return "", false, nil
	}
	names, err := vaultFile.Names()
	if err != nil {
		return "", false, err
	}
	prefix := hostSecretName(owner, "vnc-system-password:")
	username, found := "", false
	for _, name := range names {
		if account, ok := strings.CutPrefix(name, prefix); ok {
			if found {
				return "", false, nil
			}
			username, found = account, true
		}
	}
	return username, found, nil
}

// passwordDialogAddress names the account the dialog is asking about.
func passwordDialogAddress(state *State, session *Session, endpoint sshconn.Endpoint) string {
	if isVNCPasswordPrompt(session) {
		address := net.JoinHostPort(endpoint.Host, strconv.Itoa(int(endpoint.Port)))
		if account, ok := strings.CutPrefix(endpoint.User, vncAccountPrefix); ok && account != "" {
			address = account + "@" + address
		}
		return fmt.Sprintf(state.messages.Desktop.VNCLoginDescriptionFmt, address)
	}
	address := session.Address
	if endpoint.Host != "" {
		address = formatEndpoint(endpoint)
	}
	if session.host.isDesktop() && endpoint.User == spiceAccount {
		address = fmt.Sprintf("SPICE %s:%d", endpoint.Host, endpoint.Port)
	}
	if account, ok := strings.CutPrefix(endpoint.User, rdpAccountPrefix); ok && session.host.Protocol == protocolRDP {
		address = fmt.Sprintf("RDP %s@%s:%d", account, endpoint.Host, endpoint.Port)
	}
	return fmt.Sprintf(state.messages.PasswordDescription, address)
}

// The sentinel user names also happen to be valid SSH account names. The
// desktop connection knows whether the question belongs to VNC or its tunnel.
func isVNCPasswordPrompt(session *Session) bool {
	if session.host.Protocol != protocolVNC || session.role == sshconn.EndpointProxyJump ||
		(session.endpoint.User != vncAccount && !strings.HasPrefix(session.endpoint.User, vncAccountPrefix)) {
		return false
	}
	if conn, ok := session.conn.(*desktopConn); ok {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return conn.asking
	}
	return true
}

func isVNCCredentialsQuestion(session *Session) bool {
	return isVNCPasswordPrompt(session) && strings.HasPrefix(session.endpoint.User, vncAccountPrefix) &&
		len(session.questions) == 2 && !session.questions[0].Secret && session.questions[1].Secret
}

// passwordQuestionIndex is the question whose answer is the account password:
// the first secret prompt that is not asking for a one-time code. -1 means no
// answer here is worth saving as the password.
func passwordQuestionIndex(questions []sshconn.Question) int {
	for index, question := range questions {
		if question.Secret && classifyOTPPrompt(question.Text) == noOTPPrompt {
			return index
		}
	}
	return -1
}

func basePasswordInputIndex(questions []sshconn.Question, totpName string) int {
	if totpName != "" {
		// The single field takes a base password and appends the code on submit.
		return 0
	}
	return passwordQuestionIndex(questions)
}

// The default applies only to recognizable account passwords. An unrecognized
// hidden challenge can still offer manual saving through the dialog.
func isAccountPasswordInput(questions []sshconn.Question, index int, totpName string) bool {
	return index >= 0 && isPasswordQuestion(questions[index:index+1], totpName != "")
}

// otpQuestionIndex is the question asking for a one-time code, if one does.
func otpQuestionIndex(questions []sshconn.Question) int {
	for index, question := range questions {
		if question.Secret && classifyOTPPrompt(question.Text) == codeOnlyPrompt {
			return index
		}
	}
	return -1
}

// prefillPasswordAnswers fills what the vault can answer without sending it:
// a multi-question round is confirmed by the user, and a code sent by itself
// would be spent if the dialog was dismissed. A single question keeps the
// existing autofill path, which may answer and submit on its own.
func (state *State) prefillPasswordAnswers(session *Session, passwordName string) {
	if len(state.passwordQuestions) < 2 || session.attempt > 1 || session.round > 1 {
		return
	}
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() || !vaultFile.KeyLoaded() {
		return
	}
	if index := passwordQuestionIndex(state.passwordQuestions); index >= 0 && passwordName != "" {
		if value, found, err := vaultFile.GetIfKeyLoaded(passwordName); err == nil && found {
			state.passwordFields[index].Insert(value)
		}
	}
	if index := otpQuestionIndex(state.passwordQuestions); index >= 0 && !session.hasSentOTP(session.endpoint, session.role) {
		value, found, err := vaultFile.GetIfKeyLoaded(state.otpSecretName(session))
		if err != nil || !found {
			return
		}
		secret, err := otp.Parse(value)
		if err != nil || secret.Kind != otp.TOTP {
			// A counter-based code used by another application would be
			// advanced behind its back; it stays the user's to type.
			return
		}
		state.passwordFields[index].Insert(secret.Code(state.options.WallNow()))
	}
}

// An SSH password challenge belongs to the account already sent to the
// server. Only a system fallback on a user-facing login may be replaced.
// Auxiliary connections (including a file channel for an existing shell)
// must keep the account of their owner.
func (state *State) shouldRedialSSHLogin(session *Session, entry credential, totpName string) bool {
	host := session.host
	if entry.User == "" || entry.User == session.endpoint.User || entry.usesKey() {
		return false
	}
	if !host.Protocol.usesSSH() || !host.Auth.usesPassword() || host.PromptUsername || host.askedUser ||
		state.storedLogin(host) != "" || session.endpoint.User != state.systemUser {
		return false
	}
	if session.role != sshconn.EndpointTarget || session.endpoint.Host != host.Address ||
		port22(session.endpoint.Port) != port22(host.Port) || session.factorAccepted || session.round > 1 ||
		!isAccountPasswordInput(state.passwordQuestions, state.passwordBaseIndex, totpName) {
		return false
	}
	_, terminal := state.sessionByIDPointer(session.ID)
	return terminal || state.ownedSFTPTab(session.ID) != nil || state.dashboardSourceBySessionID(session.ID) != nil
}

// Carry the choice, never the old challenge or its answers, to the new
// account's first password question. Binding still requires a successful login.
type sshRedialPassword struct {
	id   string
	save bool
}

func (state *State) redialSSHLogin(session *Session, entry credential) {
	host := hostWithAskedUser(session.host, entry.User)
	host.Credential, host.linkPassword = "", ""
	session.redialPassword = sshRedialPassword{id: entry.ID, save: state.secrets.canSave && state.secrets.save}
	state.closeModal()
	session.filledSecret = ""
	session.forgetTypedPassword()
	session.pendingSecretName, session.pendingSecretValue = "", ""
	session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
	if source := state.dashboardSourceBySessionID(session.ID); source != nil {
		session.host = host
		state.connectDashboardSource(source)
	} else {
		state.startSSHLogin(session, host)
	}
	state.showNextPrompt()
}

// resumeSSHPassword restores the selection once, after the new connection
// has passed its own host key check. A changed challenge still needs a user
// response, and a changed identity cannot answer for the requested account.
func (state *State) resumeSSHPassword(session *Session, totpName string) bool {
	choice := session.redialPassword
	session.redialPassword = sshRedialPassword{}
	entry, ok := state.credentialByID(choice.id)
	if !ok || entry.usesKey() || entry.User != session.endpoint.User || session.factorAccepted ||
		session.attempt > 1 || session.round > 1 || !isAccountPasswordInput(state.passwordQuestions, state.passwordBaseIndex, totpName) {
		return false
	}
	state.passwordCredential = entry.ID
	state.updatePasswordCanSave(session)
	state.secrets.save = choice.save && state.secrets.canSave
	return true
}

// submitPassword sends every answer of the round and forgets them.
func (state *State) submitPassword() {
	session := state.promptSession()
	if session == nil || session.conn == nil {
		state.closeModal()
		return
	}
	answers := make([]string, len(state.passwordFields))
	for index := range state.passwordFields {
		answers[index] = state.passwordFields[index].String()
	}
	totpName := state.promptPasswordTOTP(session, state.passwordQuestions)
	passwordIndex := basePasswordInputIndex(state.passwordQuestions, totpName)
	usingCredential := state.passwordCredential != "" && passwordIndex >= 0 && passwordIndex < len(answers)
	if usingCredential {
		entry, ok := state.credentialByID(state.passwordCredential)
		if !ok {
			state.passwordCredential = ""
			state.updatePasswordCanSave(session)
			state.passwordError = state.messages.Credentials.SourceMissing
			return
		}
		secretName := credentialSecretName(entry.ID)
		vaultFile := state.secrets.vault
		if vaultFile == nil {
			state.passwordError = state.messages.VaultUnavailable
			return
		}
		value, found, err := vaultFile.Get(secretName)
		if err != nil {
			state.passwordError = state.vaultErrorText(err)
			return
		}
		if !found {
			state.passwordError = state.messages.Credentials.SourceMissing
			return
		}
		if state.shouldRedialSSHLogin(session, entry, totpName) {
			state.redialSSHLogin(session, entry)
			return
		}
		answers[passwordIndex] = value
		if totpName == "" {
			session.filledSecret = secretName
		}
	}
	if isVNCPasswordPrompt(session) {
		if passwordIndex >= 0 && passwordIndex < len(answers) && answers[passwordIndex] == "" {
			state.passwordError = state.messages.Desktop.ErrVNCPassword
			return
		}
	}
	if isVNCCredentialsQuestion(session) {
		// Name the saved secret after the account the user actually submitted,
		// before publishing the answers to the connection goroutine.
		session.endpoint.User = vncAccountPrefix + answers[0]
	}
	basePassword := ""
	if passwordIndex >= 0 && passwordIndex < len(answers) {
		basePassword = answers[passwordIndex]
		password, ok := state.passwordWithTOTP(basePassword, totpName)
		if !ok {
			state.passwordError = state.messages.Tools.ErrPasswordTOTPRequired
			return
		}
		answers[passwordIndex] = password
	}
	session.conn.SubmitAnswers(answers)
	if isOTPQuestion(state.passwordQuestions) {
		session.otpRounds.recordOTP(session.endpoint, session.role, session.exchange, session.attempt, session.round)
	} else {
		session.otpRounds.reset()
	}
	if passwordIndex >= 0 && passwordIndex < len(answers) {
		session.passwordSaveChoice = passwordSaveChoice{
			endpoint: session.endpoint, role: session.role, attempt: session.attempt, exchange: session.exchange,
			set: state.secrets.canSave && !usingCredential, save: state.secrets.save,
			password: isAccountPasswordInput(state.passwordQuestions, passwordIndex, totpName),
		}
		if usingCredential {
			state.stageCredentialBinding(session, state.passwordBindableHostID(session), state.passwordCredential)
		} else {
			state.stageSecret(session, state.passwordName(session), basePassword)
		}
		if _, redirected := rdpRedirectAccount(session.host, session.endpoint); !redirected {
			// Sibling tabs borrow the host's own password, not a redirected account's.
			session.typedPendingName, session.typedPendingValue = state.passwordName(session), basePassword
		}
	}
	if otpQuestionIndex(state.passwordQuestions) >= 0 || isCombinedOTPQuestion(state.passwordQuestions) {
		// A refused code is the user's to retype, not one to refill.
		session.recordOTPSent()
	}
	state.answered(session)
}

// passwordCredentialCandidates 返回排序后的共享凭证列表：匹配当前连接用户名或未指定
// 用户名的凭证排在前面，其余凭证排在后面，全部展示供用户选择。
func (state *State) passwordCredentialCandidates(session *Session) []credential {
	if len(state.credentials) == 0 || (session != nil && state.bitwardenAuth(session)) {
		return nil
	}
	user := ""
	if session != nil {
		user = session.endpoint.User
		if account, ok := strings.CutPrefix(user, vncAccountPrefix); ok {
			user = account
		} else if account, ok := strings.CutPrefix(user, rdpAccountPrefix); ok {
			user = account
		}
		if user == vncAccount {
			user = ""
		}
	}
	preferred := make([]credential, 0, len(state.credentials))
	others := make([]credential, 0, len(state.credentials))
	for _, entry := range state.credentials {
		// Only a password identity can answer a password prompt; a key identity has no
		// password to offer here.
		if entry.usesKey() {
			continue
		}
		if entry.User == "" || (user != "" && entry.User == user) {
			preferred = append(preferred, entry)
		} else {
			others = append(others, entry)
		}
	}
	return append(preferred, others...)
}

// passwordBindableHostID 返回当前密码弹窗可绑定共享凭证的已保存主机 ID；
// 临时主机或未匹配到已保存主机时返回 0。
func (state *State) passwordBindableHostID(session *Session) uint32 {
	if session == nil {
		return 0
	}
	if _, redirected := rdpRedirectAccount(session.host, session.endpoint); redirected && session.role == sshconn.EndpointTarget {
		return 0 // binding would make it the password of the host's own account
	}
	if session.role == sshconn.EndpointTarget && session.host.ID != 0 {
		if _, ok := state.hostByID(session.host.ID); ok {
			return session.host.ID
		}
	}
	if session.role != sshconn.EndpointTarget && session.endpoint.Host != "" {
		if owner, ok := state.hostByConnection(session.endpoint.Host, session.endpoint.User, session.endpoint.Port); ok && owner.ID != 0 {
			return owner.ID
		}
	}
	return 0
}

// updatePasswordCanSave 根据当前是手动输入还是已选共享凭证，更新保存复选框的可用状态。
func (state *State) updatePasswordCanSave(session *Session) {
	if session != nil && state.bitwardenAuth(session) {
		// A Bitwarden host's password comes from Bitwarden: the fallback
		// password dialog must not offer to save it in Motty's vault.
		state.secrets.canSave, state.secrets.save = false, false
		return
	}
	vaultFile := state.secrets.vault
	canUseVault := vaultFile != nil && vaultFile.PrepareIfUnlocked() == nil
	passwordIndex := basePasswordInputIndex(state.passwordQuestions, state.promptPasswordTOTP(session, state.passwordQuestions))
	if passwordIndex < 0 || isRedirectedAccountQuestion(session) {
		// A redirected account's password is not kept (see rdpRedirectPasswordPart).
		state.secrets.canSave, state.secrets.save = false, false
		return
	}
	if state.passwordCredential != "" {
		hostID := state.passwordBindableHostID(session)
		if hostID == 0 {
			state.secrets.canSave = false
			state.secrets.save = false
			return
		}
		host, ok := state.hostByID(hostID)
		if !ok || host.Credential == state.passwordCredential {
			state.secrets.canSave = false
			state.secrets.save = false
			return
		}
		state.secrets.canSave = canUseVault
		return
	}
	if state.passwordShared(session) {
		state.secrets.canSave = false
		return
	}
	state.secrets.canSave = canUseVault
}

// clickPasswordCredential 处理连接密码弹窗中共享凭证下拉选择器的点击事件。
func (state *State) clickPasswordCredential(id gfx.ID) bool {
	session := state.promptSession()
	if session != nil && state.bitwardenAuth(session) {
		return false
	}
	previous := state.passwordCredential
	switch {
	case id == hitPasswordCredential, id == hitPasswordCredentialValue:
		if len(state.credentials) == 0 {
			return false
		}
		state.passwordCredentialOpen = !state.passwordCredentialOpen
	case id == hitPasswordCredentialClear, id == hitPasswordCredentialOwn:
		state.passwordCredential = ""
		state.passwordCredentialOpen = false
		state.passwordError = ""
		state.updatePasswordCanSave(session)
	case id.Scope() == hitPasswordCredentialItems:
		candidates := state.passwordCredentialCandidates(session)
		index := item(id)
		if index < 0 || index >= len(candidates) {
			return false
		}
		chosen := candidates[index]
		state.passwordCredential = chosen.ID
		state.passwordCredentialOpen = false
		state.passwordError = ""
		if session != nil && isVNCCredentialsQuestion(session) && len(state.passwordFields) > 0 &&
			state.passwordFields[0].String() == "" && chosen.User != "" {
			state.passwordFields[0].Insert(chosen.User)
		}
		state.updatePasswordCanSave(session)
	default:
		return false
	}
	if state.passwordCredential != previous {
		if session != nil {
			state.updatePasswordDescription(session, state.promptPasswordTOTP(session, state.passwordQuestions))
		}
		// Saving a typed password and binding a shared credential each require
		// a choice for the current source.
		state.secrets.save = false
	}
	return true
}
