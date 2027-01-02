// Package vault keeps the secrets a user chose to save (SSH passwords, key
// passphrases, API keys and the like) in one encrypted file.
//
// The records are sealed with AES-256-GCM under a random 32-byte data key. The
// key lives in the system's own secret store (Keychain, Credential Manager,
// Secret Service), which opens it for this application without a prompt, and in
// a key file beside the vault where the system has no such store or the data is
// meant to travel (see FileKeystore). Record names are hidden too: a record's id
// is a keyed hash of its name and the name is inside the sealed part.
//
// Versions before the one that removed it could protect the data key with a
// master password. Such a file is opened once with ConvertLegacy and is an
// ordinary vault from then on.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

// The service and account the data key is kept under in the system's store.
const (
	KeyService = "motty vault"
	KeyAccount = "data key"
)

// Errors callers act on; test with errors.Is.
var (
	// ErrNeedsConversion means the file is still kept by a master password, which
	// this version no longer has: ConvertLegacy opens it once with that password.
	ErrNeedsConversion = errors.New("vault: protected by a master password from an earlier version")
	// ErrWrongPassword means the master password did not open the vault.
	ErrWrongPassword = errors.New("vault: wrong master password")
	// ErrKeyLost means the file holds records but the system store has lost the
	// key that opens them. Clear the vault to start again.
	ErrKeyLost = errors.New("vault: the key for the saved secrets is gone")
	// ErrUnavailable means there is no master password and the system has no
	// secret store to keep the key in, so nothing can be saved.
	ErrUnavailable = errors.New("vault: no secret store to keep the key in; set a master password")
	// ErrCorrupt means the file is not a vault, or a record was changed.
	ErrCorrupt = errors.New("vault: the file is damaged")
	// ErrTooLarge means the change would grow the file past maxFileSize, which a
	// later Open would refuse to read. Nothing was written.
	ErrTooLarge = errors.New("vault: the file would exceed its size limit")

	// ErrKeystoreNotFound, ErrKeystoreUnavailable, ErrKeystoreDenied,
	// ErrKeystoreFull and ErrKeystoreLocked are what a Keystore reports for a
	// missing key, a system without a store, a refusal, a store that has no room
	// for another key, and a locked store that LoadIfUnlocked will not ask to
	// unlock.
	ErrKeystoreNotFound    = errors.New("vault: the key is not in the secret store")
	ErrKeystoreUnavailable = errors.New("vault: the system has no secret store")
	ErrKeystoreDenied      = errors.New("vault: the secret store refused access")
	ErrKeystoreFull        = errors.New("vault: the system's secret store is full")
	ErrKeystoreLocked      = errors.New("vault: the secret store is locked")
	ErrRollbackFailed      = errors.New("vault: could not restore the previous records")
	// ErrConflict means another session modified the vault file after this
	// Vault loaded or last wrote it. The write or rollback was refused so
	// newer secrets are not overwritten.
	ErrConflict = errors.New("vault: saved secrets changed; reload before saving")
)

// Keystore is a store for a small secret: what the data key lives in.
type Keystore interface {
	Store(service, account string, secret []byte) error
	// Load returns the secret, asking the user to unlock the store when it is
	// locked.
	Load(service, account string) ([]byte, error)
	// LoadIfUnlocked returns the secret only when the store can answer without
	// asking the user to unlock it, and ErrKeystoreLocked when it is locked.
	LoadIfUnlocked(service, account string) ([]byte, error)
	Delete(service, account string) error
}

