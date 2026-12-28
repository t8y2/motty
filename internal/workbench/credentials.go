package workbench

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"motty/internal/sshconn"
	"motty/internal/vault"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// Identities. One login name and password kept once and used by several hosts: a
// host names one (Host.Credential) instead of keeping a password of its own, so
// changing it changes every host that uses it. The password lives in the vault
// under the credential's id, never in the settings file or a record that syncs
// in the clear; the record holds the id, the name the user gave it and the login
// name. A host's own login name wins over the identity's; a host with neither
// signs in as the system user. The login name is resolved in one place
// (hostCatalog.login), so forwards, jump routes and SSH-config entries follow it.

const (
	maxCredentialName = 80
	maxCredentialUser = 128
	maxCredentials    = 256
)

// credential is one identity: a login name and the way it signs in. It carries
// either a shared password (kept in the vault under the identity's id) or a
// reference to one imported private key (kept in the key library), never both.
// User is empty when the identity only carries authentication material; a host
// then keeps its own login name.
type credential struct {
	ID   string
	Name string
	User string
	// Auth is how the identity signs in: authPassword for a shared password, or
	// authPrivateKey for a key from the key library named by Key. Records saved
	// before identities carried a method decode as authPassword.
	Auth hostAuth
	// Key is the fingerprint of the imported private key a key identity signs in
	// with. Empty for a password identity.
	Key string
}

// usesKey reports whether the identity signs in with a key from the key library
// rather than a password in the vault.
func (c credential) usesKey() bool { return c.Auth == authPrivateKey && c.Key != "" }

// saved returns the record written to the state file. A password identity keeps
// the fields it always had, so an older reader still sees what it expects.
func (c credential) saved() savedCredential {
	record := savedCredential{ID: c.ID, Name: c.Name, User: c.User}
	if c.usesKey() {
		record.Auth, record.Key = "key", c.Key
	}
	return record
}

// credentialSecretName is where a shared password is kept in the vault. The id is
// random, so the name is the same on every computer the vault syncs to.
func credentialSecretName(id string) string { return "credential:" + id }

func freshCredentialID(taken func(string) bool) string {
	for {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			panic("workbench: no randomness for a credential id: " + err.Error())
		}
		if id := "cred_" + hex.EncodeToString(random[:]); !taken(id) {
			return id
		}
	}
}

func (catalog *hostCatalog) credentialByID(id string) (credential, bool) {
	if id == "" {
		return credential{}, false
	}
	index := slices.IndexFunc(catalog.credentials, func(entry credential) bool { return entry.ID == id })
	if index < 0 {
		return credential{}, false
	}
	return catalog.credentials[index], true
}

// credentialUses is how many hosts take their password from a shared one.
func (catalog *hostCatalog) credentialUses(id string) int {
	count := 0
	for _, host := range catalog.hosts {
		if host.Credential == id {
			count++
		}
	}
	for _, server := range catalog.proxmoxServers {
		if server.Credential == id {
			count++
		}
	}
	return count
}

// usesCredential says the host's password is a shared one that still exists. A
// host that names one that is gone falls back to a password of its own.
func (catalog *hostCatalog) usesCredential(host Host) bool {
	_, ok := catalog.credentialByID(host.Credential)
	return ok
}

// usesPasswordCredential says the host takes its password from a shared
// identity that holds a password. A key identity shares a key, not a password, so
// the password prompt keeps the host's own.
func (catalog *hostCatalog) usesPasswordCredential(host Host) bool {
	entry, ok := catalog.credentialByID(host.Credential)
	return ok && !entry.usesKey() && (!host.PromptUsername || !host.askedUser || entry.User == "" || entry.User == host.User)
}

