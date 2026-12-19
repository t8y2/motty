package workbench

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// sftpPlacesMenuWidth is the widest the favorites and places menu grows. A
// favorite that keeps both folders describes both, and a menu as wide as two
// long paths would cover the panes it jumps between.
const sftpPlacesMenuWidth = float32(480)

var (
	hitSFTPLocalPlaces = tree.ID(sftpHits, "local-places")
	hitSFTPLocalStar   = tree.ID(sftpHits, "local-favorite")
	sftpLocalPlaces    = tree.Sub(sftpHits, tree.Name("local-places-list"))
	hitSFTPPlacesBar   = tree.ID(sftpHits, "places-scroll")
)

type sftpLocalPlaceKind uint8

const (
	localPlaceHome sftpLocalPlaceKind = iota
	localPlaceDesktop
	localPlaceDownloads
	localPlaceDocuments
	localPlacePictures
	localPlaceMusic
	localPlaceVideos
	localPlaceMovies
	localPlaceApplications
	localPlaceDrive
)

type sftpLocalPlace struct {
	kind sftpLocalPlaceKind
	path string
}

type sftpPlaceMenu struct {
	local     bool
	locations []sftpLocalPlace
	anchors   [2]gfx.Rect
}

// A sidebar and a detached window share navigation shortcuts and favorites.
// The view owns the popup and the favorite editor; a temporary painter never
// owns asynchronous work.
type sftpPlaceBrowser struct {
	owner   *State
	session *Session
	view    *sftpView
}

// placeBrowser is the places menu and favorite editor of the pane the user is
// working in: a borrowed pane keeps its own view and server, so the window's
// own view is not enough.
func (w *sftpWindow) placeBrowser() sftpPlaceBrowser {
	return w.placeBrowserForSide(w.activeLocal)
}

// placeBrowserForSide is placeBrowser for one pane, whose server keeps the
// favorites the menu lists and the editor saves.
func (w *sftpWindow) placeBrowserForSide(local bool) sftpPlaceBrowser {
	session := w.paneSession(local)
	if session == nil {
		session = &w.session
	}
	return sftpPlaceBrowser{owner: w.owner, session: session, view: w.paneView(local)}
}

// placeBrowserFor is placeBrowserForSide for a view already known: a dialog or
// popup answers on the pane that opened it.
func (w *sftpWindow) placeBrowserFor(view *sftpView) sftpPlaceBrowser {
	session := &w.session
	if view != nil {
		for _, local := range [...]bool{true, false} {
			if view != w.paneView(local) {
				continue
			}
			if pane := w.paneSession(local); pane != nil {
				session = pane
				break
			}
		}
	}
	return sftpPlaceBrowser{owner: w.owner, session: session, view: view}
}

func (w *sftpWindow) directoryFavorite(local bool) bool {
	// The declaration asks about a side, not the pane the user last acted on.
	return w.placeBrowserForSide(local).directoryFavorite(local)
}
func (w *sftpWindow) editFolderFavorite(local bool) {
	w.activeLocal = local
	w.placeBrowser().editFolderFavorite(local)
}
func (w *sftpWindow) openDirectoryPlaces(local bool) {
	w.activeLocal = local
	w.closeBookmarks()
	w.placeBrowser().openDirectoryPlaces(local)
}

// sftpFavorite is one row of a side's favorites: a folder of this computer
// kept on its own, or a favorite the connection keeps.
type sftpFavorite struct {
	localOnly string       // this computer's folder, kept for no connection
	bookmark  sftpBookmark // a favorite of the connection
}

// paired reports whether opening the favorite moves both panes.
func (f sftpFavorite) paired() bool { return f.bookmark.path != "" && f.bookmark.local != "" }

// folder is the favorite's folder on a side, this computer's or the server's.
func (f sftpFavorite) folder(local bool) string {
	if !local {
		return f.bookmark.path
	}
	if f.localOnly != "" {
		return f.localOnly
	}
	return f.bookmark.local
}

func (w sftpPlaceBrowser) folder(local bool) *sftpFolder {
	// A window's local side is always the window's own local folder, even when
	// the menu belongs to a pane borrowing another server.
	if window := w.view.detached; window != nil {
		return window.folder(local)
	}
	if local {
		return &w.view.lfolder
	}
	return &w.view.sftpFolder
}

