//go:build unix

package sftpsync

import (
	"errors"
	"os"
	"syscall"
)

// syncDir flushes directory metadata (rename/unlink entries) to stable storage.
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// sameDevice reports whether paths a and b reside on the same filesystem so
// ancestor syncing does not cross mountpoint boundaries.
func sameDevice(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false
	}
	sa, okA := ia.Sys().(*syscall.Stat_t)
	sb, okB := ib.Sys().(*syscall.Stat_t)
	if !okA || !okB {
		return true
	}
	return sa.Dev == sb.Dev
}

// isIgnorableAncestorSyncErr reports whether an error syncing a pre-existing
// system ancestor directory (such as a 0711 /home or read-only rootfs mount)
// should be skipped rather than aborting writes inside a writable subdirectory.
func isIgnorableAncestorSyncErr(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EOPNOTSUPP)
}
