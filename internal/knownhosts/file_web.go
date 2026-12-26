//go:build js && wasm

package knownhosts

import (
	"bytes"
	"errors"
	"strings"
	"sync"
)

// A page has no known_hosts file. The relay keeps the records; this package
// holds the page's copy so the management page and the connections read and
// write one document.
var webFile struct {
	mu     sync.Mutex
	data   []byte
	loaded bool
	load   func() ([]byte, error)
	save   func(path string, data []byte) error
}

// SetWebFile installs where the page's known_hosts contents come from and where
// a rewrite goes. load runs once, here; save is told after the page's copy
// changed.
func SetWebFile(load func() ([]byte, error), save func(path string, data []byte) error) {
	webFile.mu.Lock()
	webFile.load, webFile.save = load, save
	data := []byte(nil)
	if load != nil {
		if seeded, err := load(); err == nil {
			data = append([]byte(nil), seeded...)
		}
	}
	webFile.data, webFile.loaded = data, true
	webFile.mu.Unlock()
}

// SetWebLines replaces the page's copy, for the connection side that writes a
// newly trusted key.
func SetWebLines(lines []string) {
	text := strings.Join(lines, "\n")
	if text != "" {
		text += "\n"
	}
	webFile.mu.Lock()
	webFile.data = []byte(text)
	webFile.loaded = true
	webFile.mu.Unlock()
}

// WebLines returns the page's copy as lines, for the connection side.
func WebLines() []string {
	webFile.mu.Lock()
	defer webFile.mu.Unlock()
	text := strings.TrimSpace(string(webFile.data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// ReloadWeb refreshes the page's copy from the relay's load hook so entries
// merged server-side become visible to both the management page and SSH.
func ReloadWeb() ([]string, error) {
	webFile.mu.Lock()
	load := webFile.load
	webFile.mu.Unlock()
	if load == nil {
		return nil, nil
	}
	data, err := load()
	if err != nil {
		return nil, err
	}
	webFile.mu.Lock()
	webFile.data = append([]byte(nil), data...)
	webFile.loaded = true
	webFile.mu.Unlock()
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

func readKnownHostsFile(string) ([]byte, error) {
	webFile.mu.Lock()
	defer webFile.mu.Unlock()
	if !webFile.loaded {
		return nil, errors.New("knownhosts: the page has no relay")
	}
	return append([]byte(nil), webFile.data...), nil
}

// replaceKnownHosts swaps the page's copy, refusing a rewrite of a document
// that has moved since it was read.
func replaceKnownHosts(path string, original, replacement []byte, _ renameFile) error {
	webFile.mu.Lock()
	if !webFile.loaded {
		webFile.mu.Unlock()
		return errors.New("knownhosts: the page has no relay")
	}
	if !bytes.Equal(webFile.data, original) {
		webFile.mu.Unlock()
		return ErrChanged
	}
	webFile.data = append([]byte(nil), replacement...)
	save := webFile.save
	webFile.mu.Unlock()
	if save != nil {
		return save(path, replacement)
	}
	return nil
}
