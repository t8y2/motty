//go:build !unix && !js

package sftpsync

import (
	"errors"
	"os"
)

// syncDir is a no-op on non-Unix platforms (such as Windows) where opening a
// directory for fsync is not supported.
func syncDir(string) error {
	return nil
}

func sameDevice(string, string) bool {
	return true
}

func isIgnorableAncestorSyncErr(err error) bool {
	return errors.Is(err, os.ErrPermission)
}
