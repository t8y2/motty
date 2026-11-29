//go:build windows

package workbench

// localChmodAvailable reports whether this computer's files carry a POSIX mode
// the permissions dialog can edit. Windows keeps permissions as access control
// lists instead, so the panel offers no permissions action for local files.
func localChmodAvailable() bool { return false }

// localFileSystemReadOnly reports the failure a change gets on a mount that
// carries no writes at all: Windows reports one as an access denial, which the
// panel already explains.
func localFileSystemReadOnly(error) bool { return false }
