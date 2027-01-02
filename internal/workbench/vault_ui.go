package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/otp"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// Saved passwords. The vault package keeps them encrypted; this file is what the
// workbench does with it: offer to save a password or a key passphrase when the
// user types one, answer the same question by itself the next time it is asked,
// and let the user forget everything in Settings. A vault still kept by the master
// password of an earlier version is opened once, by the dialog below, and is an
// ordinary one afterwards.

// secretsUI is the state of saving and using secrets.
type secretsUI struct {
	vault *vault.Vault
	// identitiesLoaded is set once the stored keys and the key files named by
	// saved passphrases have been read since the data key came into memory.
	identitiesLoaded bool
	// declined is set when the user dismissed the dialog that asks for the old
	// master password, so the window does not ask again at every prompt until the
	// next start; Settings can ask again.
	declined bool
	// canSave is whether the open password or passphrase dialog offers to save,
	// worked out when it opened, and save whether the box is ticked.
	canSave, save bool

	unlock       text.Editor
	dialogError  string
	forgetReturn modalKind
	// after is what to do once the vault is unlocked from Settings.
	after func()
	// actions is where Settings lays out its buttons, so painting them keeps no
	// slice of its own.
	actions [3]components.ButtonAction
	// The save box of the password and passphrase dialogs is declared in their
	// page; the help icon is painted into the slot it leaves.
	saveBoxDraw   func(*ui.DrawContext)
	saveBoxHintID gfx.ID
	saveBoxHint   string
	saveBoxHelp   ui.Box
	// unlockForm and unlockText are the unlock dialog's field row and its text, bound to
	// unlock; unlockShown reveals it. forgetText is the description the forget body wraps.
	unlockForm  ui.FormFieldState
	unlockText  ui.Field
	unlockBound bool
	unlockShown bool
	forgetText  string
	forgetLines int
}

// secretPurpose says what a secret is for: its name in the vault, and the
// wording of the box the user ticks.
type secretKind uint8

const (
	secretPassword secretKind = iota + 1
	secretPassphrase
)

// The parts of a host's secrets: hostSecretName(catalogID, part). They are kept
// under the host, so editing its address or login moves nothing and deleting it
// deletes them.
const (
	hostPasswordPart = "password"
	hostOTPPart      = "otp"
	// hostLoginPasswordPart answers the password prompt of a login command.
	hostLoginPasswordPart = "login-password"
)

func hostSecretName(catalogID, part string) string { return "host:" + catalogID + ":" + part }

// quickConnectCredentialName indexes the account of a temporary connection by
// the address and protocol the user typed beside it. Its value is the account
// and port, encoded by encodeQuickConnectCredential; the password itself stays
// under the host secret name derived from the temporary host's catalog ID.
func quickConnectCredentialName(protocol hostProtocol, address string) string {
	kind := "ssh"
	switch protocol {
	case protocolSFTP:
		kind = "sftp"
	case protocolFTP:
		kind = "ftp"
	case protocolTelnet:
		kind = "telnet"
	case protocolVNC:
		kind = "vnc"
	case protocolRDP:
		kind = "rdp"
	case protocolSPICE:
		kind = "spice"
	}
	return "quick-connect:" + kind + ":" + strings.ToLower(strings.TrimSpace(address))
}

func encodeQuickConnectCredential(user string, port uint16) string {
	return strconv.FormatUint(uint64(port), 10) + "\x00" + user
}

func decodeQuickConnectCredential(value string) (user string, port uint16, ok bool) {
	portText, user, found := strings.Cut(value, "\x00")
	if !found || user == "" {
		return "", 0, false
	}
	parsed, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || parsed == 0 {
		return "", 0, false
	}
	return user, uint16(parsed), true
}

// rememberedQuickConnectAccount returns the account and port saved for the
// typed address and protocol. A query that names another port does not borrow
// the saved account; the key is read only when the vault is already unlocked.
func (state *State) rememberedQuickConnectAccount(protocol hostProtocol, address string, port uint16, explicitPort bool) (string, uint16, bool) {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() {
		return "", 0, false
	}
	if !vaultFile.KeyLoaded() && vaultFile.PrepareIfUnlocked() != nil {
		return "", 0, false
	}
	raw, found, err := vaultFile.GetIfKeyLoaded(quickConnectCredentialName(protocol, address))
	if err != nil || !found {
		return "", 0, false
	}
	user, savedPort, ok := decodeQuickConnectCredential(raw)
	if !ok || (explicitPort && port != savedPort) {
		return "", 0, false
	}
	return user, savedPort, true
}

// passwordName and otpSecretName are the secrets of the host the prompt of a
// session is about (see hostCatalog.secretOwner).
func (state *State) passwordName(session *Session) string {
	return state.passwordSecret(session.host, session.endpoint, session.role)
}

func vncSystemPasswordPart(username string) string { return "vnc-system-password:" + username }

// rdpRedirectPasswordPart is the password of an account an RDP server
// redirected the host's login to: a password of its own, never the host's.
// It is never saved: the question for it offers no save box (see
// updatePasswordCanSave), so the name only keeps the host's password and its
// shared password from answering it.
func rdpRedirectPasswordPart(account string) string { return "rdp-redirect-password:" + account }

