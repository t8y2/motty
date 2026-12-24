package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The detached file window's right-click menu refresh must relist the pane it
// was opened on, on the local and the remote side alike.
func TestSFTPWorkspaceContextMenuRefreshRelistsPane(t *testing.T) {
	state, w, remote, host, localDir := dualSFTPFixture(t, 1)
	hasRow := func(local bool, name string) bool {
		folder := w.folder(local)
		if folder == nil {
			return false
		}
		for _, row := range folder.rows {
			if row.entry.Name == name {
				return true
			}
		}
		return false
	}
	refreshViaMenu := func(local bool) {
		t.Helper()
		w.setActiveSide(sideIndex(local))
		rows := w.windowMenuRows()
		for i := range rows.count {
			entry := rows.entry(i)
			if entry.separator || entry.item.ID != hitSFTPWindowMenuRefresh {
				continue
			}
			if entry.item.Disabled {
				t.Fatal("context menu refresh is disabled")
			}
			w.clickFileMenuAction(entry.item.ID)
			return
		}
		t.Fatal("context menu has no refresh row")
	}

	if err := os.Mkdir(filepath.Join(localDir, "abc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if hasRow(true, "abc") {
		t.Fatal("fixture folder was listed before the refresh")
	}
	refreshViaMenu(true)
	dualWait(t, state, w, host.windows[0].view, func() bool { return hasRow(true, "abc") })

	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "arrived", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_500, 0)})
	remote.mu.Unlock()
	if hasRow(false, "arrived") {
		t.Fatal("fixture file was listed before the refresh")
	}
	refreshViaMenu(false)
	dualWait(t, state, w, host.windows[0].view, func() bool {
		view := w.testRemoteView()
		return view != nil && !view.busy && hasRow(false, "arrived")
	})
}
