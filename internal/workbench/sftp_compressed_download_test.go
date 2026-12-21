package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestSFTPCompressedDownloadToOtherPane(t *testing.T) {
	state, w, _, host, local := dualSFTPFixture(t, 1)
	ui := host.windows[0].view
	row := dualHit(t, ui, dualRow(t, w, false, "notes.txt"))
	if err := ui.RightClick(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualClickMenuLabel(t, ui, state.messages.SFTPCompressedDownload)
	dualWait(t, state, w, ui, func() bool {
		return len(state.transfers.entries) == 1 && state.transfers.entries[0].snapshot.State == sftpclient.TransferFailed
	})
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.Source != "/home/test/notes.txt" || snapshot.Destination != filepath.Join(local, "notes.txt") || snapshot.Error != state.messages.SFTPArchivePackingUnavailable {
		t.Fatalf("download target or server advice: %+v", snapshot)
	}
	if _, err := os.Stat(snapshot.Destination); !os.IsNotExist(err) {
		t.Fatalf("unexpected uncompressed download: %v", err)
	}
}

func TestSFTPCompressedDownloadKeepsConflictDecision(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	dest := t.TempDir()
	state.sftpDownloadDirectory = dest
	file := filepath.Join(dest, "notes.txt")
	if err := os.WriteFile(file, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPCompressedDownload)
	if view.dialog != sftpDialogDownloadConflict || len(view.transfers) != 0 {
		t.Fatal("download started without a conflict decision")
	}
	state.resolveSFTPDownloadConflict(view, false)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferFailed
	})
	snapshot := view.transfers[0]
	if snapshot.Destination != filepath.Join(dest, "notes (1).txt") || snapshot.ArchiveStage == 0 {
		t.Fatalf("lost numbered copy or compression after prompt: %+v", snapshot)
	}
	if original, err := os.ReadFile(file); err != nil || string(original) != "local" {
		t.Fatalf("overwrote original: %q %v", original, err)
	}
}

func TestSFTPClipboardPasteUploadsFileAndFolderWithoutCompression(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	dir := t.TempDir()
	file, folder := filepath.Join(dir, "one"), filepath.Join(dir, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{file, filepath.Join(folder, "two")} {
		if err := os.WriteFile(name, []byte(filepath.Base(name)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{file, folder}, nil }
	if result, ok := state.sftpClipboardShortcut(gfx.KeyEvent{Target: hitSFTPListBackground}, shortcutPaste); !ok || !result.Handled {
		t.Fatal("file list did not handle paste")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 2 && view.transfers[0].State == sftpclient.TransferCompleted && view.transfers[1].State == sftpclient.TransferCompleted
	})
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if string(remote.files["/home/test/one"]) != "one" || string(remote.files["/home/test/folder/two"]) != "two" {
		t.Fatal("pasted file or folder missing")
	}
	for _, task := range session.files.transfers {
		if task.ArchiveStage != 0 {
			t.Fatal("paste enabled archive mode")
		}
	}
}
