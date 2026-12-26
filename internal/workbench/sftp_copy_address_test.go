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

// The painted panel routes the copy press through the click dispatch like a
// real click on the button does.
func TestSFTPCopyAddressPanelPointerHit(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	var copied string
	state.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}
	state.Click(hitSFTPCopyAddress)
	if copied != "/home/test" {
		t.Fatalf("copied %q, want the current directory /home/test", copied)
	}
}

// The detached window's places row routes its copy button to the visible tab's
// path and activates the pressed side.
func TestSFTPCopyAddressWindowRoute(t *testing.T) {
	state, _, w, _, remote, _, _ := openSFTPWorkspaceFixture(t)
	w.activeSide = 0
	var copied string
	state.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}
	if tab := w.visibleTabOn(1); tab == nil {
		t.Fatal("the remote pane has no visible tab")
	} else if tab.view.active().path == "" {
		t.Fatal("the remote tab has no folder path")
	}
	w.click(sftpPanePlacesCopy[1])
	if copied != remote.view.active().path {
		t.Fatalf("window copied %q, want %q", copied, remote.view.active().path)
	}
	if w.activeSide != 1 {
		t.Fatalf("active side %d, want the pressed side 1", w.activeSide)
	}
}

// Clicking the path selects all of its text (#3549), so a copy or an overwrite
// needs no extra drag.
func TestSFTPPathEditingStartsSelected(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	folder := session.files.active()
	if result := state.startSFTPPathEditing(session.files); !result.Handled {
		t.Fatal("starting path editing was not handled")
	}
	selection := folder.pathInput().Selection()
	if selection.Start != 0 || selection.End != len([]rune(folder.path)) {
		t.Fatalf("selection %d..%d, want the whole path selected", selection.Start, selection.End)
	}
}
