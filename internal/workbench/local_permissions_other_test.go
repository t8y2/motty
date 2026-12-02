//go:build !windows

package workbench

import (
	"os"
	"syscall"
	"testing"
)

// The platform predicate the panel asks before it offers to change this
// computer's permissions.
func TestLocalPermissionModeIsAvailableOnThisPlatform(t *testing.T) {
	if !localChmodAvailable() {
		t.Fatal("a POSIX platform reported no local mode to edit")
	}
}

// A local change explains the same failures the server's dialog does, and the
// read-only mount has a wording of its own.
func TestLocalPermissionFailureIsExplained(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	readOnly := &os.PathError{Op: "rename", Path: "/ro/report.txt", Err: syscall.EROFS}
	if got := state.localFileError(readOnly); got != state.messages.SFTPErrReadOnlyLocation {
		t.Fatalf("read-only mount explained as %q", got)
	}
	denied := &os.PathError{Op: "chmod", Path: "/root/report.txt", Err: syscall.EACCES}
	if got := state.localFileError(denied); got != state.messages.SFTPErrPermissionDenied {
		t.Fatalf("access denial explained as %q", got)
	}
	taken := &os.PathError{Op: "rename", Path: "/dir/report.txt", Err: os.ErrExist}
	if got := state.localFileError(taken); got != state.messages.SFTPErrDirectoryExists {
		t.Fatalf("existing destination explained as %q", got)
	}
}
