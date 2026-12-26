//go:build js && wasm

package vault

import (
	"os"
	"sync"
)

// SetWebFiles installs the browser's storage for the vault and its key file.
// The page calls it before the workbench opens the vault: load seeds a file the
// first time it is read, save writes the relay's file synchronously and reports
// whether the write is durable (a nil value removes it). Both may block their
// caller until the relay answers.
func SetWebFiles(load func(path string) ([]byte, error), save func(path string, data []byte) error) {
	webVaultFiles.mu.Lock()
	webVaultFiles.load, webVaultFiles.save = load, save
	webVaultFiles.mu.Unlock()
}

var webVaultFiles struct {
	mu     sync.Mutex
	files  map[string][]byte
	loaded map[string]bool
	load   func(path string) ([]byte, error)
	save   func(path string, data []byte) error
}

func invalidateWebCache() {
	webVaultFiles.mu.Lock()
	webVaultFiles.files = nil
	webVaultFiles.loaded = nil
	webVaultFiles.mu.Unlock()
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

func removeFile(path string) error {
	webVaultFiles.mu.Lock()
	save := webVaultFiles.save
	webVaultFiles.mu.Unlock()
	if save != nil {
		if err := save(path, nil); err != nil {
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

func writeFileAtomic(path string, data []byte) error {
	webVaultFiles.mu.Lock()
	save := webVaultFiles.save
	webVaultFiles.mu.Unlock()
	if save != nil {
		if err := save(path, append([]byte(nil), data...)); err != nil {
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
