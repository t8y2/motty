//go:build !js

package knownhosts

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// readKnownHostsFile reads the OpenSSH file. A missing file is empty.
func readKnownHostsFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// replaceKnownHosts replaces the file atomically, but only while it still
// holds original: another writer's change is a conflict, not a lost update.
func replaceKnownHosts(path string, original, replacement []byte, rename renameFile) (err error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".known_hosts-*")
	if err != nil {
		return fmt.Errorf("knownhosts: create temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		temporary.Close()
		if removeErr := os.Remove(temporaryPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) && err == nil {
			err = fmt.Errorf("knownhosts: remove temporary file: %w", removeErr)
		}
	}()

	if err = temporary.Chmod(0o600); err != nil {
		return fmt.Errorf("knownhosts: set temporary permissions: %w", err)
	}
	if _, err = temporary.Write(replacement); err != nil {
		return fmt.Errorf("knownhosts: write temporary file: %w", err)
	}
	if err = temporary.Sync(); err != nil {
		return fmt.Errorf("knownhosts: sync temporary file: %w", err)
	}
	if err = temporary.Close(); err != nil {
		return fmt.Errorf("knownhosts: close temporary file: %w", err)
	}

	current, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("knownhosts: verify source file: %w", readErr)
	}
	if !bytes.Equal(current, original) {
		return ErrChanged
	}
	if err = rename(temporaryPath, path); err != nil {
		return fmt.Errorf("knownhosts: replace file: %w", err)
	}
	return nil
}