func passwordPart(host Host, endpoint sshconn.Endpoint) string {
	if host.Protocol == protocolVNC {
		if username, ok := strings.CutPrefix(endpoint.User, vncAccountPrefix); ok {
			return vncSystemPasswordPart(username)
		}
	}
	if account, ok := rdpRedirectAccount(host, endpoint); ok {
		return rdpRedirectPasswordPart(account)
	}
	return hostPasswordPart
}

// rdpRedirectAccount reports the account a password question of an RDP host
// is about when it is not the host's own: one a server redirected the login to
// (see desktopConn.askAccount).
// isRedirectedAccountQuestion reports the question of a session's own RDP
// connection for an account a redirection named.
func isRedirectedAccountQuestion(session *Session) bool {
	_, redirected := rdpRedirectAccount(session.host, session.endpoint)
	return redirected && session.role == sshconn.EndpointTarget
}

func rdpRedirectAccount(host Host, endpoint sshconn.Endpoint) (string, bool) {
	if host.Protocol != protocolRDP {
		return "", false
	}
	account, ok := strings.CutPrefix(endpoint.User, rdpAccountPrefix)
	return account, ok && account != host.User
}

func (state *State) otpSecretName(session *Session) string {
	return hostSecretName(state.secretOwner(session.host, session.endpoint, session.role), hostOTPPart)
}

// aiKeySecretName is where the API key of an AI provider is kept. The provider
// ID is random, so the name is the same on every computer the vault syncs to.
func aiKeySecretName(providerID string) string { return "aikey:" + providerID }

// aiHeaderValuesSecretName is where a provider's custom header values are kept:
// a JSON list of {name, value} matching the record's header names. The names
// are config; the values authenticate the request, so they are vault material
// like the key and the proxy password.
func aiHeaderValuesSecretName(providerID string) string { return "aikey:" + providerID + ":headers" }

// aiProxyPasswordSecretName is where a provider's proxy password is kept. It
// shares the aikey: prefix so the sync engine treats it as AI configuration and
// reloads the providers when it changes.
func aiProxyPasswordSecretName(providerID string) string { return "aikey:" + providerID + ":proxy" }

func passphraseSecretName(identity string) string { return "passphrase:" + identity }

// initSecrets opens the vault next to the state file. A file that cannot be read
// is set aside, not overwritten: it may hold what a later release can open.
func (state *State) initSecrets() {
	path := filepath.Join(filepath.Dir(state.options.StatePath), "vault.json")
	keys := state.options.Keystore
	if keys == nil {
		keys = defaultKeystore(path)
	}
	opened, err := vault.OpenShared(path, keys)
	if errors.Is(err, vault.ErrCorrupt) {
		aside := path + ".bad-" + time.Now().Format("20060102-150405")
		if os.Rename(path, aside) == nil {
			vault.Forget(path)
			opened, err = vault.OpenShared(path, keys)
			state.status = fmt.Sprintf(state.messages.VaultCorruptFmt, filepath.Base(aside))
		}
	}
	if err != nil {
		return // no saved passwords this run; the rest of the application is unaffected
	}
	state.secrets.vault = opened
}

// isPasswordQuestion reports a single hidden field the password can answer.
// A combined field requires the endpoint's opt-in to append a TOTP.
func isPasswordQuestion(questions []sshconn.Question, appendTOTP bool) bool {
	if len(questions) != 1 || !questions[0].Secret {
		return false
	}
	wording := questions[0].Text
	switch classifyOTPPrompt(wording) {
	case noOTPPrompt:
		return wording == "" || looksLikePasswordPrompt(wording)
	case passwordPlusOTPPrompt:
		return appendTOTP
	default:
		return false
	}
}

var passwordPromptWords = []string{
	"password", "passwd", "passwort", "mot de passe", "contraseña", "senha", "пароль",
	"密码", "密碼", "口令", "パスワード", "비밀번호",
}

