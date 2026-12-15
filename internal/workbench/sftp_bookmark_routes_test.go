package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

// pressFavoriteStar presses the star of one pane of a transfer window, as a
// user does: the editor opens on that pane's folder, as a new favorite or the
// one kept already.
func pressFavoriteStar(t *testing.T, w *sftpWindow, view *headless.Session, local bool) {
	t.Helper()
	star := hitSFTPBookmarkToggle
	if local {
		star = hitSFTPLocalStar
	}
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	r := dualHit(t, view, star)
	if err := view.Click(r.X+r.Width/2, r.Y+r.Height/2); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmark.open {
		t.Fatal("the star did not open the favorite editor")
	}
	// The dialog is declared in the repaint the click asks for.
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	view.Rest()
}

func openFavoriteEditor(t *testing.T, local bool) (*sftpWindow, *headless.Session) {
	t.Helper()
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "native-bookmark"
	pressFavoriteStar(t, w, view, local)
	return w, view
}

// chooseFavorite opens one side's menu and picks the favorite its row is
// named by, as a user does.
func chooseFavorite(t *testing.T, state *State, w *sftpWindow, view *headless.Session, local bool, label string) {
	t.Helper()
	list := hitSFTPBookmarkList
	if local {
		list = hitSFTPLocalPlaces
	}
	w.click(list)
	if !w.view.bookmarksOpen {
		t.Fatal("the favorites menu did not open")
	}
	row := dualHitLabel(t, view, label)
	if err := view.Click(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	// The row's action runs in the repaint its click asks for: it closes the
	// menu and starts the navigation, which then has to settle.
	dualWait(t, state, w, view, func() bool { return !w.view.bookmarksOpen && !w.navigationBusy() })
}

// clickEditorControl presses a control of the open editor by its identity.
func clickEditorControl(t *testing.T, w *sftpWindow, view *headless.Session, id gfx.ID) {
	t.Helper()
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	r := dualHit(t, view, id)
	if err := view.Click(r.X+r.Width/2, r.Y+r.Height/2); err != nil {
		t.Fatal(err)
	}
	// The page declares what the click changed in the repaint it asks for.
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	view.Rest()
}

// clickEditorMenuRow chooses a row of the editor's open scope menu by its label.
func clickEditorMenuRow(t *testing.T, view *headless.Session, label string) {
	t.Helper()
	row := dualHitLabel(t, view, label)
	if err := view.Click(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
}

func TestFavoriteEditorOpensOnThePressedSide(t *testing.T) {
	w, view := openFavoriteEditor(t, false)
	b := &w.view.bookmark
	// The server's star keeps the server folder, and offers the local pane's folder for the pair.
	if b.local || b.editing || b.pair || b.fields[2].String() != w.view.path || b.fields[1].String() != w.view.lfolder.path || b.fields[0].String() != "" {
		t.Fatalf("server star: local=%v editing=%v pair=%v name=%q local=%q server=%q", b.local, b.editing, b.pair, b.fields[0].String(), b.fields[1].String(), b.fields[2].String())
	}
	clickEditorControl(t, w, view, hitSFTPBookmarkCancel)
	pressFavoriteStar(t, w, view, true)
	b = &w.view.bookmark
	if !b.local || b.editing || b.pair || b.fields[1].String() != w.view.lfolder.path || b.fields[2].String() != w.view.path {
		t.Fatalf("local star: local=%v editing=%v pair=%v name=%q local=%q server=%q", b.local, b.editing, b.pair, b.fields[0].String(), b.fields[1].String(), b.fields[2].String())
	}
}

func TestFavoriteEditorButtonsAndKeysReachTheirActions(t *testing.T) {
	t.Run("cancel and escape close without saving", func(t *testing.T) {
		w, view := openFavoriteEditor(t, false)
		clickEditorControl(t, w, view, hitSFTPBookmarkCancel)
		if w.view.bookmark.open {
			t.Fatal("Cancel left the editor open")
		}
		pressFavoriteStar(t, w, view, false)
		if err := view.Keys("escape"); err != nil {
			t.Fatal(err)
		}
		if w.view.bookmark.open || len(w.owner.sftpBookmarks) != 0 {
			t.Fatal("Escape left the editor open or saved the favorite")
		}
	})
	t.Run("enter in a field saves and closes", func(t *testing.T) {
		w, view := openFavoriteEditor(t, false)
		if err := view.Keys("enter"); err != nil {
			t.Fatal(err)
		}
		if w.view.bookmark.open || len(w.owner.sftpBookmarks) != 1 {
			t.Fatalf("Enter: open=%v favorites=%+v", w.view.bookmark.open, w.owner.sftpBookmarks)
		}
	})
	t.Run("an invalid folder keeps the editor open on the draft", func(t *testing.T) {
		w, _ := openFavoriteEditor(t, false)
		w.view.bookmark.fields[2] = *text.NewEditor("relative/path")
		w.click(hitSFTPBookmarkSave)
		if !w.view.bookmark.open || w.view.bookmark.errorText == "" || w.view.bookmark.fields[2].String() != "relative/path" || len(w.owner.sftpBookmarks) != 0 {
			t.Fatalf("invalid folder: open=%v error=%q", w.view.bookmark.open, w.view.bookmark.errorText)
		}
	})
	t.Run("remove is offered for a kept favorite only", func(t *testing.T) {
		state, w, _, host, _ := dualSFTPFixture(t, 1)
		view := host.windows[0].view
		w.session.host.CatalogID = "remove-favorite"
		pressFavoriteStar(t, w, view, false)
		if _, ok := findSnapshotHit(view.Snapshot(), hitSFTPBookmarkRemove); ok {
			t.Fatal("a new favorite offered Remove")
		}
		w.click(hitSFTPBookmarkSave)
		pressFavoriteStar(t, w, view, false)
		if !w.view.bookmark.editing {
			t.Fatal("the star on a favorited folder did not open it for editing")
		}
		clickEditorControl(t, w, view, hitSFTPBookmarkRemove)
		if w.view.bookmark.open || len(state.sftpBookmarks) != 0 {
			t.Fatal("Remove left the editor open or the favorite kept")
		}
	})
}

func TestFavoritePairSwitchKeepsSynchronizedBrowsingWithBothFolders(t *testing.T) {
	w, view := openFavoriteEditor(t, false)
	// Without the pair there is no sync switch, and no local folder to keep.
	if _, ok := findSnapshotHit(view.Snapshot(), hitSFTPBookmarkSync); ok {
		t.Fatal("a single folder offered synchronized browsing")
	}
	clickEditorControl(t, w, view, hitSFTPBookmarkPair)
	if !w.view.bookmark.pair {
		t.Fatal("a click did not keep the pair")
	}
	clickEditorControl(t, w, view, hitSFTPBookmarkSync)
	if !w.view.bookmark.sync {
		t.Fatal("a click did not turn sync on")
	}
	// Space and Enter turn the focused switch back and again.
	if err := view.Keys("space"); err != nil {
		t.Fatal(err)
	}
	if w.view.bookmark.sync {
		t.Fatal("Space did not turn sync off")
	}
	if err := view.Keys("enter"); err != nil {
		t.Fatal(err)
	}
	if !w.view.bookmark.sync {
		t.Fatal("Enter did not turn sync on")
	}
	// Dropping the pair drops what needs it: the sync switch and its state.
	clickEditorControl(t, w, view, hitSFTPBookmarkPair)
	if w.view.bookmark.pair || w.view.bookmark.sync {
		t.Fatal("a single folder kept synchronized browsing")
	}
	if _, ok := findSnapshotHit(view.Snapshot(), hitSFTPBookmarkSync); ok {
		t.Fatal("the sync switch stayed after the pair was dropped")
	}
	// The scope and the name are the connection's favorite's: a local folder on its own has neither.
	clickEditorControl(t, w, view, hitSFTPBookmarkCancel)
	pressFavoriteStar(t, w, view, true)
	for _, id := range []gfx.ID{hitSFTPBookmarkScope, hitSFTPBookmarkFields.At(0)} {
		if _, ok := findSnapshotHit(view.Snapshot(), id); ok {
			t.Fatal("a local folder on its own offered a name or connections", id)
		}
	}
}

func TestFavoriteScopeSelectOpensChoosesAndDismisses(t *testing.T) {
	w, view := openFavoriteEditor(t, false)
	m := w.owner.messages.SFTPWindow
	if w.view.bookmark.shared {
		t.Fatal("a new favorite starts with its connection's scope")
	}
	// A click on the trigger opens the list; choosing All connections closes it and sets the scope.
	clickEditorControl(t, w, view, hitSFTPBookmarkScope)
	if !w.view.bookmark.scopeOpen {
		t.Fatal("the scope list did not open")
	}
	clickEditorMenuRow(t, view, m.FavoriteShared)
	if w.view.bookmark.scopeOpen || !w.view.bookmark.shared {
		t.Fatalf("after choosing shared: open=%v shared=%v", w.view.bookmark.scopeOpen, w.view.bookmark.shared)
	}
	// A press outside the list dismisses it without changing the scope.
	clickEditorControl(t, w, view, hitSFTPBookmarkScope)
	if err := view.Click(240, 130); err != nil {
		t.Fatal(err)
	}
	if w.view.bookmark.scopeOpen || !w.view.bookmark.shared || !w.view.bookmark.open {
		t.Fatalf("after dismissing: open=%v shared=%v editor=%v", w.view.bookmark.scopeOpen, w.view.bookmark.shared, w.view.bookmark.open)
	}
	// Escape closes the open list and leaves the editor open.
	clickEditorControl(t, w, view, hitSFTPBookmarkScope)
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	if w.view.bookmark.scopeOpen || !w.view.bookmark.open {
		t.Fatalf("Escape on the open list: scopeOpen=%v editorOpen=%v", w.view.bookmark.scopeOpen, w.view.bookmark.open)
	}
}

func TestFavoriteScopeSelectKeysChooseAndTabCloses(t *testing.T) {
	w, view := openFavoriteEditor(t, false)
	m := w.owner.messages.SFTPWindow
	clickEditorControl(t, w, view, hitSFTPBookmarkScope)
	// Down takes the options in turn and Enter chooses: All connections.
	for range 2 {
		if err := view.Keys("down"); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Keys("enter"); err != nil {
		t.Fatal(err)
	}
	if w.view.bookmark.scopeOpen || !w.view.bookmark.shared {
		t.Fatalf("Down, Down, Enter: open=%v shared=%v", w.view.bookmark.scopeOpen, w.view.bookmark.shared)
	}
	// The focus after choosing is the dialog's own initial focus, the pressed
	// side's folder, not the trigger the code asks for: pinned as it is, so a
	// change is a decision.
	w.window.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if got := view.Snapshot().Focused; got != hitSFTPBookmarkFields.At(2) {
		t.Fatalf("after choosing, the focus is %v, want the server folder field %v", got, hitSFTPBookmarkFields.At(2))
	}
	clickEditorControl(t, w, view, hitSFTPBookmarkScope)
	if err := view.Keys("tab"); err != nil {
		t.Fatal(err)
	}
	if w.view.bookmark.scopeOpen {
		t.Fatal("Tab left the scope list open")
	}
	// A favorite the connection keeps is listed for it alone; another connection does not see it.
	clickEditorControl(t, w, view, hitSFTPBookmarkScope)
	clickEditorMenuRow(t, view, m.FavoriteSite)
	w.click(hitSFTPBookmarkSave)
	other := w.session
	other.host.CatalogID = "another-connection"
	if len(w.owner.sftpHostBookmarks(&other)) != 0 || len(w.owner.sftpHostBookmarks(&w.session)) != 1 {
		t.Fatal("a favorite kept for this connection was offered to another")
	}
}

func TestSingleFolderFavoritesStayOnTheirSide(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "single-folder"
	pressFavoriteStar(t, w, view, true)
	w.click(hitSFTPBookmarkSave)
	if !slices.Equal(state.sftpLocalBookmarks, []string{dir}) || len(state.sftpBookmarks) != 0 || w.view.bookmark.open {
		t.Fatalf("local star: local=%v connection=%+v", state.sftpLocalBookmarks, state.sftpBookmarks)
	}
	pressFavoriteStar(t, w, view, false)
	w.click(hitSFTPBookmarkSave)
	marks := state.sftpBookmarks
	if len(marks) != 1 || marks[0].path != w.view.path || marks[0].local != "" || marks[0].shared || marks[0].sync {
		t.Fatalf("server star kept more than its folder: %+v", marks)
	}
	// Each list offers the favorite that names a folder on its side.
	if favorites := w.placeBrowser().favorites(true); len(favorites) != 1 || favorites[0].localOnly != dir {
		t.Fatalf("local favorites = %+v", favorites)
	}
	if favorites := w.placeBrowser().favorites(false); len(favorites) != 1 || favorites[0].bookmark != marks[0] {
		t.Fatalf("server favorites = %+v", favorites)
	}
	// Opening the server favorite moves the server pane alone.
	w.navigate(true, filepath.Join(dir, "tree"))
	dualWait(t, state, w, view, func() bool { return !w.navigationBusy() && w.view.lfolder.path == filepath.Join(dir, "tree") })
	chooseFavorite(t, state, w, view, false, marks[0].path)
	if w.view.lfolder.path != filepath.Join(dir, "tree") || w.view.path != marks[0].path || w.browse.enabled {
		t.Fatal("a single folder moved both panes or enabled synchronized browsing")
	}
}

// The issue's case: one favorite keeps both folders; opening it from either
// list moves both panes and restores the synchronized browsing it was saved with.
func TestPairedFavoriteOpensBothPanesAndRestoresSyncFromEitherList(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "paired-favorite"
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	pressFavoriteStar(t, w, view, false)
	w.click(hitSFTPBookmarkPair)
	w.click(hitSFTPBookmarkSync)
	w.view.bookmark.fields[0] = *text.NewEditor("部署目录")
	w.click(hitSFTPBookmarkSave)
	marks := state.sftpBookmarks
	if w.view.bookmark.open || len(marks) != 1 || marks[0].local != dir || marks[0].path != w.view.path || !marks[0].sync || marks[0].name != "部署目录" {
		t.Fatalf("the pair was not saved: open=%v %+v", w.view.bookmark.open, marks)
	}
	// Saving moved nothing, and both stars show the folder kept.
	if w.view.lfolder.path != dir || w.view.path != marks[0].path || !w.directoryFavorite(true) || !w.directoryFavorite(false) {
		t.Fatal("saving the pair moved a pane or left a star empty")
	}
	for _, local := range []bool{false, true} {
		if favorites := w.placeBrowser().favorites(local); len(favorites) != 1 || !favorites[0].paired() || favorites[0].bookmark != marks[0] {
			t.Fatalf("local=%v favorites = %+v", local, favorites)
		}
	}
	for _, fromLocal := range []bool{false, true} {
		// The panes leave the pair's folders with synchronized browsing off: a
		// folder whose counterpart is missing would stop them on the way.
		if w.browse.enabled {
			w.toggleBrowseSync()
		}
		w.navigate(true, filepath.Join(dir, "tree"))
		w.navigate(false, "/home/test/docs")
		dualWait(t, state, w, view, func() bool { return !w.navigationBusy() && w.view.path == "/home/test/docs" })
		chooseFavorite(t, state, w, view, fromLocal, marks[0].name)
		if w.view.lfolder.path != dir || w.view.path != marks[0].path || !w.browse.enabled || w.browse.roots != [2]string{dir, marks[0].path} {
			t.Fatalf("local=%v: the pair did not open both panes with its roots: %q %q enabled=%v roots=%q",
				fromLocal, w.view.lfolder.path, w.view.path, w.browse.enabled, w.browse.roots)
		}
		// The star on the pane the list was opened from edits the pair, not a
		// new favorite.
		pressFavoriteStar(t, w, view, fromLocal)
		if !w.view.bookmark.editing || w.view.bookmark.original != marks[0] || !w.view.bookmark.pair || !w.view.bookmark.sync {
			t.Fatalf("local=%v: the star on the pair's folder: editing=%v original=%+v", fromLocal, w.view.bookmark.editing, w.view.bookmark.original)
		}
		w.click(hitSFTPBookmarkCancel)
		// From there the panes browse in sync again.
		w.navigate(true, filepath.Join(dir, "docs"))
		dualWait(t, state, w, view, func() bool { return !w.navigationBusy() && w.view.path == "/home/test/docs" })
		if w.view.lfolder.path != filepath.Join(dir, "docs") || !w.browse.enabled {
			t.Fatal("synchronized browsing did not follow after the pair was opened")
		}
	}
	if len(w.view.worker.Transfers(nil)) != 0 {
		t.Fatal("opening a favorite queued a transfer")
	}
}

// Location profiles saved before favorites kept pairs are the same records: they
// are listed with each side's favorites and open as a pair, with the synchronized
// browsing they were saved with.
func TestSavedLocationProfilesAreFavoritesOnBothSides(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "profile-host"
	project := sftpBookmark{host: "profile-host", name: "Project", local: dir, path: "/home/test", sync: true}
	logs := sftpBookmark{shared: true, name: "Logs", path: "/var/log"}
	state.sftpBookmarks = []sftpBookmark{project, logs, {host: "another-host", name: "Elsewhere", path: "/home/test"}}
	// Each list offers the saved pairs that name one of its folders: the pair
	// with a folder of this computer on both sides, the server's alone on the
	// server's; another connection's on neither.
	want := map[bool][]sftpBookmark{false: {project, logs}, true: {project}}
	for _, local := range []bool{false, true} {
		favorites := w.placeBrowser().favorites(local)
		if len(favorites) != len(want[local]) {
			t.Fatalf("local=%v favorites = %+v, want %+v", local, favorites, want[local])
		}
		for i, favorite := range favorites {
			if favorite.localOnly != "" || favorite.bookmark != want[local][i] {
				t.Fatalf("local=%v favorites = %+v, want %+v", local, favorites, want[local])
			}
		}
	}
	// Opening the pair from this computer's list moves both panes and restores
	// the synchronized browsing it was saved with.
	w.navigate(true, filepath.Join(dir, "tree"))
	w.navigate(false, "/home/test/docs")
	dualWait(t, state, w, view, func() bool { return !w.navigationBusy() && w.view.path == "/home/test/docs" })
	chooseFavorite(t, state, w, view, true, project.name)
	if w.view.lfolder.path != dir || w.view.path != "/home/test" || !w.browse.enabled || w.browse.roots != [2]string{dir, "/home/test"} {
		t.Fatalf("the saved pair did not open with its roots: %q %q enabled=%v roots=%q", w.view.lfolder.path, w.view.path, w.browse.enabled, w.browse.roots)
	}
	// The star edits the pair that keeps the folder; saving adds no favorite beside it.
	pressFavoriteStar(t, w, view, false)
	if !w.view.bookmark.editing || w.view.bookmark.original != project || !w.view.bookmark.pair || !w.view.bookmark.sync {
		t.Fatalf("the star did not open the saved pair: editing=%v original=%+v pair=%v sync=%v", w.view.bookmark.editing, w.view.bookmark.original, w.view.bookmark.pair, w.view.bookmark.sync)
	}
	w.click(hitSFTPBookmarkSave)
	if len(state.sftpBookmarks) != 3 || state.sftpBookmarks[0] != project || len(state.sftpLocalBookmarks) != 0 {
		t.Fatalf("saving an edited pair changed the favorites: %+v", state.sftpBookmarks)
	}
}

// The star is asked while the pane is declared, so finding the favorite of a
// folder must not allocate.
func TestFindingTheFavoriteOfAFolderDoesNotAllocate(t *testing.T) {
	state, w, _, _, dir := dualSFTPFixture(t, 1)
	w.session.host.CatalogID = "count-favorites"
	state.sftpBookmarks = []sftpBookmark{
		{host: "count-favorites", name: "Project", local: dir, path: "/home/test"},
		{host: "another-host", name: "Elsewhere", path: "/home/test"},
		{shared: true, name: "Logs", path: "/var/log"},
	}
	state.sftpLocalBookmarks = []string{dir, filepath.Join(dir, "tree")}
	if !w.directoryFavorite(true) || !w.directoryFavorite(false) {
		t.Fatal("the panes' folders are not favorites")
	}
	// The pair the panes show wins over the folder kept on its own.
	favorite, ok := w.placeBrowser().folderFavorite(true)
	if !ok || favorite.localOnly != "" || favorite.bookmark.name != "Project" {
		t.Fatalf("the local folder's favorite = %+v", favorite)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_ = w.directoryFavorite(true)
		_ = w.directoryFavorite(false)
	}); allocs != 0 {
		t.Errorf("finding a folder's favorite allocates %v times", allocs)
	}
}

// A local terminal's panel has no server: it keeps this computer's folders on
// their own and offers no pair.
func TestLocalTerminalPanelKeepsSingleFoldersOnly(t *testing.T) {
	state, w, _, _, dir := dualSFTPFixture(t, 1)
	w.session.host.CatalogID = "local-only"
	state.sftpBookmarks = []sftpBookmark{{host: "local-only", name: "Project", local: dir, path: "/home/test"}}
	state.sftpLocalBookmarks = []string{dir}
	local := sftpPlaceBrowser{owner: state, session: &w.session, view: &sftpView{local: true, localOnly: true, lfolder: sftpFolder{path: dir}}}
	if local.pairAvailable() || local.offersConnectionFavorites() {
		t.Fatal("a local terminal's panel offered a pair or the connection's favorites")
	}
	if favorites := local.favorites(false); len(favorites) != 0 {
		t.Fatalf("server favorites = %+v", favorites)
	}
	if favorites := local.favorites(true); len(favorites) != 1 || favorites[0].localOnly != dir {
		t.Fatalf("local favorites = %+v", favorites)
	}
}

// The editor's fields take native typing, at every scale and in either language.
func TestFavoriteEditorTakesNativeTypingAtDifferentScales(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 1.75, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			state, w, _, host, _ := dualSFTPFixture(t, scale)
			state.setLanguage(i18n.Chinese)
			view := host.windows[0].view
			w.session.host.CatalogID = "native-typing"
			pressFavoriteStar(t, w, view, false)
			for i := range w.view.bookmark.fields {
				if input := w.textInput(app.TextInputContext{ID: hitSFTPBookmarkFields.At(i)}); input == nil || input.Editor != &w.view.bookmark.fields[i] {
					t.Fatal("missing native favorite input", i)
				}
			}
			if got := view.Snapshot().Focused; got != hitSFTPBookmarkFields.At(2) {
				t.Fatalf("the editor opened with the focus on %v, want the pressed side's folder", got)
			}
			clickEditorControl(t, w, view, hitSFTPBookmarkScope)
			original := w.view.bookmark.fields[2].String()
			clickEditorMenuRow(t, view, state.messages.SFTPWindow.FavoriteShared)
			if !w.view.bookmark.shared || w.view.bookmark.scopeOpen || w.view.bookmark.fields[2].String() != original {
				t.Fatal("the scope choice discarded the draft")
			}
			clickEditorControl(t, w, view, hitSFTPBookmarkFields.At(0))
			if err := view.Type("验收项目"); err != nil {
				t.Fatal(err)
			}
			if err := view.Keys("enter"); err != nil {
				t.Fatal(err)
			}
			marks := state.sftpBookmarks
			if w.view.bookmark.open || len(marks) != 1 || marks[0].name != "验收项目" || !marks[0].shared {
				t.Fatalf("native Enter did not save the favorite: open=%v %+v", w.view.bookmark.open, marks)
			}
			// The folder's star shows it is kept, and opens the favorite for editing.
			if !w.directoryFavorite(false) {
				t.Fatal("the star did not show the kept folder")
			}
			pressFavoriteStar(t, w, view, false)
			if !w.view.bookmark.editing || w.view.bookmark.fields[0].String() != "验收项目" {
				t.Fatal("the star did not open the kept favorite for editing")
			}
			if err := view.Keys("escape"); err != nil {
				t.Fatal(err)
			}
			if w.view.bookmark.open {
				t.Fatal("Escape did not close the editor")
			}
		})
	}
}

