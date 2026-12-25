package workbench

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/text"

	"motty/internal/otp"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// One-time code secrets are kept in the saved-passwords vault, one per host,
// as an otpauth:// address.

// otpName is where the one-time code secret of a host is kept: under the host,
// so that it follows the host wherever its address or login is edited.
func otpName(host Host) string { return hostSecretName(host.CatalogID, hostOTPPart) }

// prepareOTPState tells the host dialog whether the host being edited has a
// secret saved. The secret itself is never read into the form.
func (state *State) prepareOTPState(host Host) {
	editor, vaultFile := &state.editor, state.secrets.vault
	editor.otpSaved, editor.otpRemove = false, false
	if vaultFile == nil || vaultFile.Len() == 0 || vaultFile.NeedsConversion() || !host.Protocol.supportsPasswordTOTP() {
		return
	}
	_, editor.otpSaved, _ = vaultFile.Get(otpName(host))
}

// otpPrecheck says why the secret cannot be kept, before anything is saved, so a
// host is not stored with its secret silently dropped.
func (state *State) otpPrecheck() string {
	editor := &state.editor
	if !editor.protocol.supportsPasswordTOTP() || (editor.value(fieldOTP) == "" && !editor.otpRemove) {
		return ""
	}
	vaultFile := state.secrets.vault
	switch {
	case vaultFile == nil:
		return state.messages.Tools.ErrOTPNoVault
	case vaultFile.NeedsConversion():
		return state.messages.Tools.ErrOTPLocked
	case vaultFile.Prepare() != nil:
		return state.messages.Tools.ErrOTPNoVault
	}
	return ""
}

// hostDialogOTPChanges plans the one-time code secret typed in the form, so it
// can go into the same vault transaction as the password. The secret is never
// part of Host. A parse failure is reported here; the vault itself is checked
// by otpPrecheck before this is called.
func (state *State) hostDialogOTPChanges(host Host) (changes []vault.Change, failure string) {
	editor := &state.editor
	if !host.Protocol.supportsPasswordTOTP() {
		return nil, ""
	}
	if (editor.value(fieldOTP) != "" || editor.otpRemove) && state.secrets.vault == nil {
		return nil, state.messages.Tools.ErrOTPNoVault
	}
	name := otpName(host)
	var required string
	if host.AppendTOTP {
		required = state.messages.Tools.ErrPasswordTOTPRequired
	} else if editor.showExpect() && editor.expect.enabled && editor.expect.hasCode() {
		required = state.expectText().noCode
	}
	switch typed := editor.value(fieldOTP); {
	case typed != "":
		secret, err := otp.Parse(typed)
		if err != nil {
			return nil, state.messages.Tools.ErrOTPInvalid
		}
		if required != "" && secret.Kind != otp.TOTP {
			return nil, required
		}
		return []vault.Change{{Name: name, Value: secret.String()}}, ""
	case editor.otpRemove:
		if required != "" {
			return nil, required
		}
		return []vault.Change{{Name: name, Delete: true}}, ""
	case required != "":
		if _, ok := state.savedPasswordTOTP(name); !ok {
			return nil, required
		}
	}
	return nil, ""
}

// passwordTOTPSecret names the seed of the host which asks for the password.
// A jump uses its own setting, even when the target is an RDP host.
func (catalog *hostCatalog) passwordTOTPSecret(target Host, endpoint sshconn.Endpoint, role sshconn.EndpointRole) string {
	host := target
	if role != sshconn.EndpointTarget {
		host, _ = catalog.hostByConnection(endpoint.Host, endpoint.User, endpoint.Port)
	} else if _, redirected := rdpRedirectAccount(target, endpoint); redirected {
		return "" // the host's code is its own account's, not one a redirection named
	}
	if !host.AppendTOTP || !host.supportsPasswordTOTP() {
		return ""
	}
	return hostSecretName(catalog.secretOwner(target, endpoint, role), hostOTPPart)
}

type otpPromptKind uint8

const (
	noOTPPrompt otpPromptKind = iota
	codeOnlyPrompt
	passwordPlusOTPPrompt
	ambiguousOTPPrompt
)

// These names refer to a code, even though they contain a word for "password".
var otpPasswordNames = strings.NewReplacer(
	"one-time password", "otp", "one time password", "otp", "one-time-password", "otp",
	"一次性密码", "otp", "一次性密碼", "otp", "一次性口令", "otp",
	"动态密码", "otp", "動態密碼", "otp", "动态口令", "otp", "動態口令", "otp",
)