// looksLikePasswordPrompt reports whether a server's prompt names the password,
// in the languages servers commonly answer in.
func looksLikePasswordPrompt(wording string) bool {
	lower := strings.ToLower(wording)
	for _, word := range passwordPromptWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

var nonLoginPasswordWords = []string{
	"new", "current", "old", "retype", "repeat", "confirm", "verify", "change", "reenter",
	"again", "2nd", "second", "secondary",
}

var nonLoginPasswordPhrases = []string{
	"re-enter", "re-type",
	"新密码", "新密碼", "新口令", "当前密码", "當前密碼", "当前口令",
	"旧密码", "舊密碼", "旧口令", "原密码", "原密碼",
	"确认密码", "確認密碼", "重复密码", "重複密碼", "重新输入", "重新輸入", "再次输入", "再次輸入",
	"neues passwort", "altes passwort", "aktuelles passwort", "passwort wiederholen", "passwort bestätigen",
	"nouveau mot de passe", "ancien mot de passe", "mot de passe actuel", "confirmer le mot de passe", "répéter le mot de passe",
	"nueva contraseña", "contraseña actual", "contraseña anterior", "confirmar contraseña", "repetir contraseña",
	"nova senha", "senha atual", "senha antiga", "confirmar senha", "repetir senha",
	"новый пароль", "текущий пароль", "старый пароль", "повторите пароль", "подтвердите пароль",
	"新しいパスワード", "現在のパスワード", "古いパスワード", "パスワードの確認", "パスワードを再入力",
	"새 비밀번호", "현재 비밀번호", "이전 비밀번호", "비밀번호 확인", "비밀번호 다시",
}

var passwordPromptModifiers = []string{
	"unix", "linux", "ssh", "pam", "ldap", "domain", "kerberos", "system", "login", "account", "your", "the",
}

var passwordChangeContextPhrases = []string{
	"required to change your password",
	"must change your password",
	"password change required",
	"changing password for",
	"password has expired",
	"password expired",
	"choose a new password",
	"enter a new password",
	"select a new password",
	"retype new password",
	"repeat new password",
	"confirm new password",
	"密码已过期", "密碼已過期",
	"需要更改密码", "需要更改密碼",
	"必须更改密码", "必須更改密碼",
	"修改密码", "修改密碼",
	"更改密码", "更改密碼",
}

func looksLikePasswordChangePrompt(wording string) bool {
	lower := strings.ToLower(wording)
	for _, phrase := range nonLoginPasswordPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	words := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, word := range words {
		if word != "password" && word != "passwd" {
			continue
		}
		for j, skipped := i-1, 0; j >= 0 && skipped <= 2; j-- {
			prev := words[j]
			if slices.Contains(nonLoginPasswordWords, prev) {
				return true
			}
			if !slices.Contains(passwordPromptModifiers, prev) {
				break
			}
			skipped++
		}
		if i+1 < len(words) {
			next := words[i+1]
			if slices.Contains(nonLoginPasswordWords, next) {
				return true
			}
			if next == "to" && i+2 < len(words) && slices.Contains(nonLoginPasswordWords, words[i+2]) {
				return true
			}
		}
	}
	return false
}

func looksLikePasswordChangeContext(context string) bool {
	if strings.TrimSpace(context) == "" {
		return false
	}
	lower := strings.ToLower(context)
	for _, phrase := range passwordChangeContextPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// isLaterPasswordQuestion reports a single named password prompt safe to answer
// from the vault after earlier OTP-only rounds in the same exchange. Blank
// prompts, combined password+OTP prompts, and password-change wording stay manual.
func isLaterPasswordQuestion(questions []sshconn.Question) bool {
	if !isPasswordQuestion(questions, false) {
		return false
	}
	wording := questions[0].Text
	return strings.TrimSpace(wording) != "" &&
		!looksLikePasswordChangePrompt(wording) &&
		!looksLikePasswordChangeContext(questions[0].Context)
}

// otpOnlyRounds tracks consecutive standalone OTP prompts answered in one
// keyboard-interactive exchange. A later round may autofill the saved password
// only when every prior round for the same endpoint, role, and exchange asked
// for a one-time code alone.
type otpOnlyRounds struct {
	endpoint sshconn.Endpoint
	role     sshconn.EndpointRole
	exchange int
	round    int
}

func (r *otpOnlyRounds) reset() { *r = otpOnlyRounds{} }

func (r *otpOnlyRounds) recordOTP(endpoint sshconn.Endpoint, role sshconn.EndpointRole, exchange, attempt, round int) {
	if attempt != 1 || exchange <= 0 || round <= 0 {
		r.reset()
		return
	}
	if round == 1 || (r.round > 0 && r.endpoint == endpoint && r.role == role && r.exchange == exchange && round == r.round+1) {
		*r = otpOnlyRounds{endpoint: endpoint, role: role, exchange: exchange, round: round}
		return
	}
	r.reset()
}

func (r otpOnlyRounds) allowsPassword(endpoint sshconn.Endpoint, role sshconn.EndpointRole, exchange, attempt, round int) bool {
	return attempt == 1 && exchange > 0 && round > 1 && r.round > 0 &&
		r.endpoint == endpoint && r.role == role && r.exchange == exchange && r.round == round-1
}

func (r otpOnlyRounds) passwordPromptAllowed(endpoint sshconn.Endpoint, role sshconn.EndpointRole, exchange, attempt, round int, factorAccepted bool, questions []sshconn.Question, appendTOTP bool) bool {
	if attempt != 1 {
		return false
	}
	if round <= 1 {
		return isPasswordQuestion(questions, appendTOTP)
	}
	return !factorAccepted && r.allowsPassword(endpoint, role, exchange, attempt, round) && isLaterPasswordQuestion(questions)
}

type authExchangeState struct {
	endpoint       sshconn.Endpoint
	role           sshconn.EndpointRole
	seenExchange   int
	factorAccepted bool
	otpRounds      otpOnlyRounds
}

func (s *authExchangeState) noteExchange(status sshconn.Status) {
	if status.Endpoint.Host != "" && (status.Endpoint != s.endpoint || status.EndpointRole != s.role) {
		s.endpoint, s.role = status.Endpoint, status.EndpointRole
		s.seenExchange, s.factorAccepted = 0, false
		s.otpRounds.reset()
	}
	if status.Exchange != s.seenExchange {
		if s.seenExchange != 0 && status.Attempt <= 1 {
			s.factorAccepted = true
		}
		s.seenExchange = status.Exchange
	}
}

// isOTPQuestion reports a single prompt whose wording asks for a one-time code.
func isOTPQuestion(questions []sshconn.Question) bool {
	return len(questions) == 1 && classifyOTPPrompt(questions[0].Text) == codeOnlyPrompt
}

// promptSecret names the reusable secret for the first password or passphrase
// challenge, or for a password round immediately following OTP-only rounds in
// the same exchange. A repeated password question leaves the answer to the user.
func (state *State) promptSecret(session *Session, totpName string) (string, secretKind) {
	switch {
	case session.phase == sshconn.PhasePasswordPrompt &&
		session.otpRounds.passwordPromptAllowed(session.endpoint, session.role, session.exchange, session.attempt, session.round, session.factorAccepted, session.questions, totpName != ""):
		return state.passwordName(session), secretPassword
	case session.phase == sshconn.PhaseKeyPassphrasePrompt && session.attempt == 1 && session.identity != "":
		return passphraseSecretName(session.identity), secretPassphrase
	}
	return "", 0
}

type autofillResult uint8

const (
	autofillNone autofillResult = iota
	autofillSent
	// autofillUnlockPrompt means the Bitwarden vault is locked and the unlock
	// form has been opened; the connection waits for it.
	autofillUnlockPrompt
	// autofillPending means a background Bitwarden lookup is still running;
	// the connection waits for its result.
	autofillPending
)

type otpEndpoint struct {
	endpoint sshconn.Endpoint
	role     sshconn.EndpointRole
}

func (session *Session) hasSentOTP(endpoint sshconn.Endpoint, role sshconn.EndpointRole) bool {
	if endpoint.Host == "" {
		endpoint, role = session.endpoint, session.role
	}
	return session.freshOTP || session.otpSent[otpEndpoint{endpoint, role}]
}

func (session *Session) recordOTPSent() {
	if session.otpSent == nil {
		session.otpSent = make(map[otpEndpoint]bool)
	}
	session.otpSent[otpEndpoint{session.endpoint, session.role}] = true
}

// autofill answers a question from the vault when it has the answer. A
// password a link carried answers the first password question of its own
// connection and is dropped at once, so it is neither saved nor tried again
// after the server refuses it.
func (state *State) autofill(session *Session) autofillResult {
	if session.phase == sshconn.PhasePasswordPrompt && isOTPQuestion(session.questions) {
		return state.autofillOTP(session)
	}
	totpName := state.promptPasswordTOTP(session, session.questions)
	if session.freshOTP && totpName != "" {
		return autofillNone
	}
	name, kind := state.promptSecret(session, totpName)
	if session.phase == sshconn.PhasePasswordPrompt && session.role == sshconn.EndpointTarget && session.redialPassword.id != "" {
		if !state.resumeSSHPassword(session, totpName) || kind != secretPassword {
			return autofillNone
		}
		name = credentialSecretName(state.passwordCredential)
	}
	var value string
	_, redirected := rdpRedirectAccount(session.host, session.endpoint)
	if kind == secretPassword && session.role == sshconn.EndpointTarget && session.host.linkPassword != "" && !redirected {
		value = session.host.linkPassword
		session.host.linkPassword = ""
		name = ""
	} else if kind == secretPassword && session.role == sshconn.EndpointTarget && session.inheritedPassword != "" {
		if session.inheritedPasswordName == name {
			value = session.inheritedPassword
			name = ""
		}
		session.inheritedPasswordName, session.inheritedPassword = "", ""
	}
	if value == "" && kind == secretPassword && state.bitwardenAuth(session) {
		// A Bitwarden host keeps no password in Motty's vault: read it from the
		// Bitwarden vault for this endpoint. The CLI call runs on a goroutine so
		// the window thread never waits for it; its result is picked up by the
		// next autofill of this prompt. A failure opens the password dialog with
		// the reason instead of a blank field.
		lookup := state.bitwarden.lookups[session.ID]
		if lookup == nil || lookup.prompt != session.prompt || lookup.conn != session.conn {
			if state.bitwardenSessionKey() == "" {
				if state.bitwarden.unlockBusy {
					return autofillPending
				}
				state.openBitwardenUnlockForm(session)
				return autofillUnlockPrompt
			}
			state.startBitwardenLookup(session)
			return autofillPending
		}
		if !lookup.done {
			return autofillPending
		}
		delete(state.bitwarden.lookups, session.ID)
		if errors.Is(lookup.err, errBitwardenLocked) {
			state.bitwarden.session = ""
			state.openBitwardenUnlockForm(session)
			return autofillUnlockPrompt
		}
		if lookup.err != nil {
			state.passwordError = lookup.err.Error()
			return autofillNone
		}
		value = lookup.password
		name = ""
	}
	if value == "" {
		vaultFile := state.secrets.vault
		if name == "" || vaultFile == nil || vaultFile.Len() == 0 {
			return autofillNone
		}
		saved, found, err := vaultFile.GetIfKeyLoaded(name)
		if err != nil || !found {
			return autofillNone
		}
		value = saved
	}
	switch kind {
	case secretPassword:
		password, ok := state.passwordWithTOTP(value, totpName)
		if !ok {
			return autofillNone
		}
		if totpName == "" && !isCombinedOTPQuestion(session.questions) {
			submitReusablePassword(session.conn, password)
		} else {
			session.conn.SubmitPassword(password)
		}
		if _, redirected := rdpRedirectAccount(session.host, session.endpoint); !redirected {
			// Sibling tabs borrow the host's own password, not a redirected account's.
			session.typedPendingName, session.typedPendingValue = state.passwordName(session), value
		}
		if isCombinedOTPQuestion(session.questions) {
			session.recordOTPSent()
		}
		if state.passwordCredential != "" {
			state.stageCredentialBinding(session, state.passwordBindableHostID(session), state.passwordCredential)
		}
		// Refusal of a combined or multi-round answer does not tell us which factor failed.
		if totpName != "" || session.round > 1 {
			name = ""
		}
	case secretPassphrase:
		session.conn.SubmitKeyPassphrase(value)
	}
	session.otpRounds.reset()
	session.answered = promptKey(session.phase, session.prompt)
	session.filledSecret = name
	return autofillSent
}

// canAutofill reports whether the question a connection is about to ask is one
// the vault answers with no one's help, as a restore needs to know before it
// decides to give up on the tab. It reads only a key that is already in memory:
// a locked store must not show an unlock prompt for a restore.
func (state *State) canAutofill(session *Session, status sshconn.Status) bool {
	owner := state.secretOwner(session.host, status.Endpoint, status.EndpointRole)
	vaultFile := state.secrets.vault
	if vaultFile != nil && vaultFile.Len() > 0 && status.Phase == sshconn.PhasePasswordPrompt &&
		isOTPQuestion(status.Questions) {
		if session.hasSentOTP(status.Endpoint, status.EndpointRole) {
			return false
		}
		_, found, err := vaultFile.GetIfKeyLoaded(hostSecretName(owner, hostOTPPart))
		return err == nil && found
	}
	if vaultFile == nil || vaultFile.Len() == 0 || status.Attempt > 1 {
		return false
	}
	endpoint, role := status.Endpoint, status.EndpointRole
	if endpoint.Host == "" {
		endpoint, role = session.endpoint, session.role
	}
	var name string
	totpName := ""
	if status.Round <= 1 {
		totpName = state.hostCatalog.passwordTOTPSecret(session.host, status.Endpoint, status.EndpointRole)
	}
	switch {
	case status.Phase == sshconn.PhasePasswordPrompt &&
		session.otpRounds.passwordPromptAllowed(endpoint, role, status.Exchange, status.Attempt, status.Round, session.factorAccepted, status.Questions, totpName != ""):
		name = state.passwordSecret(session.host, status.Endpoint, status.EndpointRole)
		if totpName != "" {
			if _, ok := state.savedPasswordTOTP(totpName); !ok || session.freshOTP {
				return false
			}
		}
	case status.Phase == sshconn.PhaseKeyPassphrasePrompt && status.Round <= 1 && status.IdentityPath != "":
		name = passphraseSecretName(status.IdentityPath)
	default:
		return false
	}
	_, found, err := vaultFile.GetIfKeyLoaded(name)
	return err == nil && found
}

// takeFilledSecret reports an autofill only on the first retry of that secret.
func (session *Session) takeFilledSecret(name string) bool {
	if name == "" || session.filledSecret != name {
		return false
	}
	session.filledSecret = ""
	return true
}

// offerToSave works out whether the dialog that is opening can save what is
// typed into it, and starts with the box clear.
func (state *State) offerToSave() {
	state.secrets.save = false
	vaultFile := state.secrets.vault
	// A password prompt can open from a background reconnect; deciding whether
	// the dialog can save must not ask the system store to unlock.
	state.secrets.canSave = vaultFile != nil && vaultFile.PrepareIfUnlocked() == nil
}

// stageSecret keeps what the user typed, if the box to save it is ticked, until the
// server has accepted it: a wrong password is not worth saving.
// forgetTypedPassword drops the password kept for a tab to lend its siblings.
func (session *Session) forgetTypedPassword() {
	session.typedPasswordName, session.typedPassword = "", ""
	session.typedPendingName, session.typedPendingValue = "", ""
	session.inheritedPasswordName, session.inheritedPassword = "", ""
}

func (state *State) stageSecret(session *Session, name, value string) {
	if isRedirectedAccountQuestion(session) {
		return // never saved, and the host's own staged password stays
	}
	session.pendingSecretName, session.pendingSecretValue = "", ""
	session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
	if state.secrets.canSave && state.secrets.save && value != "" {
		session.pendingSecretName, session.pendingSecretValue = name, value
	}
}

// stageCredentialBinding 暂存待绑定到主机的共享凭证，待服务器认证通过后正式生效。
func (state *State) stageCredentialBinding(session *Session, hostID uint32, credID string) {
	if session != nil && state.bitwardenAuth(session) {
		return // a Bitwarden host never binds a Motty credential
	}
	if isRedirectedAccountQuestion(session) {
		return // nothing to bind, and the host's own staged password stays
	}
	session.pendingSecretName, session.pendingSecretValue = "", ""
	session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
	if state.secrets.canSave && state.secrets.save && hostID != 0 && credID != "" {
		session.pendingCredentialHostID, session.pendingCredentialID = hostID, credID
	}
}

// rememberSecret saves what the user asked to be saved, once the server has
// accepted it. A failure is told, and never stops the connection.
func (state *State) rememberSecret(session *Session) {
	hostID, credID := session.pendingCredentialHostID, session.pendingCredentialID
	session.pendingCredentialHostID, session.pendingCredentialID = 0, ""
	if hostID != 0 && credID != "" {
		session.pendingSecretName, session.pendingSecretValue = "", ""
		if entry, ok := state.credentialByID(credID); ok {
			if hostIndex := slices.IndexFunc(state.hosts, func(h Host) bool { return h.ID == hostID }); hostIndex >= 0 {
				previous := state.hosts[hostIndex]
				if previous.Credential != credID {
					updated := previous
					updated.Credential = credID
					state.replaceHost(hostIndex, previous, updated)
					if session.host.ID == hostID {
						session.host.Credential = credID
						session.dialedHostCredential = credID
					}
					state.hostDataChanged()
					state.save()
					state.showActionInfo(state.messages.PasswordSave, fmt.Sprintf(state.messages.VaultSavedFmt, entry.Name))
				}
			}
		}
		return
	}
	name, value := session.pendingSecretName, session.pendingSecretValue
	session.pendingSecretName, session.pendingSecretValue = "", ""
	if name == "" || state.secrets.vault == nil {
		return
	}
	if err := state.secrets.vault.Set(name, value); err != nil {
		// The main window does not paint state.status; a save the user asked
		// for must be answered where they can see it.
		state.showActionFailure(state.messages.PasswordSave, err, fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err)))
		return
	}
	if session.host.quickConnect && session.host.User != "" && session.host.Port != 0 && name == state.passwordName(session) {
		indexName := quickConnectCredentialName(session.host.Protocol, session.host.Address)
		indexValue := encodeQuickConnectCredential(session.host.User, session.host.Port)
		if err := state.secrets.vault.Set(indexName, indexValue); err != nil {
			state.showActionFailure(state.messages.PasswordSave, err, fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err)))
			return
		}
	}
	state.showActionInfo(state.messages.PasswordSave, fmt.Sprintf(state.messages.VaultSavedFmt, session.endpoint.User+"@"+session.endpoint.Host))
}

