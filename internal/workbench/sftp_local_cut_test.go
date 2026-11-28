package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"motty/internal/sftpclient"
)

// The issue this covers: the file panel offered copying, but no way to move a
// file it shows. A cut now records the rows, and the next paste renames them.
func TestLocalCutPastesAsAMove(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")

	if !state.cutSFTPSelection(view) {
		t.Fatal("a local selection was not cut")
	}
	clip := state.sftpRemoteClipboard()
	if !clip.cut || !clip.local || len(clip.entries) != 1 || clip.entries[0].Name != "report.txt" {
		t.Fatalf("cut clipboard = %+v", clip)
	}
	if !state.sftpCutRow(&view.lfolder, clip.entries[0]) {
		t.Fatal("the cut row does not read as picked up")
	}

	// Pasting into the subfolder moves the file out of the folder it was cut
	// from, rather than leaving a copy behind.
	sub := filepath.Join(dir, "photos")
	if err := state.listLocal(view, sub); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return view.lfolder.path == sub })
	if !state.pasteSFTPClipboard(view) {
		t.Fatalf("paste after a cut was not taken: %q", view.status)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.localBusy })

	if _, err := os.Stat(filepath.Join(sub, "report.txt")); err != nil {
		t.Fatalf("the cut file is not in the target folder: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("the cut file is still at its source: %v", err)
	}
	if !state.sftpRemoteClipboard().empty() {
		t.Fatal("the paste kept the cut on the clipboard")
	}
}

// A row is either copied or cut: the last gesture wins, as a file manager's
// clipboard works.
func TestLocalCopyAndCutReplaceEachOther(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	state.options.SetClipboardFiles = func([]string) error { return nil }
	clickSFTPLocalRow(t, state, view, "report.txt")

	if !state.cutSFTPSelection(view) {
		t.Fatal("the local selection was not cut")
	}
	if _, err := state.copySFTPSelection(view); err != nil {
		t.Fatal(err)
	}
	if clip := state.sftpRemoteClipboard(); clip.cut || !clip.empty() {
		t.Fatalf("a copy after a cut kept the cut: %+v", clip)
	}

	if !state.cutSFTPSelection(view) {
		t.Fatal("the local selection was not cut again")
	}
	if clip := state.sftpRemoteClipboard(); !clip.cut {
		t.Fatalf("a cut after a copy did not take: %+v", clip)
	}
}

// A server's rows keep their own move dialog, so the menu offers no cut there.
// The local side offers both, and the shortcut is bound for it.
func TestCutIsOfferedOnlyForLocalRows(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")
	if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuCutFiles] {
		t.Fatal("a local selection has no cut action")
	}
	if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuPasteFiles] {
		t.Fatal("a cut local selection cannot be pasted")
	}

	state.Click(hitSFTPPaneToggle)
	if view.local {
		t.Fatal("the panel did not go back to the server side")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	clickSFTPRow(t, state, view, "notes.txt")
	if sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuCutFiles] {
		t.Fatal("the server side offers a cut it cannot honour")
	}
	if chord := state.shortcuts.chords.Chord(shortcutCut); !chord.Valid() || shortcutCut.String() != "cut" {
		t.Fatalf("cut binding = %+v, name %q", chord, shortcutCut.String())
	}
}

// Handing a cut to a server copies it, because the server never learns where
// the originals were, and the panel says so.
func TestCutHandedToAServerCopies(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")
	if !state.cutSFTPSelection(view) {
		t.Fatal("the local selection was not cut")
	}

	state.Click(hitSFTPPaneToggle)
	if view.local {
		t.Fatal("the panel did not go back to the server side")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	target := view.active().path
	if !state.pasteSFTPClipboard(view) {
		t.Fatal("a cut was not pasted onto the server")
	}
	if want := fmt.Sprintf(state.messages.SFTPCutCopiedFmt, 1, target); state.status != want {
		t.Fatalf("paste status = %q, want %q", state.status, want)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	remote.mu.Lock()
	_, copied := remote.files["/home/test/report.txt"]
	remote.mu.Unlock()
	if !copied {
		t.Fatal("the cut file was not copied to the server")
	}
	if _, err := os.Stat(filepath.Join(dir, "report.txt")); err != nil {
		t.Fatalf("the local original went away: %v", err)
	}
}