// The star and the places chevron act on their first click, with nothing
// previewed under a resting pointer, and the popup hangs off the chevron it
// opens from: it ends within the chevron's own width and starts below it, where
// the pointer is, instead of back across the path field.
func TestSFTPFavoriteStarAndPlacesPopupOpenOnTheFirstClick(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "first-click"
	pressFavoriteStar(t, w, view, false)
	w.click(hitSFTPBookmarkSave)
	view.Rest()
	press := func(id gfx.ID) gfx.Rect {
		t.Helper()
		button := dualHit(t, view, id)
		x, y := button.X+button.Width/2, button.Y+button.Height/2
		if err := view.Move(x, y); err != nil {
			t.Fatal(err)
		}
		if w.view.bookmark.open || w.view.bookmarksOpen {
			t.Fatal("the pointer resting on a button opened something before a click", id)
		}
		if err := view.Click(x, y); err != nil {
			t.Fatal(err)
		}
		w.window.Invalidate()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		view.Rest()
		return button
	}
	press(hitSFTPBookmarkToggle)
	if !w.view.bookmark.open {
		t.Fatal("the first click on the star did not open the editor")
	}
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	chevron := press(hitSFTPBookmarkList)
	if !w.view.bookmarksOpen {
		t.Fatal("the first click on the chevron did not open the favorites")
	}
	var popup gfx.Rect
	rows := 0
	for _, hit := range view.Snapshot().Hits {
		if hit.Role != gfx.RoleMenuItem {
			continue
		}
		if rows == 0 {
			popup = hit.Bounds
		} else {
			left, top := min(popup.X, hit.Bounds.X), min(popup.Y, hit.Bounds.Y)
			right := max(popup.X+popup.Width, hit.Bounds.X+hit.Bounds.Width)
			popup = gfx.Rect{X: left, Y: top, Width: right - left, Height: max(popup.Y+popup.Height, hit.Bounds.Y+hit.Bounds.Height) - top}
		}
		rows++
	}
	if rows == 0 {
		t.Fatal("the favorites popup painted no row")
	}
	if popup.X+popup.Width < chevron.X || popup.X+popup.Width > chevron.X+chevron.Width+1 {
		t.Fatalf("the popup ends at x=%g, outside the chevron %g..%g", popup.X+popup.Width, chevron.X, chevron.X+chevron.Width)
	}
	if popup.Y < chevron.Y+chevron.Height {
		t.Fatalf("the popup starts at y=%g, above the chevron's bottom %g", popup.Y, chevron.Y+chevron.Height)
	}
}