// vaultErrorText says why the vault refused, in the current language.
func (state *State) vaultErrorText(err error) string {
	switch {
	case errors.Is(err, vault.ErrNeedsConversion):
		return state.messages.VaultNeedsConversion
	case errors.Is(err, vault.ErrKeyLost):
		return state.messages.VaultKeyLost
	case errors.Is(err, vault.ErrUnavailable):
		return state.messages.VaultUnavailable
	case errors.Is(err, vault.ErrWrongPassword):
		return state.messages.VaultWrongPassword
	case errors.Is(err, vault.ErrTooLarge):
		return state.messages.VaultTooLarge
	case errors.Is(err, vault.ErrConflict):
		return state.messages.VaultConflict
	}
	return err.Error()
}

// openVaultUnlock asks for the master password of an earlier version, once, to
// move the saved passwords under the key store. after, if set, runs once it has
// been typed correctly; otherwise the prompt that was waiting goes on.
func (state *State) openVaultUnlock(session *Session, after func()) {
	state.modal = modalVaultUnlock
	if session != nil {
		state.modalSession = session.ID
	}
	state.secrets.unlock = text.Editor{}
	state.secrets.dialogError = ""
	state.secrets.after = after
}

func (state *State) clickVaultUnlock(id gfx.ID) {
	switch id {
	case hitVaultUnlockSubmit:
		state.submitVaultUnlock()
	case hitVaultUnlockCancel, hitVaultUnlockClose, hitVaultUnlockDismiss:
		state.secrets.declined = true
		state.secrets.after = nil
		state.closeModal()
		state.showNextPrompt()
	}
}

