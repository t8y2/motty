package workbench

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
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
	// triggers is where the panel last laid out the button that opens the
	// places menu, per side. The menu reads it while laying out the next
	// frame to bound its width before its own anchor is laid out.
	triggers [2]gfx.Rect
}

// placesMenuWidth is the widest the places menu may open in a panel of
// panelWidth whose trigger ends at triggerRight. Besides the menu's own cap
// and the panel's width, an end-aligned menu can only use the room to the
// left of the trigger inside the window: any wider, the window's left edge
// shifts it back right, away from the button it hangs off.
func placesMenuWidth(panelWidth, triggerRight float32) float32 {
	most := min(sftpPlacesMenuWidth, panelWidth)
	if room := triggerRight - components.DropdownMenuPadding; room > 0 {
		most = min(most, room)
	}
	return most
}

// A sidebar and a detached window share navigation shortcuts and favorites.
// The view owns the popup and the favorite editor; a temporary painter never
// owns asynchronous work.
type sftpPlaceBrowser struct {
	owner   *State
	session *Session
	view    *sftpView
}

func (w *sftpWindow) placeBrowserForTab(tab *sftpPaneTab) sftpPlaceBrowser {
	if tab == nil {
		return sftpPlaceBrowser{owner: w.owner}
	}
	return sftpPlaceBrowser{owner: w.owner, session: &tab.session, view: tab.view}
}