// The docked panel's editor is modal as the panel's file dialogs are: paste
// reaches its own field and nothing else, the panel's shortcuts wait for it,
// and its keys are its own.
func TestDockedFavoriteEditorTakesPasteAndKeysAndHoldsThePanelShortcuts(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	files := session.files
	session.host.CatalogID = "docked-editor"
	preview, err := headless.Open(state.WindowConfig(app.Config{
		Title: "favorite editor", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize, OnWake: state.Wake, TextInput: state.SFTPInput,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	open := func() {
		t.Helper()
		if err := preview.Rest(); err != nil {
			t.Fatal(err)
		}
		star, ok := findSnapshotHit(preview.Snapshot(), contextID(hitSFTPBookmarkToggle))
		if !ok {
			t.Fatal("no star in the panel")
		}
		if err := preview.Click(star.Bounds.X+star.Bounds.Width/2, star.Bounds.Y+star.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := preview.Rest(); err != nil {
			t.Fatal(err)
		}
		if !files.bookmark.open || files.bookmark.local {
			t.Fatalf("the panel's star did not open the editor on the server folder: %+v", files.bookmark)
		}
	}
	open()
	if got := preview.Snapshot().Focused; got != hitSFTPBookmarkFields.At(2) {
		t.Fatalf("the editor took the focus to %v, want the server folder", got)
	}
	// Paste goes to the editor's focused field, as one line: not to the
	// terminal behind it, and not to the paste review.
	state.options.ClipboardText = func() (string, error) { return "echo one\necho two", nil }
	shell := session.term.shell.(*fakeShell)
	pasted := state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "v", Target: hitSFTPBookmarkFields.At(2)})
	if !pasted.Handled {
		t.Fatalf("paste in the editor was not handled: %+v", pasted)
	}
	if got, want := files.bookmark.fields[2].String(), text.SingleLine(files.path+"echo one\necho two"); got != want {
		t.Fatalf("the server folder field holds %q after the paste, want %q", got, want)
	}
	// With the keys on the panel behind it, paste is swallowed rather than
	// sent on, as it is while a file dialog is open.
	for _, target := range []gfx.ID{{}, contextID(hitSFTPListBackground)} {
		if result := state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "v", Target: target}); !result.Handled {
			t.Fatalf("paste with the keys on %v was not handled", target)
		}
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("paste leaked to the terminal shell: %q", got)
	}
	if state.modal != modalNone {
		t.Fatalf("paste opened the paste review %v", state.modal)
	}
	if got := files.bookmark.fields[2].String(); got == "" || strings.ContainsRune(got, '\n') {
		t.Fatalf("a paste outside the fields changed the editor: %q", got)
	}
	// The panel's filter shortcut waits for the editor as it waits for a dialog.
	if result, handled := state.sftpFilterShortcut(contextID(hitSFTPListBackground)); handled {
		t.Fatalf("the filter shortcut acted behind the editor: %+v", result)
	}
	if files.active().filterOpen {
		t.Fatal("the filter opened behind the editor")
	}
	// Escape closes the editor without saving; Enter in a field saves.
	if err := preview.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	if files.bookmark.open || len(state.sftpBookmarks) != 0 {
		t.Fatal("Escape left the editor open or saved the favorite")
	}
	open()
	if err := preview.Keys("enter"); err != nil {
		t.Fatal(err)
	}
	if files.bookmark.open || len(state.sftpBookmarks) != 1 || state.sftpBookmarks[0].path != files.path {
		t.Fatalf("Enter did not save the favorite: open=%v favorites=%+v", files.bookmark.open, state.sftpBookmarks)
	}
}