func (state *State) submitVaultUnlock() {
	if state.secrets.vault == nil {
		state.closeModal()
		return
	}
	if err := state.secrets.vault.ConvertLegacy(state.secrets.unlock.String()); err != nil {
		state.secrets.dialogError = state.vaultErrorText(err)
		state.secrets.unlock = text.Editor{}
		return
	}
	state.secrets.declined = false
	state.afterVaultKeyLoaded() // keys and names that arrived while it was locked
	after := state.secrets.after
	state.secrets.after = nil
	state.closeModal()
	if after != nil {
		after()
	}
	state.showNextPrompt()
}

// declareVaultUnlockDialog declares the unlock dialog as a dialog of the
// workbench page.
func (state *State) declareVaultUnlockDialog() {
	m := state.messages
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 480, m.VaultConvertDescription, withError(dialogRowHeight(ui.PageTheme())+4, state.secrets.dialogError))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.VaultUnlockTitle, Description: m.VaultConvertDescription, Width: 480, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitVaultUnlockDismiss, CloseID: hitVaultUnlockClose, InitialFocusID: hitVaultUnlockField,
	})
	dialog.Body(func() { state.declareVaultUnlockBody() })
	dialog.Footer(func() {
		if dialogButton(m.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickVaultUnlock(hitVaultUnlockCancel) })
		}
		if dialogButton(m.VaultUnlockButton, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickVaultUnlock(hitVaultUnlockSubmit) })
		}
	})
}

