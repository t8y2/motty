//go:build !js

package pins

import (
	"os"
	"path/filepath"
)

// readPinFile reads the pin file. A missing file is empty.
func readPinFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

// writePinFile replaces the pin file atomically, creating its directory.
func writePinFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