// passwordSecret is the vault name of the password that answers the password
// prompt of a connection: the shared password of the host the prompt is about
// when it uses one, and otherwise the host's own (see secretOwner).
func (catalog *hostCatalog) passwordSecret(target Host, endpoint sshconn.Endpoint, role sshconn.EndpointRole) string {
	owner := target
	if role != sshconn.EndpointTarget {
		owner, _ = catalog.hostByConnection(endpoint.Host, endpoint.User, endpoint.Port)
	}
	// The shared password of the host is its own account's: an account a
	// redirection named has a password of its own.
	if _, redirected := rdpRedirectAccount(target, endpoint); catalog.usesPasswordCredential(owner) && !(role == sshconn.EndpointTarget && redirected) {
		return credentialSecretName(owner.Credential)
	}
	return hostSecretName(catalog.secretOwner(target, endpoint, role), askedUserPasswordPart(target, role, passwordPart(target, endpoint)))
}

// passwordShared reports whether the password a prompt would be answered with
// belongs to a shared password rather than to the host alone.
func (state *State) passwordShared(session *Session) bool {
	return strings.HasPrefix(state.passwordName(session), credentialSecretName(""))
}

// ---------------------------------------------------------------------------
// The state file

type savedCredential struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// User is optional: records saved before identities carried a login name
	// have none.
	User string `json:"user,omitempty"`
	// Auth is "key" for an identity that signs in with a key; empty (or
	// "password") is a shared password. Records from before identities carried a
	// method have neither field and stay password identities.
	Auth string `json:"auth,omitempty"`
	// Key is the fingerprint of the private key a key identity signs in with.
	Key string `json:"key,omitempty"`
}

func (state *State) savedCredentials() []savedCredential {
	var saved []savedCredential
	for _, entry := range state.credentials {
		saved = append(saved, entry.saved())
	}
	return saved
}

// decodeCredentials turns saved records into identities. A record without an id
// or a name, or whose id repeats, is dropped; an unusable login name is dropped
// alone, which leaves the identity a password-only one. A key identity needs a
// key reference; without one it decodes as a password identity, which then asks
// the vault for a secret it does not have and prompts at the next connection.
func decodeCredentials(saved []savedCredential) []credential {
	var credentials []credential
	for _, entry := range saved {
		name := cleanSnippetText(entry.Name, maxCredentialName)
		if entry.ID == "" || name == "" || len(credentials) >= maxCredentials ||
			slices.ContainsFunc(credentials, func(have credential) bool { return have.ID == entry.ID }) {
			continue
		}
		identity := credential{ID: entry.ID, Name: name, User: cleanSnippetText(entry.User, maxCredentialUser)}
		if strings.EqualFold(strings.TrimSpace(entry.Auth), "key") {
			if key := strings.TrimSpace(entry.Key); key != "" {
				identity.Auth, identity.Key = authPrivateKey, key
			}
		}
		credentials = append(credentials, identity)
	}
	return credentials
}

func (state *State) restoreCredentials(saved savedState) {
	state.credentials = decodeCredentials(saved.Credentials)
}

// ---------------------------------------------------------------------------
// The dialog

var credentialHits = tree.Feature("credentials")

var (
	hitCredentialName     = tree.ID(credentialHits, "credential-name")
	hitCredentialAuth     = tree.ID(credentialHits, "credential-auth")
	hitCredentialUser     = tree.ID(credentialHits, "credential-user")
	hitCredentialPassword = tree.ID(credentialHits, "credential-password")
	hitCredentialKey      = tree.ID(credentialHits, "credential-key")
	hitCredentialSubmit   = tree.ID(credentialHits, "credential-submit")
	hitCredentialCancel   = tree.ID(credentialHits, "credential-cancel")
	hitCredentialClose    = tree.ID(credentialHits, "credential-close")
)

// credentialAuthChoices are the ways an identity may sign in: a shared password or
// one key from the key library.
var credentialAuthChoices = [...]hostAuth{authPassword, authPrivateKey}

