// Package sqlitefile prepares private database files without bypassing SQLite's locks.
package sqlitefile

import (
	"errors"
	"os"
	"path/filepath"
)

// Prepare creates a missing database with private permissions. Never open
// and close an existing database outside SQLite: on Unix even closing a
// read-only descriptor drops this process's POSIX locks on the file.
func Prepare(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if errors.Is(err, os.ErrExist) {
		return CheckWritable(path)
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// CheckWritable checks an existing database without creating it or
// opening an extra descriptor that would interfere with SQLite's locks.
func CheckWritable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	// SQLite can fall back to a read-only connection. A writable store
	// must refuse a read-only file before tightening its permissions.
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 == 0 {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
	}
	return nil
}
