//go:build !windows

package workbench

import (
	"errors"
	"syscall"
)

// localChmodAvailable reports whether this computer's files carry a POSIX mode
// the permissions dialog can edit.
func localChmodAvailable() bool { return true }

// localFileSystemReadOnly reports the failure a change gets on a mount that
// carries no writes at all.
func localFileSystemReadOnly(err error) bool { return errors.Is(err, syscall.EROFS) }