// credentialUI is the dialog that adds or edits an identity: a shared password or a
// key from the key library, with the login name that goes with it.
type credentialUI struct {
	// editing is the id of the identity being edited; empty adds a new one.
	editing              string
	auth                 hostAuth
	key                  string
	name, user, password text.Editor
	dialogError          string
	// keyLost is set when the last save failed because the vault's data key is
	// gone (data copied from another computer: its system store did not come
	// along). The dialog then offers the vault's "forget all" way out.
	keyLost              bool
	dialogErrorSelection ui.TextSelectionState // what the user selected of dialogError, to copy it
	// passwordShown swaps the password's bullets for its text, as the field's
	// eye button does; closing the dialog forgets it.
	passwordShown bool
	// nameField, userField and passwordField are the page's handles on the same
	// editors, so the platform edits and the dialog reads one text. authField
	// and keyField are the two choices' form handles.
	nameField, userField, passwordField ui.Field
	authField, keyField                 ui.FormFieldState
	authBox, keyBox                     ui.Box
}

func (state *State) openCredentialDialog(id string) {
	_ = state.loadVaultIdentities()
	form := &state.credentialForm
	*form = credentialUI{editing: id, auth: authPassword}
	// The handles point at the form's own editors, which live as long as it does.
	form.nameField.Bind(&form.name)
	form.userField.Bind(&form.user)
	form.passwordField.Bind(&form.password)
	if entry, ok := state.credentialByID(id); ok {
		form.name.Insert(entry.Name)
		form.user.Insert(entry.User)
		if entry.usesKey() {
			form.auth, form.key = authPrivateKey, entry.Key
		} else if vaultFile := state.secrets.vault; vaultFile != nil && vaultFile.Len() > 0 {
			// The dialog shows what is saved, as a host's does; a vault that
			// cannot answer leaves the field empty, which saving reads as "keep".
			if value, found, err := vaultFile.Get(credentialSecretName(id)); err == nil && found {
				form.password.Insert(value)
			}
		}
	}
	state.modal = modalCredential
}

func (state *State) clickCredentialDialog(id gfx.ID) {
	switch id {
	case hitCredentialSubmit:
		state.submitCredential()
	case hitCredentialCancel, hitCredentialClose:
		state.closeModal()
	case hitDialogVaultForget:
		state.openVaultForgetFromDialog()
	}
}

func (state *State) submitCredential() {
	form, m := &state.credentialForm, state.messages.Credentials
	fail := func(message string) {
		form.dialogError = message
		form.keyLost = false
	}
	failVault := func(err error) {
		form.dialogError = fmt.Sprintf(m.ErrorVaultFmt, state.vaultErrorText(err))
		form.keyLost = errors.Is(err, vault.ErrKeyLost)
	}
	name := cleanSnippetText(form.name.String(), maxCredentialName)
	user := cleanSnippetText(form.user.String(), maxCredentialUser)
	switch {
	case name == "":
		fail(m.ErrorName)
		return
	case slices.ContainsFunc(state.credentials, func(entry credential) bool {
		return entry.ID != form.editing && entry.Name == name
	}):
		fail(m.ErrorNameTaken)
		return
	case form.editing == "" && len(state.credentials) >= maxCredentials:
		fail(m.ErrorTooMany)
		return
	}
	id := form.editing
	if id == "" {
		id = freshCredentialID(func(candidate string) bool {
			_, taken := state.credentialByID(candidate)
			return taken
		})
	}
	identity := credential{ID: id, Name: name, User: user}
	if form.auth == authPrivateKey {
		key := strings.TrimSpace(form.key)
		if _, ok := state.identityForFingerprint(key); key == "" || !ok {
			fail(m.ErrorKey)
			return
		}
		identity.Auth, identity.Key = authPrivateKey, key
	} else {
		value := form.password.String()
		vaultFile := state.secrets.vault
		if value == "" {
			// An edit that left the field empty keeps the password it has, if it has one.
			// When the vault cannot be read right now (its key is lost or its store is
			// locked), the secret is still kept rather than asking the user to retype
			// it; only a vault that answers and has no such secret requires one.
			kept := false
			if form.editing != "" && vaultFile != nil && vaultFile.Len() > 0 {
				_, found, err := vaultFile.Get(credentialSecretName(id))
				kept = found || err != nil
			}
			if !kept {
				fail(m.ErrorPassword)
				return
			}
		} else {
			if vaultFile == nil {
				failVault(vault.ErrUnavailable)
				return
			}
			if err := vaultFile.Prepare(); err != nil {
				failVault(err)
				return
			}
			if err := vaultFile.Set(credentialSecretName(id), value); err != nil {
				failVault(err)
				return
			}
		}
	}
	if index := slices.IndexFunc(state.credentials, func(entry credential) bool { return entry.ID == id }); index >= 0 {
		state.credentials[index] = identity
	} else {
		state.credentials = append(state.credentials, identity)
	}
	form.password = text.Editor{}
	returning := state.credentialReturn
	state.closeModal()
	if returning == modalProxmox && !identity.usesKey() {
		state.proxmox.draft.Credential = id
	}
	if returning == modalNewHost {
		state.editor.credential = id
		if identity.usesKey() {
			state.editor.identity = identity.Key
		}
	}
	state.save()
}

