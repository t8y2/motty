package workbench

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/sftpclient"
)

// The native lookup is tested in Viva. Keep the file and its target distinct
// here so the workbench's open and transfer actions run on every platform.
func writeSFTPShortcut(t *testing.T, state *State, name, target string) {
	t.Helper()
	if err := os.WriteFile(name, []byte("shortcut data"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.LocalFolderShortcut = func(path string) (string, bool) {
		if path == name {
			return target, true
		}
		return "", false
	}
}

// Transfer results can be observed before the worker finishes notifying the
// window. Join it before the fixture closes that window.
func joinShortcutWorker(t *testing.T, worker *sftpclient.Worker) {
	t.Cleanup(func() {
		worker.Close()
		<-worker.Done()
	})
}

func TestSFTPWorkspaceFolderShortcut(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	joinShortcutWorker(t, w.testRemoteView().worker)
	desktop := t.TempDir()
	target := filepath.Join(t.TempDir(), "文件 folder")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSFTPShortcut(t, state, filepath.Join(desktop, "Folder.LNK"), target)
	view := host.windows[0].view
	w.navigate(true, desktop)
	dualWait(t, state, w, view, func() bool { return w.folder(true).path == desktop })
	row := dualHit(t, view, dualRow(t, w, true, "Folder.LNK"))
	if err := view.DoubleClick(row.X+12, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := w.folder(true).path; !strings.EqualFold(got, target) || len(state.fileWindows.documents) != 0 {
		t.Fatalf("double-click opened %q, want folder %q", got, target)
	}
	w.folder(false).selectRow(rowIndexOnSide(t, w, 1, "notes.txt"), 0)
	w.markSideSelectionChanged(1)
	w.queueSelectionFromSide(1)
	download := filepath.Join(target, "notes.txt")
	dualWait(t, state, w, view, func() bool {
		return workspaceTransferCompleted(w.testRemoteView(), sftpclient.OperationDownload, download)
	})
	if data, err := os.ReadFile(download); err != nil || string(data) != "hello world" {
		t.Fatalf("download in target = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(desktop, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected download beside shortcut: %v", err)
	}
}

func TestSFTPLocalFolderShortcutOpen(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	desktop, target := t.TempDir(), t.TempDir()
	writeSFTPShortcut(t, state, filepath.Join(desktop, "folder.lnk"), target)
	view := openLocalPane(t, state, session, desktop)
	clickSFTPLocalRow(t, state, view, "folder.lnk")
	if view.lfolder.path != desktop {
		t.Fatal("selecting a shortcut followed it")
	}
	state.sftpLocalDoubleClick = localDoubleClickUpload
	state.Click(hitSFTPOpenEntry)
	if got := view.lfolder.path; !strings.EqualFold(got, target) {
		t.Fatalf("Open navigated to %q, want %q", got, target)
	}
}

func TestSFTPFolderShortcutFileOperations(t *testing.T) {
	state, _, w, local, remoteTab, remote, desktop := openSFTPWorkspaceFixture(t)
	joinShortcutWorker(t, remoteTab.view.worker)
	target := t.TempDir()
	name := filepath.Join(desktop, "folder.lnk")
	writeSFTPShortcut(t, state, name, target)
	want, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	w.navigateTab(local, desktop)
	index := rowIndexOnSide(t, w, 0, "folder.lnk")
	entry := local.folder().rows[index].entry
	if !entry.Mode.IsRegular() || entry.IsDir() || entry.IsLink() {
		t.Fatalf("shortcut should remain a regular file: %+v", entry)
	}
	state.sftpLocalDoubleClick = localDoubleClickUpload
	w.activateEntry(0, index, true)
	waitSFTPWorkspace(t, state, func() bool {
		return workspaceTransferCompleted(remoteTab.view, sftpclient.OperationUpload, "/home/test/folder.lnk")
	})
	if !bytes.Equal(remote.files["/home/test/folder.lnk"], want) {
		t.Fatal("upload changed the shortcut")
	}
	dst := filepath.Join(t.TempDir(), "copy.lnk")
	if err := copyLocalTree(t.Context(), name, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("copy changed the shortcut: %v", err)
	}
	if result := removeLocalEntries(desktop, []sftpclient.Entry{entry}, false, nil); result.err != nil {
		t.Fatal(result.err)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("shortcut was not removed")
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatal("removing the shortcut affected its target")
	}
}