// declareVaultUnlockBody lays out the unlock dialog: the master password field,
// painted by paintSecretInput into the slot it reserves, and the error under it.
func (state *State) declareVaultUnlockBody() {
	secrets := &state.secrets
	m := state.messages
	if !secrets.unlockBound {
		secrets.unlockText.Bind(&secrets.unlock)
		secrets.unlockBound = true
	}
	secrets.unlockText.Secure = !secrets.unlockShown
	secrets.unlockText.Invalid = secrets.dialogError != ""
	ui.Column().Fill().PadSides(2, 4, 0, 4).Gap(12).Children(func() {
		ui.FormField(&secrets.unlockForm, m.VaultUnlockLabel).FillWidth().Height(dialogRowHeight(ui.PageTheme())).Children(func() {
			box := ui.TextField(&secrets.unlockText, m.VaultUnlockLabel, "", ui.WithID(hitVaultUnlockField))
			icon, label := lucideIcons[iconEye], m.ShowSecret
			if secrets.unlockShown {
				icon, label = lucideIcons[iconEyeOff], m.HideSecret
			}
			box.Action(icon, label)
			if box.ActionClicked() {
				secrets.unlockShown = !secrets.unlockShown
			}
		})
		state.problemLineC(secrets.dialogError)
	})
}

