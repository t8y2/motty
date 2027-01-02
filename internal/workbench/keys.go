package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	"motty/internal/i18n"
	"motty/internal/keyidentity"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// keyTableSource reads the keychain page's table cells when the table asks for
// them, one visible cell at a time.
type keyTableSource struct {
	records *[]identityRecord
}

func (source *keyTableSource) Len() int {
	if source == nil || source.records == nil {
		return 0
	}
	return len(*source.records)
}

func (source *keyTableSource) Cell(row, column int) string {
	if source == nil || source.records == nil {
		return ""
	}
	records := *source.records
	if row < 0 || row >= len(records) || column < 0 || column >= len(records[row].cells) {
		return ""
	}
	return records[row].cells[column]
}

// syncKeyTable keeps checkbox selection attached to the same key across a
// refresh or an import while displaying the key the rest of the page uses.
func (state *State) syncKeyTable() int {
	seed := ""
	if identity, ok := state.identityByID(state.selectedIdentityID); ok {
		seed = identity.Path
	}
	row := state.keySelection.sync(&state.keysTable, len(state.identities), seed, func(index int) string {
		return state.identities[index].Path
	})
	return row
}

// takeKeyTableSelection adopts the cursor without changing the table's chosen
// rows. Ctrl/Command and Shift gestures remain Viva's responsibility.
func (state *State) takeKeyTableSelection() {
	if row := state.keysTable.Selected(); row >= 0 && row < len(state.identities) {
		state.keySelection.active = state.identities[row].Path
		state.selectIdentity(state.identities[row].ID)
	}
}

func (state *State) selectedKeyRecords() []identityRecord {
	selected := make([]identityRecord, 0, state.keySelection.checked.Len())
	for row := range state.identities {
		if state.keySelection.checked.Has(row) {
			selected = append(selected, state.identities[row])
		}
	}
	return selected
}

func (state *State) copySelectedPublicKeys() {
	var publicKeys []string
	for _, identity := range state.selectedKeyRecords() {
		if identity.Error == "" && identity.PublicKey != "" {
			publicKeys = append(publicKeys, identity.PublicKey)
		}
	}
	if len(publicKeys) == 0 {
		state.showActionInfo(state.messages.KeyTitle, state.messages.KeyPublicUnavailable)
		return
	}
	state.writeClipboardText(strings.Join(publicKeys, "\n"), func() {
		state.status = fmt.Sprintf(state.messages.Keychain.PublicCopiedSelectedFmt, len(publicKeys))
	}, func(err error) {
		state.showActionFailure(state.messages.KeyCopyPublic, err, state.messages.ActionFeedback.ClipboardFailed)
	})
}

func (state *State) exportSelectedPublicKeys() {
	var publicKeys []string
	for _, identity := range state.selectedKeyRecords() {
		if identity.Error == "" && identity.PublicKey != "" {
			publicKeys = append(publicKeys, identity.PublicKey)
		}
	}
	if len(publicKeys) == 0 {
		state.showActionInfo(state.messages.KeyTitle, state.messages.KeyPublicUnavailable)
		return
	}
	payload := []byte(strings.Join(publicKeys, "\n") + "\n")
	count := len(publicKeys)
	state.saveFileContent(app.SaveFileOptions{
		Title: state.messages.KeyExportTitle, SuggestedName: "motty-public-keys.pub",
	}, payload, func(name string, err error) {
		clear(payload)
		if err != nil {
			state.showFileSaveFailure(state.messages.KeyExportTitle, err)
		} else if name != "" {
			state.status = fmt.Sprintf(state.messages.Keychain.ExportedSelectedFmt, count)
		}
	})
}

type identityRecord struct {
	ID          uint32
	Path        string
	Name        string
	Algorithm   string
	Fingerprint string
	// PublicKey is the key as a server's authorized_keys line; empty while the key
	// is locked and its public half is not readable.
	PublicKey string
	Encrypted bool
	// UnlockedByPassphrase is set when only the saved passphrase names the key:
	// its own bytes carry no public half until they are opened (an old
	// encrypted PEM block or an encrypted PKCS#8 file).
	UnlockedByPassphrase bool
	// Certificate is true when the key signs in with an OpenSSH user
	// certificate: kept with a stored key in the vault, or in the -cert.pub file
	// beside an identity file.
	Certificate bool
	// Stored marks a key kept in the vault (see stored_keys.go): Path is then its
	// reference, not a file.
	Stored bool
	// SecurityKey marks a FIDO2/U2F key. It signs through an ssh-agent that
	// reaches the device; the passphrase is asked by ssh-add, not saved here.
	SecurityKey bool
	Error       string
	cells       [5]string
}

func inspectIdentity(id uint32, path string, messages keyMessages, secrets passwordReader) identityRecord {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		absolute = filepath.Clean(path)
	}
	record := identityRecord{ID: id, Path: absolute, Name: filepath.Base(absolute)}
	info, inspectErr := keyidentity.Inspect(absolute)
	if inspectErr != nil {
		record.Error = inspectErr.Error()
		record.refreshCells(messages)
		return record
	}
	record.Path = info.Path
	record.Name = info.Name
	record.Algorithm = info.Algorithm
	record.Fingerprint = info.Fingerprint
	record.PublicKey = info.PublicKey
	record.Encrypted = info.Encrypted
	record.SecurityKey = info.SecurityKey
	record.Certificate = sshconn.CertificateBeside(absolute)
	nameIdentity(&record, secrets)
	record.refreshCells(messages)
	return record
}

