//go:build darwin || linux || windows

package workbench

import (
	"slices"
	"testing"
	"time"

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

func TestSFTPUploadToolbarSettingsTracksDropdown(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openToolbarSettings(toolbarSFTP)
	state.moveToolbarEntry(1, 0)
	if got := state.toolbars.entries(toolbarSFTP)[1].Key; got != "upload-folder" {
		t.Fatalf("reorder moved the unavailable folder row to a different slot: %q", got)
	}
	preview := openSFTPColumnPreview(t, state)
	files := hitToolbarToggles.At(toolbarEntryIndex(toolbarSFTP, "upload-file"))
	folder := hitToolbarToggles.At(toolbarEntryIndex(toolbarSFTP, "upload-folder"))
	click := func(id gfx.ID) {
		t.Helper()
		hit, ok := hitByIDSnapshot(preview.Snapshot().Hits, id)
		if !ok || hit.Offscreen {
			t.Fatalf("toolbar setting %v is unavailable", id)
		}
		if err := preview.Driver().Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	defaultCount := len(toolbarDefaults[toolbarSFTP])
	checkFolder := func(wantShown bool, wantEnabled int) {
		t.Helper()
		if err := preview.Settle(10*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
		if _, shown := hitByIDSnapshot(preview.Snapshot().Hits, folder); shown != wantShown {
			t.Fatalf("folder upload switch present = %t, want %t", shown, wantShown)
		}
		wantAvailable := defaultCount
		if !wantShown {
			wantAvailable--
		}
		if enabled, available := state.toolbarSettingsCounts(toolbarSFTP); enabled != wantEnabled || available != wantAvailable {
			t.Fatalf("toolbar count = %d of %d, want %d of %d", enabled, available, wantEnabled, wantAvailable)
		}
	}
	checkFolder(false, defaultCount-1)
	click(files)
	checkFolder(true, defaultCount-1)
	click(folder)
	checkFolder(true, defaultCount-2)
	click(files)
	checkFolder(false, defaultCount-1)
	state.clickToolbarSettings(folder)
	click(files)
	checkFolder(true, defaultCount-2)
	click(hitToolbarEnableAll)
	checkFolder(false, defaultCount-1)
	click(hitToolbarDisableAll)
	checkFolder(true, 0)
}
