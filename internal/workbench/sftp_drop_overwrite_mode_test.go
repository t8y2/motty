package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

// Replacing a remote file by dropping a local file of the same name must keep
// the permissions the remote file already had, rather than taking the dropped
// file's (which on Windows are a synthetic 0666) or the server's default.
func TestDroppedFileOverwritingRemoteKeepsItsPermissions(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	entries := remote.entries["/home/test"]
	for index := range entries {
		if entries[index].Name() == "notes.txt" {
			info := entries[index].(workbenchFileInfo)
			info.mode = info.mode.Type() | 0o777
			entries[index] = info
		}
	}
	remote.mu.Unlock()

	local := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(local, []byte("updated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	panel := state.contextRect
	event := gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: panel.X + 40, Y: panel.Y + 60, Paths: []string{local}}
	if result := state.FileDrop(event); !result.Handled {
		t.Fatal("the drop on the remote panel was not accepted")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
	paintedTexts(state)
	state.Click(hitTransferConflictReplace)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(state.transfers.entries) == 1 && state.transfers.entries[0].snapshot.State == sftpclient.TransferCompleted
	})

	remote.mu.Lock()
	defer remote.mu.Unlock()
	if got := string(remote.files["/home/test/notes.txt"]); got != "updated\n" {
		t.Fatalf("remote content = %q", got)
	}
	for _, item := range remote.entries["/home/test"] {
		if item.Name() == "notes.txt" {
			if got := item.Mode().Perm(); got != 0o777 {
				t.Fatalf("remote mode = %o, want 777", got)
			}
			return
		}
	}
	t.Fatal("notes.txt is missing from the remote folder")
}
