//go:build js

package pins

import (
	"errors"
	"sync"
)

// A page has no files, so the pin file lives wherever the platform puts it.
// The relay serves it beside the other persisted state; a build without a
// backend keeps pins for this page only.
var (
	webMu   sync.Mutex
	webLoad func() ([]byte, error)
	webSave func([]byte) error
	webData []byte
)

// SetWebFile installs the store behind the pin file: load returns its current
// contents, and save replaces them. Nil leaves the pins in memory only.
func SetWebFile(load func() ([]byte, error), save func([]byte) error) {
	webMu.Lock()
	defer webMu.Unlock()
	webLoad, webSave = load, save
	if load != nil {
		if data, err := load(); err == nil {
			webData = data
		}
	}
}

func readPinFile(string) ([]byte, error) {
	webMu.Lock()
	defer webMu.Unlock()
	if webLoad == nil && webData == nil {
		return nil, nil
	}
	return append([]byte(nil), webData...), nil
}

func writePinFile(_ string, data []byte) error {
	webMu.Lock()
	defer webMu.Unlock()
	if webSave == nil {
		webData = append([]byte(nil), data...)
		return nil
	}
	if err := webSave(append([]byte(nil), data...)); err != nil {
		return errors.New("pins: the relay did not save the server identities: " + err.Error())
	}
	webData = append([]byte(nil), data...)
	return nil
}