func (w sftpPlaceBrowser) localBusy() bool {
	return w.view.detached != nil && w.view.detached.pendingLocal != ""
}
func (w sftpPlaceBrowser) navigationBusy() bool {
	if w.view.detached != nil {
		return w.view.detached.navigationBusy()
	}
	return !w.view.local && w.view.busy
}
func (w sftpPlaceBrowser) connected() bool {
	return !w.session.isLocal() && w.session.canBrowseFiles() && w.view.worker != nil && w.session.phase == sshconn.PhaseConnected
}
func (w sftpPlaceBrowser) cancelDrag() {
	if w.view.detached != nil {
		w.view.detached.cancelDrag()
	}
	w.owner.sftpMenu.open = false
}
func (w sftpPlaceBrowser) closeHeaderMenu() {
	w.view.headerMenuOpen, w.view.lfolder.headerMenuOpen, w.view.sftpFolder.headerMenuOpen = false, false, false
}
func (w sftpPlaceBrowser) navigate(local bool, directory string) {
	if w.view.detached != nil {
		w.view.detached.navigate(local, directory)
		return
	}
	if w.navigationBusy() || w.view.dialogOpen() {
		return
	}
	w.view.local = local
	folder := w.folder(local)
	*folder.pathInput() = *text.NewEditor(folder.displayFilename(directory))
	w.owner.navigateSFTPPath(w.view, directory)
}

