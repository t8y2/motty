//go:build windows || darwin || linux

package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/configstore"
	"motty/internal/i18n"
)

// A folder kept on its own and a pair are favorites of one list. Each star
// opens the editor on the favorite of its pane's folder: the pair the panes
// are showing when one keeps them, otherwise a new favorite of that folder
// alone. This computer's folders are not shared configuration.
func TestSFTPSingleFolderFavoritesAndPairsAreKeptTogetherAndSurviveRestart(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "favorite-host"
	state.sftpBookmarks = []sftpBookmark{
		{host: "favorite-host", name: "project-a", local: filepath.Join(dir, "a"), path: "/srv/a"},
		{host: "favorite-host", name: "project-b", local: filepath.Join(dir, "tree"), path: "/srv/b"},
	}
	browser := w.placeBrowser()
	// Neither pane's folder is kept yet: each star opens a new favorite, saved
	// for its own side.
	pressFavoriteStar(t, w, view, true)
	if w.view.bookmark.editing || !w.view.bookmark.local {
		t.Fatal("this computer's star did not open a new favorite of its folder")
	}
	w.click(hitSFTPBookmarkSave)
	pressFavoriteStar(t, w, view, false)
	if w.view.bookmark.editing || w.view.bookmark.local {
		t.Fatal("the server's star did not open a new favorite of its folder")
	}
	w.click(hitSFTPBookmarkSave)
	if len(state.sftpBookmarks) != 3 || state.sftpBookmarks[2].path != "/home/test" || state.sftpBookmarks[2].local != "" ||
		!slices.Equal(state.sftpLocalBookmarks, []string{dir}) || !w.directoryFavorite(true) || !w.directoryFavorite(false) {
		t.Fatalf("single folders were not kept on their own side: %+v %v", state.sftpBookmarks, state.sftpLocalBookmarks)
	}
	// Each list offers the pairs that name one of its folders, then the side's
	// own folder.
	for _, local := range []bool{false, true} {
		favorites := browser.favorites(local)
		own := sftpFavorite{bookmark: state.sftpBookmarks[2]}
		if local {
			own = sftpFavorite{localOnly: dir}
		}
		if len(favorites) != 3 || favorites[0].bookmark.name != "project-a" || favorites[1].bookmark.name != "project-b" || favorites[2] != own {
			t.Fatalf("local=%v favorites = %+v", local, favorites)
		}
	}
	// Receiving shared configuration must never reset this computer's folders.
	shared := state.snapshot()
	shared.SFTPLocalBookmarks = nil
	state.restoreShared(shared)
	if !slices.Equal(state.sftpLocalBookmarks, []string{dir}) {
		t.Fatal("shared configuration erased local favorites")
	}
	file := filepath.Join(t.TempDir(), "config.db")
	if err := saveState(file, state.snapshot()); err != nil {
		t.Fatal(err)
	}
	restored, _, err := loadState(file)
	if err != nil || len(restored.SFTPBookmarks) != 3 || !slices.Equal(restored.SFTPLocalBookmarks, []string{dir}) {
		t.Fatalf("pairs or favorites were lost: %+v, %v", restored.SFTPBookmarks, err)
	}
	state.restoreSFTPLocalFavorites([]string{dir, filepath.Join(dir, "."), "relative/folder", ""})
	if !slices.Equal(state.sftpLocalBookmarks, []string{dir}) {
		t.Fatal("restoring local favorites accepted duplicates or relative paths")
	}
	store, err := configstore.Open(file, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	records, err := store.Records()
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.ID == "sftp_local_bookmarks" || strings.Contains(string(record.Payload), `"sftp_local_bookmarks"`) {
			t.Fatal("local favorites leaked into synced records")
		}
	}
	// Each star opens the favorite of its pane's folder, where Remove forgets
	// it and nothing else.
	pressFavoriteStar(t, w, view, false)
	if !w.view.bookmark.editing || w.view.bookmark.original != state.sftpBookmarks[2] {
		t.Fatalf("the server's star did not open the folder's favorite: %+v", w.view.bookmark.original)
	}
	w.click(hitSFTPBookmarkRemove)
	pressFavoriteStar(t, w, view, true)
	if !w.view.bookmark.editing || w.view.bookmark.kept || w.view.bookmark.originalLocal != dir {
		t.Fatalf("this computer's star did not open the folder's favorite: editing=%v kept=%v original=%q",
			w.view.bookmark.editing, w.view.bookmark.kept, w.view.bookmark.originalLocal)
	}
	w.click(hitSFTPBookmarkRemove)
	if len(state.sftpBookmarks) != 2 || len(state.sftpLocalBookmarks) != 0 || w.directoryFavorite(true) || w.directoryFavorite(false) {
		t.Fatalf("removing the single folders changed the pairs: %+v %v", state.sftpBookmarks, state.sftpLocalBookmarks)
	}
	// The lists offer the pairs as the favorites they are, by their names.
	for _, local := range []bool{false, true} {
		w.openDirectoryPlaces(local)
		w.window.Invalidate()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		view.Rest()
		listed := map[string]bool{}
		for _, hit := range view.Snapshot().Hits {
			if hit.Role == gfx.RoleMenuItem {
				listed[hit.Label] = true
			}
		}
		for _, name := range []string{"project-a", "project-b"} {
			if !listed[name] {
				t.Fatalf("local=%v: the list does not offer the saved pair %q: %v", local, name, listed)
			}
		}
	}
}

