package workbench

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"motty/internal/keyidentity"
	"motty/internal/sshconn"
	"motty/internal/storedkeys"
	"motty/internal/vault"
)

// A stored key is a private key that is not a file: one pasted into Motty or made
// by it. The vault keeps it, sealed like a password, under a random reference
// that begins sshconn.StoredKeyPrefix. The reference is what the identity lists
// and the passphrase secrets name it by where a file's path would stand, so a
// stored key connects, asks for its passphrase and is chosen for a host exactly
// as a file does. Because the vault travels with the user's other computers, so
// do the keys in it, and the list of keys is read from the vault, not from the
// saved state.

// storedKey is the vault's record of one stored private key.
type storedKey = storedkeys.Key

// storedKeySource is the part of the vault that lists and reads stored keys.
type storedKeySource interface {
	passwordReader
	Names() ([]string, error)
}

func newStoredKeyRef() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return sshconn.StoredKeyPrefix + hex.EncodeToString(random[:]), nil
}

func marshalStoredKey(key storedKey) string { return storedkeys.Marshal(key) }

func unmarshalStoredKey(value string) (storedKey, error) { return storedkeys.Unmarshal(value) }

// readStoredKey reads the private key a reference names from the vault.
func readStoredKey(source passwordReader, ref string) ([]byte, error) {
	return storedkeys.KeyReader(source)(ref)
}

// readStoredKeyRecord reads what the vault holds under a stored key reference.
func readStoredKeyRecord(source passwordReader, ref string) (storedKey, error) {
	return storedkeys.Read(source, ref)
}

// storedKeyReader is how a connection reads the private key a reference names.
func storedKeyReader(source passwordReader) func(string) ([]byte, error) {
	return storedkeys.KeyReader(source)
}

// storedCertificateReader is how a connection reads the certificate a stored key
// carries, if any.
func storedCertificateReader(source passwordReader) func(string) ([]byte, error) {
	return storedkeys.CertificateReader(source)
}

// storeCertificate replaces the certificate kept with the stored key ref. The
// caller has already checked that it belongs to the key.
func (state *State) storeCertificate(ref, certificate string) error {
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return vault.ErrUnavailable
	}
	key, err := readStoredKeyRecord(vaultFile, ref)
	if err != nil {
		return err
	}
	key.Certificate = certificate
	return vaultFile.Set(ref, marshalStoredKey(key))
}

// setStoredKeySourcePath remembers where a stored key came from on this
// computer. Keys kept before the path was recorded gain it when the same key
// file is imported again.
func (state *State) setStoredKeySourcePath(ref, path string) error {
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return vault.ErrUnavailable
	}
	key, err := readStoredKeyRecord(vaultFile, ref)
	if err != nil {
		return err
	}
	if key.SourcePath == path {
		return nil
	}
	key.SourcePath = path
	return vaultFile.Set(ref, marshalStoredKey(key))
}

// toggleFreshCertificate turns reading the selected stored key's certificate
// beside its original file at connection time on or off, keeping the vault copy
// as the answer when that file cannot be read.
func (state *State) toggleFreshCertificate() {
	m := state.messages
	identity, ok := state.identityByID(state.selectedIdentityID)
	if !ok || !identity.Stored || identity.SourcePath == "" {
		return
	}
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		state.status = m.VaultUnavailable
		return
	}
	key, err := readStoredKeyRecord(vaultFile, identity.Path)
	if err != nil {
		state.showActionFailure(m.KeyFreshCertificate, err, err.Error())
		return
	}
	key.FreshCertificate = !key.FreshCertificate
	if err := vaultFile.Set(identity.Path, marshalStoredKey(key)); err != nil {
		state.showActionFailure(m.KeyFreshCertificate, err, fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err)))
		return
	}
	for index := range state.identities {
		if state.identities[index].ID == identity.ID {
			state.identities[index].FreshCertificate = key.FreshCertificate
			state.identities[index].Certificate = key.Certificate != "" || key.FreshCertificate
			state.identities[index].refreshCells(state.keyMessages())
		}
	}
	if key.FreshCertificate {
		state.status = fmt.Sprintf(m.KeyFreshCertificateOnFmt, identity.Name)
	} else {
		state.status = fmt.Sprintf(m.KeyFreshCertificateOffFmt, identity.Name)
	}
}

