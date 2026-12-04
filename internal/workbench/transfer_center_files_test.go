package workbench

import (
	"path/filepath"
	"strings"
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
			if hit.Role == gfx.RoleOption && hit.Label == "guide.md, "+state.messages.Transfers.Completed {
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

func TestTransferFolderFilesSupportArrowNavigation(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/home/test/docs"] = append(remote.entries["/home/test/docs"],
		workbenchFileInfo{name: "other.md", size: 5, mode: 0o644})
	remote.files["/home/test/docs/other.md"] = []byte("other")
	remote.mu.Unlock()
	docs := session.files.rows[sftpRowIndex(t, session.files, "docs")].entry
	state.queueSFTPDownload(session.files, docs, filepath.Join(t.TempDir(), "docs"))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	folder := state.transfers.entries[0].id
	state.Click(hitTransfersExpand)
	state.Click(hitTransfersFolderFiles.At(folder))
	driver := modalEventDriverSize(t, state, 1400, 900)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	var children []gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleOption && (strings.HasPrefix(hit.Label, "guide.md, ") || strings.HasPrefix(hit.Label, "other.md, ")) {
			children = append(children, hit)
		}
	}
	if len(children) != 2 || !children[0].Focusable || !children[1].Focusable {
		t.Fatalf("folder file rows are not focusable options: %+v", children)
	}
	clickPaintedHit(t, driver, children[0].ID)
	if got := driver.Snapshot().Focused; got != children[0].ID {
		t.Fatalf("first file focus = %v", got)
	}
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != children[1].ID {
		t.Fatalf("Down focus = %v, want second file %v", got, children[1].ID)
	}
	if err := driver.Key(gfx.KeyUp, 0); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != children[0].ID {
		t.Fatalf("Up focus = %v, want first file %v", got, children[0].ID)
	}
}
