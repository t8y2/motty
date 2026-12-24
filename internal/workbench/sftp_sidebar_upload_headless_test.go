//go:build darwin || linux || windows

package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPPanelUploadFolderEntry(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scp        bool
		hideUpload bool
		wantMenu   bool
	}{
		{name: "dropdown", wantMenu: true},
		{name: "unsupported compression", scp: true, wantMenu: true},
		{name: "upload hidden", hideUpload: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			if tc.scp {
				session.host.Transfer = transferSCP
			}
			if tc.hideUpload {
				state.toolbars.layouts[toolbarSFTP] = slices.Clone(toolbarDefaults[toolbarSFTP])
				for i := range state.toolbars.layouts[toolbarSFTP] {
					if state.toolbars.layouts[toolbarSFTP][i].Key == "upload-file" {
						state.toolbars.layouts[toolbarSFTP][i].Enabled = false
					}
				}
			}
			preview := openSFTPColumnPreview(t, state)
			hasAction := func(id gfx.ID) bool {
				if _, ok := hitByIDSnapshot(preview.Snapshot().Hits, id); ok {
					return true
				}
				for _, tool := range state.chrome.sftpPanel.overflowTools {
					if tool.id == id {
						return true
					}
				}
				return false
			}
			if got := hasAction(hitSFTPUploadMenu); got != tc.wantMenu {
				t.Fatalf("upload dropdown present = %t, want %t", got, tc.wantMenu)
			}
			if got := hasAction(hitSFTPUploadDirectory); got == tc.wantMenu {
				t.Fatalf("standalone folder action present = %t, want %t", got, !tc.wantMenu)
			}
			if tc.wantMenu {
				rows := sftpMenuRowIDs(state.uploadMenuRows(session.files))
				if !rows[hitSFTPUploadDirectory] || !rows[hitSFTPUpload] || rows[hitSFTPCompressedFolder] == tc.scp || rows[hitSFTPCompressedFile] == tc.scp {
					t.Fatal("upload dropdown does not match available transfer actions")
				}
			}
		})
	}
}

func TestSFTPPanelOverflowUploadFolderEntry(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.chrome.sftpPanel.overflowTools = []barTool{{id: hitSFTPUploadMenu}}
	rows := sftpMenuRowIDs(state.panelHeaderMenuRows(session.files.active(), session.files))
	if !rows[hitSFTPUploadDirectory] || !rows[hitSFTPCompressedFolder] || !rows[hitSFTPCompressedFile] {
		t.Fatal("overflowed upload dropdown lost a folder or compressed upload action")
	}
	session.host.Transfer = transferSCP
	rows = sftpMenuRowIDs(state.panelHeaderMenuRows(session.files.active(), session.files))
	if !rows[hitSFTPUploadDirectory] || rows[hitSFTPCompressedFolder] || rows[hitSFTPCompressedFile] {
		t.Fatal("overflowed upload dropdown exposed unsupported compression or hid folder upload")
	}
}