// kdfParams are the Argon2id costs the wrapped key of a legacy vault was made
// with. They are in the file.
type kdfParams struct {
	Name      string `json:"name"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
	Salt      []byte `json:"salt"`
}

type record struct {
	ID   []byte `json:"id"`
	Data []byte `json:"data"`
}

type fileData struct {
	Version    int        `json:"version"`
	KDF        *kdfParams `json:"kdf,omitempty"`
	WrappedKey []byte     `json:"wrapped_key,omitempty"`
	KeyID      string     `json:"key_id,omitempty"`
	Records    []record   `json:"records"`
}

const fileVersion = 1

const (
	keySize        = 32
	wrapAssociated = "motty vault data key"
	idContext      = "motty vault record id\x00"
	keyIDContext   = "motty vault key id\x00"
	// maxFileSize is the one bound on the vault: what it takes to read the whole
	// file into memory, now and at every later Open. Record counts are not bounded
	// separately, because a record costs what its name and value cost and a count
	// would refuse a third of the bytes the file can hold for short passwords. A
	// write that would pass it fails whole (ErrTooLarge) rather than leaving a file
	// this same code would refuse to open.
	maxFileSize = 8 << 20
)

// Vault is the file and what is known about opening it.
type Vault struct {
	path string
	keys Keystore

	mu      sync.Mutex
	file    fileData
	key     []byte
	stamper func() (string, error)
	// digest is the SHA-256 hex digest of the raw file bytes this Vault last
	// loaded or wrote; "" means the file did not exist (or was empty on web).
	digest string
}

func contentDigest(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func keyFingerprint(key []byte) string {
	if len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(keyIDContext))
	return hex.EncodeToString(mac.Sum(nil))
}

// Secret is one saved secret as it travels between devices: its name, its value
// (empty for a deletion), the version stamp that orders it against other copies
// of the same name, and whether it is a tombstone.
type Secret struct {
	Name    string `json:"name"`
	Value   string `json:"value,omitempty"`
	Stamp   string `json:"stamp"`
	Deleted bool   `json:"deleted,omitempty"`
}

// Change is one local mutation in an atomic Apply call. Delete ignores Value;
// otherwise Value replaces the secret under Name.
type Change struct {
	Name   string
	Value  string
	Delete bool
	// Restamp writes the value again even when it already matches, so a
	// restored snapshot takes a newer version stamp.
	Restamp bool
}

// SetStamper sets the source of version stamps. Stamps are opaque strings that
// compare in time order as plain strings; the vault never makes one itself. With
// a stamper, every change is stamped and Delete leaves a tombstone so the
// deletion can reach other devices. With nil the vault stamps nothing and Delete
// removes the record outright.
func (vault *Vault) SetStamper(next func() (string, error)) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.stamper = next
}

// stamp issues a fresh stamp, or "" when there is no stamper.
func (vault *Vault) stamp() (string, error) {
	if vault.stamper == nil {
		return "", nil
	}
	return vault.stamper()
}

// openAll opens every record of the file, in file order.
func (vault *Vault) openAll() ([]plainRecord, error) {
	plains := make([]plainRecord, len(vault.file.Records))
	for index, entry := range vault.file.Records {
		plain, err := open(vault.key, entry)
		if err != nil {
			return nil, err
		}
		plains[index] = plain
	}
	return plains, nil
}

// Open reads the vault at path. A file that does not exist is an empty vault; one
// that is not a vault is ErrCorrupt. Nothing is asked of the system's store yet.
func Open(path string, keys Keystore) (*Vault, error) {
	vault := &Vault{path: path, keys: keys, file: fileData{Version: fileVersion}}
	size, err := fileSize(path)
	if errors.Is(err, os.ErrNotExist) {
		return vault, nil
	}
	if err != nil {
		return nil, err
	}
	if size > maxFileSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrCorrupt, size)
	}
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	var file fileData
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if file.Version != fileVersion {
		return nil, fmt.Errorf("%w: version %d", ErrCorrupt, file.Version)
	}
	if (file.KDF == nil) != (len(file.WrappedKey) == 0) {
		return nil, fmt.Errorf("%w: inconsistent contents", ErrCorrupt)
	}
	if file.KDF != nil && (file.KDF.Name != "argon2id" || file.KDF.Time == 0 || file.KDF.Time > 64 || file.KDF.MemoryKiB < 8 ||
		file.KDF.MemoryKiB > 1<<21 || file.KDF.Threads == 0 || len(file.KDF.Salt) < 8) {
		return nil, fmt.Errorf("%w: unusable key derivation settings", ErrCorrupt)
	}
	vault.file = file
	vault.digest = contentDigest(data)
	return vault, nil
}

// NeedsConversion reports whether the file is still kept by a master password
// from an earlier version. Nothing can be read or saved until ConvertLegacy.
func (vault *Vault) NeedsConversion() bool {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.file.KDF != nil
}

// Len is how many secrets are saved; tombstones are not secrets. Until the data
// key has been read the records cannot be told apart, so Len then counts them
// all, which is enough to tell an empty vault from one that holds something.
func (vault *Vault) Len() int {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.key == nil {
		return len(vault.file.Records)
	}
	count := 0
	for _, entry := range vault.file.Records {
		if plain, err := open(vault.key, entry); err != nil || !plain.Deleted {
			count++ // a damaged record still occupies a place
		}
	}
	return count
}

// Prepare makes the vault usable: it takes the data key from the key store,
// asking the user to unlock a locked store. It returns ErrNeedsConversion for a
// file still kept by a master password, ErrKeyLost when records exist but their
// key is gone, and ErrUnavailable when there is no store. An empty vault with a
// store is ready: the key is made when the first secret is saved.
func (vault *Vault) Prepare() error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.prepare(false)
}

// PrepareIfUnlocked is Prepare for work that must not show an unlock prompt: it
// loads the data key only when the system store is already unlocked, and
// returns ErrKeystoreLocked without asking when it is locked.
func (vault *Vault) PrepareIfUnlocked() error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.keys == nil {
		return ErrUnavailable
	}
	return vault.prepareFrom(false, vault.keys.LoadIfUnlocked)
}

// KeyLoaded reports whether the data key is in memory, so reading a secret needs
// no access to the store.
func (vault *Vault) KeyLoaded() bool {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.key != nil
}

func (vault *Vault) prepare(create bool) error {
	return vault.prepareFrom(create, vault.keys.Load)
}

func (vault *Vault) prepareFrom(create bool, load func(string, string) ([]byte, error)) error {
	if vault.key != nil {
		return nil
	}
	if vault.file.KDF != nil {
		return ErrNeedsConversion
	}
	if vault.keys == nil {
		return ErrUnavailable
	}
	key, err := load(KeyService, KeyAccount)
	switch {
	case err == nil && len(key) == keySize:
		vault.key = key
		return nil
	case err == nil:
		return fmt.Errorf("%w: the stored key has the wrong size", ErrCorrupt)
	case errors.Is(err, ErrKeystoreUnavailable):
		return ErrUnavailable
	case errors.Is(err, ErrKeystoreDenied), errors.Is(err, ErrKeystoreLocked):
		return err
	case !errors.Is(err, ErrKeystoreNotFound):
		return err
	}
	if len(vault.file.Records) > 0 {
		return ErrKeyLost
	}
	if !create {
		return nil
	}
	unlock, err := lockVaultPath(vault.path)
	if err != nil {
		return err
	}
	defer unlock()
	actual, err := currentFileDigest(vault.path)
	if err != nil {
		return err
	}
	if actual != vault.digest {
		return ErrConflict
	}
	// Another session may have stored the key while we waited for the lock.
	key, err = load(KeyService, KeyAccount)
	switch {
	case err == nil && len(key) == keySize:
		vault.key = key
		return nil
	case err == nil:
		return fmt.Errorf("%w: the stored key has the wrong size", ErrCorrupt)
	case errors.Is(err, ErrKeystoreUnavailable):
		return ErrUnavailable
	case errors.Is(err, ErrKeystoreDenied), errors.Is(err, ErrKeystoreLocked):
		return err
	case !errors.Is(err, ErrKeystoreNotFound):
		return err
	}
	key = make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	var storeErr error
	if storer, ok := vault.keys.(newKeyStorer); ok {
		storeErr = storer.storeNew(KeyService, KeyAccount, key)
	} else {
		storeErr = vault.keys.Store(KeyService, KeyAccount, key)
	}
	if storeErr != nil {
		if errors.Is(storeErr, ErrKeystoreUnavailable) {
			return ErrUnavailable
		}
		return storeErr
	}
	vault.key = key
	return nil
}

// ConvertLegacy opens a vault kept by a master password, the way earlier versions
// did, and keeps it by the key store from now on: the data key is stored first,
// and only then is the file rewritten without the password, so a failure leaves
// the vault as it was. A vault that is not kept by a password is left alone.
func (vault *Vault) ConvertLegacy(password string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.file.KDF == nil {
		return nil
	}
	if vault.keys == nil {
		return ErrUnavailable
	}
	key, err := unwrapKey(vault.file, password)
	if err != nil {
		return err
	}
	unlock, err := lockVaultPath(vault.path)
	if err != nil {
		clear(key)
		return err
	}
	defer unlock()
	if actual, err := liveFileDigest(vault.path); err != nil {
		clear(key)
		return err
	} else if actual != vault.digest {
		clear(key)
		return ErrConflict
	}
	var storeErr error
	if storer, ok := vault.keys.(newKeyStorer); ok {
		storeErr = storer.storeNew(KeyService, KeyAccount, key)
	} else {
		storeErr = vault.keys.Store(KeyService, KeyAccount, key)
	}
	if storeErr != nil {
		clear(key)
		if errors.Is(storeErr, ErrKeystoreUnavailable) {
			return ErrUnavailable
		}
		return storeErr
	}
	file := fileData{Version: fileVersion, KeyID: keyFingerprint(key), Records: vault.file.Records}
	if file.Records == nil {
		file.Records = []record{}
	}
	digest, err := writeFileIfMatchLocked(vault.path, vault.digest, file)
	if err != nil {
		if deleter, ok := vault.keys.(matchingKeyDeleter); ok {
			_ = deleter.deleteMatching(KeyService, KeyAccount, key)
		} else if !errors.Is(err, ErrConflict) {
			_ = vault.keys.Delete(KeyService, KeyAccount)
		}
		clear(key)
		return err
	}
	vault.file = file
	vault.digest = digest
	vault.key = key
	return nil
}

// Get returns the secret saved under name, and whether there is one. It fails on
// a record that has been changed.
func (vault *Vault) Get(name string) (string, bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.prepare(false); err != nil {
		return "", false, err
	}
	return vault.get(name)
}

// GetIfKeyLoaded reads a secret only if the vault already has its data key in memory.
func (vault *Vault) GetIfKeyLoaded(name string) (string, bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.get(name)
}

// Revision identifies the encrypted record currently stored under name. It
// changes on replacement, even when a name is reused. Missing and deleted
// records have the zero revision.
func (vault *Vault) Revision(name string) ([32]byte, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	_, revision, _, err := vault.getWithRevision(name)
	return revision, err
}

// GetWithRevision reads a secret and its revision under the same lock.
func (vault *Vault) GetWithRevision(name string) (string, [32]byte, bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.getWithRevision(name)
}

func (vault *Vault) getWithRevision(name string) (string, [32]byte, bool, error) {
	if len(vault.file.Records) == 0 {
		return "", [32]byte{}, false, nil
	}
	if err := vault.prepare(false); err != nil {
		return "", [32]byte{}, false, err
	}
	value, data, err := vault.lookup(name)
	if data == nil {
		return "", [32]byte{}, false, err
	}
	return value, sha256.Sum256(data), true, nil
}

func (vault *Vault) get(name string) (string, bool, error) {
	value, data, err := vault.lookup(name)
	return value, data != nil, err
}

// lookup reads a live record while the caller holds the vault lock.
func (vault *Vault) lookup(name string) (string, []byte, error) {
	if vault.key == nil {
		return "", nil, nil
	}
	id := recordID(vault.key, name)
	for _, entry := range vault.file.Records {
		if hmac.Equal(entry.ID, id) {
			plain, err := open(vault.key, entry)
			if err != nil {
				return "", nil, err
			}
			if plain.Deleted {
				return "", nil, nil
			}
			return plain.Value, entry.Data, nil
		}
	}
	return "", nil, nil
}

// Set saves a secret under name, replacing one of the same name, and writes the
// file. A secret that already holds exactly value is left alone, stamp included.
// A deleted name comes back to life with a new stamp.
func (vault *Vault) Set(name, value string) error {
	return vault.Apply([]Change{{Name: name, Value: value}})
}

// CopyOnce copies source to target and records receipt in the same write. A
// live receipt prevents any later copy, even if target has since been deleted.
// An existing target is never overwritten; it still consumes the receipt.
// A live name under priorTargetsPrefix also consumes the receipt without
// copying, for callers migrating previously copied values. Empty disables this
// check. All checks share the write lock; the source remains available.
func (vault *Vault) CopyOnce(source, target, receipt, priorTargetsPrefix string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if source == "" || target == "" || receipt == "" || source == target || source == receipt || target == receipt {
		return errors.New("vault: copy requires three distinct secret names")
	}
	if err := vault.prepare(false); err != nil {
		return err
	}
	if _, found, err := vault.get(receipt); err != nil || found {
		return err
	}
	value, found, err := vault.get(source)
	if err != nil || !found {
		return err
	}
	if priorTargetsPrefix != "" {
		plains, err := vault.openAll()
		if err != nil {
			return err
		}
		for _, plain := range plains {
			if !plain.Deleted && strings.HasPrefix(plain.Name, priorTargetsPrefix) {
				_, err := vault.apply([]Change{{Name: receipt, Value: plain.Name}})
				return err
			}
		}
	}
	changes := []Change{{Name: receipt, Value: target}}
	if _, found, err := vault.get(target); err != nil {
		return err
	} else if !found {
		changes = append(changes, Change{Name: target, Value: value})
	}
	_, err = vault.apply(changes)
	return err
}

// Apply validates and seals every local change before writing the vault once.
// If any change fails, none of them become visible.
func (vault *Vault) Apply(changes []Change) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	_, err := vault.apply(changes)
	return err
}

// ApplyIfRevision writes a single change only while the named record is still
// at the revision the caller read. The check and write share the vault lock.
func (vault *Vault) ApplyIfRevision(change Change, expected [32]byte) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	_, current, _, err := vault.getWithRevision(change.Name)
	if err != nil {
		return err
	}
	if current != expected {
		return ErrConflict
	}
	_, err = vault.apply([]Change{change})
	return err
}

// ApplyWithCommit retains the previous encrypted records until commit succeeds.
// A failed commit restores those records without creating a synced tombstone.
func (vault *Vault) ApplyWithCommit(changes []Change, commit func() error) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.applyWithCommit(changes, commit)
}

// ApplyMissingWithCommit checks absence under the same lock that writes the
// vault. A concurrent writer's existing value always wins over the import.
func (vault *Vault) ApplyMissingWithCommit(changes []Change, commit func(int) error) (int, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.prepare(false); err != nil {
		return 0, err
	}
	plains, err := vault.openAll()
	if err != nil {
		return 0, err
	}
	existing := make(map[string]bool, len(plains))
	for _, plain := range plains {
		if !plain.Deleted {
			existing[plain.Name] = true
		}
	}
	missing := make([]Change, 0, len(changes))
	for _, change := range changes {
		if change.Delete || existing[change.Name] {
			continue
		}
		missing = append(missing, change)
		existing[change.Name] = true
	}
	if err := vault.applyWithCommit(missing, func() error { return commit(len(missing)) }); err != nil {
		return 0, err
	}
	return len(missing), nil
}

func (vault *Vault) applyWithCommit(changes []Change, commit func() error) error {
	previous := append([]record(nil), vault.file.Records...)
	changed, err := vault.apply(changes)
	if err != nil {
		return err
	}
	if err := commit(); err != nil {
		if changed {
			if restoreErr := vault.write(previous); restoreErr != nil {
				return errors.Join(err, fmt.Errorf("%w: %w", ErrRollbackFailed, restoreErr))
			}
		}
		return err
	}
	return nil
}

func (vault *Vault) apply(changes []Change) (bool, error) {
	if len(changes) == 0 {
		return false, nil
	}
	create := false
	for _, change := range changes {
		if change.Name == "" {
			return false, errors.New("vault: a secret needs a name")
		}
		create = create || !change.Delete || change.Restamp
	}
	if err := vault.prepare(create); err != nil {
		return false, err
	}
	if vault.key == nil {
		return false, nil // deleting from an empty vault
	}
	if actual, err := currentFileDigest(vault.path); err != nil {
		return false, err
	} else if actual != vault.digest {
		return false, ErrConflict
	}
	plains, err := vault.openAll()
	if err != nil {
		return false, err
	}
	records := append([]record(nil), vault.file.Records...)
	positions := make(map[string]int, len(plains))
	for index, plain := range plains {
		positions[plain.Name] = index
	}
	changed := false
	for _, change := range changes {
		position, known := positions[change.Name]
		if change.Delete {
			if !known && !change.Restamp || known && plains[position].Deleted && !change.Restamp {
				continue
			}
			if vault.stamper == nil {
				if !known {
					continue
				}
				records = slices.Delete(records, position, position+1)
				plains = slices.Delete(plains, position, position+1)
				delete(positions, change.Name)
				for name, at := range positions {
					if at > position {
						positions[name] = at - 1
					}
				}
			} else {
				stamp, err := vault.stamp()
				if err != nil {
					return false, err
				}
				plain := plainRecord{Name: change.Name, Deleted: true, Stamp: stamp}
				sealed, err := seal(vault.key, plain)
				if err != nil {
					return false, err
				}
				if known {
					records[position], plains[position] = sealed, plain
				} else {
					positions[change.Name] = len(records)
					records, plains = append(records, sealed), append(plains, plain)
				}
			}
			changed = true
			continue
		}

		if known && !plains[position].Deleted && plains[position].Value == change.Value && !change.Restamp {
			continue
		}
		stamp, err := vault.stamp()
		if err != nil {
			return false, err
		}
		plain := plainRecord{Name: change.Name, Value: change.Value, Stamp: stamp}
		sealed, err := seal(vault.key, plain)
		if err != nil {
			return false, err
		}
		if known {
			records[position], plains[position] = sealed, plain
		} else {
			positions[change.Name] = len(records)
			records, plains = append(records, sealed), append(plains, plain)
		}
		changed = true
	}
	if !changed {
		return false, nil
	}
	if err := vault.write(records); err != nil {
		return false, err
	}
	return true, nil
}

// Delete forgets the secret saved under name; there being none is not an error.
// With a stamper the record becomes a tombstone, so that the deletion can be
// merged into other devices; deleting a tombstone does nothing.
func (vault *Vault) Delete(name string) error {
	return vault.Apply([]Change{{Name: name, Delete: true}})
}

// Export returns every record, tombstones included, sorted by name. With a
// stamper, secrets that have no stamp yet (saved before stamps existed) are
// stamped first, so what is exported always carries one.
func (vault *Vault) Export() ([]Secret, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.prepare(false); err != nil {
		return nil, err
	}
	if vault.key == nil {
		return nil, nil
	}
	plains, err := vault.openAll()
	if err != nil {
		return nil, err
	}
	if vault.stamper != nil {
		records := append([]record(nil), vault.file.Records...)
		order := make([]int, len(plains))
		for index := range order {
			order[index] = index
		}
		sort.Slice(order, func(a, b int) bool { return plains[order[a]].Name < plains[order[b]].Name })
		changed := false
		for _, index := range order {
			if plains[index].Deleted || plains[index].Stamp != "" {
				continue
			}
			stamp, err := vault.stamper()
			if err != nil {
				return nil, err
			}
			plains[index].Stamp = stamp
			if records[index], err = seal(vault.key, plains[index]); err != nil {
				return nil, err
			}
			changed = true
		}
		if changed {
			if err := vault.write(records); err != nil {
				return nil, err
			}
		}
	}
	var secrets []Secret
	for _, plain := range plains {
		secrets = append(secrets, Secret{Name: plain.Name, Value: plain.Value, Stamp: plain.Stamp, Deleted: plain.Deleted})
	}
	sort.Slice(secrets, func(a, b int) bool { return secrets[a].Name < secrets[b].Name })
	return secrets, nil
}

// Merge takes in secrets received from another device. A received entry wins when
// the name is unknown here or its stamp is greater than the local one; equal or
// older entries, and entries without a name or a stamp, are ignored. Everything
// accepted is written at once, and returned; a merge whose result would pass
// maxFileSize fails whole (ErrTooLarge) instead of dropping what does not fit.
// Merge never makes a stamp.
func (vault *Vault) Merge(received []Secret) ([]Secret, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.prepare(true); err != nil {
		return nil, err
	}
	plains, err := vault.openAll()
	if err != nil {
		return nil, err
	}
	records := append([]record(nil), vault.file.Records...)
	positions := make(map[string]int, len(records))
	for index, entry := range records {
		positions[string(entry.ID)] = index
	}
	var applied []Secret
	for _, secret := range received {
		if secret.Name == "" || secret.Stamp == "" {
			continue
		}
		plain := plainRecord{Name: secret.Name, Value: secret.Value, Stamp: secret.Stamp, Deleted: secret.Deleted}
		if plain.Deleted {
			plain.Value = ""
		}
		id := recordID(vault.key, secret.Name)
		position, known := positions[string(id)]
		if known && plains[position].Stamp >= secret.Stamp {
			continue
		}
		sealed, err := seal(vault.key, plain)
		if err != nil {
			return nil, err
		}
		if known {
			records[position], plains[position] = sealed, plain
		} else {
			positions[string(id)] = len(records)
			records, plains = append(records, sealed), append(plains, plain)
		}
		applied = append(applied, Secret{Name: plain.Name, Value: plain.Value, Stamp: plain.Stamp, Deleted: plain.Deleted})
	}
	if len(applied) == 0 {
		return nil, nil
	}
	if err := vault.write(records); err != nil {
		return nil, err
	}
	return applied, nil
}

// Prune removes the tombstones stamped before the given stamp and says how many
// there were. A tombstone is only needed until every device has seen it.
func (vault *Vault) Prune(before string) (int, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.prepare(false); err != nil {
		return 0, err
	}
	if vault.key == nil {
		return 0, nil
	}
	plains, err := vault.openAll()
	if err != nil {
		return 0, err
	}
	records := make([]record, 0, len(plains))
	for index, plain := range plains {
		if !plain.Deleted || plain.Stamp >= before {
			records = append(records, vault.file.Records[index])
		}
	}
	pruned := len(plains) - len(records)
	if pruned == 0 {
		return 0, nil
	}
	if err := vault.write(records); err != nil {
		return 0, err
	}
	return pruned, nil
}

// Names lists what is saved, sorted.
func (vault *Vault) Names() ([]string, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.prepare(false); err != nil {
		return nil, err
	}
	var names []string
	if vault.key != nil {
		for _, entry := range vault.file.Records {
			plain, err := open(vault.key, entry)
			if err != nil {
				return nil, err
			}
			if !plain.Deleted {
				names = append(names, plain.Name)
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

// Clear forgets every saved secret and the data key: the next secret saved starts
// a vault of its own. It is the way out of ErrKeyLost, and of a master password
// from an earlier version that was forgotten.
func (vault *Vault) Clear() error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	unlock, err := lockVaultPath(vault.path)
	if err != nil {
		return err
	}
	defer unlock()
	if err := clearVaultFiles(vault.path, vault.keys); err != nil {
		return err
	}
	vault.file = fileData{Version: fileVersion}
	vault.digest = ""
	clear(vault.key)
	vault.key = nil
	return nil
}

// write saves a new state of the file atomically if the file on disk still
// matches the digest this Vault last loaded or wrote, adopting it on success.
func (vault *Vault) write(records []record) error {
	file := fileData{Version: fileVersion, KeyID: keyFingerprint(vault.key), Records: records}
	if file.Records == nil {
		file.Records = []record{}
	}
	data, err := marshalVaultFile(file)
	if err != nil {
		return err
	}
	unlock, err := lockVaultPath(vault.path)
	if err != nil {
		return err
	}
	defer unlock()
	expectedKeyDigest := ""
	if vault.digest == "" && vault.key != nil && vault.keys != nil {
		if currentKey, loadErr := vault.keys.LoadIfUnlocked(KeyService, KeyAccount); errors.Is(loadErr, ErrKeystoreNotFound) ||
			(loadErr == nil && !hmac.Equal(currentKey, vault.key)) {
			clear(vault.key)
			vault.key = nil
			return ErrConflict
		}
		if digester, ok := vault.keys.(fileKeyDigester); ok {
			if digest, ok := digester.keyFileDigest(vault.key); ok {
				expectedKeyDigest = digest
			}
		}
	}
	if err := writeFileAtomicIfMatchLockedWithKey(vault.path, vault.digest, expectedKeyDigest, data); err != nil {
		if vault.digest == "" && errors.Is(err, ErrConflict) {
			clear(vault.key)
			vault.key = nil
		}
		return err
	}
	vault.file = file
	vault.digest = contentDigest(data)
	return nil
}

func writeFileIfMatchLocked(path, expectedDigest string, file fileData) (string, error) {
	data, err := marshalVaultFile(file)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomicIfMatchLocked(path, expectedDigest, data); err != nil {
		return "", err
	}
	return contentDigest(data), nil
}

func marshalVaultFile(file fileData) ([]byte, error) {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return data, nil
}

func writeFileUnconditional(path string, file fileData) (string, error) {
	data, err := marshalVaultFile(file)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomicUnconditional(path, data); err != nil {
		return "", err
	}
	return contentDigest(data), nil
}

type plainRecord struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Stamp   string `json:"stamp,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

func recordID(key []byte, name string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(idContext))
	mac.Write([]byte(name))
	return mac.Sum(nil)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func seal(key []byte, plain plainRecord) (record, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return record{}, err
	}
	data, err := json.Marshal(plain)
	if err != nil {
		return record{}, err
	}
	id := recordID(key, plain.Name)
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return record{}, err
	}
	return record{ID: id, Data: gcm.Seal(nonce, nonce, data, id)}, nil
}