// loadIdentitySigner opens the private key an identity names with passphrase: a
// file from disk, or a key from the vault, exactly as a connection reads it.
// Callers own the passphrase bytes and can clear them as soon as this returns.
func loadIdentitySigner(identity identityRecord, secrets passwordReader, passphrase []byte) (ssh.Signer, error) {
	if !identity.Stored {
		return keyidentity.Load(identity.Path, passphrase)
	}
	if secrets == nil {
		return nil, vault.ErrUnavailable
	}
	data, err := readStoredKey(secrets, identity.Path)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return keyidentity.Parse(data, passphrase)
}

// nameIdentity fills in the public half of a key whose own bytes cannot name it
// until it is opened: an old encrypted PEM block or an encrypted PKCS#8 file.
// The passphrase the vault keeps for the key opens it, so saving one gives the
// key its fingerprint, its public text and a name a host can pin. A passphrase
// that does not open the key leaves it unnamed; the connection asks for the
// real one and can replace what it no longer opens.
func nameIdentity(record *identityRecord, secrets passwordReader) {
	if secrets == nil || record.Error != "" || record.Fingerprint != "" || !record.Encrypted || record.SecurityKey {
		return
	}
	passphrase, found, err := secrets.Get(passphraseSecretName(record.Path))
	if err != nil || !found || passphrase == "" {
		return
	}
	secret := []byte(passphrase)
	signer, err := loadIdentitySigner(*record, secrets, secret)
	clear(secret)
	if err != nil {
		return
	}
	record.Algorithm, record.Fingerprint, record.PublicKey = keyidentity.DescribePublic(signer.PublicKey())
	record.UnlockedByPassphrase = true
}

func (record *identityRecord) refreshCells(messages keyMessages) {
	if record.Error != "" {
		record.cells = [5]string{record.Name, messages.Unavailable, "—", "—", record.Path}
		return
	}
	protection := messages.Unencrypted
	if record.SecurityKey {
		protection = messages.SecurityKey
	} else if record.Encrypted {
		protection = messages.Passphrase
	}
	algorithm := record.Algorithm
	if algorithm == "" {
		algorithm = messages.EncryptedUnknown
	}
	certificate := "—"
	if record.Certificate {
		certificate = messages.CertificatePresent
	}
	record.cells = [5]string{record.Name, algorithm, protection, certificate, record.Fingerprint}
}

type keyMessages struct {
	Unavailable        string
	Unencrypted        string
	Passphrase         string
	SecurityKey        string
	EncryptedUnknown   string
	CertificatePresent string
}

func (state *State) keyMessages() keyMessages { return keyMessagesIn(state.messages) }

func keyMessagesIn(messages i18n.Messages) keyMessages {
	return keyMessages{
		Unavailable:        messages.KeyUnavailable,
		Unencrypted:        messages.KeyUnencrypted,
		Passphrase:         messages.KeyPassphraseProtected,
		SecurityKey:        messages.KeySecurityKey,
		EncryptedUnknown:   messages.KeyEncryptedUnknown,
		CertificatePresent: messages.KeyCertificatePresent,
	}
}

func (state *State) restoreIdentities(paths []string) {
	clear(state.identities)
	// A start must not show an unlock prompt: read the vault only when its store
	// is already unlocked. A locked store is read when the user asks for the
	// keys it holds (see loadVaultIdentities).
	var secrets passwordReader
	if vaultFile := state.secrets.vault; vaultFile != nil && vaultFile.Len() > 0 && !vaultFile.NeedsConversion() {
		if vaultFile.PrepareIfUnlocked() == nil {
			secrets = vaultFile
			state.secrets.identitiesLoaded = true
		}
	}
	state.identities = append(state.identities[:0], decodeIdentities(paths, state.keyMessages(), secrets)...)
	state.nextIdentityID = uint32(len(state.identities)) + 1
	if len(state.identities) > 0 {
		state.selectedIdentityID = state.identities[0].ID
	}
	state.reloadStoredIdentities()
}

func (state *State) clickKeys(id gfx.ID) {
	if state.activeSection != sectionKeys || state.modal != modalNone {
		return
	}
	_ = state.loadVaultIdentities()
	state.syncKeyTable()
	switch {
	case id == hitKeysAdd:
		state.keysMenu = true
	case id == hitKeysImport:
		state.importKeys()
	case id == hitKeysPaste:
		state.openPasteKeyForm()
	case id == hitKeysGenerate:
		state.openGenerateKeyForm()
	case id == hitKeysCopyPublic:
		state.copySelectedPublicKey()
	case id == hitKeysCopyPrivate:
		state.copySelectedPrivateKey()
	case id == hitKeysMore:
		state.keysMore = true
	case id == hitKeysExport:
		state.exportSelectedKey()
	case id == hitKeysDeploy:
		state.openHostKeyDeployment()
	case id == hitKeysEdit:
		if state.keySelection.checked.Len() == 1 {
			state.editSelectedKey()
		}
	case id == hitKeysRemove:
		if state.keySelection.checked.Len() > 1 {
			state.askDeleteSelectedKeys()
		} else {
			state.removeSelectedIdentity()
		}
	case id == hitKeysClearSelection:
		state.keySelection.clear(&state.keysTable)
	case id == hitKeysCopySelectedPublic:
		state.copySelectedPublicKeys()
	case id == hitKeysExportSelectedPublic:
		state.exportSelectedPublicKeys()
	case id == hitKeysRemoveSelected:
		state.askDeleteSelectedKeys()
	case id == hitKeysPassphrase:
		state.openKeyPassphraseForm()
	case id == hitKeysCertificate:
		state.chooseCertificate()
	}
}

