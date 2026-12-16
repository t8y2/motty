package workbench

import (
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPWorkspaceUpButtonPrecedesPath(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	for side := range 2 {
		up := dualHit(t, view, sftpWindowUp[side])
		address := dualHit(t, view, sftpWindowPathEdit[side])
		if up.Y >= address.Y+address.Height || up.Y+up.Height <= address.Y || up.X+up.Width > address.X {
			t.Errorf("side %d: up button %+v should be directly before path %+v", side, up, address)
		}
		if _, found := menuRowsLabel(w.headerMenuRows(side, 300), sftpWindowUp[side]); found {
			t.Errorf("side %d: compact overflow still duplicates the up button", side)
		}
	}
}

func TestSFTPWorkspaceParentRowUsesPaneNavigation(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	findParent := func(side int) (gfx.Hit, bool) {
		list := w.ui.listRows[side]
		for _, h := range view.Snapshot().Hits {
			if !h.Block && h.ID != sftpWindowUp[side] && h.Label == state.messages.SFTPUp &&
				h.Bounds.X == list.X && h.Bounds.Y < list.Y {
				return h, true
			}
		}
		return gfx.Hit{}, false
	}

	local, ok := findParent(sideIndex(true))
	if !ok {
		t.Fatal("local parent row is missing")
	}
	remote, ok := findParent(sideIndex(false))
	if !ok {
		t.Fatal("remote parent row is missing")
	}
	row := dualHit(t, view, dualRow(t, w, false, "docs"))
	if remote.Bounds.Y+remote.Bounds.Height != row.Y {
		t.Fatalf("parent and first entry should be flush: parent=%+v first=%+v", remote.Bounds, row)
	}
	if err := view.Click(row.X+12, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	remotePath := w.folder(false).path
	if err := view.Click(remote.Bounds.X+12, remote.Bounds.Y+remote.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if w.folder(false).path != remotePath || w.sideSelection(sideIndex(false)).count != 0 || w.drag.armed {
		t.Fatal("single click should clear file selection without navigating or arming a drag")
	}
	if hit, ok := findParent(sideIndex(false)); !ok || !hit.Selected {
		t.Fatal("parent row should be selected after a single click")
	}
	if err := view.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return !w.testRemoteView().busy && w.folder(false).path == "/home" })
	if w.folder(true).path != dir {
		t.Fatal("remote navigation unexpectedly changed the local pane")
	}
	if err := view.DoubleClick(local.Bounds.X+12, local.Bounds.Y+local.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return w.folder(true).path == filepath.Dir(dir) })
	if w.folder(false).path != "/home" {
		t.Fatal("local navigation unexpectedly changed the remote pane")
	}

	up := dualHit(t, view, sftpWindowUp[sideIndex(false)])
	if err := view.Click(up.X+up.Width/2, up.Y+up.Height/2); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return !w.testRemoteView().busy && w.folder(false).path == "/" })
	if !w.upDisabled(sideIndex(false)) {
		t.Fatal("root up button should be disabled")
	}
	if _, ok := findParent(sideIndex(false)); ok {
		t.Fatal("root has no parent row")
	}
}

func TestSFTPWorkspaceParentRowSpaceNavigatesUp(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	list := w.ui.listRows[sideIndex(false)]
	var parent gfx.Hit
	found := false
	for _, h := range view.Snapshot().Hits {
		if !h.Block && h.ID != sftpWindowUp[sideIndex(false)] && h.Label == state.messages.SFTPUp &&
			h.Bounds.X == list.X && h.Bounds.Y < list.Y {
			parent = h
			found = true
			break
		}
	}
	if !found {
		t.Fatal("remote parent row is missing")
	}
	if err := view.Click(parent.Bounds.X+12, parent.Bounds.Y+parent.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Keys("Space"); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return !w.testRemoteView().busy && w.folder(false).path == "/home" })
}
