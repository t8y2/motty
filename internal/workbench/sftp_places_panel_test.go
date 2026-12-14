//go:build windows || darwin || linux

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"
)

func TestSFTPPanelPlacesNativeNavigationMatchesDetachedFavorites(t *testing.T) {
	for _, side := range []layoutcore.ContextSide{layoutcore.ContextLeft, layoutcore.ContextRight} {
		for _, scale := range []float64{1, 1.5, 2} {
			t.Run(fmt.Sprintf("%v/%v", side, scale), func(t *testing.T) {
				state, session, _, _ := openTestSFTP(t)
				state.setLanguage(i18n.Chinese)
				session.host.CatalogID = "sidebar-favorites"
				files := session.files
				dir := t.TempDir()
				child := filepath.Join(dir, "child")
				if err := os.Mkdir(child, 0700); err != nil {
					t.Fatal(err)
				}
				if err := state.listLocal(files, dir); err != nil {
					t.Fatal(err)
				}
				files.local = true
				context, _ := state.deck.Context(state.deck.ActiveWorkspace())
				setPanelSide(t, state, sidePanelFiles, side == layoutcore.ContextLeft)
				if err := state.deck.SetContext(state.deck.ActiveWorkspace(), context); err != nil {
					t.Fatal(err)
				}
				preview, err := headless.Open(app.Config{Title: "SFTP places", Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize, OnWake: state.Wake, TextInput: state.SFTPInput}, nil, headless.Options{Scale: scale})
				if err != nil {
					t.Fatal(err)
				}
				defer preview.Close()
				click := func(id gfx.ID) {
					t.Helper()
					hit, ok := findSnapshotHit(preview.Snapshot(), contextID(id))
					if !ok {
						t.Fatal("missing panel control", id)
					}
					if err := preview.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
						t.Fatal(err)
					}
				}
				// The panel's star opens the editor on the pane's folder; saving
				// keeps it for this computer, wherever the files are shown from.
				click(hitSFTPLocalStar)
				if err := preview.Rest(); err != nil {
					t.Fatal(err)
				}
				if !files.bookmark.open || !files.bookmark.local || files.bookmark.pair {
					t.Fatalf("the panel's star did not open the editor on this computer's folder: %+v", files.bookmark)
				}
				click(hitSFTPBookmarkSave)
				other := sftpPlaceBrowser{owner: state, session: session, view: &sftpView{lfolder: sftpFolder{path: dir}}}
				if !other.directoryFavorite(true) || files.path != "/home/test" || files.bookmark.open {
					t.Fatal("local favorites were not kept without moving the server pane")
				}
				click(hitSFTPLocalPlaces)
				if err := preview.Driver().Pump(); err != nil {
					t.Fatal(err)
				}
				if !files.bookmarksOpen {
					t.Fatal("sidebar local locations did not open")
				}
				files.places.locations = []sftpLocalPlace{{kind: localPlaceDocuments, path: child}, {kind: localPlaceDrive, path: dir}}
				if err := preview.Rest(); err != nil {
					t.Fatal(err)
				}
				if output := os.Getenv("MOTTY_PANEL_PLACES_SCREENSHOTS"); output != "" && scale == 1 {
					if err := os.MkdirAll(output, 0700); err != nil {
						t.Fatal(err)
					}
					if err := preview.Screenshot(filepath.Join(output, fmt.Sprintf("panel-%v.png", side))); err != nil {
						t.Fatal(err)
					}
				}
				preview.Driver().Pump()
				dualClickMenuLabel(t, preview, state.messages.SFTPWindow.LocalDocuments)
				if files.lfolder.path != child || files.path != "/home/test" || files.bookmarksOpen {
					t.Fatal("sidebar shortcut did not navigate its local pane")
				}
				click(hitSFTPLocalPlaces)
				if err := preview.Driver().Pump(); err != nil {
					t.Fatal(err)
				}
				dualClickMenuLabel(t, preview, dir)
				if files.lfolder.path != dir {
					t.Fatal("sidebar local favorite did not reopen")
				}
				click(hitSFTPLocalPlaces)
				if err := preview.Keys("escape"); err != nil {
					t.Fatal(err)
				}
				if files.bookmarksOpen {
					t.Fatal("Escape left the sidebar menu open")
				}
				click(hitSFTPPaneToggle)
				click(hitSFTPBookmarkToggle)
				if err := preview.Rest(); err != nil {
					t.Fatal(err)
				}
				click(hitSFTPBookmarkSave)
				browser := sftpPlaceBrowser{owner: state, session: session, view: files}
				if files.local || files.bookmark.open || len(browser.favorites(false)) != 1 || len(browser.favorites(true)) != 1 || files.lfolder.path != dir {
					t.Fatalf("the server favorite was not kept apart from this computer's: local=%v server=%+v own=%+v",
						files.local, browser.favorites(false), browser.favorites(true))
				}
				click(hitSFTPBookmarkList)
				terminal := state.workspacePixelBounds(gfx.Size{Width: 1400, Height: 900})
				if err := preview.Click(terminal.X+terminal.Width/2, terminal.Y+terminal.Height/2); err != nil {
					t.Fatal(err)
				}
				if files.bookmarksOpen {
					t.Fatal("clicking outside did not dismiss sidebar places")
				}
			})
		}
	}
}

func TestSFTPPanelPlacesScrollbarDoesNotScrollTheFileListOrDismiss(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	files := session.files
	files.local = true
	files.lfolder.path = t.TempDir()
	for i := range maxBookmarksPerHost {
		state.sftpLocalBookmarks = append(state.sftpLocalBookmarks, filepath.Join(files.lfolder.path, fmt.Sprintf("favorite-%02d", i)))
	}
	preview, err := headless.Open(app.Config{Title: "SFTP places scroll", Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll, OnResize: state.Resize}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	trigger, ok := findSnapshotHit(preview.Snapshot(), contextID(hitSFTPLocalPlaces))
	if !ok {
		t.Fatal("missing local places trigger")
	}
	if err := preview.Click(trigger.Bounds.X+trigger.Bounds.Width/2, trigger.Bounds.Y+trigger.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := preview.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if !files.bookmarksOpen {
		t.Fatal("the places menu did not open")
	}
	// The page menu scrolls itself: a wheel over it must keep it open and leave
	// the file list behind it where it was.
	row, ok := snapshotMenuHit(preview, state.sftpLocalBookmarks[0])
	if !ok {
		t.Fatal("long location menu did not paint its favorites")
	}
	if err := preview.Scroll(gfx.ScrollEvent{
		X: row.Bounds.X + row.Bounds.Width/2, Y: row.Bounds.Y + row.Bounds.Height/2, DeltaY: 400,
	}); err != nil {
		t.Fatal(err)
	}
	if !files.bookmarksOpen || files.lfolder.first != 0 {
		t.Fatal("scrolling the places menu dismissed it or moved the underlying file list")
	}
}
