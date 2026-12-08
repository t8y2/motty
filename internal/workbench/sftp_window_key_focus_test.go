package workbench

import (
	"path"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPWindowIgnoresFileListKeysOutsideFileList(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	view.Driver().Pump()
	view.Rest()

	remote := w.folder(false)
	if len(remote.rows) < 2 {
		t.Fatalf("remote pane has %d rows, want at least 2", len(remote.rows))
	}
	w.activeLocal, w.view.local = false, false
	remote.selectRow(0, 0)
	startPath := remote.path

	outsideTargets := []struct {
		name   string
		target gfx.ID
	}{
		{name: "queue row", target: sftpWindowQueueRows.At(1)},
		{name: "directory tree row", target: sftpWindowTreeRows[1].At(0)},
		{name: "directory tree disclosure", target: sftpWindowTreeDisclosures[1].At(0)},
		{name: "directory tree toggle", target: sftpWindowTreeToggle[1]},
		{name: "refresh button", target: sftpWindowRefresh[1]},
		{name: "show hidden button", target: sftpWindowHidden[1]},
		{name: "zero target", target: gfx.ID{}},
	}
	keys := []gfx.Key{
		gfx.KeyDelete,
		gfx.KeyBackspace,
		gfx.KeyF2,
		gfx.KeyF5,
		gfx.KeyDown,
		gfx.KeyUp,
		gfx.KeyHome,
		gfx.KeyEnd,
		gfx.KeyPageUp,
		gfx.KeyPageDown,
	}

	for _, tc := range outsideTargets {
		for _, key := range keys {
			res := w.key(gfx.KeyEvent{Target: tc.target, Key: key})
			if res.Handled {
				t.Fatalf("%s + key %v was handled outside file list: %+v", tc.name, key, res)
			}
			if w.view.dialog != sftpDialogNone {
				t.Fatalf("%s + key %v opened dialog %d", tc.name, key, w.view.dialog)
			}
			if w.view.rename != nil {
				t.Fatalf("%s + key %v started inline rename", tc.name, key)
			}
			if remote.path != startPath {
				t.Fatalf("%s + key %v navigated remote path from %q to %q", tc.name, key, startPath, remote.path)
			}
			if remote.selected != 0 {
				t.Fatalf("%s + key %v changed remote selection from 0 to %d", tc.name, key, remote.selected)
			}
			if transfers := w.view.worker.Transfers(nil); len(transfers) != 0 {
				t.Fatalf("%s + key %v queued %d transfers", tc.name, key, len(transfers))
			}
		}
	}
}

func TestSFTPWindowFileListKeysWorkInsideFileList(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	view.Driver().Pump()
	view.Rest()

	remote := w.folder(false)
	if len(remote.rows) < 2 {
		t.Fatalf("remote pane has %d rows, want at least 2", len(remote.rows))
	}
	w.activeLocal, w.view.local = false, false
	remote.selectRow(0, 0)
	row := w.rowID(1, 0)

	// Delete on a file row opens the delete confirmation dialog.
	if res := w.key(gfx.KeyEvent{Target: row, Key: gfx.KeyDelete}); !res.Handled || w.view.dialog != sftpDialogDelete {
		t.Fatalf("Delete on file row = %+v, dialog = %d", res, w.view.dialog)
	}
	w.owner.closeSFTPDialog(w.view)

	// F2 on a file row begins inline rename.
	if res := w.key(gfx.KeyEvent{Target: row, Key: gfx.KeyF2}); !res.Handled || w.view.rename == nil {
		t.Fatalf("F2 on file row = %+v, rename = %+v", res, w.view.rename)
	}
	w.view.rename = nil

	// Backspace on the list container itself navigates to the parent folder.
	wantParent := path.Dir(remote.path)
	if res := w.key(gfx.KeyEvent{Target: sftpWindowList[1], Key: gfx.KeyBackspace}); !res.Handled {
		t.Fatalf("Backspace on list container was not handled: %+v", res)
	}
	dualWait(t, w.owner, w, view, func() bool { return remote.path == wantParent })
}