func classifyOTPPrompt(wording string) otpPromptKind {
	label := otpPasswordNames.Replace(strings.ToLower(wording))
	if !otp.LooksLikeQuestion(label) {
		return noOTPPrompt
	}
	if !looksLikePasswordPrompt(label) {
		return codeOnlyPrompt
	}
	// Only an explicit password-first pair specifies how to join the answers.
	// A reversed pair, an alternative or an instruction stays with the user.
	label = strings.TrimRight(strings.TrimSpace(label), ":：")
	for _, separator := range []string{"+", "＋", "&", "＆", " and "} {
		password, code, found := strings.Cut(label, separator)
		if !found || !slices.Contains(passwordPromptWords, strings.TrimSpace(password)) {
			continue
		}
		switch strings.TrimSpace(code) {
		case "otp", "totp", "verification code", "authenticator code", "token", "passcode", "验证码", "驗證碼":
			return passwordPlusOTPPrompt
		}
	}
	return ambiguousOTPPrompt
}

func isCombinedOTPQuestion(questions []sshconn.Question) bool {
	return len(questions) == 1 && classifyOTPPrompt(questions[0].Text) == passwordPlusOTPPrompt
}

func (state *State) promptPasswordTOTP(session *Session, questions []sshconn.Question) string {
	if session.round > 1 || !isPasswordQuestion(questions, true) {
		return ""
	}
	return state.hostCatalog.passwordTOTPSecret(session.host, session.endpoint, session.role)
}

func parsePasswordTOTP(value string) (otp.Secret, bool) {
	secret, err := otp.Parse(value)
	return secret, err == nil && secret.Kind == otp.TOTP
}

func (state *State) savedPasswordTOTP(name string) (otp.Secret, bool) {
	value, result := state.vaultSecret(name)
	if result != vaultFound {
		return otp.Secret{}, false
	}
	return parsePasswordTOTP(value)
}

func (state *State) passwordWithTOTP(password, name string) (string, bool) {
	value, ok := state.passwordWithTOTPNow(password, name)
	return value, ok
}

// passwordWithTOTPPending defers command sources instead of blocking the UI.
func (state *State) passwordWithTOTPPending(password, name string, session *Session) (string, bool) {
	if name == "" {
		return password, true
	}
	secret, ok := state.savedPasswordTOTP(name)
	if !ok {
		return "", false
	}
	if secret.Command != "" {
		if session == nil {
			return "", false
		}
		session.pendingCommandOTP = &pendingPromptOTP{request: secret.RequestAsync(state.options.WallNow()), secret: secret, password: password, started: state.now()}
		state.scheduleWake(time.Millisecond)
		return "", false
	}
	code, err := secret.CodeWithError(state.options.WallNow())
	if err != nil {
		return "", false
	}
	return password + code, true
}

func (state *State) passwordWithTOTPNow(password, name string) (string, bool) {
	if name == "" {
		return password, true
	}
	secret, ok := state.savedPasswordTOTP(name)
	if !ok {
		return "", false
	}
	code, err := secret.CodeWithError(state.options.WallNow())
	if err != nil {
		return "", false
	}
	return password + code, true
}

// noteOTPCommit records that the secret was stored or removed, after the vault
// transaction has released its lock. It does not touch the vault.
func (state *State) noteOTPCommit(host Host) {
	if !host.Protocol.supportsPasswordTOTP() {
		return
	}
	label := state.login(host) + "@" + host.Address
	switch {
	case state.editor.value(fieldOTP) != "":
		state.status = fmt.Sprintf(state.messages.Tools.OTPSavedFmt, label)
	case state.editor.otpRemove:
		state.status = fmt.Sprintf(state.messages.Tools.OTPRemovedFmt, label)
	}
}

// scanOTPImage asks for an image of a QR code and puts the secret in it into the
// form's field, where it is shown, checked and saved like a pasted address. The
// image is read once; neither it nor the text in it is kept or logged.
func (state *State) scanOTPImage() {
	m := state.messages.Tools
	state.pickFileContentLimited(app.OpenFileOptions{
		Title:   m.OTPScanTitle,
		Filters: []app.FileFilter{{Name: m.OTPScanFilter, Pattern: "*.png;*.jpg;*.jpeg;*.gif"}},
	}, otp.MaxImageBytes, func(_ string, data []byte, tooLarge bool, err error) {
		switch {
		case errors.Is(err, app.ErrCanceled):
			return
		case err != nil:
			state.dialogError = fmt.Sprintf(m.ErrOTPScanReadFmt, err)
			return
		case tooLarge:
			state.dialogError = m.ErrOTPScanTooLarge
			return
		}
		secrets, err := otp.FromImage(data)
		state.takeScannedSecrets(secrets, err)
	})
}

