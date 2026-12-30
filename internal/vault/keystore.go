package vault

import (
	"crypto/hmac"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// FileKeystore keeps the data key in a file of its own, next to the vault it
// opens. It is the store for a system without a secret store, and for data that
// travels with its program (a portable copy), where a key left in one computer's
// store would not open the file on another.
//
// The file is readable by its user only, and it is as private as the directory it
// is in: whoever can copy the vault can copy the key. That is the price of having
// no system store, and the reason the system's store comes first wherever there is
// one (see FallbackKeystore).
type FileKeystore struct {
	Path string
}

// newKeyStorer is implemented by file-backed keystores so first-time creation
// of a data key refuses to overwrite a key written concurrently by another
// session.
type newKeyStorer interface {
	storeNew(service, account string, secret []byte) error
}

// matchingKeyDeleter removes a key file only when its bytes still match secret,
// so a failed legacy conversion cleans up its own key without deleting a peer's.
type matchingKeyDeleter interface {
	deleteMatching(service, account string, secret []byte) error
}

// fileKeyDigester reports the digest of the stored key file bytes for secret.
type fileKeyDigester interface {
	keyFileDigest(secret []byte) (string, bool)
}

func fileKeyBytes(secret []byte) []byte {
	return []byte(hex.EncodeToString(secret) + "\n")
}

// Store writes the key. The service and account name the system's entry and mean
// nothing to a file that holds one key.
func (store FileKeystore) Store(_, _ string, secret []byte) error {
	return writeFileAtomic(store.Path, fileKeyBytes(secret))
}

func (store FileKeystore) storeNew(_, _ string, secret []byte) error {
	return writeFileAtomicIfMatch(store.Path, "", fileKeyBytes(secret))
}

func (store FileKeystore) deleteMatching(_, _ string, secret []byte) error {
	return removeFileIfMatch(store.Path, contentDigest(fileKeyBytes(secret)))
}

func (store FileKeystore) keyFileDigest(secret []byte) (string, bool) {
	if store.Path == "" || len(secret) == 0 {
		return "", false
	}
	return contentDigest(fileKeyBytes(secret)), true
}

// Load reads the key, or reports ErrKeystoreNotFound when there is no file.
func (store FileKeystore) Load(_, _ string) ([]byte, error) {
	data, err := readFile(store.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrKeystoreNotFound
	}
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: the key file is not a key", ErrCorrupt)
	}
	return key, nil
}

