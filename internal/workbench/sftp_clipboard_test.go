//go:build darwin || linux || windows

package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

func TestSFTPEmptyPasteNotice(t *testing.T) {
	for _, tc := range []struct {
		name string
		menu bool
		err  error
	}{
		{name: "toolbar", err: fmt.Errorf("read files: %w", app.ErrNoFiles)},
		{name: "context menu", menu: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			reads := 0
			state.options.ClipboardFiles = func() ([]string, error) {
				reads++
				return nil, tc.err
			}
			ui := openSFTPColumnPreview(t, state)
			if tc.menu {
				list := dualHit(t, ui, hitSFTPListBackground)
				if err := ui.RightClick(list.X+24, list.Y+list.Height/2); err != nil {
					t.Fatal(err)
				}
				dualClickMenuLabel(t, ui, state.messages.SFTPWindow.PasteFiles)
			} else {
				clickHitID(t, ui, hitSFTPPasteFiles)
			}
			notices := state.fileNotices.items
			if len(notices) != 1 || notices[0].kind != components.ToastInfo || notices[0].detail != state.messages.SFTPWindow.NoFilesToPaste {
				t.Fatalf("empty paste notices = %+v", notices)
			}
			if reads != 1 || len(session.files.transfers) != 0 || len(state.transfers.entries) != 0 {
				t.Fatalf("clipboard reads = %d, transfers = %v", reads, session.files.transfers)
			}
		})
	}
}

func TestSFTPPasteSkipsUnavailableClipboardAndTarget(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.options.ClipboardFiles = func() ([]string, error) { return nil, errors.New("clipboard busy") }
	state.Click(hitSFTPPasteFiles)
	state.options.ClipboardFiles = func() ([]string, error) {
		t.Fatal("read the clipboard without a paste target")
		return nil, nil
	}
	session.files.path = ""
	state.Click(hitSFTPPasteFiles)
	if len(state.fileNotices.items) != 0 || len(state.transfers.entries) != 0 {
		t.Fatalf("unexpected notices or transfers: %+v, %+v", state.fileNotices.items, state.transfers.entries)
	}
}

func TestSFTPPasteUsesNewerSystemFiles(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	state.options.ClipboardFiles = func() ([]string, error) {
		return []string{filepath.Join(dir, "Zeta.txt")}, nil
	}
	clickSFTPRow(t, state, session.files, "notes.txt")
	state.Click(hitSFTPCopyFiles)
	if state.sftpRemoteClipboard().empty() {
		t.Fatal("remote copy did not populate the clipboard")
	}
	file := filepath.Join(dir, "report.txt")
	reads := 0
	state.options.ClipboardFiles = func() ([]string, error) {
		reads++
		return []string{file}, nil
	}
	state.Click(hitSFTPPasteFiles)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return workspaceTransferCompleted(view, sftpclient.OperationUpload, "/home/test/report.txt")
	})
	if reads != 1 || len(session.files.transfers) != 1 {
		t.Fatalf("clipboard reads = %d, transfers = %v", reads, session.files.transfers)
	}
}

func TestSFTPPasteMovesLocallyCutFiles(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	clickSFTPLocalRow(t, state, view, "report.txt")
	state.options.ClipboardFiles = func() ([]string, error) {
		t.Fatal("read the system clipboard while moving a local cut")
		return nil, nil
	}
	state.Click(hitSFTPCutFiles)
	target := filepath.Join(dir, "photos")
	if err := state.listLocal(view, target); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSFTPPasteFiles)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.localBusy })
	if _, err := os.Stat(filepath.Join(dir, "report.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat source after move: %v, want file not found", err)
	}
	if contents, err := os.ReadFile(filepath.Join(target, "report.txt")); err != nil || string(contents) != "local report" {
		t.Fatalf("read moved file: %q, %v", contents, err)
	}
}