// pasteOTPImage reads the QR code from an image on the clipboard, as scanOTPImage
// does from a file. The clipboard is read when the button is pressed and not
// before: asking another program whether it holds an image can take a while, and a
// picture copied after the dialog opened must still be found.
func (state *State) pasteOTPImage() {
	m := state.messages.Tools
	data, err := state.options.ClipboardImagePNG()
	switch {
	case errors.Is(err, app.ErrNoImage):
		state.dialogError = m.ErrOTPPasteNoImage
		return
	case errors.Is(err, app.ErrTooLarge):
		state.dialogError = m.ErrOTPScanTooLarge
		return
	case err != nil:
		state.dialogError = fmt.Sprintf(m.ErrOTPScanReadFmt, err)
		return
	}
	secrets, err := otp.FromImage(data)
	state.takeScannedSecrets(secrets, err)
}

// takeScannedSecrets puts what a QR code carried into the form's field, or says
// why it could not.
func (state *State) takeScannedSecrets(secrets []otp.Secret, err error) {
	m := state.messages.Tools
	if err != nil {
		state.dialogError = state.otpScanErrorText(err)
		return
	}
	secret, ok := state.pickScannedSecret(secrets)
	if !ok {
		state.dialogError = fmt.Sprintf(m.ErrOTPScanManyFmt, len(secrets))
		return
	}
	state.editor.otp = text.Editor{}
	state.editor.otp.Insert(secret.String())
	state.editor.otpRemove = false
	state.dialogError = ""
	state.status = fmt.Sprintf(m.OTPScannedFmt, scannedLabel(secret))
}

// pickScannedSecret chooses the secret for this host. An export QR code holds
// every account of the authenticator, so with several the one named like the
// host's user is taken, and when none is, the choice is left to the person.
func (state *State) pickScannedSecret(secrets []otp.Secret) (otp.Secret, bool) {
	if len(secrets) == 1 {
		return secrets[0], true
	}
	user := strings.ToLower(state.editor.value(fieldUser))
	address := strings.ToLower(state.editor.value(fieldAddress))
	var found []otp.Secret
	for _, secret := range secrets {
		account := strings.ToLower(secret.Account)
		local, _, _ := strings.Cut(account, "@")
		if user != "" && (account == user || local == user) || address != "" && strings.Contains(account, address) {
			found = append(found, secret)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return otp.Secret{}, false
}

func scannedLabel(secret otp.Secret) string {
	switch {
	case secret.Issuer != "" && secret.Account != "":
		return secret.Issuer + " · " + secret.Account
	case secret.Issuer != "":
		return secret.Issuer
	}
	return secret.Account
}

func (state *State) otpScanErrorText(err error) string {
	m := state.messages.Tools
	switch {
	case errors.Is(err, otp.ErrImageTooLarge):
		return m.ErrOTPScanTooLarge
	case errors.Is(err, otp.ErrImageDimension):
		return m.ErrOTPScanDimension
	case errors.Is(err, otp.ErrNotImage):
		return m.ErrOTPScanNotImage
	case errors.Is(err, otp.ErrNoQRCode):
		return m.ErrOTPScanNoCode
	case errors.Is(err, otp.ErrNotOTPQRCode):
		return m.ErrOTPScanNotOTP
	case errors.Is(err, otp.ErrMigration):
		return m.ErrOTPScanMigration
	case errors.Is(err, os.ErrNotExist), errors.Is(err, os.ErrPermission):
		return fmt.Sprintf(m.ErrOTPScanReadFmt, err)
	case errors.Is(err, otp.ErrSecret), errors.Is(err, otp.ErrScheme), errors.Is(err, otp.ErrParameter), errors.Is(err, otp.ErrNoSecretKey), errors.Is(err, otp.ErrEmpty):
		return m.ErrOTPInvalid
	}
	return fmt.Sprintf(m.ErrOTPScanReadFmt, err)
}