// The limit is reported where the save was asked for, and the draft stays.
func TestFavoriteLimitKeepsTheEditorOnTheDraft(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	w.session.host.CatalogID = "limit"
	for range maxBookmarksPerHost {
		state.sftpBookmarks = append(state.sftpBookmarks, sftpBookmark{host: "limit", path: "/srv/folder"})
	}
	pressFavoriteStar(t, w, view, false)
	w.view.bookmark.fields[0] = *text.NewEditor("放不下的收藏")
	w.click(hitSFTPBookmarkSave)
	if !w.view.bookmark.open || w.view.bookmark.errorText != state.messages.SFTPWindow.FavoriteLimit || w.view.bookmark.fields[0].String() != "放不下的收藏" {
		t.Fatalf("over the limit: open=%v error=%q", w.view.bookmark.open, w.view.bookmark.errorText)
	}
	if len(state.sftpBookmarks) != maxBookmarksPerHost {
		t.Fatal("a favorite was kept over the limit")
	}
	// Freeing a place lets the same draft be kept.
	state.sftpBookmarks = state.sftpBookmarks[:0]
	w.click(hitSFTPBookmarkSave)
	if w.view.bookmark.open || len(state.sftpBookmarks) != 1 || state.sftpBookmarks[0].name != "放不下的收藏" {
		t.Fatalf("the draft was not kept once there was room: open=%v %+v", w.view.bookmark.open, state.sftpBookmarks)
	}
}

