package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"motty/internal/sftpclient"

	"github.com/vivaui/viva/app"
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
