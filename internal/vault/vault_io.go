//go:build !js

package vault

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// The vault reads and writes its file and its key file through these helpers,
// so the browser build can keep both on the relay that serves the page.

var pathLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func lockPathInProcess(path string) func() {
	key, err := filepath.Abs(path)
	if err != nil {
		key = path
	}
	pathLocks.mu.Lock()
	if pathLocks.locks == nil {
		pathLocks.locks = make(map[string]*sync.Mutex)
	}
	lock := pathLocks.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		pathLocks.locks[key] = lock
	}
	pathLocks.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func fileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func readFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func currentFileDigest(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return contentDigest(data), nil
}

func liveFileDigest(path string) (string, error) {
	return currentFileDigest(path)
}

func removeFile(path string) error {
	return os.Remove(path)
}

func removeFileIfMatch(path, expectedDigest string) error {
	unlock, err := lockVaultPath(path)
	if err != nil {
		return err
	}
	defer unlock()
	actual, err := currentFileDigest(path)
	if err != nil {
		return err
	}
	if actual != expectedDigest {
		return ErrConflict
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func clearVaultFiles(path string, keys Keystore) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if keys != nil {
		_ = keys.Delete(KeyService, KeyAccount)
	}
	return nil
}

func writeFileAtomicIfMatch(path, expectedDigest string, data []byte) error {
	unlock, err := lockVaultPath(path)
	if err != nil {
		return err
	}
	defer unlock()
	return writeFileAtomicIfMatchLocked(path, expectedDigest, data)
}

func writeFileAtomicIfMatchLocked(path, expectedDigest string, data []byte) error {
	actual, err := currentFileDigest(path)
	if err != nil {
		return err
	}
	if actual != expectedDigest {
		return ErrConflict
	}
	return writeFileAtomic(path, data)
}

func writeFileAtomicIfMatchLockedWithKey(path, expectedDigest, _ string, data []byte) error {
	return writeFileAtomicIfMatchLocked(path, expectedDigest, data)
}

func writeFileAtomicUnconditional(path string, data []byte) error {
	unlock, err := lockVaultPath(path)
	if err != nil {
		return err
	}
	defer unlock()
	return writeFileAtomic(path, data)
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".vault-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		os.Remove(temporary)
		return err
	}
	if err := os.Chmod(temporary, 0o600); err != nil {
		os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		os.Remove(temporary)
		return err
	}
	return nil
}