// sameLocalFolder reports whether two paths name the same folder on this
// computer: the same cleaned spelling, or the same ignoring case on Windows.
func sameLocalFolder(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func localFavoriteIndex(favorites []string, directory string) int {
	directory = filepath.Clean(directory)
	return slices.IndexFunc(favorites, func(other string) bool { return sameLocalFolder(other, directory) })
}

func (state *State) restoreSFTPLocalFavorites(favorites []string) {
	state.sftpLocalBookmarks = nil
	for _, directory := range favorites {
		if directory == "" || !validBookmarkLocal(directory) || len(state.sftpLocalBookmarks) >= maxBookmarksPerHost {
			continue
		}
		directory = filepath.Clean(directory)
		if localFavoriteIndex(state.sftpLocalBookmarks, directory) < 0 {
			state.sftpLocalBookmarks = append(state.sftpLocalBookmarks, directory)
		}
	}
}

// offersConnectionFavorites reports whether a view lists the favorites its
// connection keeps at all. A local terminal's panel has no connection, so it
// offers this computer's own folders alone.
func (w sftpPlaceBrowser) offersConnectionFavorites() bool {
	return !w.view.localOnly
}

// favoriteOffered says whether a favorite of the connection names a folder on
// a side: always the server's; this computer's only while it is one here. A
// local folder kept from another operating system is not, so this computer's
// menu leaves the favorite out, and the server's still offers it.
func (w sftpPlaceBrowser) favoriteOffered(bookmark sftpBookmark, local bool) bool {
	if !bookmarkBelongsTo(bookmark, w.session) {
		return false
	}
	return !local || bookmark.local != "" && filepath.IsAbs(bookmark.local)
}

// favorites is what a side's menu offers, in the order it was kept: the
// favorites the connection keeps that name a folder on that side, then, on
// this computer, the folders kept on their own. A folder a listed pair keeps
// is not listed again on its own.
func (w sftpPlaceBrowser) favorites(local bool) []sftpFavorite {
	var favorites []sftpFavorite
	if w.offersConnectionFavorites() {
		for _, bookmark := range w.owner.sftpBookmarks {
			if w.favoriteOffered(bookmark, local) {
				favorites = append(favorites, sftpFavorite{bookmark: bookmark})
			}
		}
	}
	if local {
		for _, directory := range w.owner.sftpLocalBookmarks {
			if !slices.ContainsFunc(favorites, func(favorite sftpFavorite) bool {
				return favorite.paired() && sameLocalFolder(favorite.bookmark.local, directory)
			}) {
				favorites = append(favorites, sftpFavorite{localOnly: directory})
			}
		}
	}
	return favorites
}

// folderFavorite is the favorite that keeps the folder a side shows. When
// more than one does, the pair the panes are showing comes first, then any
// pair, then a folder kept on its own. The star asks as the pane is declared,
// so the search builds no list.
func (w sftpPlaceBrowser) folderFavorite(local bool) (sftpFavorite, bool) {
	directory, other := w.folder(local).path, w.folder(!local).path
	var best sftpFavorite
	bestRank, found := -1, false
	consider := func(favorite sftpFavorite) {
		folder := favorite.folder(local)
		if local && !sameLocalFolder(folder, directory) || !local && folder != directory {
			return
		}
		rank := 0
		if favorite.paired() {
			rank = 1
			if counterpart := favorite.folder(!local); local && counterpart == other || !local && sameLocalFolder(counterpart, other) {
				rank = 2
			}
		}
		if rank > bestRank {
			best, bestRank, found = favorite, rank, true
		}
	}
	if w.offersConnectionFavorites() {
		for _, bookmark := range w.owner.sftpBookmarks {
			if w.favoriteOffered(bookmark, local) {
				consider(sftpFavorite{bookmark: bookmark})
			}
		}
	}
	if local {
		for _, directory := range w.owner.sftpLocalBookmarks {
			consider(sftpFavorite{localOnly: directory})
		}
	}
	return best, found
}

func (w sftpPlaceBrowser) directoryFavorite(local bool) bool {
	_, ok := w.folderFavorite(local)
	return ok
}

// removeFavorite forgets one favorite, wherever it is kept.
func (w sftpPlaceBrowser) removeFavorite(favorite sftpFavorite) {
	state := w.owner
	if favorite.localOnly != "" {
		if index := localFavoriteIndex(state.sftpLocalBookmarks, favorite.localOnly); index >= 0 {
			state.sftpLocalBookmarks = slices.Delete(state.sftpLocalBookmarks, index, index+1)
			state.save()
		}
		return
	}
	if index := slices.Index(state.sftpBookmarks, favorite.bookmark); index >= 0 {
		state.sftpBookmarks = slices.Delete(state.sftpBookmarks, index, index+1)
		state.save()
	}
}

// openFavorite goes to a favorite. A pair moves both panes of a connected
// transfer window and restores its synchronized browsing; anywhere else the
// docked panel, which shows one side at a time, a local terminal's panel, or
// a window whose server is gone, it opens the folder of the side whose menu
// offered it, as every favorite does there.
func (w sftpPlaceBrowser) openFavorite(local bool, favorite sftpFavorite) {
	if favorite.paired() && w.view.detached != nil && w.connected() {
		w.view.detached.openPairedBookmark(favorite.bookmark)
		return
	}
	w.navigate(local, favorite.folder(local))
}

func (w sftpPlaceBrowser) openDirectoryPlaces(local bool) {
	w.cancelDrag()
	w.closeHeaderMenu()
	if w.view.detached != nil {
		w.view.detached.activeLocal = local
		w.view.detached.ui.menuOpen = false
	}

	w.view.local = local
	w.view.places.local = local
	if local {
		// Snapshot native locations on opening, never during paint. No volumes
		// or network shares are scanned to populate the drive list.
		w.view.places.locations = nativeSFTPLocalPlaces()
	}
	w.view.bookmarksOpen = true
}

func (w sftpPlaceBrowser) clickDirectoryPlace(id gfx.ID) {
	local := w.view.places.local
	if id == hitSFTPBookmarkNew {
		w.editFolderFavorite(local)
		return
	}
	if id == hitSFTPBookmarkNewProfile {
		w.editNewProfile(local)
		return
	}
	favorites := w.favorites(local)
	if index, ok := id.In(hitSFTPBookmarkRemoveList); ok {
		// Removing keeps the menu open, as it does for a row of this computer's
		// own folders: several can be removed one after another.
		if index < len(favorites) {
			w.removeFavorite(favorites[index])
		}
		return
	}
	if index, ok := id.In(hitSFTPBookmarkItemList); ok && index < len(favorites) {
		w.view.bookmarksOpen = false
		w.openFavorite(local, favorites[index])
		return
	}
	if local {
		if index, ok := id.In(sftpLocalPlaces); ok && index < len(w.view.places.locations) {
			w.view.bookmarksOpen = false
			w.navigate(true, w.view.places.locations[index].path)
			return
		}
	}
	w.view.bookmarksOpen = false
}

// declareDirectoryPlaces declares the places menu under the trigger that opened
// it as a page menu: the favorite action, the favorites kept, and, on this
// computer, the common folders and drives. align lines the menu's edge up with
// the trigger's across it: the file transfer window passes End so a menu hanging
// off the chevron at the right end of the address row opens under the pointer
// instead of back across the path field. most is the widest the menu may grow;
// a favorite's folders are shortened from their middle to fit it. The rows
// carry the identities the browser's click handler dispatches, and the remove
// buttons are trailing controls that do not choose their row.
func (w sftpPlaceBrowser) declareDirectoryPlaces(anchor ui.Box, align ui.Align, most float32) {
	m := w.owner.messages.SFTPWindow
	local := w.view.places.local
	favorites := w.favorites(local)
	label, glyph := m.FavoriteAdd+"…", uint8(iconStar)
	if w.directoryFavorite(local) {
		label, glyph = m.FavoriteEdit+"…", iconStarSolid
	}
	canvas, metrics := ui.Canvas(), w.owner.Theme().Metrics
	// A description has the row less its padding, icon, gaps and remove button.
	room := most - 92
	fits := func(text string) bool { return canvas.TextWidth(text, metrics.FontSizeS) <= room }
	ui.Menu(anchor, &w.view.bookmarksOpen, func(menu *ui.MenuItems) {
		menu.Align(align)
		menu.WidthRange(0, most)
		item := menu.Item(label).Icon(lucideIcons[glyph]).
			Disabled(w.folder(local).path == "" || local && w.localBusy() || !local && (w.view.busy || !w.connected()))
		if item.Clicked() {
			ui.After(func() { w.clickDirectoryPlace(hitSFTPBookmarkNew) })
		}
		if w.pairAvailable() {
			profile := menu.Item(m.FavoriteProfileAdd).Icon(lucideIcons[iconSFTPProfiles]).
				Disabled(w.folder(local).path == "" || local && w.localBusy() || !local && (w.view.busy || !w.connected()))
			if profile.Clicked() {
				ui.After(func() { w.clickDirectoryPlace(hitSFTPBookmarkNewProfile) })
			}
		}
		menu.Separator()
		renderFavorite := func(index int, favorite sftpFavorite) {
			name, description := favorite.folder(local), ""
			if favorite.bookmark.name != "" {
				name, description = favorite.bookmark.name, favorite.folder(local)
			}
			rowGlyph := uint8(iconFolderOpen)
			if favorite.paired() {
				// A pair is described by the folder it also opens on the other
				// side; the icon says it is a pair, and which kind.
				rowGlyph = uint8(iconSFTPProfiles)
				if favorite.bookmark.sync {
					rowGlyph = uint8(iconSFTPBrowseSync)
				}
				description = elideSFTPFolder(favorite.folder(!local), fits)
			}
			row := menu.Item(name).Icon(lucideIcons[rowGlyph]).Description(description).
				Disabled(w.navigationBusy() || (!local || favorite.paired() && w.view.detached != nil) && !w.connected())
			row.Trailing(24, func(canvas *gfx.Canvas, bounds gfx.Rect, theme gfx.Theme) {
				w.owner.paintIconButton(canvas, hitSFTPBookmarkRemoveList.At(index), iconClose, bounds, w.owner.messages.Tools.BookmarkRemove, false, iconButtonQuiet, w.owner.pal.surface)
			})
			if row.Clicked() {
				ui.After(func() { w.clickDirectoryPlace(hitSFTPBookmarkItemList.At(index)) })
			}
		}
		if len(favorites) == 0 {
			menu.Label(m.DirectoryFavorites)
			menu.Item(w.owner.messages.Tools.BookmarksEmpty).Disabled(true)
		} else {
			paired, single := false, false
			for _, favorite := range favorites {
				if favorite.paired() {
					paired = true
				} else {
					single = true
				}
			}
			if paired {
				menu.Label(m.LocationProfiles)
				for index, favorite := range favorites {
					if favorite.paired() {
						renderFavorite(index, favorite)
					}
				}
			}
			if single || !paired {
				if paired {
					menu.Separator()
				}
				menu.Label(m.DirectoryFavorites)
				for index, favorite := range favorites {
					if !favorite.paired() {
						renderFavorite(index, favorite)
					}
				}
			}
		}
		if local {
			lastKind := sftpLocalPlaceKind(255)
			for index, place := range w.view.places.locations {
				kind := localPlaceHome
				if place.kind == localPlaceDrive {
					kind = localPlaceDrive
				}
				if kind != lastKind {
					menu.Separator()
					heading := m.CommonFolders
					if kind == localPlaceDrive {
						heading = m.LocalDrives
					}
					menu.Label(heading)
					lastKind = kind
				}
				label, glyph := place.path, uint8(iconHardDrive)
				switch place.kind {
				case localPlaceHome:
					label, glyph = m.LocalHome, uint8(iconFolderOpen)
				case localPlaceDesktop:
					label, glyph = m.LocalDesktop, uint8(iconDesktop)
				case localPlaceDownloads:
					label, glyph = m.LocalDownloads, uint8(iconDownload)
				case localPlaceDocuments:
					label, glyph = m.LocalDocuments, uint8(iconFile)
				case localPlacePictures:
					label, glyph = m.LocalPictures, uint8(iconFolderOpen)
				case localPlaceMusic:
					label, glyph = m.LocalMusic, uint8(iconFolderOpen)
				case localPlaceVideos:
					label, glyph = m.LocalVideos, uint8(iconFilm)
				case localPlaceMovies:
					label, glyph = m.LocalMovies, uint8(iconFilm)
				case localPlaceApplications:
					label, glyph = m.LocalApplications, uint8(iconHome)
				}
				id := sftpLocalPlaces.At(index)
				row := menu.Item(label).Icon(lucideIcons[glyph]).Disabled(w.navigationBusy())
				if row.Clicked() {
					ui.After(func() { w.clickDirectoryPlace(id) })
				}
			}
		}
	})
}