func open(key []byte, entry record) (plainRecord, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return plainRecord{}, err
	}
	if len(entry.Data) < gcm.NonceSize() {
		return plainRecord{}, ErrCorrupt
	}
	nonce, sealed := entry.Data[:gcm.NonceSize()], entry.Data[gcm.NonceSize():]
	data, err := gcm.Open(nil, nonce, sealed, entry.ID)
	if err != nil {
		return plainRecord{}, ErrCorrupt
	}
	var plain plainRecord
	if err := json.Unmarshal(data, &plain); err != nil || !hmac.Equal(recordID(key, plain.Name), entry.ID) {
		return plainRecord{}, ErrCorrupt
	}
	return plain, nil
}

func deriveKey(password string, params *kdfParams) []byte {
	return argon2.IDKey([]byte(password), params.Salt, params.Time, params.MemoryKiB, params.Threads, keySize)
}

func unwrapKey(file fileData, password string) ([]byte, error) {
	kek := deriveKey(password, file.KDF)
	defer clear(kek)
	gcm, err := newGCM(kek)
	if err != nil {
		return nil, err
	}
	if len(file.WrappedKey) < gcm.NonceSize() {
		return nil, ErrCorrupt
	}
	nonce, sealed := file.WrappedKey[:gcm.NonceSize()], file.WrappedKey[gcm.NonceSize():]
	key, err := gcm.Open(nil, nonce, sealed, []byte(wrapAssociated))
	if err != nil {
		return nil, ErrWrongPassword
	}
	if len(key) != keySize {
		return nil, ErrCorrupt
	}
	return key, nil
}

var shared struct {
	sync.Mutex
	vaults map[string]*Vault
}

// OpenShared is Open that hands every caller of the same path the same Vault, so
// the windows of one process, each saving into the one file, never overwrite each
// other's records with a stale copy of it.
func OpenShared(path string, keys Keystore) (*Vault, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	shared.Lock()
	defer shared.Unlock()
	if vault, ok := shared.vaults[absolute]; ok {
		return vault, nil
	}
	vault, err := Open(absolute, keys)
	if err != nil {
		return nil, err
	}
	if shared.vaults == nil {
		shared.vaults = make(map[string]*Vault)
	}
	shared.vaults[absolute] = vault
	return vault, nil
}

// Forget drops a shared Vault from the process's registry, so the next OpenShared
// reads the file again. A vault whose file was moved aside calls it.
func Forget(path string) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	shared.Lock()
	defer shared.Unlock()
	delete(shared.vaults, absolute)
}
