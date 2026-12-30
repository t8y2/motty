//go:build js && wasm

package vault

import (
	"os"
	"sync"
)

// WebWriteOptions controls conditional preconditions and atomic vault clearing
// on the browser relay transport.
type WebWriteOptions struct {
	ExpectedDigest    string
	ExpectedKeyDigest string
	Conditional       bool
	ClearKey          bool
}

// SetWebFiles installs the browser's storage for the vault and its key file.
// The page calls it before the workbench opens the vault: load seeds a file the
// first time it is read, save writes the relay's file synchronously and reports
// whether the write is durable (a nil value removes it). Both may block their
// caller until the relay answers.
func SetWebFiles(load func(path string) ([]byte, error), save func(path string, data []byte) error) {
	SetWebFilesConditional(load, func(path string, _ WebWriteOptions, data []byte) error {
		if save == nil {
			return nil
		}
		return save(path, data)
	})
}

// SetWebFilesConditional installs browser storage that enforces WebWriteOptions
// preconditions on the relay and returns ErrConflict on HTTP 412.
func SetWebFilesConditional(load func(path string) ([]byte, error), save func(path string, opts WebWriteOptions, data []byte) error) {
	webVaultFiles.mu.Lock()
	webVaultFiles.load, webVaultFiles.save = load, save
	webVaultFiles.mu.Unlock()
}

var webVaultFiles struct {
	mu     sync.Mutex
	files  map[string][]byte
	loaded map[string]bool
	load   func(path string) ([]byte, error)
	save   func(path string, opts WebWriteOptions, data []byte) error
}

func lockVaultPath(string) (func(), error) {
	return func() {}, nil
}

// webData returns a file's bytes, reading it through the load hook once. The
// hook is called without the lock held: it may wait on the network.
func webData(path string) []byte {
	webVaultFiles.mu.Lock()
	if webVaultFiles.loaded[path] {
		data := webVaultFiles.files[path]
		webVaultFiles.mu.Unlock()
		return data
	}
	load := webVaultFiles.load
	webVaultFiles.mu.Unlock()
	var data []byte
	if load != nil {
		if loaded, err := load(path); err == nil {
			data = loaded
		}
	}
	webVaultFiles.mu.Lock()
	if webVaultFiles.loaded[path] {
		// Another reader got there first; keep what it read.
		data = webVaultFiles.files[path]
	} else {
		if webVaultFiles.files == nil {
			webVaultFiles.files = map[string][]byte{}
		}
		if webVaultFiles.loaded == nil {
			webVaultFiles.loaded = map[string]bool{}
		}
		webVaultFiles.files[path] = data
		webVaultFiles.loaded[path] = true
	}
	webVaultFiles.mu.Unlock()
	return data
}

func fileSize(path string) (int64, error) {
	data := webData(path)
	if data == nil {
		return 0, os.ErrNotExist
	}
	return int64(len(data)), nil
}

func readFile(path string) ([]byte, error) {
	data := webData(path)
	if data == nil {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), data...), nil
}

func currentFileDigest(path string) (string, error) {
	return contentDigest(webData(path)), nil
}

func liveFileDigest(path string) (string, error) {
	webVaultFiles.mu.Lock()
	load := webVaultFiles.load
	webVaultFiles.mu.Unlock()
	if load == nil {
		return currentFileDigest(path)
	}
	data, err := load(path)
	if err != nil {
		return "", err
	}
	return contentDigest(data), nil
}

func removeFile(path string) error {
	return removeWebFile(path, WebWriteOptions{})
}

func removeFileIfMatch(path, expectedDigest string) error {
	return removeWebFile(path, WebWriteOptions{ExpectedDigest: expectedDigest, Conditional: true})
}

func clearVaultFiles(path string, keys Keystore) error {
	if _, ok := keys.(fileKeyDigester); ok {
		if err := removeWebFile(path, WebWriteOptions{ClearKey: true}); err != nil {
			return err
		}
		if keyFile, ok := keyFilePath(keys); ok {
			webVaultFiles.mu.Lock()
			delete(webVaultFiles.files, keyFile)
			if webVaultFiles.loaded == nil {
				webVaultFiles.loaded = map[string]bool{}
			}
			webVaultFiles.loaded[keyFile] = true
			webVaultFiles.mu.Unlock()
		}
		return nil
	}
	if err := removeWebFile(path, WebWriteOptions{}); err != nil {
		return err
	}
	if keys != nil {
		_ = keys.Delete(KeyService, KeyAccount)
	}
	return nil
}

func keyFilePath(keys Keystore) (string, bool) {
	switch store := keys.(type) {
	case FileKeystore:
		return store.Path, store.Path != ""
	case FallbackKeystore:
		return store.File.Path, store.File.Path != ""
	default:
		return "", false
	}
}

func removeWebFile(path string, opts WebWriteOptions) error {
	webVaultFiles.mu.Lock()
	save := webVaultFiles.save
	webVaultFiles.mu.Unlock()
	if save != nil {
		if err := save(path, opts, nil); err != nil {
			return err
		}
	}
	webVaultFiles.mu.Lock()
	delete(webVaultFiles.files, path)
	if webVaultFiles.loaded == nil {
		webVaultFiles.loaded = map[string]bool{}
	}
	webVaultFiles.loaded[path] = true
	webVaultFiles.mu.Unlock()
	return nil
}

func writeFileAtomicIfMatch(path, expectedDigest string, data []byte) error {
	return writeWebFile(path, WebWriteOptions{ExpectedDigest: expectedDigest, Conditional: true}, data)
}

func writeFileAtomicIfMatchLocked(path, expectedDigest string, data []byte) error {
	return writeWebFile(path, WebWriteOptions{ExpectedDigest: expectedDigest, Conditional: true}, data)
}

func writeFileAtomicIfMatchLockedWithKey(path, expectedDigest, expectedKeyDigest string, data []byte) error {
	return writeWebFile(path, WebWriteOptions{
		ExpectedDigest:    expectedDigest,
		ExpectedKeyDigest: expectedKeyDigest,
		Conditional:       true,
	}, data)
}

func writeFileAtomicUnconditional(path string, data []byte) error {
	return writeWebFile(path, WebWriteOptions{}, data)
}

func writeFileAtomic(path string, data []byte) error {
	return writeWebFile(path, WebWriteOptions{}, data)
}

func writeWebFile(path string, opts WebWriteOptions, data []byte) error {
	webVaultFiles.mu.Lock()
	save := webVaultFiles.save
	webVaultFiles.mu.Unlock()
	if save != nil {
		if err := save(path, opts, append([]byte(nil), data...)); err != nil {
			return err
		}
	}
	webVaultFiles.mu.Lock()
	if webVaultFiles.files == nil {
		webVaultFiles.files = map[string][]byte{}
	}
	if webVaultFiles.loaded == nil {
		webVaultFiles.loaded = map[string]bool{}
	}
	webVaultFiles.files[path] = append([]byte(nil), data...)
	webVaultFiles.loaded[path] = true
	webVaultFiles.mu.Unlock()
	return nil
}
