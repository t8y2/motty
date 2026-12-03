package workbench

import (
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestTransferCenterExpandsOnlyFolderTasksAndKeepsTheirFiles(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	for _, row := range view.rows {
		state.queueSFTPDownload(view, row.entry, filepath.Join(t.TempDir(), row.entry.Name))
	}
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(v.transfers) == 2 && v.transfers[0].State == sftpclient.TransferCompleted && v.transfers[1].State == sftpclient.TransferCompleted
	})
	var folder, file int
	for _, entry := range state.transfers.entries {
		if entry.snapshot.Recursive {
			folder = entry.id
		} else {
			file = entry.id
		}
	}
	state.Click(hitTransfersExpand)
	state.archiveTransfers(view)
	scope := hitTransfersFolderFiles
	size := gfx.Size{Width: 1400, Height: 900}
	canvas, _ := paintAt(state, size)
	if _, ok := hitByID(canvas, scope.At(file)); ok {
		t.Fatal("single file has a folder toggle")
	}
	if hit, ok := hitByID(canvas, scope.At(folder)); !ok || !hit.Expandable || hit.Expanded {
		t.Fatal("folder has no disclosure after its connection closed")
	}
	state.Click(scope.At(folder))
	canvas, _ = paintAt(state, size)
	findChild := func(c *gfx.Canvas) bool {
		for _, hit := range c.Hits() {
			if hit.Label == "guide.md" && hit.Description == state.messages.Transfers.Completed {
				return true
			}
		}
		return false
	}
	if !findChild(canvas) {
		t.Fatal("expanded folder does not show its completed child")
	}
	state.Click(scope.At(folder))
	canvas, _ = paintAt(state, size)
	if findChild(canvas) {
		t.Fatal("collapsed folder still displays a child")
	}
}
