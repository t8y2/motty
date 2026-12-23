//go:build darwin || linux || windows

package workbench

import (
	"testing"
)

// The address bar's copy button beside the favorite star copies the folder a
// side shows (#3549), without touching the click that starts editing the path.
func TestSFTPCopyAddressButtonCopiesCurrentPath(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	var copied string
	state.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}
	if view.active().path != "/home/test" {
		t.Fatalf("active folder is %q, want /home/test", view.active().path)
	}
	if !state.clickSFTPExtra(session, view, hitSFTPCopyAddress) {
		t.Fatal("the copy button press was not handled")
	}
	if copied != "/home/test" {
		t.Fatalf("copied %q, want the current directory /home/test", copied)
	}
	// The click that starts editing the path keeps its behavior: the copy
	// button must not have moved the folder into editing.
	if view.active().pathEditing {
		t.Fatal("copying left the path field editing")
	}
}