// selectIdentity makes a key the selected one. The table calls it from the paint
// that delivers the click on its row.
func (state *State) selectIdentity(id uint32) {
	if _, ok := state.identityByID(id); ok {
		state.selectedIdentityID = id
		state.status = state.messages.KeySelected + state.identityName(id)
	}
}

func (state *State) selectKeyRow(row int) {
	if row >= 0 && row < len(state.identities) {
		state.keysTable.Select(row)
		state.keySelection.rightClick(&state.keysTable, row)
		state.keySelection.active = state.identities[row].Path
		state.selectIdentity(state.identities[row].ID)
	}
}

func (state *State) importKeys() {
	if state.options.PickFiles != nil {
		state.pickKeyFiles()
		return
	}
	paths, err := state.options.OpenFiles(app.OpenFileOptions{
		Title: state.messages.KeyImportPickerTitle, AllowMultiple: true, ShowHiddenFiles: true,
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		state.status = state.messages.KeyImportCanceled
		return
	}
	if err != nil {
		state.showActionFailure(state.messages.KeyImportTitle, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	state.importKeyFiles(paths)
}

// keyImportSource is one key file the user chose: its name, the path it came
// from on the desktop (empty in a page), and its contents, already read or the
// error reading them.
type keyImportSource struct {
	name string
	path string
	data []byte
	err  error
}

// pickKeyFiles reads keys the page picked. A page grants the chosen contents
// and no path, so a companion certificate beside a key and a security key's
// file handle have no counterpart there.
func (state *State) pickKeyFiles() {
	m := state.messages
	err := state.options.PickFiles(app.OpenFileOptions{
		Title: m.KeyImportPickerTitle, AllowMultiple: true, ShowHiddenFiles: true,
	}, func(files []app.FileRef, err error) {
		state.aiPost(func(*State) {
			if state.handleKeyPickerError(err) {
				return
			}
			if len(files) == 0 {
				state.status = m.KeyImportCanceled
				return
			}
			sources := make([]keyImportSource, 0, len(files))
			var read func(index int)
			read = func(index int) {
				if index >= len(files) {
					state.importKeySources(sources)
					return
				}
				file := files[index]
				if file.IsDir() {
					sources = append(sources, keyImportSource{name: file.Name(), err: fmt.Errorf("%q is a folder", file.Name())})
					read(index + 1)
					return
				}
				file.ReadAll(func(data []byte, err error) {
					sources = append(sources, keyImportSource{name: file.Name(), data: data, err: err})
					read(index + 1)
				})
			}
			read(0)
		})
	})
	state.handleKeyPickerError(err)
}

func (state *State) handleKeyPickerError(err error) bool {
	if errors.Is(err, app.ErrCanceled) {
		state.status = state.messages.KeyImportCanceled
		return true
	}
	if err != nil {
		state.showActionFailure(state.messages.KeyImportTitle, err, state.messages.ActionFeedback.FilePickerFailed)
		return true
	}
	return false
}

// importKeyFiles keeps the private keys in files in the vault, as a pasted key is
// kept, so a key no longer depends on the file it came from: moving or deleting
// the file leaves it as it was, and it travels with the vault to the user's other
// computers. A file already listed as a key, because it was imported before the
// key was kept, is upgraded in place: same row, same host pins, same saved
// passphrase. A security key's file is only a handle the agent resolves by path,
// so it stays a file.
func (state *State) importKeyFiles(paths []string) {
	sources := make([]keyImportSource, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		absolute, err := filepath.Abs(filepath.Clean(path))
		if err != nil {
			absolute = filepath.Clean(path)
		}
		data, readErr := keyidentity.ReadFile(absolute)
		sources = append(sources, keyImportSource{name: filepath.Base(absolute), path: absolute, data: data, err: readErr})
	}
	state.importKeySources(sources)
}

// importKeySources keeps the private keys the caller supplies in the vault, as a
// pasted key is kept, so a key no longer depends on the file it came from:
// moving or deleting the file leaves it as it was, and it travels with the vault
// to the user's other computers. A file already listed as a key, because it was
// imported before the key was kept, is upgraded in place: same row, same host
// pins, same saved passphrase. A security key's file is only a handle the agent
// resolves by path, so it stays a file; a page cannot give such a handle, so a
// security key picked there is reported instead.
func (state *State) importKeySources(sources []keyImportSource) {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		state.showActionFailure(m.KeyImportTitle, vault.ErrUnavailable, m.VaultUnavailable)
		return
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() { state.importKeySources(sources) })
		return
	}
	added := 0
	hadError := false
	certificateAttached := false
	for _, source := range sources {
		name, absolute := source.name, source.path
		data, err := source.data, source.err
		var info keyidentity.Info
		if err == nil {
			info, err = keyidentity.InspectData(name, data)
		}
		if err != nil {
			hadError = true
			state.showActionFailure(m.KeyImportTitle, err, fmt.Sprintf(m.ActionFeedback.ImportPrivateKeyFailedFmt, elideMiddleRunes(name, 64)))
			continue
		}
		known := slices.IndexFunc(state.identities, func(identity identityRecord) bool {
			return !identity.Stored && absolute != "" && identity.Path == absolute ||
				identity.Error == "" && info.Fingerprint != "" && identity.Fingerprint == info.Fingerprint
		})
		var certificate string
		if absolute != "" && !info.SecurityKey {
			var certificateErr error
			certificate, certificateErr = companionCertificate(absolute, info.PublicKey)
			if certificateErr != nil {
				// The key is still worth importing; the certificate it came
				// with is reported so the user can attach a good one.
				hadError = true
				state.showActionFailure(m.KeyImportTitle, certificateErr, fmt.Sprintf(m.KeyCertificateIgnoredFmt, name))
			}
		}
		if known >= 0 && state.identities[known].Stored {
			// The key is already kept. A certificate beside the file it came from
			// fills a gap, but never replaces one the user attached here.
			if certificate != "" && !state.identities[known].Certificate {
				if err := state.storeCertificate(state.identities[known].Path, certificate); err != nil {
					state.showActionFailure(m.KeyImportTitle, err, fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err)))
					continue
				}
				state.identities[known].Certificate = true
				state.identities[known].refreshCells(state.keyMessages())
				state.showActionInfo(m.KeyCertificate, fmt.Sprintf(m.KeyCertificateAttachedFmt, state.identities[known].Name))
				certificateAttached = true
			}
			continue
		}
		if known >= 0 && info.SecurityKey {
			continue // already listed
		}
		if info.SecurityKey {
			if absolute == "" {
				// The agent resolves a security key by its path; a page has none.
				hadError = true
				state.showActionInfo(m.KeyImportTitle, m.KeySecurityKeyNeedsFile)
				continue
			}
			record := inspectIdentity(state.nextIdentityID, absolute, state.keyMessages(), state.secrets.vault)
			state.identities = append(state.identities, record)
			state.selectedIdentityID = record.ID
			state.nextIdentityID++
			added++
			continue
		}
		var replaces *identityRecord
		if known >= 0 {
			replaces = &state.identities[known]
		}
		record, err := state.sealStoredKey(storedKey{Name: name, Key: string(data), Certificate: certificate}, replaces)
		if err != nil {
			hadError = true
			state.showActionFailure(m.KeyImportTitle, err, fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err)))
			continue
		}
		if known >= 0 {
			state.identities[known] = record
		} else {
			state.identities = append(state.identities, record)
		}
		state.selectedIdentityID = record.ID
		added++
	}
	if added > 0 {
		state.refreshIdentityCount()
		state.status = fmt.Sprintf(m.KeyImportedFmt, added)
		state.save()
	} else if !hadError && !certificateAttached {
		state.showActionInfo(m.KeyImportTitle, m.KeyNothingImported)
	}
}

