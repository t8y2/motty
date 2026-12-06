//go:build windows

package workbench

import "testing"

// Windows keeps permissions as access control lists, so the panel offers no
// local mode to edit; the action hides rather than opening a dialog it cannot
// apply.
func TestLocalPermissionModeIsUnavailableOnWindows(t *testing.T) {
	if localChmodAvailable() {
		t.Fatal("Windows reported a local POSIX mode to edit")
	}
}
