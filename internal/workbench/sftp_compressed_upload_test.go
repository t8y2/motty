package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/sftpclient"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestSFTPCompressedSelectionAndUnavailableServer(t *testing.T) {
	state, w, remote, host, local := dualSFTPFixture(t, 1)
	ui := host.windows[0].view
	const name = "中文上传.yml"
	row := dualHit(t, ui, dualRow(t, w, true, name))
	if err := ui.RightClick(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualClickMenuLabel(t, ui, state.messages.SFTPCompressedUpload)
	dualWait(t, state, w, ui, func() bool {
		return len(state.transfers.entries) == 1 && state.transfers.entries[0].snapshot.State == sftpclient.TransferFailed
	})
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.Source != filepath.Join(local, name) || snapshot.Destination != "/home/test/"+name ||
		snapshot.Error != state.messages.SFTPArchiveUnavailable {
		t.Fatalf("selection or unsupported server advice: %+v", snapshot)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if _, exists := remote.files[snapshot.Destination]; exists {
		t.Fatal("uploaded without compression after the server refused extraction")
	}
}

func TestSFTPCompressFoldersSettingPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsCompressFolders)
	if !state.sftpCompressFolders {
		t.Fatal("compress folders setting did not toggle")
	}
	restored := newTestState(t, options)
	if !restored.sftpCompressFolders {
		t.Fatal("compress folders setting did not persist")
	}
	restored.restoreSettingsDefaults(settingsFiles, settingsTabNone)
	if restored.sftpCompressFolders {
		t.Fatal("restore defaults kept compress folders enabled")
	}
}

func TestSFTPDroppedFolderCompressesWhenSettingEnabled(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	state.sftpCompressFolders = true
	source := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(filepath.Join(source, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "sub", "file.txt"), []byte("dropped"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	panel := state.contextRect
	event := gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: panel.X + 40, Y: panel.Y + 60, Paths: []string{source}}
	if result := state.FileDrop(event); !result.Handled {
		t.Fatal("the drop on the remote panel was not accepted")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(state.transfers.entries) == 1 && state.transfers.entries[0].snapshot.State == sftpclient.TransferCompleted
	})
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.ArchiveStage != 0 {
		t.Fatalf("fallback kept archive stage: %+v", snapshot)
	}
	remote.mu.Lock()
	uploaded := string(remote.files["/home/test/project/sub/file.txt"])
	remote.mu.Unlock()
	if uploaded != "dropped" {
		t.Fatalf("uploaded file = %q", uploaded)
	}
	fake.mu.Lock()
	calls := append([]string(nil), fake.commandCalls...)
	fake.mu.Unlock()
	if len(calls) == 0 || !strings.Contains(calls[0], "command -v tar") {
		t.Fatalf("folder drop did not try compressed upload: %q", calls)
	}
}

func TestSFTPCompressedPickerUsesUploadConflicts(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	src := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(src, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{src}, nil }
	state.Click(hitSFTPUploadMenu)
	state.Click(hitSFTPCompressedFile)
	waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
	if len(state.transfers.entries) != 1 {
		t.Fatalf("expected one transfer, got %d", len(state.transfers.entries))
	}
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.ArchiveStage == 0 || snapshot.UploadConflict == nil || snapshot.UploadConflict.LocalSize != 5 || snapshot.UploadConflict.RemoteSize != 11 {
		t.Fatalf("conflict must compare original files: %+v", snapshot)
	}
}