func TestSFTPLocalPlacesNavigationAndMissingFavoritesUseGlobalNotices(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1.25)
	state.setLanguage(i18n.Chinese)
	view := host.windows[0].view
	// This computer's star keeps the pane's folder on its own.
	dualClickID(t, view, hitSFTPLocalStar)
	dualClickID(t, view, hitSFTPBookmarkSave)
	w.navigate(true, filepath.Join(dir, "tree"))
	dualWait(t, state, w, view, func() bool { return !w.navigationBusy() })
	dualClickID(t, view, hitSFTPLocalPlaces)
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	dualText(t, view, state.messages.SFTPWindow.CommonFolders)
	dualText(t, view, state.messages.SFTPWindow.DirectoryFavorites)
	dualClickMenuLabel(t, view, dir)
	dualWait(t, state, w, view, func() bool { return !w.navigationBusy() })
	if w.view.lfolder.path != dir || w.view.path != "/home/test" || w.view.bookmarksOpen {
		t.Fatal("local favorite did not navigate only its own pane")
	}
	missing := filepath.Join(dir, "missing-directory")
	state.sftpLocalBookmarks = append(state.sftpLocalBookmarks, missing)
	dualClickID(t, view, hitSFTPLocalPlaces)
	dualClickMenuLabel(t, view, missing)
	if w.view.lfolder.path != dir || len(w.notices.items) == 0 || w.view.errorText != "" {
		t.Fatal("missing local favorite did not preserve its pane and show a global notice")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("favorite navigation created a missing directory")
	}
	w.notices = fileNotices{}
	w.toggleBrowseSync()
	outside := t.TempDir()
	w.openDirectoryPlaces(true)
	w.view.places.locations = []sftpLocalPlace{{kind: localPlaceDocuments, path: outside}}
	w.window.Invalidate()
	view.Driver().Pump()
	view.Rest()
	dualClickMenuLabel(t, view, state.messages.SFTPWindow.LocalDocuments)
	dualWait(t, state, w, view, func() bool { return !w.navigationBusy() })
	if w.browse.enabled || w.view.lfolder.path != outside || w.view.path != "/home/test" || len(w.notices.items) == 0 {
		t.Fatal("jumping outside a paired root did not pause synchronization")
	}
	if len(w.view.worker.Transfers(nil)) != 0 {
		t.Fatal("favorite or quick-place navigation queued transfers")
	}
}

func TestSFTPLocalPlacesLayoutAtDifferentScales(t *testing.T) {
	for _, scale := range []float64{1, 1.5, 2} {
		state, w, _, host, dir := dualSFTPFixture(t, scale)
		state.setLanguage(i18n.Chinese)
		view := host.windows[0].view
		w.click(hitSFTPLocalStar)
		w.click(hitSFTPBookmarkSave)
		for _, light := range []bool{true, false} {
			if light {
				state.setAppearance(appearanceLight)
			} else {
				state.setAppearance(appearanceDark)
			}
			w.window.Invalidate()
			view.Driver().Pump()
			view.Rest()
			dualClickID(t, view, hitSFTPLocalPlaces)
			seen := map[gfx.ID]bool{}
			for _, hit := range view.Snapshot().Hits {
				if hit.ID.IsZero() || hit.Block {
					continue
				}
				if seen[hit.ID] {
					t.Fatal("places popup reused a hit identity", hit.ID)
				}
				seen[hit.ID] = true
			}
			if screenshotDir := os.Getenv("MOTTY_PLACES_SCREENSHOTS"); screenshotDir != "" && scale == 1 {
				if err := os.MkdirAll(screenshotDir, 0700); err != nil {
					t.Fatal(err)
				}
				name := "places-dark.png"
				if light {
					name = "places-light.png"
				}
				if err := view.Screenshot(filepath.Join(screenshotDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			if err := view.Keys("escape"); err != nil {
				t.Fatal(err)
			}
			if w.view.bookmarksOpen || !w.directoryFavorite(true) || w.view.lfolder.path != dir {
				t.Fatal("Escape changed a favorite or directory")
			}
		}
	}
}

// The startup path must put the saved favorites back on the state, not only in
// the decoded snapshot; losing that call would silently empty the list.
func TestSFTPLocalFavoritesReturnAfterRestart(t *testing.T) {
	options := testOptions(t)
	folder := t.TempDir()
	if err := saveState(options.StatePath, savedState{SFTPLocalBookmarks: []string{folder}}); err != nil {
		t.Fatal(err)
	}
	saved, _, err := loadState(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	restarted := newTestState(t, options)
	restarted.restore(saved)
	if !slices.Equal(restarted.sftpLocalBookmarks, []string{folder}) {
		t.Fatalf("local favorites after restart = %v", restarted.sftpLocalBookmarks)
	}
}