// Delete removes the file; there being none is not an error.
func (store FileKeystore) Delete(_, _ string) error {
	if err := removeFile(store.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LoadIfUnlocked is Load: a file has no locked state.
func (store FileKeystore) LoadIfUnlocked(service, account string) ([]byte, error) {
	return store.Load(service, account)
}

// Sealer seals a key for the signed-in user of this computer and opens it again:
// the system's data protection, which keeps the key out of reach of anyone who
// only copies the file.
type Sealer interface {
	Seal(data []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// SealedFileKeystore keeps the data key sealed by Sealer in a file of its own. It
// is where a system store that exists but is full sends the key (see
// FallbackKeystore): the protection is the same user-bound one the store gives,
// without the store's shared capacity.
type SealedFileKeystore struct {
	Path   string
	Sealer Sealer
}

// Store seals the key and writes it.
func (store SealedFileKeystore) Store(_, _ string, secret []byte) error {
	sealed, err := store.Sealer.Seal(secret)
	if err != nil {
		return err
	}
	return writeFileAtomic(store.Path, []byte(hex.EncodeToString(sealed)+"\n"))
}

func (store SealedFileKeystore) storeNew(_, _ string, secret []byte) error {
	sealed, err := store.Sealer.Seal(secret)
	if err != nil {
		return err
	}
	return writeFileAtomicIfMatch(store.Path, "", []byte(hex.EncodeToString(sealed)+"\n"))
}

// Load reads and opens the key, or reports ErrKeystoreNotFound when there is no file.
func (store SealedFileKeystore) Load(_, _ string) ([]byte, error) {
	data, err := readFile(store.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrKeystoreNotFound
	}
	if err != nil {
		return nil, err
	}
	sealed, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(sealed) == 0 {
		return nil, fmt.Errorf("%w: the sealed key file is not a key", ErrCorrupt)
	}
	return store.Sealer.Open(sealed)
}

// Delete removes the file; there being none is not an error.
func (store SealedFileKeystore) Delete(_, _ string) error {
	if err := removeFile(store.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LoadIfUnlocked is Load: a file has no locked state.
func (store SealedFileKeystore) LoadIfUnlocked(service, account string) ([]byte, error) {
	return store.Load(service, account)
}

// FallbackKeystore is the system's store with key files behind it. The plain
// File is written only where the system has no store at all; a refusal by a
// store that exists is reported, never answered by putting the key somewhere
// weaker. A store that is full (its capacity taken by every program of the
// user) sends the key to Overflow, a sealed file as private as the store, where
// there is one; without Overflow the full store is reported.
type FallbackKeystore struct {
	System   Keystore
	Overflow Keystore
	File     FileKeystore
}

// Load asks the system's store, then the overflow and the file when the system
// has no key or no store.
func (store FallbackKeystore) Load(service, account string) ([]byte, error) {
	key, err := store.System.Load(service, account)
	if err == nil || !keyElsewhere(err) {
		return key, err
	}
	if store.Overflow != nil {
		key, err := store.Overflow.Load(service, account)
		if err == nil || !keyElsewhere(err) {
			return key, err
		}
	}
	return store.File.Load(service, account)
}

// LoadIfUnlocked is Load without asking a locked system store to unlock. A
// locked system store is reported as such: the key is not moved to a file.
func (store FallbackKeystore) LoadIfUnlocked(service, account string) ([]byte, error) {
	key, err := store.System.LoadIfUnlocked(service, account)
	if err == nil || !keyElsewhere(err) {
		return key, err
	}
	if store.Overflow != nil {
		key, err := store.Overflow.LoadIfUnlocked(service, account)
		if err == nil || !keyElsewhere(err) {
			return key, err
		}
	}
	return store.File.Load(service, account)
}

func keyElsewhere(err error) bool {
	return errors.Is(err, ErrKeystoreNotFound) || errors.Is(err, ErrKeystoreUnavailable)
}

// Store keeps the key in the system's store, in the overflow when the store is
// full, or in the file where there is no store.
func (store FallbackKeystore) Store(service, account string, secret []byte) error {
	err := store.System.Store(service, account, secret)
	switch {
	case errors.Is(err, ErrKeystoreUnavailable):
		return store.File.Store(service, account, secret)
	case errors.Is(err, ErrKeystoreFull) && store.Overflow != nil:
		return store.Overflow.Store(service, account, secret)
	}
	return err
}

func (store FallbackKeystore) storeNew(service, account string, secret []byte) error {
	err := store.System.Store(service, account, secret)
	switch {
	case errors.Is(err, ErrKeystoreUnavailable):
		return store.File.storeNew(service, account, secret)
	case errors.Is(err, ErrKeystoreFull) && store.Overflow != nil:
		if storer, ok := store.Overflow.(newKeyStorer); ok {
			return storer.storeNew(service, account, secret)
		}
		return store.Overflow.Store(service, account, secret)
	}
	return err
}

func (store FallbackKeystore) deleteMatching(service, account string, secret []byte) error {
	if current, err := store.System.LoadIfUnlocked(service, account); err == nil && hmac.Equal(current, secret) {
		return store.System.Delete(service, account)
	}
	if store.Overflow != nil {
		if current, err := store.Overflow.LoadIfUnlocked(service, account); err == nil && hmac.Equal(current, secret) {
			return store.Overflow.Delete(service, account)
		}
	}
	return store.File.deleteMatching(service, account, secret)
}

func (store FallbackKeystore) keyFileDigest(secret []byte) (string, bool) {
	return store.File.keyFileDigest(secret)
}

// Delete forgets the key wherever it is.
func (store FallbackKeystore) Delete(service, account string) error {
	err := errors.Join(store.System.Delete(service, account), store.File.Delete(service, account))
	if store.Overflow != nil {
		err = errors.Join(err, store.Overflow.Delete(service, account))
	}
	return err
}
