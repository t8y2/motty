package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestTransferFolderScrollEndAndChangeGroup(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	docs := session.files.rows[sftpRowIndex(t, session.files, "docs")].entry
	local := t.TempDir()
	state.queueSFTPDownload(session.files, docs, filepath.Join(local, "small"))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})

	const count = 2048
	listing := make([]os.FileInfo, count)
	for i := range listing {
		listing[i] = workbenchFileInfo{name: fmt.Sprintf("large-%04d.txt", i), mode: 0o644}
	}
	remote.mu.Lock()
	remote.entries["/home/test/docs"] = listing
	remote.mu.Unlock()
	// The second task lists the whole folder but cannot create its output
	// directory. This gives the failed group a large plan without writing it.
	blocker := filepath.Join(local, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	state.queueSFTPDownload(session.files, docs, filepath.Join(blocker, "large"))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		for _, transfer := range view.transfers {
			if transfer.State == sftpclient.TransferFailed && transfer.Files.Len() == count {
				return true
			}
		}
		return false
	})
	var small, large int
	for _, entry := range state.transfers.entries {
		switch entry.snapshot.State {
		case sftpclient.TransferCompleted:
			small = entry.id
		case sftpclient.TransferFailed:
			large = entry.id
		}
	}
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() *gfx.Canvas {
		paintAt(state, size) // Lay out the scrollbar before reading the painted rows.
		canvas, _ := paintAt(state, size)
		return canvas
	}
	state.Click(hitTransfersExpand)
	state.Click(hitTransfersFilter.At(transferFilterFailed))
	state.Click(hitTransfersFolderFiles.At(large))
	paint()
	state.transfers.listState.ScrollToEnd()
	canvas := paint()
	last, ok := hitByLabelRoleLast(canvas, "large-2047.txt", gfx.RoleStatus)
	if !ok || last.Description != state.messages.Transfers.NotTransferred {
		t.Fatalf("last file at end of folder: found %t, status %q", ok, last.Description)
	}
	if _, ok := hitByLabelRoleLast(canvas, "large-0000.txt", gfx.RoleStatus); ok {
		t.Fatal("the first file is still painted at the end of a 2048-file folder")
	}

	state.Click(hitTransfersFilter.At(transferFilterEnded))
	state.Click(hitTransfersFolderFiles.At(small))
	canvas = paint()
	if hit, ok := hitByLabelRoleLast(canvas, "guide.md", gfx.RoleStatus); !ok || hit.Description != state.messages.Transfers.Completed {
		t.Fatalf("completed folder after switching groups: found %t, status %q", ok, hit.Description)
	}
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleStatus && strings.HasPrefix(hit.Label, "large-") {
			t.Fatalf("file %q from the failed group appeared in the completed folder", hit.Label)
		}
	}
}