// The places menu names paired favorites as location profiles: it offers a
// direct way to create one from the two panes and lists saved pairs under
// their own heading, so the feature is not hidden inside the star editor.
func TestPlacesMenuOffersLocationProfiles(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	m := state.messages.SFTPWindow
	w.session.host.CatalogID = "location-profile-host"
	paint := func() {
		w.window.Invalidate()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		view.Rest()
	}
	w.openDirectoryPlaces(false)
	paint()
	dualText(t, view, m.FavoriteProfileAdd)
	dualClickMenuLabel(t, view, m.FavoriteProfileAdd)
	paint()
	b := &w.view.bookmark
	if !b.open || !b.pair || b.local || b.editing || b.fields[1].String() != dir || b.fields[2].String() != w.view.path {
		t.Fatalf("new location profile: open=%v pair=%v local=%v editing=%v local=%q server=%q",
			b.open, b.pair, b.local, b.editing, b.fields[1].String(), b.fields[2].String())
	}
	dualText(t, view, m.FavoriteProfileTitle)
	clickEditorControl(t, w, view, hitSFTPBookmarkSave)
	if len(state.sftpBookmarks) != 1 || state.sftpBookmarks[0].local != dir || state.sftpBookmarks[0].path != w.view.path {
		t.Fatalf("the new location profile was not saved: %+v", state.sftpBookmarks)
	}
	w.openDirectoryPlaces(false)
	paint()
	dualText(t, view, m.LocationProfiles)
	dualText(t, view, w.view.path)
	// A folder kept on its own beside a pair is listed under Folder favorites.
	state.sftpLocalBookmarks = []string{filepath.Join(dir, "tree")}
	w.openDirectoryPlaces(true)
	paint()
	dualText(t, view, m.LocationProfiles)
	dualText(t, view, m.DirectoryFavorites)
}