// companionCertificate is the OpenSSH user certificate beside an imported key,
// as its authorized_keys line, when the key comes with one. public may be nil
// when the key's public half is not readable before its passphrase.
func companionCertificate(identity, publicKey string) (string, error) {
	var public ssh.PublicKey
	if publicKey != "" {
		public, _, _, _, _ = ssh.ParseAuthorizedKey([]byte(publicKey))
	}
	certificate, err := sshconn.ReadCertificate(identity+"-cert.pub", public)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sshconn.CertificateLine(certificate), nil
}

// chooseCertificate attaches the OpenSSH user certificate of the selected key,
// or replaces the one it has. Certificates are short-lived, so this is how a key
// that stays in Motty keeps signing in after its old certificate expired.
func (state *State) chooseCertificate() {
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || identity.Error != "" || !identity.Stored {
		return
	}
	m := state.messages
	state.pickFileContent(app.OpenFileOptions{Title: m.KeyCertificateTitle, ShowHiddenFiles: true}, func(_ string, data []byte, err error) {
		switch {
		case errors.Is(err, app.ErrCanceled):
			return
		case isPickedFileReadError(err):
			state.showFileReadFailure(m.KeyCertificateTitle, err, m.KeyCertificateInvalid)
			return
		case err != nil:
			state.showActionFailure(m.KeyCertificateTitle, err, m.ActionFeedback.FilePickerFailed)
			return
		}
		certificate, err := sshconn.CertificateFor(data, certificatePublicKey(identity))
		if err != nil {
			state.showActionFailure(m.KeyCertificateTitle, err, m.KeyCertificateInvalid)
			return
		}
		state.keepCertificate(identity, sshconn.CertificateLine(certificate))
	})
}

// certificatePublicKey is the public half the certificate of a stored key must
// certify. It is nil when the key cannot name its public half before its
// passphrase; the match is then checked when the key is used.
func certificatePublicKey(identity identityRecord) ssh.PublicKey {
	if identity.PublicKey == "" {
		return nil
	}
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(identity.PublicKey))
	if err != nil {
		return nil
	}
	return public
}

// keepCertificate writes the certificate into the stored key in the vault and
// shows it in the list.
func (state *State) keepCertificate(identity identityRecord, certificate string) {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		state.showActionInfo(m.KeyCertificateTitle, m.VaultUnavailable)
		return
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() { state.keepCertificate(identity, certificate) })
		return
	}
	if err := state.storeCertificate(identity.Path, certificate); err != nil {
		state.showActionFailure(m.KeyCertificateTitle, err, fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err)))
		return
	}
	for index := range state.identities {
		if state.identities[index].ID == identity.ID {
			state.identities[index].Certificate = certificate != ""
			state.identities[index].refreshCells(state.keyMessages())
			break
		}
	}
	state.showActionInfo(m.KeyCertificate, fmt.Sprintf(m.KeyCertificateAttachedFmt, identity.Name))
}

// openKeyPassphraseForm asks for the passphrase of the selected encrypted key to
// keep in the vault, so connecting does not ask for it again. An empty field
// removes what is saved. The passphrase is kept by the key's path, the name the
// connection looks it up under.
func (state *State) openKeyPassphraseForm() {
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || identity.Path == "" {
		return
	}
	state.openKeyPassphraseFormFor(identity.Path)
}