func TestSFTPCompressedPickerPacksSelectionIntoOneTransfer(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	src := t.TempDir()
	first := filepath.Join(src, "first.txt")
	second := filepath.Join(src, "second.txt")
	for name, data := range map[string]string{first: "first", second: "second"} {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		return []string{first, second}, nil
	}
	state.Click(hitSFTPUploadMenu)
	state.Click(hitSFTPCompressedFile)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferFailed
	})
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.Archive == nil || len(snapshot.Archive.Sources) != 2 ||
		snapshot.Archive.Sources[0] != first || snapshot.Archive.Sources[1] != second ||
		snapshot.Destination != "/home/test" || snapshot.ArchiveStage == 0 {
		t.Fatalf("selection was not packed together: %+v", snapshot)
	}
	if snapshot.Error != state.messages.SFTPArchiveUnavailable {
		t.Fatalf("unavailable server error = %q", snapshot.Error)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	for _, name := range []string{"first.txt", "second.txt"} {
		if _, exists := remote.files["/home/test/"+name]; exists {
			t.Fatalf("uploaded %s without the archive", name)
		}
	}
}

func TestSFTPCompressedPickerBundleConflictNamesEntry(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	src := t.TempDir()
	existing := filepath.Join(src, "notes.txt")
	added := filepath.Join(src, "added.txt")
	if err := os.WriteFile(existing, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(added, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		return []string{existing, added}, nil
	}
	state.Click(hitSFTPUploadMenu)
	state.Click(hitSFTPCompressedFile)
	waitSFTP(t, state, session, func(view *sftpView) bool { return state.transferConflictView() == view })
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.Archive == nil || len(snapshot.Archive.Sources) != 2 || snapshot.Destination != "/home/test" ||
		snapshot.UploadConflict == nil || snapshot.UploadConflict.RemotePath != "/home/test/notes.txt" ||
		snapshot.UploadConflict.LocalSize != 5 || snapshot.UploadConflict.RemoteSize != 11 ||
		snapshot.ConflictPath != "/home/test/notes.txt" {
		t.Fatalf("bundle conflict attribution: %+v", snapshot)
	}
	_, texts := paintedTexts(state)
	if joined := strings.Join(texts, " "); !strings.Contains(joined, "notes.txt") {
		t.Fatalf("conflict prompt does not name the entry: %q", joined)
	}
	state.Click(hitTransferConflictCancel)
}

func TestSFTPCompressedFolderPickerPacksDirectoriesTogether(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := t.TempDir()
	first, second := filepath.Join(root, "alpha"), filepath.Join(root, "beta")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(filepath.Base(dir)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state.options.OpenDirectories = func(app.OpenDirectoryOptions) ([]string, error) {
		return []string{first, second}, nil
	}
	state.Click(hitSFTPUploadMenu)
	state.Click(hitSFTPCompressedFolder)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferFailed
	})
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.Archive == nil || len(snapshot.Archive.Sources) != 2 || !snapshot.Recursive ||
		snapshot.Destination != "/home/test" || snapshot.Error != state.messages.SFTPArchiveUnavailable {
		t.Fatalf("folder selection was not packed together: %+v", snapshot)
	}
}

func TestSFTPCompressedSendPacksLocalSelectionTogether(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	ui := host.windows[0].view
	folder := w.folder(true)
	selectNamed := func(name string) {
		for index := range folder.rows {
			if folder.rows[index].entry.Name == name {
				folder.selectRow(index, gfx.ModifierControl)
				return
			}
		}
		t.Fatalf("missing local row %q", name)
	}
	selectNamed("中文上传.yml")
	selectNamed("tree")
	row := dualHit(t, ui, dualRow(t, w, true, "tree"))
	if err := ui.RightClick(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualClickMenuLabel(t, ui, state.messages.SFTPCompressedUpload)
	dualWait(t, state, w, ui, func() bool {
		return len(state.transfers.entries) == 1 && state.transfers.entries[0].snapshot.State == sftpclient.TransferFailed
	})
	snapshot := state.transfers.entries[0].snapshot
	if snapshot.Archive == nil || len(snapshot.Archive.Sources) != 2 || !snapshot.Recursive ||
		snapshot.Destination != "/home/test" || snapshot.Error != state.messages.SFTPArchiveUnavailable {
		t.Fatalf("local selection was not packed together: %+v", snapshot)
	}
}