func (w *sftpWindow) directoryFavoriteOnSide(side int) bool {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return false
	}
	return w.placeBrowserForTab(tab).directoryFavorite(tab.isLocal())
}
func (w *sftpWindow) editFolderFavoriteOnSide(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return
	}
	w.placeBrowserForTab(tab).editFolderFavorite(tab.isLocal())
}
func (w *sftpWindow) openDirectoryPlacesOnSide(side int) {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return
	}
	w.setActiveSide(side)
	w.placeBrowserForTab(tab).openDirectoryPlaces(tab.isLocal())
}
func (w *sftpWindow) clickDirectoryPlaceForTab(tab *sftpPaneTab, id gfx.ID) {
	if tab == nil {
		return
	}
	w.placeBrowserForTab(tab).clickDirectoryPlace(id)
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

func (w sftpPlaceBrowser) counterpartTab() *sftpPaneTab {
	if w.view == nil || w.view.detached == nil || w.view.paneTab == nil {
		return nil
	}
	side, ok := w.view.detached.sideOfTab(w.view.paneTab)
	if !ok {
		return nil
	}
	return w.view.detached.visibleTabOn(1 - side)
}

func (w sftpPlaceBrowser) remoteSession() *Session {
	if w.view != nil && w.view.paneTab != nil && w.view.paneTab.isLocal() {
		if other := w.counterpartTab(); other != nil && !other.isLocal() {
			return &other.session
		}
	}
	return w.session
}

func (w sftpPlaceBrowser) folder(local bool) *sftpFolder {
	if w.view != nil && w.view.paneTab != nil {
		if w.view.paneTab.isLocal() == local {
			return w.view.paneTab.folder()
		}
		if other := w.counterpartTab(); other != nil && other.isLocal() == local {
			return other.folder()
		}
	}
	if local {
		return &w.view.lfolder
	}
	return &w.view.sftpFolder
}

func (w sftpPlaceBrowser) localBusy() bool {
	if w.view != nil && w.view.paneTab != nil {
		if w.view.paneTab.isLocal() {
			return w.view.paneTab.pendingLocal != ""
		}
		if other := w.counterpartTab(); other != nil && other.isLocal() {
			return other.pendingLocal != ""
		}
	}
	return false
}
func (w sftpPlaceBrowser) navigationBusy() bool {
	if w.view != nil && w.view.detached != nil && w.view.paneTab != nil {
		if side, ok := w.view.detached.sideOfTab(w.view.paneTab); ok {
			return w.view.detached.sideNavigationBusy(side)
		}
	}
	return !w.view.local && w.view.busy
}
func (w sftpPlaceBrowser) connected() bool {
	if w.view != nil && w.view.paneTab != nil && w.view.paneTab.isLocal() {
		if other := w.counterpartTab(); other != nil && !other.isLocal() {
			return other.connected() && other.view != nil && other.view.worker != nil
		}
		return false
	}
	return w.session != nil && !w.session.isLocal() && w.session.canBrowseFiles() && w.view.worker != nil && w.session.phase == sshconn.PhaseConnected
}
func (w sftpPlaceBrowser) cancelDrag() {
	if w.view.detached != nil {
		w.view.detached.cancelDrag()
	}
	w.owner.sftpMenu.open = false
}
func (w sftpPlaceBrowser) closeHeaderMenu() {
	w.view.headerMenuOpen, w.view.lfolder.headerMenuOpen = false, false
}
func (w sftpPlaceBrowser) navigate(local bool, directory string) {
	if w.view.detached != nil && w.view.paneTab != nil {
		w.view.detached.navigateTab(w.view.paneTab, directory)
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
	if !w.view.localOnly {
		return true
	}
	if other := w.counterpartTab(); other != nil && !other.isLocal() {
		return true
	}
	return false
}

func (w sftpPlaceBrowser) favoriteOffered(bookmark sftpBookmark, local bool) bool {
	session := w.remoteSession()
	if session == nil || !bookmarkBelongsTo(bookmark, session) {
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
	if favorite.paired() && w.view.detached != nil && w.view.paneTab != nil && w.connected() {
		w.view.detached.openPairedBookmarkForTab(w.view.paneTab, favorite.bookmark)
		return
	}
	w.navigate(local, favorite.folder(local))
}

func (w sftpPlaceBrowser) openDirectoryPlaces(local bool) {
	w.cancelDrag()
	w.closeHeaderMenu()
	if w.view.detached != nil {
		if w.view.paneTab != nil {
			if side, ok := w.view.detached.sideOfTab(w.view.paneTab); ok {
				w.view.detached.setActiveSide(side)
			}
		}
		w.view.detached.ui.menuOpen = false
	}

	w.view.local = local
	w.view.places.local = local
	if local {
		w.view.places.locations = nativeSFTPLocalPlaces()
	}
	w.view.bookmarksOpen = true
}

// after defers a place choice after the click that delivered it, inside the
// detached panel window's context when the menu was declared there.
func (w sftpPlaceBrowser) after(fn func()) {
	if w.owner != nil {
		w.owner.after(fn)
		return
	}
	ui.After(fn)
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
// the trigger's across it: the docked panel and the file transfer window pass
// End so a menu hanging off the chevron at the right end of the address row
// opens under the pointer instead of back across the path field. most is the
// widest the menu may grow; a favorite's folders are shortened from their
// middle to fit it. The rows
// carry the identities the browser's click handler dispatches, and the remove
// buttons are trailing controls that do not choose their row.
func (w sftpPlaceBrowser) declareDirectoryPlaces(anchor ui.Box, align ui.Align, most float32) {
	m := w.owner.messages.SFTPWindow
	local := w.view.places.local
	favorites := w.favorites(local)
	label, glyph := m.FavoriteAdd, uint8(iconStar)
	if w.directoryFavorite(local) {
		label, glyph = m.FavoriteEdit, iconStarSolid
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
			w.after(func() { w.clickDirectoryPlace(hitSFTPBookmarkNew) })
		}
		if w.pairAvailable() {
			profile := menu.Item(m.FavoriteProfileAdd).Icon(lucideIcons[iconSFTPProfiles]).
				Disabled(w.folder(local).path == "" || local && w.localBusy() || !local && (w.view.busy || !w.connected()))
			if profile.Clicked() {
				w.after(func() { w.clickDirectoryPlace(hitSFTPBookmarkNewProfile) })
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
				w.after(func() { w.clickDirectoryPlace(hitSFTPBookmarkItemList.At(index)) })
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
					w.after(func() { w.clickDirectoryPlace(id) })
				}
			}
		}
	})
}