// Reloading the settings or unlocking the vault can renumber the keys while
// the dialog is open. Only the path stays with the key across those reloads.
func (state *State) openKeyPassphraseFormFor(path string) {
	identity, ok := state.identityByPath(path)
	if !ok || !identity.Encrypted || identity.SecurityKey {
		return
	}
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		state.showActionInfo(m.KeySavePassphraseTitle, m.VaultUnavailable)
		return
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() { state.openKeyPassphraseFormFor(path) })
		return
	}
	saved, revision, found, err := vaultFile.GetWithRevision(passphraseSecretName(path))
	if err != nil {
		// An empty submission removes the secret, so a failed read must stop here.
		state.showActionFailure(m.KeySavePassphraseTitle, err, state.vaultErrorText(err))
		return
	}
	form := state.openForm(formDialog{
		title: m.KeySavePassphraseTitle, description: fmt.Sprintf(m.KeySavePassphraseFmt, identity.Name), submit: m.KeySavePassphraseSubmit,
		run: func(state *State, form *formDialog) string {
			serial := state.formSerial
			message := state.keepKeyPassphrase(path, identity.Fingerprint, form.value(0), revision)
			if message == "" && state.formSerial == serial {
				form.set(0, "")
			}
			return message
		},
	}, formField{label: m.KeyPassphraseLabel, secure: true})
	if found {
		form.set(0, saved)
	}
}

// keyPassphraseOpens reports whether passphrase opens the private key the
// identity names. A key kept in the vault is read from there, exactly as a
// connection reads it; a file is read from disk. Callers own the passphrase
// bytes and can clear them as soon as this returns.
func (state *State) keyPassphraseOpens(identity identityRecord, passphrase []byte) error {
	_, err := loadIdentitySigner(identity, state.secrets.vault, passphrase)
	return err
}

// keepKeyPassphrase saves, or with an empty passphrase forgets, the passphrase
// of the key at path. A passphrase that does not open the key is refused: it would
// only fail at the next connection, after the saved one is tried and forgotten.
// Forgetting is refused while a host signs in with the key and the passphrase
// is what names it: the host would otherwise be left pointing at a key that
// cannot be found.
func (state *State) keepKeyPassphrase(path, fingerprint, passphrase string, revision [32]byte) string {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return m.VaultUnavailable
	}
	identity, ok := state.identityByPath(path)
	if !ok || !identity.Encrypted || identity.SecurityKey ||
		(fingerprint != "" && identity.Fingerprint != "" && fingerprint != identity.Fingerprint) {
		return m.AuthKeyUnavailable
	}
	// A stored key can only be read and checked after the vault is unlocked.
	needsConversion := vaultFile.NeedsConversion()
	if passphrase != "" && !(identity.Stored && needsConversion) {
		secret := []byte(passphrase)
		err := state.keyPassphraseOpens(identity, secret)
		clear(secret)
		if err != nil {
			return m.KeyPassphraseWrong
		}
	} else if passphrase == "" && identity.UnlockedByPassphrase {
		// A key that its own bytes name keeps its fingerprint after the saved
		// passphrase is forgotten; this one would lose the name a host pins.
		for _, host := range state.hosts {
			if host.Auth == authPrivateKey && host.Identity == identity.Fingerprint {
				return fmt.Sprintf(m.KeyInUseFmt, host.Label)
			}
		}
	}
	if needsConversion {
		state.openVaultUnlock(nil, func() {
			if message := state.keepKeyPassphrase(path, fingerprint, passphrase, revision); message != "" {
				state.status = message
			}
		})
		return ""
	}
	change := vault.Change{Name: passphraseSecretName(identity.Path), Value: passphrase, Delete: passphrase == ""}
	if err := vaultFile.ApplyIfRevision(change, revision); err != nil {
		return fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
	state.refreshIdentity(identity.ID)
	if passphrase == "" {
		state.status = fmt.Sprintf(m.KeyPassphraseRemovedFmt, identity.Name)
	} else {
		state.status = fmt.Sprintf(m.KeyPassphraseSavedFmt, identity.Name)
	}
	return ""
}

// refreshIdentity re-inspects the identity of id after what can name it changed:
// the passphrase the vault keeps for it, or the key itself.
func (state *State) refreshIdentity(id uint32) {
	for index := range state.identities {
		identity := state.identities[index]
		if identity.ID != id {
			continue
		}
		if identity.Stored {
			key, err := readStoredKeyRecord(state.secrets.vault, identity.Path)
			if err != nil {
				return
			}
			state.identities[index] = inspectStoredIdentity(id, identity.Path, key, state.keyMessages(), state.secrets.vault)
			return
		}
		state.identities[index] = inspectIdentity(id, identity.Path, state.keyMessages(), state.secrets.vault)
		return
	}
}

func (state *State) removeSelectedIdentity() {
	for index, identity := range state.identities {
		if identity.ID != state.selectedIdentityID {
			continue
		}
		if hosts, linked := keyFingerprintUse(identity, state.hosts, state.credentials); len(hosts)+len(linked) > 0 {
			if len(hosts) > 0 {
				state.showActionWarning(state.messages.KeyTitle, fmt.Sprintf(state.messages.KeyInUseFmt, hosts[0]))
			} else {
				state.showActionWarning(state.messages.KeyTitle, fmt.Sprintf(state.messages.Keychain.BatchDeleteIdentitiesFmt, linked[0]))
			}
			return
		}
		if identity.Stored {
			state.confirmDeleteStoredKey(identity)
			return
		}
		state.identities = slices.Delete(state.identities, index, index+1)
		state.selectedIdentityID = 0
		if len(state.identities) > 0 {
			next := min(index, len(state.identities)-1)
			state.selectedIdentityID = state.identities[next].ID
			state.keySelection.active = state.identities[next].Path
		} else {
			state.keySelection.active = ""
		}
		state.keySelection.rows = nil
		state.keySelection.checked.Clear()
		state.keySelection.initialized = false
		state.status = state.messages.KeyRemoved + identity.Name
		state.refreshIdentityCount()
		state.save()
		return
	}
}