func (state *State) openVaultForgetFromDialog() {
	state.secrets.forgetReturn = state.modal
	state.openVaultForget()
}

func (state *State) openVaultForget() {
	state.modal = modalVaultForget
	state.secrets.dialogError = ""
}

func (state *State) clickVaultForget(id gfx.ID) {
	returning := state.secrets.forgetReturn
	returningHost := returning == modalNewHost
	returningCredential := returning == modalCredential
	state.secrets.forgetReturn = modalNone
	switch id {
	case hitVaultForgetConfirm:
		if state.secrets.vault != nil {
			if err := state.secrets.vault.Clear(); err != nil {
				state.status = fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
				if returningHost {
					// The form is still the user's work: say why on it, not behind it.
					state.modal = modalNewHost
					state.dialogError = state.status
					state.editor.keyLostError = ""
					return
				}
				if returningCredential {
					state.modal = modalCredential
					state.credentialForm.dialogError = state.status
					state.credentialForm.keyLost = false
					return
				}
				state.closeModal()
				state.showNextPrompt()
				return
			}
			state.status = state.messages.VaultCleared
			state.secrets.identitiesLoaded = false
			state.reloadStoredIdentities()
			if err := state.refreshSyncScopeFromStore(); err == nil {
				state.sync.staleCredentials = false
				if state.options.Group != nil {
					state.options.Group.syncVaultCleared(state)
				}
			}
		}
		if returningHost {
			state.modal = modalNewHost
			state.dialogError = ""
			state.editor.keyLostError = ""
			state.submitHostDialog()
			return
		}
		if returningCredential {
			state.modal = modalCredential
			state.credentialForm.dialogError = ""
			state.credentialForm.keyLost = false
			state.submitCredential()
			return
		}
		state.closeModal()
		state.showNextPrompt()
	case hitVaultForgetCancel, hitVaultForgetClose, hitVaultForgetDismiss:
		if returningHost {
			state.modal = modalNewHost
			return
		}
		if returningCredential {
			state.modal = modalCredential
			return
		}
		state.closeModal()
		state.showNextPrompt()
	}
}

// declareVaultForgetDialog declares the forget dialog as a dialog of the
// workbench page.
func (state *State) declareVaultForgetDialog() {
	m := state.messages
	// The text is wrapped to the body's width: 540 less the dialog's padding.
	description := m.VaultForgetDescription
	if stored := state.storedKeyCount(); stored > 0 {
		description += " " + fmt.Sprintf(m.VaultForgetKeysFmt, stored)
	}
	var wrapped [5]string
	lines := ui.Canvas().WrapLines(wrapped[:0], description, metrics.FontSizeM, gfx.WeightRegular, 500, len(wrapped))
	state.secrets.forgetText, state.secrets.forgetLines = description, len(wrapped)
	bodyHeight := float32(len(lines))*21 - 1
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 540, "", bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.VaultForgetTitle, Width: 540, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitVaultForgetDismiss, CloseID: hitVaultForgetClose, InitialFocusID: hitVaultForgetCancel,
	})
	dialog.Body(func() { state.declareVaultForgetBody() })
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitVaultForgetCancel, Label: m.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitVaultForgetConfirm, Label: m.VaultForgetConfirm, Variant: components.ButtonDanger},
		)
	})
}

// declareVaultForgetBody lays out the forget dialog's explanation, wrapped to
// the lines the dialog's height was worked out from.
func (state *State) declareVaultForgetBody() {
	secrets := &state.secrets
	ui.Paragraph(secrets.forgetText, secrets.forgetLines).FontSize(metrics.FontSizeM).Color(state.pal.muted).LineHeight(21)
}

