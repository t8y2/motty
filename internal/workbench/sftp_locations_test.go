//go:build windows || darwin || linux

package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestSFTPDirectoryFavoritesAndProfilesPersistIndependently(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	w.session.host.CatalogID = "favorite-host"
	state.sftpBookmarks = []sftpBookmark{
		{host: "favorite-host", name: "project-a", local: dir, path: "/home/test"},
		{host: "favorite-host", name: "project-b", local: filepath.Join(dir, "tree"), path: "/home/test"},
	}
	w.placeBrowser().toggleDirectoryFavorite(true)
	w.placeBrowser().toggleDirectoryFavorite(false)
	if w.bookmark.open || len(w.visibleProfiles()) != 2 || len(w.directoryFavorites()) != 1 || !w.directoryFavorite(true) || !w.directoryFavorite(false) {
		t.Fatal("directory stars changed paired profiles")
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
		t.Fatalf("same-server-path profiles or favorites were lost: %+v, %v", restored.SFTPBookmarks, err)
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
	w.placeBrowser().toggleDirectoryFavorite(false)
	w.placeBrowser().toggleDirectoryFavorite(true)
	if len(w.visibleProfiles()) != 2 || len(w.directoryFavorites()) != 0 || len(state.sftpLocalBookmarks) != 0 {
		t.Fatal("unbookmarking removed a named profile")
	}
	w.openDirectoryPlaces(false)
	w.window.Invalidate()
	host.windows[0].view.Driver().Pump()
	host.windows[0].view.Rest()
	for _, label := range host.windows[0].view.Snapshot().Texts {
		if label.Value == state.messages.SFTPWindow.BookmarkAdd || label.Value == "project-a" {
			t.Fatal("server directory menu still contains paired profile actions")
		}
	}
}

// The star is the only directory-favorites control: one press opens the menu
// the old chevron opened, at the star, without bookmarking anything.
func TestSFTPDirectoryStarOpensPlacesAtTheStar(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	star := dualHit(t, view, hitSFTPLocalStar)
	if err := view.Click(star.X+star.Width/2, star.Y+star.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmarksOpen {
		t.Fatal("the press did not open the places menu")
	}
	if w.directoryFavorite(true) {
		t.Fatal("opening the places menu bookmarked the folder")
	}
	row := dualHitLabel(t, view, state.messages.SFTPWindow.FavoriteAdd)
	if row.X+row.Width < star.X {
		t.Fatalf("the menu opened away from the star: row=%v star=%v", row, star)
	}
	// Keyboard activation opens the same menu rather than bookmarking behind
	// the user's back.
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	focusSFTPHit(t, view, hitSFTPLocalStar)
	if err := view.Keys("enter"); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmarksOpen {
		t.Fatal("keyboard activation did not open the places menu")
	}
	if w.directoryFavorite(true) {
		t.Fatal("keyboard activation bookmarked the folder")
	}
}

// The star keeps the menu reachable while a listing is busy or the server is
// gone, where it used to be disabled: both the pointer and the keyboard open
// the menu, and neither silently changes the folder's favorite.
func TestSFTPDirectoryStarOpensPlacesWhenBusyOrDisconnected(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	open := func() {
		t.Helper()
		w.window.Invalidate()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
	}
	open()
	w.view.busy = true
	open()
	star := dualHit(t, view, hitSFTPLocalStar)
	if err := view.Click(star.X+star.Width/2, star.Y+star.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmarksOpen || w.directoryFavorite(true) {
		t.Fatal("the busy star did not only open the places menu")
	}
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}

	focusSFTPHit(t, view, hitSFTPLocalStar)
	if err := view.Keys("enter"); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmarksOpen || w.directoryFavorite(true) {
		t.Fatal("keyboard activation on the busy star did not only open the menu")
	}
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}

	w.view.busy = false
	w.session.phase = sshconn.PhaseFailed
	open()
	star = dualHit(t, view, hitSFTPLocalStar)
	if err := view.Click(star.X+star.Width/2, star.Y+star.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmarksOpen || w.directoryFavorite(true) {
		t.Fatal("the disconnected star did not only open the places menu")
	}
}

func focusSFTPHit(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	for step := 0; step < 128 && view.Snapshot().Focused != id; step++ {
		if err := view.Keys("tab"); err != nil {
			t.Fatal(err)
		}
	}
	if view.Snapshot().Focused != id {
		t.Fatalf("keyboard could not reach %v", id)
	}
}

func TestSFTPLocalPlacesNavigationAndMissingFavoritesUseGlobalNotices(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1.25)
	state.setLanguage(i18n.Chinese)
	view := host.windows[0].view
	// Keep the local folder, then navigate away: the menu opened below chooses
	// that favorite and moves only the local pane.
	w.placeBrowser().toggleDirectoryFavorite(true)
	w.navigate(true, filepath.Join(dir, "tree"))
	dualWait(t, state, w, view, func() bool { return !w.navigationBusy() })
	w.openDirectoryPlaces(true)
	w.window.Invalidate()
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
	w.openDirectoryPlaces(true)
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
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
		w.placeBrowser().toggleDirectoryFavorite(true)
		for _, light := range []bool{true, false} {
			if light {
				state.setAppearance(appearanceLight)
			} else {
				state.setAppearance(appearanceDark)
			}
			w.window.Invalidate()
			view.Driver().Pump()
			view.Rest()
			w.openDirectoryPlaces(true)
			w.window.Invalidate()
			if err := view.Driver().Pump(); err != nil {
				t.Fatal(err)
			}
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