func (state *State) refreshIdentityCount() {
	state.identityCountText = fmt.Sprintf(state.messages.KeyCountFmt, len(state.identities))
}

func (state *State) refreshIdentityCells() {
	messages := state.keyMessages()
	for index := range state.identities {
		state.identities[index].refreshCells(messages)
	}
}

func (state *State) identityByID(id uint32) (identityRecord, bool) {
	for _, identity := range state.identities {
		if identity.ID == id {
			return identity, true
		}
	}
	return identityRecord{}, false
}

func (state *State) identityByPath(path string) (identityRecord, bool) {
	for _, identity := range state.identities {
		if path != "" && identity.Path == path {
			return identity, true
		}
	}
	return identityRecord{}, false
}

// identityLabel names the key a connection asks the passphrase of: the name of a
// stored key, the file name of a file.
func (state *State) identityLabel(ref string) string {
	for _, identity := range state.identities {
		if identity.Path == ref && identity.Stored {
			return identity.Name
		}
	}
	return filepath.Base(ref)
}

func (state *State) identityName(id uint32) string {
	identity, _ := state.identityByID(id)
	return identity.Name
}

// openPasteKeyForm asks for the text of a private key to keep in the vault, so
// a key never has to be a file first.
func (state *State) openPasteKeyForm() {
	m := state.messages
	state.openForm(formDialog{
		title: m.KeyPasteTitle, description: m.KeyPasteDescription, submit: m.KeyPasteSubmit,
		run: func(state *State, form *formDialog) string {
			serial := state.formSerial
			message := state.pasteKey(form.value(1), form.value(0), form.value(2))
			if message == "" && state.formSerial == serial {
				form.set(0, "")
				form.set(2, "")
			}
			return message
		},
	},
		formField{label: m.KeyTextLabel, placeholder: m.KeyTextPlaceholder, multiline: true},
		formField{label: m.KeyNameLabel, placeholder: m.KeyNamePlaceholder},
		formField{label: m.KeyGeneratePassphraseLabel, secure: true},
	)
}

// pasteKey keeps pasted key text under name (a default when it is empty). It
// returns what is wrong with it, "" when it was kept.
func (state *State) pasteKey(name, text, passphrase string) string {
	data, err := keyidentity.Normalize(text)
	if err != nil {
		return fmt.Sprintf(state.messages.KeyInvalidTextFmt, err)
	}
	return state.addStoredKeyWithPassphrase(name, data, passphrase, func(record identityRecord) {
		state.status = fmt.Sprintf(state.messages.KeyAddedFmt, record.Name)
		state.save()
	})
}

// editSelectedKey opens the edit form of the selected key: only a key Motty
// keeps itself is Motty's to rewrite. One that is a file is its owner's to edit,
// and a security key's file is only a handle for the device.
func (state *State) editSelectedKey() {
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || identity.Error != "" || !identity.Stored || identity.SecurityKey {
		return
	}
	state.openEditKeyForm(identity)
}

// openEditKeyForm asks for the name and the text of a stored key, as they are
// kept. The text is concealed until it is shown. What the form says warns of the
// one thing its fields cannot: the hosts that sign in with this key take a
// different private key along with them.
func (state *State) openEditKeyForm(identity identityRecord) {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		state.showActionInfo(m.KeyEdit, m.VaultUnavailable)
		return
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() { state.openEditKeyForm(identity) })
		return
	}
	key, err := readStoredKeyRecord(vaultFile, identity.Path)
	if err != nil {
		state.showFileReadFailure(m.KeyEdit, err, m.KeyEditReadFailed)
		return
	}
	description := ""
	if users := state.hostsUsingIdentity(identity.Fingerprint); len(users) > 0 {
		description = fmt.Sprintf(m.KeyEditHostsFollowFmt, len(users))
	}
	form := state.openForm(formDialog{
		title: m.KeyEdit, description: description, submit: m.KeyEditSubmit,
		run: func(state *State, form *formDialog) string {
			message := state.saveKeyEdit(identity, form.value(0), form.value(1))
			if message == "" {
				form.set(1, "") // the key does not stay in the form's memory
			}
			return message
		},
	},
		formField{label: m.KeyNameLabel, placeholder: m.KeyNamePlaceholder},
		formField{label: m.KeyTextLabel, placeholder: m.KeyTextPlaceholder, multiline: true, reveal: secretWords{show: m.KeyShow, hide: m.KeyHide}},
	)
	form.set(0, key.Name)
	// The text opens at its first line, as a document does, where the caret is:
	// a key is longer than its box, and its end is the part least worth seeing.
	form.set(1, key.Key)
	form.fields[1].editor.MoveTo(0, false)
}