// clickVaultSettings handles the buttons of the Saved passwords group. It
// reports whether the click was one of them.
func (state *State) clickVaultSettings(id gfx.ID) bool {
	vaultFile := state.secrets.vault
	switch id {
	case hitSettingsVaultForget:
		if vaultFile != nil {
			state.openVaultForget()
		}
	case hitSettingsVaultConvert:
		if vaultFile != nil && vaultFile.NeedsConversion() {
			state.secrets.declined = false
			state.openVaultUnlock(nil, nil)
		}
	default:
		return false
	}
	return true
}

// paintSecuritySettings is the Security category: the local session journal
// followed by the Saved passwords card. The card remains available for the
// session-only SSH agent even when no vault has been created.
func (state *State) paintSecuritySettings(page *settingsPage) {
	m := state.messages
	page.groups(func() {
		state.paintAppLockSettings(page)
		state.paintSessionLogSettingsGroup(page)
		vaultFile := state.secrets.vault
		if vaultFile == nil {
			state.paintVaultSSHAgentSettingsGroup(page, m.SettingsVaultEmpty, true)
			return
		}
		convert, count := vaultFile.NeedsConversion(), vaultFile.Len()
		description := m.SettingsVaultEmpty
		switch {
		case count > 0 && convert:
			description = fmt.Sprintf(m.SettingsVaultDescriptionLockedFmt, count)
		case count > 0:
			description = fmt.Sprintf(m.SettingsVaultDescriptionFmt, count)
		}
		actions := state.secrets.actions[:0]
		if convert {
			actions = append(actions, components.ButtonAction{ID: hitSettingsVaultConvert, Label: m.SettingsVaultConvert})
		}
		actions = append(actions, components.ButtonAction{ID: hitSettingsVaultForget, Label: m.SettingsVaultForgetAll, Variant: components.ButtonDefault})
		state.paintVaultSSHAgentSettingsGroup(page, description, count == 0, actions...)
	})
}

func withError(height float32, problem string) float32 {
	if problem != "" {
		return height + 30
	}
	return height
}

// secretFieldBody is the height of a dialog body that is one secret field, the
// error under it when there is one, and the box offering to save what is typed
// when the vault can.
func (state *State) secretFieldBody(problem string) float32 {
	if state.secrets.canSave {
		return 134
	}
	return withError(66, problem)
}

// declareSaveBox declares the box that offers to save a secret in the page of a
// dialog that has one: a checkbox, its label and, where there is a hint, the room
// its help icon takes. The checkbox keeps its application identity, so the
// window's dispatcher still handles its click; the help icon is the one part the
// page leaves to the window.
func (state *State) declareSaveBox(id gfx.ID, label, hint string, hintID gfx.ID) {
	s := &state.secrets
	s.saveBoxHint, s.saveBoxHintID = hint, hintID
	row := ui.Row().Fill().PadX(0).Gap(6).Items(ui.Center)
	row.Children(func() {
		ui.Checkbox(state.pageFlag(s.save), label).Hit(id, label).Color(state.pal.text).Shrink(0)
		if hint != "" {
			s.saveBoxHelp = ui.Slot().Size(16, 16).Shrink(0)
		}
		// Keep the help icon beside the label; the rest of the row stays empty
		// instead of pushing it to the far edge.
		ui.Spacer().Grow(1)
	})
	if s.saveBoxDraw == nil {
		s.saveBoxDraw = state.paintSaveBoxHelp
	}
	row.DrawOver(s.saveBoxDraw)
}

// paintSaveBoxHelp paints the help icon the declared save box leaves room for.
func (state *State) paintSaveBoxHelp(d *ui.DrawContext) {
	s := &state.secrets
	if s.saveBoxHint == "" {
		return
	}
	help := s.saveBoxHelp.Rect()
	if help.Width <= 0 || help.Height <= 0 {
		return
	}
	d.Canvas.HitWithOptions(s.saveBoxHintID, help, s.saveBoxHint, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: s.saveBoxHint})
	paintIcon(d.Canvas, iconHelp, insetRect(help, 0.08), state.pal.muted)
}

// problemLineC declares the one-line error under a dialog's fields, when
// there is one.
func (state *State) problemLineC(problem string) {
	if problem != "" {
		ui.Text(problem).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(18)
	}
}

// autofillOTP answers a question for a one-time code from the account's secret.
// It does so once per endpoint: a code the server refused is the user's to
// retype, not something to send again until the account locks.
func (state *State) autofillOTP(session *Session) autofillResult {
	vaultFile := state.secrets.vault
	if session.hasSentOTP(session.endpoint, session.role) || vaultFile == nil || vaultFile.Len() == 0 {
		return autofillNone
	}
	name := state.otpSecretName(session)
	value, found, err := vaultFile.Get(name)
	switch {
	case err != nil || !found:
		return autofillNone
	}
	secret, err := otp.Parse(value)
	if err != nil {
		return autofillNone
	}
	session.conn.SubmitPassword(secret.Code(state.options.WallNow()))
	session.recordOTPSent()
	session.otpRounds.recordOTP(session.endpoint, session.role, session.exchange, session.attempt, session.round)
	session.answered = promptKey(session.phase, session.prompt)
	if secret.Kind == otp.HOTP {
		// The counter moves with every code used, or the next one would repeat.
		if err := vaultFile.Set(name, secret.Next().String()); err != nil {
			state.status = fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
		}
	}
	return autofillSent
}