// deleteCredential removes an identity and its secret. The hosts that used it
// keep no password of their own, so they ask for one at the next connection. They
// keep its login name too, as their own, so they do not silently sign in as the
// system user instead.
func (state *State) deleteCredential(id string) {
	index := slices.IndexFunc(state.credentials, func(entry credential) bool { return entry.ID == id })
	if index < 0 {
		return
	}
	gone := state.credentials[index]
	// A key identity keeps no password in the vault; only a password one has a
	// secret to remove. When the vault's data key is lost, the stale record cannot
	// be removed or read anyway; it must not keep the identity itself undeletable.
	if !gone.usesKey() && state.secrets.vault != nil {
		if err := state.secrets.vault.Delete(credentialSecretName(id)); err != nil && !errors.Is(err, vault.ErrKeyLost) {
			state.showActionFailure(state.messages.Credentials.DeleteTitle, err, state.hostPasswordSaveError(err))
			return
		}
	}
	state.credentials = slices.Delete(state.credentials, index, index+1)
	for i := range state.proxmoxServers {
		if state.proxmoxServers[i].Credential == id {
			state.proxmoxServers[i].Credential = ""
		}
	}
	for hostIndex := range state.hosts {
		if previous := state.hosts[hostIndex]; previous.Credential == id {
			updated := previous
			updated.Credential = ""
			if updated.User == "" {
				updated.User = gone.User
			}
			state.replaceHost(hostIndex, previous, updated)
		}
	}
	state.hostDataChanged()
	state.save()
}

// The identity dialog's width, the room its body keeps on each side of its
// fields, and the error line under them. A vault error can be a sentence long,
// so the dialog grows to the lines its words wrap to instead of cutting them at
// its edge.
const (
	credentialDialogWidth = float32(520)
	credentialBodyPad     = float32(4)
	credentialProblemLine = float32(18)
	credentialProblemGap  = float32(12)
)

// credentialProblemHeight is the room the error under the identity fields
// takes: its gap above and as many lines as its words need at the body's
// width, measured the way the paragraph is drawn.
func (state *State) credentialProblemHeight(canvas *gfx.Canvas, problem string) float32 {
	if problem == "" {
		return 0
	}
	metrics := state.Theme().Metrics
	width := credentialDialogWidth - 2*(metrics.PadSurface+metrics.GapItem) - 2*credentialBodyPad
	// The scratch holds the lines of an error of ordinary length; a longer one
	// allocates, which is rare enough not to keep room for.
	var scratch [8]string
	lines := canvas.WrapLines(scratch[:0], problem, metrics.FontSizeS, gfx.WeightMedium, max(width, 1), math.MaxInt32)
	return credentialProblemGap + float32(len(lines))*credentialProblemLine
}