// saveKeyEdit keeps name and text in place of the stored key identity: the same
// row, reference and selection. Text that is the same key public half changes
// nothing a host sees. Text that is another key takes the hosts pinning the old
// one along, as a host's key file holds whatever its owner keeps in it: the host
// names the entry, not the key, and each new key would otherwise leave those
// hosts with no identity. A text whose public half stays locked behind its
// passphrase cannot be known for the same key, so it is refused while hosts use
// the old one. It returns what is wrong, "" when the key was saved.
func (state *State) saveKeyEdit(identity identityRecord, name, text string) string {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return m.VaultUnavailable
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() {
			if message := state.saveKeyEdit(identity, name, text); message != "" {
				state.status = message
			}
		})
		return ""
	}
	data, err := keyidentity.Normalize(text)
	if err != nil {
		return fmt.Sprintf(m.KeyInvalidTextFmt, err)
	}
	info, err := keyidentity.InspectData("", data)
	if err != nil {
		return fmt.Sprintf(m.KeyInvalidTextFmt, err)
	}
	stored, err := readStoredKeyRecord(vaultFile, identity.Path)
	if err != nil {
		return m.KeyEditReadFailed
	}
	if name = strings.TrimSpace(name); name == "" {
		name = defaultKeyName(info)
	}
	users := state.hostsUsingIdentity(identity.Fingerprint)
	another := info.Fingerprint != "" && identity.Fingerprint != "" && info.Fingerprint != identity.Fingerprint
	switch {
	case info.Fingerprint == "":
		// Not a key whose public half can be read: it cannot take the hosts along.
		if len(users) > 0 {
			return m.KeyEditUnverified
		}
	case another:
		for _, other := range state.identities {
			if other.ID != identity.ID && other.Error == "" && other.Fingerprint == info.Fingerprint {
				return fmt.Sprintf(m.KeyDuplicateFmt, other.Name)
			}
		}
	}
	// A certificate names the key it certifies, so it outlives an edit that keeps
	// the key; until a locked text is opened at a connection, its match is checked there.
	certificate := stored.Certificate
	if another {
		certificate = ""
	}
	changes := []vault.Change{{Name: identity.Path, Value: marshalStoredKey(storedKey{Name: name, Key: string(data), Certificate: certificate})}}
	// A passphrase saved for the key is for the key as it was: one that no longer
	// opens it, or an unencrypted key has no use for, is forgotten, so connecting
	// asks instead of trying it.
	if passphrase, found, err := vaultFile.Get(passphraseSecretName(identity.Path)); err != nil {
		return fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err))
	} else if found && (!info.Encrypted || info.SecurityKey) {
		changes = append(changes, vault.Change{Name: passphraseSecretName(identity.Path), Delete: true})
	} else if found {
		secret := []byte(passphrase)
		_, err := keyidentity.Parse(data, secret)
		clear(secret)
		if err != nil {
			changes = append(changes, vault.Change{Name: passphraseSecretName(identity.Path), Delete: true})
		}
	}
	if err := vaultFile.Apply(changes); err != nil {
		return fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
	key := storedKey{Name: name, Key: string(data), Certificate: certificate}
	for index := range state.identities {
		if state.identities[index].ID == identity.ID {
			state.identities[index] = inspectStoredIdentity(identity.ID, identity.Path, key, state.keyMessages(), state.secrets.vault)
			break
		}
	}
	if another {
		state.retargetHosts(users, info.Fingerprint)
	}
	state.refreshIdentityCount()
	if another && len(users) > 0 {
		state.status = fmt.Sprintf(m.KeyEditReplacedFmt, name, len(users))
	} else {
		state.status = fmt.Sprintf(m.KeyEditedFmt, name)
	}
	state.save()
	return ""
}

// hostsUsingIdentity names the hosts that sign in with the key of a fingerprint.
func (state *State) hostsUsingIdentity(fingerprint string) []uint32 {
	if fingerprint == "" {
		return nil
	}
	var users []uint32
	for _, host := range state.hosts {
		if host.Auth == authPrivateKey && host.Identity == fingerprint {
			users = append(users, host.ID)
		}
	}
	return users
}

// retargetHosts makes each of the hosts sign in with the key of fingerprint: what
// the user asked for by keeping the key's entry and changing the key in it.
func (state *State) retargetHosts(hosts []uint32, fingerprint string) bool {
	changed := false
	for _, id := range hosts {
		for index := range state.hosts {
			host := state.hosts[index]
			if host.ID != id || host.Auth != authPrivateKey || host.Identity == fingerprint {
				continue
			}
			updated := host
			updated.Identity = fingerprint
			state.replaceHost(index, host, updated)
			changed = true
		}
	}
	if changed {
		state.hostDataChanged()
	}
	return changed
}

// openGenerateKeyForm asks for the name, and optionally the passphrase, of a new
// key. The name is also the comment the public key carries, which is what
// identifies it in a server's authorized_keys.
func (state *State) openGenerateKeyForm() {
	m := state.messages
	state.openForm(formDialog{
		title: m.KeyGenerateTitle, description: m.KeyGenerateDescription, submit: m.KeyGenerateSubmit,
		run: func(state *State, form *formDialog) string {
			return state.generateKey(form.value(0), form.value(1), form.checked)
		},
		checkLabel: m.KeyGenerateSavePassphrase, checkDescription: m.KeyGenerateSaveDescription,
	},
		formField{label: m.KeyNameLabel, placeholder: m.KeyGenerateNamePlaceholder},
		formField{label: m.KeyGeneratePassphraseLabel, secure: true},
	)
}

