package workbench

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// Deleting a large remote folder takes as many round trips as the folder
// holds entries. The panel must stay usable meanwhile (issue #2293): the
// toolbar stays enabled and the folder can still be read again, while the
// removal keeps going on the server.
func TestSFTPRemoteFolderDeleteKeepsThePanelUsable(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files

	clickSFTPRow(t, state, view, "docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.prefetching) == 0 })
	release := holdSFTPRemovals(t, remote)
	docsReads := remote.readCount("/home/test/docs")

	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	// The walk has read the folder and is now held at its first removal.
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return remote.readCount("/home/test/docs") > docsReads
	})
	if view.busy {
		t.Fatal("a remote folder deletion locks the files panel until it ends")
	}

	before := remote.readCount("/home/test")
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return remote.readCount("/home/test") > before && !view.busy
	})
	if !view.deletingRemote() {
		t.Fatal("the deletion ended while its removals were held")
	}

	release()
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.deletingRemote() && !view.busy && sftpRowIndexOrNegative(view, "docs") < 0
	})
	remote.mu.Lock()
	_, docsExist := remote.entries["/home/test/docs"]
	remote.mu.Unlock()
	if docsExist {
		t.Fatal("the folder is still on the server")
	}
}

// holdSFTPRemovals makes every removal on remote wait until the returned
// release is called; the test's cleanup releases it too.
func holdSFTPRemovals(t *testing.T, remote *workbenchSFTPRemote) func() {
	t.Helper()
	gate := make(chan struct{})
	released := false
	release := func() {
		if !released {
			released = true
			close(gate)
		}
	}
	t.Cleanup(release)
	remote.mu.Lock()
	remote.removeGate = gate
	remote.mu.Unlock()
	return release
}

// addSFTPFolder puts a folder holding one file under /home/test and lists the
// panel's folder again so its row is there.
func addSFTPFolder(t *testing.T, state *State, session *Session, remote *workbenchSFTPRemote, name string) {
	t.Helper()
	folder := "/home/test/" + name
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: name, mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_400, 0)})
	remote.entries[folder] = []os.FileInfo{workbenchFileInfo{name: "keep.txt", size: 4, mode: 0o644, when: time.Unix(1_700_000_400, 0)}}
	remote.files[folder+"/keep.txt"] = []byte("keep")
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, name) >= 0
	})
}

// The user may open another folder while a deletion runs. The entries still
// leave the folder they were chosen in, not the one shown when the next of
// them is queued, and the folder now shown keeps its rows.
func TestSFTPRemoteDeleteKeepsItsFolderWhileTheUserBrowses(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	addSFTPFolder(t, state, session, remote, "other")

	clickSFTPRow(t, state, view, "notes.txt")
	clickSFTPRow(t, state, view, "docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.prefetching) == 0 })
	release := holdSFTPRemovals(t, remote)
	docsReads := remote.readCount("/home/test/docs")
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return remote.readCount("/home/test/docs") > docsReads
	})

	state.navigateSFTPDirectory(view, "/home/test/other")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/other" && sftpRowIndexOrNegative(view, "keep.txt") >= 0
	})
	// A second deletion waits for the first.
	clickSFTPRow(t, state, view, "keep.txt")
	state.Click(hitSFTPDelete)
	if view.dialog != sftpDialogNone {
		t.Fatalf("a second deletion was offered while the first runs: dialog %v", view.dialog)
	}

	release()
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.deletingRemote() && !view.busy })
	remote.mu.Lock()
	_, notesExist := remote.files["/home/test/notes.txt"]
	_, docsExist := remote.entries["/home/test/docs"]
	_, keepExists := remote.files["/home/test/other/keep.txt"]
	remote.mu.Unlock()
	if notesExist || docsExist {
		t.Fatalf("the deletion left its entries behind: notes=%v docs=%v", notesExist, docsExist)
	}
	if !keepExists {
		t.Fatal("the deletion removed a file of the folder the user opened meanwhile")
	}
	if view.path != "/home/test/other" || sftpRowIndexOrNegative(view, "keep.txt") < 0 {
		t.Fatalf("the folder shown changed: path %q rows %v", view.path, rowNames(view.rows))
	}

	state.navigateSFTPDirectory(view, "/home/test")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test" && sftpRowIndexOrNegative(view, "other") >= 0
	})
	if sftpRowIndexOrNegative(view, "docs") >= 0 || sftpRowIndexOrNegative(view, "notes.txt") >= 0 {
		t.Fatalf("the deleted entries came back: %v", rowNames(view.rows))
	}
}

// A folder the user opened inside the one being deleted is gone when the
// deletion ends; the panel goes back to the folder the deletion started in.
func TestSFTPRemoteDeleteLeavesAFolderItRemoved(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files

	clickSFTPRow(t, state, view, "docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.prefetching) == 0 })
	release := holdSFTPRemovals(t, remote)
	docsReads := remote.readCount("/home/test/docs")
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return remote.readCount("/home/test/docs") > docsReads
	})
	state.navigateSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/docs"
	})

	release()
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.deletingRemote() && !view.busy && view.path == "/home/test"
	})
	if sftpRowIndexOrNegative(view, "docs") >= 0 {
		t.Fatalf("the removed folder is still listed: %v", rowNames(view.rows))
	}
}

// Canceling from the status line stops the deletion only: the connection the
// panel shares with transfers stays open, and what was not removed stays.
func TestSFTPRemoteDeleteCancelStopsOnlyTheDeletion(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files

	clickSFTPRow(t, state, view, "docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.prefetching) == 0 })
	release := holdSFTPRemovals(t, remote)
	docsReads := remote.readCount("/home/test/docs")
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return remote.readCount("/home/test/docs") > docsReads
	})

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1200})
	if !canvasHasText(&canvas, state.messages.SFTPCancelTransfer) {
		t.Fatal("the status line offers no cancel while the deletion runs")
	}
	if !canvasHasText(&canvas, fmt.Sprintf(state.messages.SFTPDeletingFmt, "docs")) {
		t.Fatal("the status line does not say what is being deleted")
	}
	state.cancelSFTPOperation(view)
	release()
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.deletingRemote() && !view.busy && view.status == state.messages.SFTPCanceled
	})
	remote.mu.Lock()
	_, docsExist := remote.entries["/home/test/docs"]
	closed := remote.closed
	remote.mu.Unlock()
	if !docsExist || sftpRowIndexOrNegative(view, "docs") < 0 {
		t.Fatalf("the canceled deletion still removed the folder: remote=%v rows=%v", docsExist, rowNames(view.rows))
	}
	if closed {
		t.Fatal("canceling the deletion closed the connection")
	}
}
