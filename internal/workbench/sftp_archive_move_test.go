package workbench

import "testing"

func TestRemoteMoveDialogRespectsCompressionDestination(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/home/test/other"] = nil
	remote.mu.Unlock()
	view := session.files
	view.compression = newSFTPCompression("docs", false, view.path, []string{"docs"}, "docs.zip")
	view.extracting = true
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPMove)
	replaceSFTPDialogText(t, state, "docs")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogMove || view.busy || view.dialogError != state.messages.Tools.CompressReserved {
		t.Fatalf("move into a folder being compressed: dialog=%v, busy=%t, error=%q", view.dialog, view.busy, view.dialogError)
	}
	replaceSFTPDialogText(t, state, "other")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && sftpRowIndexOrNegative(view, "notes.txt") < 0 })
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if _, moved := remote.files["/home/test/other/notes.txt"]; !moved {
		t.Fatal("move to an unrelated folder did not reach its destination")
	}
}
