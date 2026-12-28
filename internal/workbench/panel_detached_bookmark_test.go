package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// The detached Files panel window declares the favorite editor with the
// application's shared identities, so its buttons only answer when the
// window's click routing hands those identities to the editor. It did not
// (issue #4302): Cancel and Save did nothing there, while the same dialog
// worked in the SFTP transfer window, whose routing keeps the branch.

func TestDetachedFilesBookmarkDialogButtonsRespond(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		t.Cleanup(state.Close)
		_, session := addConnectedTestSession(t, state, 608, "files-host", "10.0.2.8")

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("note"), 0o600); err != nil {
			t.Fatal(err)
		}
		session.files = &sftpView{local: true, localOnly: true}
		if err := state.listLocal(session.files, dir); err != nil {
			t.Fatal(err)
		}
		state.showFilesPanel(session)
		if !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("failed to detach files panel")
		}
		filesWin := state.detachedPanelFor(sidePanelFiles, session.ID)
		if filesWin == nil {
			t.Fatal("detached files window was not recorded")
		}
		width, height := filesWin.module.defaultSize()
		view, err := headless.Open(filesWin.config(width, height, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached files: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}

		browser := sftpPlaceBrowser{owner: state, session: session, view: session.files}
		press := func(id gfx.ID) {
			hit, ok := detachedHitByID(view, id)
			if !ok || hit.Bounds.Width <= 0 {
				t.Fatal("the favorite editor does not paint a usable button for", id)
			}
			if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
		}

		// Cancel closes the editor and keeps no favorite.
		browser.editFolderFavorite(true)
		if !session.files.bookmark.open {
			t.Fatal("the favorite editor did not open")
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		kept := len(state.sftpLocalBookmarks)
		press(hitSFTPBookmarkCancel)
		if session.files.bookmark.open {
			t.Fatal("Cancel did not close the favorite editor")
		}
		if got := len(state.sftpLocalBookmarks); got != kept {
			t.Fatalf("Cancel kept %d favorites, want %d", got, kept)
		}

		// Save keeps the folder as one of this computer's and closes.
		browser.editFolderFavorite(true)
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		press(hitSFTPBookmarkSave)
		if session.files.bookmark.open {
			t.Fatal("Save did not close the favorite editor")
		}
		if got := len(state.sftpLocalBookmarks); got != kept+1 {
			t.Fatalf("Save kept %d favorites, want %d", got, kept+1)
		}
	})
}
