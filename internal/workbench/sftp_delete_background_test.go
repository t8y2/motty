package workbench

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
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

func TestSFTPPartialDeleteRefreshesCurrentDescendant(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		force   bool
		busy    bool
		missing bool
	}{
		{name: "failure", err: os.ErrPermission},
		{name: "forced failure", err: os.ErrPermission, force: true},
		{name: "canceled", err: sftpclient.ErrCanceled},
		{name: "busy when canceled", err: sftpclient.ErrCanceled, busy: true},
		{name: "descendant removed", err: os.ErrPermission, missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			view := session.files
			state.navigateSFTPDirectory(view, "/home/test/docs")
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && view.path == "/home/test/docs" && sftpRowIndexOrNegative(view, "guide.md") >= 0
			})

			remote.mu.Lock()
			delete(remote.files, "/home/test/docs/guide.md")
			remote.entries["/home/test/docs"] = nil
			if tc.missing {
				remote.missing = map[string]bool{"/home/test/docs": true}
				delete(remote.entries, "/home/test/docs")
				remote.removeEntryLocked("/home/test", "docs")
			}
			remote.mu.Unlock()
			if tc.busy {
				state.listSFTP(view, view.path)
			}
			view.deleteTotal = 1
			view.deleteDir = "/home/test"
			view.deleteForce = tc.force
			state.finishSFTPDelete(view, sftpclient.Result{
				Operation: sftpclient.OperationRemoveDirectory,
				Path:      "/home/test/docs",
				Err:       tc.err,
				Removed:   1,
			})
			wantPath := "/home/test/docs"
			if tc.missing {
				wantPath = "/home/test"
			}
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && len(view.settleAfterDelete) == 0 &&
					view.path == wantPath && sftpRowIndexOrNegative(view, "guide.md") < 0
			})
			if tc.missing && sftpRowIndexOrNegative(view, "docs") >= 0 {
				t.Fatal("the vanished directory is still listed")
			}
			if tc.err == sftpclient.ErrCanceled && view.status != state.messages.SFTPCanceled {
				t.Fatalf("cancel status lost: %q", view.status)
			}
		})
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

// waitSFTPRemovalHeld waits until a removal has reached the held gate.
func waitSFTPRemovalHeld(t *testing.T, ready func(func() bool), remote *workbenchSFTPRemote) {
	t.Helper()
	ready(func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return remote.removeHeld > 0
	})
}

// A cancel holds for the whole selection. The entry already on the wire may
// still finish, but the entries after it are not queued (review on #2306).
func TestSFTPRemoteDeleteCancelHoldsForTheWholeSelection(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "zeta.txt", size: 4, mode: 0o644, when: time.Unix(1_700_000_500, 0)})
	remote.files["/home/test/zeta.txt"] = []byte("zeta")
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "zeta.txt") >= 0
	})

	clickSFTPRow(t, state, view, "notes.txt")
	clickSFTPRow(t, state, view, "zeta.txt")
	release := holdSFTPRemovals(t, remote)
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTPRemovalHeld(t, func(ready func() bool) {
		waitSFTP(t, state, session, func(*sftpView) bool { return ready() })
	}, remote)

	// The first file is past the cancel check and on the wire: it succeeds.
	state.cancelSFTPOperation(view)
	release()
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.deletingRemote() && !view.busy && view.status == state.messages.SFTPCanceled
	})
	remote.mu.Lock()
	_, notesExist := remote.files["/home/test/notes.txt"]
	_, zetaExists := remote.files["/home/test/zeta.txt"]
	remote.mu.Unlock()
	if notesExist {
		t.Fatal("the entry that was on the wire was not removed")
	}
	if !zetaExists || sftpRowIndexOrNegative(view, "zeta.txt") < 0 {
		t.Fatalf("the canceled deletion went on to the next entry: remote=%v rows=%v", zetaExists, rowNames(view.rows))
	}
}

// Switching sudo replaces the worker. The deletion running on the old one is
// settled: the panel does not stay "deleting" and accepts a new deletion, and
// the old worker's late result changes nothing (review on #2306).
func TestSFTPRemoteDeleteSettlesWhenSudoReplacesTheWorker(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files

	clickSFTPRow(t, state, view, "docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.prefetching) == 0 })
	release := holdSFTPRemovals(t, remote)
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTPRemovalHeld(t, func(ready func() bool) {
		waitSFTP(t, state, session, func(*sftpView) bool { return ready() })
	}, remote)

	old := view.worker
	state.switchSudoSFTP(session, view, "", false)
	if view.worker == old {
		t.Fatal("the sudo switch kept the old worker")
	}
	if view.deletingRemote() {
		t.Fatal("the panel stayed deleting after its worker was replaced")
	}
	if len(state.fileNotices.items) == 0 || state.fileNotices.items[len(state.fileNotices.items)-1].kind != components.ToastWarning {
		t.Fatalf("the abandoned deletion was not reported: %+v", state.fileNotices.items)
	}
	release()
	<-old.Done()
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	if view.deletingRemote() {
		t.Fatal("the old worker's result revived the deletion")
	}

	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPDelete)
	if view.dialog != sftpDialogDelete {
		t.Fatalf("a new deletion is refused after the worker was replaced: dialog %v", view.dialog)
	}
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.deletingRemote() && !view.busy && sftpRowIndexOrNegative(view, "notes.txt") < 0
	})
}

// A file window that reconnects replaces its worker too. Its deletion is
// settled the same way, and the window offers the deletion's own cancel while
// it runs (review on #2306).
func TestSFTPWindowReconnectSettlesARunningDeletion(t *testing.T) {
	state, source, w, remote, _ := openSFTPTabFixture(t)
	view := w.view
	view.local = false
	index := sftpRowIndexOrNegative(view, "docs")
	if index < 0 {
		t.Fatalf("no docs row: %v", rowNames(view.rows))
	}
	view.rows[index].selected = true
	release := holdSFTPRemovals(t, remote)
	state.openSFTPDialog(view, sftpDialogDelete)
	if view.dialog != sftpDialogDelete || len(view.dialogEntries) != 1 {
		t.Fatalf("delete dialog = %v entries %d", view.dialog, len(view.dialogEntries))
	}
	state.startSFTPDelete(view, false)
	waitSFTPRemovalHeld(t, func(ready func() bool) { waitSFTPTab(t, state, w, ready) }, remote)

	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	if !canvasHasText(&canvas, state.messages.SFTPCancelTransfer) {
		t.Fatal("the file window offers no cancel while a deletion runs")
	}

	old := view.worker
	w.reconnectBrowser(source)
	if view.worker == old || view.deletingRemote() {
		t.Fatalf("reconnect left the deletion running: new worker %v, deleting %v", view.worker != old, view.deletingRemote())
	}
	release()
	<-old.Done()
	waitSFTPTab(t, state, w, func() bool { return !view.busy && sftpRowIndexOrNegative(view, "docs") >= 0 })
	if view.deletingRemote() {
		t.Fatal("the old worker's result revived the deletion")
	}
	// The reconnect read the folder again; choose the row anew.
	view.local = false
	view.rows[sftpRowIndexOrNegative(view, "docs")].selected = true
	state.openSFTPDialog(view, sftpDialogDelete)
	if view.dialog != sftpDialogDelete {
		t.Fatalf("a new deletion is refused after the reconnect: dialog %v", view.dialog)
	}
	state.closeSFTPDialog(view)
}
