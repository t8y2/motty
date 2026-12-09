package workbench

import (
	"path/filepath"
	"testing"
)

// The file panel's display choices are shared like the other settings: a
// computer that changes how the transfer panes lay out, open and list files
// changes it everywhere. Paths stay with the computer they name.
func TestFilePanelDisplayChoicesSyncToAnotherComputer(t *testing.T) {
	server, _ := newFakeDAV(t)
	source, _, _ := backupTestState(t)
	source.sftpWindowOrder = sftpRemoteLeft
	source.sftpOpenMode = sftpOpenTab
	source.sftpDirectoryTree = true
	source.sftpDownloadByHostDate = true
	source.sftpRenameOnClick = true
	source.sftpRenameSelectedOnClick = true
	source.sftpShowHidden = false
	source.sftpLocalShowHidden = true
	source.sftpColumns.setEnabled(sftpColumnModified, false)
	// Each computer names a folder of its own, absolute on every platform.
	source.sftpDownloadDirectory = filepath.Join(t.TempDir(), "source-downloads")
	source.save()
	configureSync(t, source, server)
	syncAndWait(t, source, hitSyncNow, source.messages.Tools.SyncDone)

	target, _, _ := backupTestState(t)
	targetDownloads := filepath.Join(t.TempDir(), "target-downloads")
	target.sftpDownloadDirectory = targetDownloads
	target.save()
	configureSync(t, target, server)
	syncAndWait(t, target, hitSyncNow, target.messages.Tools.SyncDone)

	if target.sftpWindowOrder != sftpRemoteLeft || target.sftpOpenMode != sftpOpenTab || !target.sftpDirectoryTree {
		t.Fatalf("file panel choices did not reach the other computer: order %v, open %v, tree %v",
			target.sftpWindowOrder, target.sftpOpenMode, target.sftpDirectoryTree)
	}
	if target.sftpShowHidden || !target.sftpLocalShowHidden {
		t.Fatalf("hidden-file choices did not reach the other computer: server show=%v local show=%v",
			target.sftpShowHidden, target.sftpLocalShowHidden)
	}
	if !target.sftpRenameOnClick || !target.sftpRenameSelectedOnClick {
		t.Fatal("the file rename preference did not reach the other computer")
	}
	if target.sftpColumns.enabled(sftpColumnModified) {
		t.Fatal("the file list's column choice did not reach the other computer")
	}
	if target.sftpDownloadDirectory != targetDownloads {
		t.Fatalf("a download folder named by another computer replaced this one: %q", target.sftpDownloadDirectory)
	}
	if !target.sftpDownloadByHostDate {
		t.Fatal("the download organization preference did not reach the other computer")
	}
}