// generateKey makes an Ed25519 key, keeps it in the vault and puts its public
// key on the clipboard: the next thing anyone does with a new key is to add that
// line to a server.
func (state *State) generateKey(name, passphrase string, savePassphrase bool) string {
	m := state.messages
	name = strings.TrimSpace(name)
	if name == "" {
		return m.KeyNameRequired
	}
	secret := []byte(passphrase)
	generated, err := keyidentity.Generate(name, secret)
	clear(secret)
	if err != nil {
		return fmt.Sprintf(m.KeyInvalidTextFmt, err)
	}
	savedPassphrase := ""
	if savePassphrase {
		savedPassphrase = passphrase
	}
	return state.addStoredKeyWithPassphrase(name, generated.Private, savedPassphrase, func(record identityRecord) {
		if err := state.options.SetClipboardText(generated.Public); err != nil {
			state.status = fmt.Sprintf(m.KeyGeneratedNotCopiedFmt, record.Name)
			return
		}
		state.status = fmt.Sprintf(m.KeyGeneratedFmt, record.Name)
	})
}

// copySelectedPublicKey puts the public key of the selected key on the clipboard.
func (state *State) copySelectedPublicKey() {
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || identity.Error != "" {
		return
	}
	if identity.PublicKey == "" {
		state.showActionInfo(state.messages.KeyTitle, state.messages.KeyPublicUnavailable)
		return
	}
	if err := state.options.SetClipboardText(identity.PublicKey); err != nil {
		state.status = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
		return
	}
	state.status = fmt.Sprintf(state.messages.KeyPublicCopiedFmt, identity.Name)
}

// copySelectedPrivateKey puts the text of the selected key on the clipboard,
// exactly as it is kept and as Export Key saves it: a passphrase-protected key
// stays protected. A security key has no private key in its file to copy.
func (state *State) copySelectedPrivateKey() {
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || identity.Error != "" || identity.SecurityKey {
		return
	}
	m := state.messages
	if vaultFile := state.secrets.vault; identity.Stored && vaultFile != nil && vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, state.copySelectedPrivateKey)
		return
	}
	data, err := state.identityKeyData(identity)
	if err != nil {
		state.showFileReadFailure(m.KeyCopyPrivate, err, m.KeyExportReadFailed)
		return
	}
	defer clear(data)
	if err := state.options.SetClipboardText(string(data)); err != nil {
		state.status = fmt.Sprintf(m.StatusClipboardFailedFmt, err)
		return
	}
	state.status = fmt.Sprintf(m.KeyPrivateCopiedFmt, identity.Name)
}

// exportSelectedKey saves the selected private key to a file the user chooses,
// exactly as it is kept: a passphrase-protected key stays protected. It is the
// way back out for a key that exists only in Motty, and the plain way to move a
// key to another tool or computer.
func (state *State) exportSelectedKey() {
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || identity.Error != "" {
		return
	}
	m := state.messages
	if vaultFile := state.secrets.vault; identity.Stored && vaultFile != nil && vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, state.exportSelectedKey)
		return
	}
	data, err := state.identityKeyData(identity)
	if err != nil {
		state.showFileReadFailure(m.KeyExportTitle, err, m.KeyExportReadFailed)
		return
	}
	payload := append([]byte(nil), data...)
	defer clear(data)
	state.saveFileContent(app.SaveFileOptions{Title: m.KeyExportTitle, SuggestedName: keyExportName(identity.Name)}, payload, func(name string, err error) {
		clear(payload)
		if err != nil {
			state.showFileSaveFailure(m.KeyExportTitle, err)
			return
		}
		if name == "" {
			return
		}
		state.status = fmt.Sprintf(m.KeyExportedFmt, identity.Name)
	})
}

// identityKeyData reads the private key a record names: from the vault for a
// stored key, from its file otherwise. The caller owns the bytes.
func (state *State) identityKeyData(identity identityRecord) ([]byte, error) {
	if !identity.Stored {
		return keyidentity.ReadFile(identity.Path)
	}
	if state.secrets.vault == nil {
		return nil, vault.ErrUnavailable
	}
	return readStoredKey(state.secrets.vault, identity.Path)
}

// keyExportName turns a key's name into a file name the platforms accept: the
// characters a path or a file system reserves become underscores.
func keyExportName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name))
	if name = strings.Trim(name, "."); name == "" {
		return "id_motty"
	}
	return name
}

// confirmDeleteStoredKey asks before deleting a key that exists nowhere else.
func (state *State) confirmDeleteStoredKey(identity identityRecord) {
	m := state.messages
	state.openForm(formDialog{
		title: m.KeyDeleteTitle, description: fmt.Sprintf(m.KeyDeleteDescriptionFmt, identity.Name), submit: m.KeyDeleteConfirm, danger: true,
		run: func(state *State, _ *formDialog) string { return state.deleteStoredKey(identity) },
	})
}

// deleteStoredKey removes a stored key and the passphrase saved for it.
func (state *State) deleteStoredKey(identity identityRecord) string {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return m.VaultUnavailable
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() {
			if message := state.deleteStoredKey(identity); message != "" {
				state.status = message
			}
		})
		return ""
	}
	err := vaultFile.Apply([]vault.Change{
		{Name: identity.Path, Delete: true},
		{Name: passphraseSecretName(identity.Path), Delete: true},
	})
	if err != nil {
		return fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
	index := slices.IndexFunc(state.identities, func(other identityRecord) bool { return other.Path == identity.Path })
	if index >= 0 {
		state.identities = slices.Delete(state.identities, index, index+1)
		state.selectedIdentityID = 0
		if len(state.identities) > 0 {
			next := min(index, len(state.identities)-1)
			state.selectedIdentityID = state.identities[next].ID
			state.keySelection.active = state.identities[next].Path
		} else {
			state.keySelection.active = ""
		}
		state.keySelection.rows = nil
		state.keySelection.checked.Clear()
		state.keySelection.initialized = false
	}
	state.refreshIdentityCount()
	state.status = fmt.Sprintf(m.KeyDeletedFmt, identity.Name)
	return ""
}
