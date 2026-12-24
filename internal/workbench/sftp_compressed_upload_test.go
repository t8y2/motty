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