// declareCredentialDialog declares the shared-password dialog in the window
// page. The page names its two fields and their buttons, so typing, focus and
// the initial focus are the page's; the dialog keeps no body page of its own.
func (state *State) declareCredentialDialog() {
	if state.modal != modalCredential {
		return
	}
	form, m := &state.credentialForm, state.messages.Credentials
	title := m.DialogAddTitle
	if form.editing != "" {
		title = m.DialogEditTitle
	}
	const width float32 = credentialDialogWidth
	bodyHeight := float32(68*4+8) + state.credentialProblemHeight(ui.Canvas(), form.dialogError)
	if form.keyLost {
		bodyHeight += 38
	}
	// No scrim dismiss: a press beside the form must not discard its input.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: width, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitCredentialClose, InitialFocusID: hitCredentialName,
	})
	dialog.Body(func() {
		ui.Column().Height(bodyHeight).PadSides(2, 4, 0, 4).Children(func() {
			state.credentialField(hitCredentialName, &form.nameField, m.Name, m.NamePlaceholder, 62, false)
			state.credentialAuthField(m.Auth)
			state.credentialField(hitCredentialUser, &form.userField, m.User, m.UserPlaceholder, 62, false)
			if form.auth == authPrivateKey {
				state.credentialKeyField(m.Key)
			} else {
				placeholder := ""
				if form.editing != "" {
					placeholder = m.PasswordKeep
				}
				state.credentialField(hitCredentialPassword, &form.passwordField, m.Password, placeholder, 62, true)
			}
			if form.dialogError != "" {
				ui.TextSelectionArea(&form.dialogErrorSelection).Children(func() {
					ui.Paragraph(form.dialogError, 0).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).
						Color(state.pal.danger).LineHeight(credentialProblemLine).MarginSides(credentialProblemGap, 0, 0, 0)
				})
			}
			if form.keyLost {
				ui.Row().Height(30).Items(ui.Center).MarginSides(8, 0, 0, 0).Children(func() {
					ui.Button(state.messages.SettingsVaultForgetAll).Small().DangerOutline().
						Hit(hitDialogVaultForget, state.messages.SettingsVaultForgetAll)
				})
			}
		})
	})
	dialog.Footer(func() {
		// The page owns its buttons; the window's dispatch runs after the paint,
		// as it did when the dialog was painted by hand.
		if ui.Button(state.messages.Cancel).Secondary().Shrink(0).Clicked() {
			ui.After(func() { state.clickCredentialDialog(hitCredentialCancel) })
		}
		if ui.Button(m.Save).Primary().Shrink(0).Clicked() {
			ui.After(func() { state.clickCredentialDialog(hitCredentialSubmit) })
		}
	})
	if dialog.Dismissed() {
		state.closeModal()
	}
}

