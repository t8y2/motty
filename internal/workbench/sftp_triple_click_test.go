package workbench

import (
	"os"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// nestSFTPFolder gives the fixture's docs folder a folder of its own at the
// top, where a third press on docs lands once docs is open.
func nestSFTPFolder(remote *workbenchSFTPRemote) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	inner := workbenchFileInfo{name: "inner", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_300, 0)}
	remote.entries["/home/test/docs"] = append([]os.FileInfo{inner}, remote.entries["/home/test/docs"]...)
	remote.entries["/home/test/docs/inner"] = nil
}

// A triple click on a folder in the file panel enters that folder once: the
// third press selects the row it lands on there instead of opening it (#1921).
func TestSFTPTripleClickEntersOneFolder(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	nestSFTPFolder(remote)
	view := session.files
	press := func(index, clicks int) {
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks,
			Target: contextID(hitSFTPEntryList.At(index - view.first)),
		})
	}
	docs := sftpRowIndex(t, view, "docs")
	press(docs, 1)
	press(docs, 2)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/docs" && len(view.rows) == 2
	})

	inner := sftpRowIndex(t, view, "inner")
	press(inner, 3)
	for range 20 {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if view.busy || view.path != "/home/test/docs" {
		t.Fatalf("the third press left the panel at %q (busy %v), want /home/test/docs", view.path, view.busy)
	}
	if !view.rows[inner].selected || selectedSFTPCount(view) != 1 {
		t.Fatalf("the third press did not select only the row it landed on: %+v", view.rows)
	}
}

// The file transfer window answers a triple click the same way (#1921).
func TestSFTPWindowTripleClickEntersOneFolder(t *testing.T) {
	state, _, w, remote, _ := openSFTPTabFixture(t)
	nestSFTPFolder(remote)
	press := func(index, clicks int) {
		w.pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks,
			Target: sftpWindowRows[1].At(index),
		})
		w.pointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, ClickCount: clicks,
			Target: sftpWindowRows[1].At(index),
		})
	}
	docs := rowIndexByName(t, w, false, "docs")
	press(docs, 1)
	press(docs, 2)
	waitSFTPTab(t, state, w, func() bool {
		return !w.view.busy && w.view.path == "/home/test/docs" && len(w.view.rows) == 2
	})

	inner := rowIndexByName(t, w, false, "inner")
	press(inner, 3)
	for range 20 {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.view.busy || w.view.path != "/home/test/docs" {
		t.Fatalf("the third press left the window at %q (busy %v), want /home/test/docs", w.view.path, w.view.busy)
	}
	if !w.view.rows[inner].selected {
		t.Fatal("the third press did not select the row it landed on")
	}
}