// inspectStoredIdentity describes one stored key like inspectIdentity does a
// file: from its text, and with the passphrase the vault keeps for it when the
// text cannot name its own public half.
func inspectStoredIdentity(id uint32, ref string, key storedKey, messages keyMessages, secrets passwordReader) identityRecord {
	record := identityRecord{
		ID: id, Path: ref, Name: key.Name, Stored: true,
		// A stored key signs in with a certificate through the kept copy, or,
		// with FreshCertificate, through the one beside its original file.
		Certificate:      key.Certificate != "" || key.FreshCertificate && key.SourcePath != "",
		SourcePath:       key.SourcePath,
		FreshCertificate: key.FreshCertificate,
	}
	info, err := keyidentity.InspectData(ref, []byte(key.Key))
	if err != nil {
		record.Error = err.Error()
	} else {
		record.Algorithm, record.Fingerprint, record.PublicKey, record.Encrypted = info.Algorithm, info.Fingerprint, info.PublicKey, info.Encrypted
		record.SecurityKey = info.SecurityKey
		nameIdentity(&record, secrets)
	}
	record.refreshCells(messages)
	return record
}

// storedIdentities lists the stored keys in source, by name, numbering them from
// first. A vault that cannot be opened has none to show.
func storedIdentities(source storedKeySource, first uint32, messages keyMessages) []identityRecord {
	names, err := source.Names()
	if err != nil {
		return nil
	}
	var identities []identityRecord
	for _, ref := range names {
		if !sshconn.IsStoredKey(ref) {
			continue
		}
		value, found, err := source.Get(ref)
		if err != nil || !found {
			continue
		}
		key, err := unmarshalStoredKey(value)
		if err != nil {
			continue
		}
		identities = append(identities, inspectStoredIdentity(0, ref, key, messages, source))
	}
	slices.SortStableFunc(identities, func(a, b identityRecord) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	for index := range identities {
		identities[index].ID = first + uint32(index)
	}
	return identities
}

// reloadStoredIdentities makes the stored keys in the list those the vault holds:
// at start, and after the vault received keys from another computer. What was
// selected stays selected when it is still there. It reads the vault only when
// the data key is already in memory; loadVaultIdentities brings it in later.
func (state *State) reloadStoredIdentities() {
	selected := ""
	if identity, ok := state.identityByID(state.selectedIdentityID); ok {
		selected = identity.Path
	}
	state.identities = slices.DeleteFunc(state.identities, func(identity identityRecord) bool { return identity.Stored })
	for _, identity := range state.identities {
		state.nextIdentityID = max(state.nextIdentityID, identity.ID+1)
	}
	if vaultFile := state.secrets.vault; vaultFile != nil && vaultFile.KeyLoaded() {
		stored := storedIdentities(vaultFile, state.nextIdentityID, state.keyMessages())
		state.identities = append(state.identities, stored...)
		state.nextIdentityID += uint32(len(stored))
	}
	state.selectedIdentityID = 0
	for _, identity := range state.identities {
		if identity.Path == selected {
			state.selectedIdentityID = identity.ID
		}
	}
	if state.selectedIdentityID == 0 && len(state.identities) > 0 {
		state.selectedIdentityID = state.identities[0].ID
	}
	state.refreshIdentityCount()
}

// addStoredKey keeps a private key in the vault and lists it. It returns the text
// of what is wrong, "" when the key was added, and also "" when the vault first
// has to be unlocked: the key is added when it is, and then says so in the
// status line.
func (state *State) addStoredKey(name string, data []byte, onAdded func(identityRecord)) string {
	return state.addStoredKeyWithPassphrase(name, data, "", onAdded)
}

// addStoredKeyWithPassphrase keeps a private key and, when the user explicitly
// asked for it, its passphrase in the same vault transaction.
func (state *State) addStoredKeyWithPassphrase(name string, data []byte, passphrase string, onAdded func(identityRecord)) string {
	m := state.messages
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return m.VaultUnavailable
	}
	info, err := keyidentity.InspectData("", data)
	if err != nil {
		return fmt.Sprintf(m.KeyInvalidTextFmt, err)
	}
	if passphrase != "" {
		if !info.Encrypted || info.SecurityKey {
			return m.KeyPassphraseNotNeeded
		}
		secret := []byte(passphrase)
		signer, err := keyidentity.Parse(data, secret)
		clear(secret)
		if err != nil {
			return m.KeyPassphraseWrong
		}
		// Encrypted PEM and PKCS#8 only reveal the public key after decryption.
		if info.Fingerprint == "" {
			info.Algorithm, info.Fingerprint, info.PublicKey = keyidentity.DescribePublic(signer.PublicKey())
		}
	}
	if info.Fingerprint != "" {
		for _, identity := range state.identities {
			if identity.Error == "" && identity.Fingerprint == info.Fingerprint {
				return fmt.Sprintf(m.KeyDuplicateFmt, identity.Name)
			}
		}
	}
	if name = strings.TrimSpace(name); name == "" {
		name = defaultKeyName(info)
	}
	if vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() {
			if message := state.addStoredKeyWithPassphrase(name, data, passphrase, onAdded); message != "" {
				state.status = message
			}
		})
		return ""
	}
	record, err := state.sealStoredKeyWithPassphrase(storedKey{Name: name, Key: string(data)}, passphrase, nil)
	if err != nil {
		return fmt.Sprintf(m.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
	state.identities = append(state.identities, record)
	state.selectedIdentityID = record.ID
	state.refreshIdentityCount()
	onAdded(record)
	return ""
}

// sealStoredKey keeps a private key and its certificate, when it has one, in the
// vault under a new reference and returns its record, numbered but not yet
// listed. A key that was listed as a file passes it as replaces: the record
// takes its ID, so what was selected stays selected, and the passphrase saved
// for the file's path moves to the new reference in the same write, so the key
// does not ask for it again.
func (state *State) sealStoredKey(key storedKey, replaces *identityRecord) (identityRecord, error) {
	return state.sealStoredKeyWithPassphrase(key, "", replaces)
}

func (state *State) sealStoredKeyWithPassphrase(key storedKey, passphrase string, replaces *identityRecord) (identityRecord, error) {
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return identityRecord{}, vault.ErrUnavailable
	}
	ref, err := newStoredKeyRef()
	if err != nil {
		return identityRecord{}, err
	}
	changes := []vault.Change{{Name: ref, Value: marshalStoredKey(key)}}
	if passphrase != "" {
		changes = append(changes, vault.Change{Name: passphraseSecretName(ref), Value: passphrase})
	}
	id := state.nextIdentityID
	if replaces != nil {
		id = replaces.ID
		if passphrase, found, err := vaultFile.Get(passphraseSecretName(replaces.Path)); err != nil {
			return identityRecord{}, err
		} else if found {
			changes = append(changes,
				vault.Change{Name: passphraseSecretName(ref), Value: passphrase},
				vault.Change{Name: passphraseSecretName(replaces.Path), Delete: true})
		}
	}
	if err := vaultFile.Apply(changes); err != nil {
		return identityRecord{}, err
	}
	if replaces == nil {
		state.nextIdentityID++
	}
	return inspectStoredIdentity(id, ref, key, state.keyMessages(), state.secrets.vault), nil
}

// defaultKeyName names a key whose adder gave it no name: its type and the start
// of its fingerprint, which tells two keys apart.
func defaultKeyName(info keyidentity.Info) string {
	kind := strings.TrimPrefix(info.Algorithm, "ssh-")
	if kind == "" {
		kind = "key"
	}
	fingerprint := strings.TrimPrefix(info.Fingerprint, "SHA256:")
	if fingerprint == "" {
		return kind
	}
	return kind + "-" + fingerprint[:min(len(fingerprint), 6)]
}

// storedKeyCount is how many keys the vault holds that exist nowhere else.
func (state *State) storedKeyCount() int {
	count := 0
	for _, identity := range state.identities {
		if identity.Stored {
			count++
		}
	}
	return count
}