// credentialField declares one labelled field of the shared-password dialog in
// the same row rhythm components.BeginField gives it. A secret field gets the
// eye button that swaps bullets for text.
func (state *State) credentialField(id gfx.ID, field *ui.Field, title, placeholder string, height float32, secret bool) {
	theme := ui.PageTheme()
	m := theme.Metrics
	gap := m.GapItem / 2
	form := &state.credentialForm
	field.Secure = secret && !form.passwordShown
	ui.Column().Height(height).MarginSides(0, 0, 6, 0).Children(func() {
		ui.Text(title).FontSize(m.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(m.FontSizeM + 4).Ellipsis()
		box := ui.TextField(field, title, placeholder, ui.WithID(id)).Height(m.ControlHeight).MarginSides(gap, 0, 0, 0)
		if secret {
			icon, label := lucideIcons[iconEye], state.messages.ShowSecret
			if form.passwordShown {
				icon, label = lucideIcons[iconEyeOff], state.messages.HideSecret
			}
			box.Action(icon, label)
			if box.ActionClicked() {
				form.passwordShown = !form.passwordShown
				if state.options.Invalidate != nil {
					state.options.Invalidate()
				}
			}
		}
	})
}

// credentialAuthField declares the identity's sign-in method: a shared password or
// one key from the key library. It sits where the password field would and the
// material field below it follows the choice.
func (state *State) credentialAuthField(title string) {
	theme := ui.PageTheme()
	m := theme.Metrics
	form := &state.credentialForm
	ui.Column().Height(62).MarginSides(0, 0, 6, 0).Children(func() {
		ui.Text(title).FontSize(m.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(m.FontSizeM + 4).Ellipsis()
		form.authBox = ui.Select(&form.auth, credentialAuthChoices[:], state.credentialAuthLabel).Label(title).FillWidth()
		if form.authBox.Changed() {
			form.dialogError = ""
			form.keyLost = false
			if state.options.Invalidate != nil {
				state.options.Invalidate()
			}
		}
	})
}

func (state *State) credentialAuthLabel(auth hostAuth) string {
	if auth == authPrivateKey {
		return state.messages.AuthPrivateKey
	}
	return state.messages.AuthPassword
}

// credentialKeyField declares the key an identity signs in with: the imported keys
// that have a fingerprint a host can pin. The key's own passphrase stays with
// the key (Keychain), so every identity and host that names the key shares it.
func (state *State) credentialKeyField(title string) {
	theme := ui.PageTheme()
	m := theme.Metrics
	form := &state.credentialForm
	choices := make([]string, 0, len(state.identities)+1)
	names := make(map[string]string, len(state.identities)+1)
	for _, identity := range state.identities {
		if identity.Error != "" || identity.Fingerprint == "" {
			continue
		}
		choices = append(choices, identity.Fingerprint)
		names[identity.Fingerprint] = identity.Name
	}
	if form.key != "" {
		if _, ok := names[form.key]; !ok {
			choices = append(choices, form.key)
			names[form.key] = state.messages.Credentials.MissingKey
		}
	}
	ui.Column().Height(62).MarginSides(0, 0, 6, 0).Children(func() {
		ui.Text(title).FontSize(m.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(m.FontSizeM + 4).Ellipsis()
		if len(choices) == 0 {
			ui.Text(state.messages.Credentials.NoKeys).FontSize(m.FontSizeS).Color(state.pal.muted).LineHeight(m.FontSizeS + 4).Ellipsis()
			return
		}
		form.keyBox = ui.Select(&form.key, choices, func(fingerprint string) string { return names[fingerprint] }).Label(title).FillWidth()
		if form.keyBox.Changed() {
			form.dialogError = ""
			form.keyLost = false
		}
	})
}

// ---------------------------------------------------------------------------
// The host form's choice

var credentialChoiceHits = tree.Feature("host-credential")

var (
	hitDialogCredential         = tree.ID(credentialChoiceHits, "dialog-credential")
	hitDialogCredentialOwn      = tree.ID(credentialChoiceHits, "dialog-credential-own")
	hitDialogCredentialNew      = tree.ID(credentialChoiceHits, "dialog-credential-new")
	hitDialogCredentialValue    = tree.ID(credentialChoiceHits, "dialog-credential-value")
	hitDialogCredentialItemList = tree.Sub(credentialChoiceHits, tree.Name("dialog-credential-item")) // + credential index
)

// hostOffersCredential says the form has a choice of password source: the host
// signs in with a password. The choice is offered even with no identity saved,
// because it is where the first one is made.
func (state *State) hostOffersCredential() bool {
	editor := &state.editor
	switch editor.protocol {
	case protocolSSH:
		return editor.auth.usesPassword()
	case protocolTelnet, protocolVNC, protocolRDP, protocolSPICE, protocolFTP:
		return true
	}
	return false
}

// hostTakesCredential says the form's host uses a shared password, so the form
// has no password field of its own.
func (state *State) hostTakesCredential() bool {
	if !state.hostOffersCredential() {
		return false
	}
	entry, ok := state.credentialByID(state.editor.credential)
	return ok && !entry.usesKey()
}

// hostUserHint is the hint of the host form's login field when the form's host
// takes its login name from an identity: the identity's name, shown where the
// field is empty, so the user sees the login the host will sign in as. Otherwise
// it is the hint the field would show anyway.
func (state *State) hostUserHint(hint string) string {
	if username := state.hostCredentialUsername(); username != "" {
		return username
	}
	return hint
}

// hostCredentialUsername is the login name the form's host takes from the
// identity it uses, if any; empty when it keeps its own. A key identity carries
// a login name too, so the key field's hint shows it as the password field's does.
func (state *State) hostCredentialUsername() string {
	entry, ok := state.credentialByID(state.editor.credential)
	if !ok {
		return ""
	}
	if !state.hostOffersCredential() && !(state.editor.auth == authPrivateKey && entry.usesKey()) {
		return ""
	}
	return entry.User
}

// paintHostPasswordWithCredential is the password field of a form that has
// shared passwords to choose from. Clicking the field types this host's own
// password; the arrow at its end opens the list. The reveal button moves to the
// start to make room. With a shared password chosen the field is a read-only
// line naming it: a button at its start goes back to this host's own, and the
// arrow stays at its end.
func (state *State) paintHostPasswordWithCredential(canvas *gfx.Canvas, content gfx.Rect, title, placeholder string) {
	editor, theme, m := &state.editor, state.Theme(), state.messages.Credentials
	state.revealHostField(canvas, hitDialogPassword, content)
	editor.credentialAnchor = content
	arrow := components.InputGroupSlot{
		Kind: components.InputGroupSlotButton, ID: hitDialogCredential, Icon: lucideIcons[iconChevronDown], Label: m.FieldSource,
		ButtonSize: components.InputGroupButtonIconXS,
	}
	entry, taken := state.credentialByID(editor.credential)
	if !state.hostTakesCredential() {
		focused := canvas.Focused() == hitDialogPassword
		value := editor.password.String()
		selection := editor.password.Selection()
		// A click on the field that already has the keyboard starts its caret lit,
		// as ui.Field does for every other field in the form.
		if !focused || canvas.Clicked(hitDialogPassword) && canvas.Pressed() == hitDialogPassword {
			editor.passwordBlink.Rest()
		}
		compositionStart, compositionEnd := 0, 0
		if marked, ok := editor.password.Composition(); ok {
			compositionStart = editor.password.ByteOffset(marked.Start)
			compositionEnd = editor.password.ByteOffset(marked.End)
		}
		state.paintSecretInputSlots(canvas, content, components.InputSnapshot{
			ID: hitDialogPassword, Label: title, Value: value, Placeholder: placeholder, Secure: true,
			Focused: focused, ShowCaret: focused && selection.Start == selection.End,
			Caret:            editor.password.ByteOffset(editor.password.Caret()),
			SelectionStart:   editor.password.ByteOffset(selection.Start),
			SelectionEnd:     editor.password.ByteOffset(selection.End),
			CompositionStart: compositionStart, CompositionEnd: compositionEnd,
			Blink: &editor.passwordBlink, Scroll: &editor.passwordScroll,
		}, arrow, true)
		return
	}
	_ = taken
	components.PaintInputGroup(canvas, theme, content, components.InputGroupSnapshot{
		ID: hitDialogCredentialValue, Label: title, Value: entry.Name, ReadOnly: true,
		InlineStart: components.InputGroupSlot{
			Kind: components.InputGroupSlotButton, ID: hitDialogCredentialOwn, Icon: lucideIcons[iconClose], Label: m.SourceOwn,
			ButtonSize: components.InputGroupButtonIconXS,
		},
		InlineEnd: arrow,
	})
}

// declareHostCredentialMenu declares the list of shared passwords under the
// password field as a page menu.
func (state *State) declareHostCredentialMenu() {
	editor, m := &state.editor, state.messages.Credentials
	if !editor.credentialOpen || !state.hostOffersCredential() {
		return
	}
	anchor := editor.credentialAnchor
	if anchor.Width <= 0 {
		return
	}
	var rows menuRows
	rows.add(components.ContextMenuItem{
		ID: hitDialogCredentialOwn, Label: m.SourceOwn, Kind: components.ContextMenuRadio, Checked: !state.hostTakesCredential(), Selected: !state.hostTakesCredential(),
	})
	for index, entry := range state.credentials {
		// A password field only takes password identities; a key identity is
		// chosen from the key field of a private-key host.
		if entry.usesKey() {
			continue
		}
		rows.add(components.ContextMenuItem{
			ID: hitDialogCredentialItemList.At(index), Label: entry.Name, Kind: components.ContextMenuRadio,
			Checked: entry.ID == editor.credential, Selected: entry.ID == editor.credential,
		})
	}
	rows.add(components.ContextMenuItem{ID: hitDialogCredentialNew, Label: m.Add})
	ui.PopupLayer(dialogLayer)
	ui.MenuAt(&editor.credentialOpen, anchor, func(menu *ui.MenuItems) {
		menu.WidthRange(anchor.Width, anchor.Width)
		rows.declare(state.after, menu, state.chooseHostCredential)
	})
}

// chooseHostCredential runs a choice of the shared-password menu, which closed
// with it.
func (state *State) chooseHostCredential(id gfx.ID) {
	state.clickHostCredential(id)
}

func (state *State) clickHostCredential(id gfx.ID) bool {
	editor := &state.editor
	switch {
	case id == hitDialogCredential, id == hitDialogCredentialValue:
		editor.credentialOpen = !editor.credentialOpen
		editor.authOpen, editor.identityOpen = false, false
	case id == hitDialogCredentialOwn:
		editor.credential, editor.credentialOpen = "", false
	case id == hitDialogCredentialNew:
		// The identity dialog goes over the host form; saving or cancelling it
		// brings the form back, with the new identity chosen.
		editor.credentialOpen = false
		state.credentialReturn = modalNewHost
		state.openCredentialDialog("")
		return true
	case id.Scope() == hitDialogCredentialItemList:
		index := item(id)
		if index < 0 || index >= len(state.credentials) {
			return false
		}
		editor.credential, editor.credentialOpen = state.credentials[index].ID, false
	default:
		return false
	}
	state.dialogError = ""
	return true
}

// defaultSSHHostUser is the account a new SSH host uses when the default SSH
// username setting is left blank.
const defaultSSHHostUser = "root"

// newSSHHostDefaultUser supplies the fallback for a new SSH host's empty
// username field. A username from its password credential takes precedence.
// With the default username left blank the host gets root, unless the user
// asked to be prompted for a missing username: the host then names none and
// its tab asks when it connects.
func (state *State) newSSHHostDefaultUser() string {
	if state.hostDialogMode != hostDialogAdd || state.editor.protocol != protocolSSH {
		return ""
	}
	if state.hostCredentialUsername() != "" {
		return ""
	}
	if username := strings.TrimSpace(state.defaultSSHUsername); username != "" {
		return username
	}
	if state.sshPromptUsername {
		return ""
	}
	return defaultSSHHostUser
}

func (state *State) hostSSHUserHint() string {
	if state.editor.promptUsername {
		return ""
	}
	if username := state.hostCredentialUsername(); username != "" {
		return username
	}
	if username := state.newSSHHostDefaultUser(); username != "" {
		return state.hostDefaultUserHint(username)
	}
	// A host left without a username is asked for one when it connects.
	if state.sshPromptUsername && state.editor.protocol == protocolSSH {
		return state.messages.FieldUserAskedOnConnect
	}
	return state.hostSystemUserHint()
}

func (state *State) hostSystemUserHint() string {
	return state.hostDefaultUserHint(state.hostCatalog.systemUser)
}

// hostDefaultUserHint names the account an empty login field will use. Reuse
// the formatted hint until the account or language changes.
func (state *State) hostDefaultUserHint(username string) string {
	m := state.messages
	if username == "" {
		return m.FieldUserPlaceholder
	}
	if cache := &state.hostLoginHint; cache.format != m.FieldUserDefaultFmt || cache.user != username {
		*cache = hostDefaultUserHintCache{format: m.FieldUserDefaultFmt, user: username}
		cache.text = fmt.Sprintf(cache.format, cache.user)
	}
	return state.hostLoginHint.text
}

type hostDefaultUserHintCache struct{ format, user, text string }
