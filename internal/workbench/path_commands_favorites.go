package workbench

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The Folder Favorites tab manages the folders the file manager's star menu
// offers, which is the same list it reads: the folders kept on this computer in
// state.sftpLocalBookmarks, and the remote folders kept per host in
// state.sftpBookmarks. A row is one folder: a local one, or a remote one every
// host carrying it shares. The saved location profiles (a bookmark with a name or
// a local folder) are not folder favorites and are never touched here.

// isDirectoryFavorite reports whether the bookmark is a folder kept from the star
// menu rather than a saved location profile.
func (bookmark sftpBookmark) isDirectoryFavorite() bool {
	return bookmark.name == "" && bookmark.local == ""
}

func (state *State) declarePathFavoritesTab(c ui.C, bounds gfx.Rect, view *pathCommandsSectionUI) {
	page, m := &state.pathCommands, state.messages.Tools
	tab := &page.favorites
	tab.kind = pathTabFavorites
	tab.rows = state.pathFavoriteRows(tab.rows[:0])
	tab.arrange(state)
	if len(tab.rows) == 0 {
		tab.checked.Clear()
		view.empty = state.reserveEmptyPage(c, bounds, m.PathFavoritesEmpty, m.PathFavoritesEmptySub, m.PathFavoritesAdd, hitPathCommandsAdd, iconStar, true)
		return
	}
	state.declarePathTab(c, tab, bounds, pathTabSpec{
		titles:     [3]string{m.PathCommandsColPath, m.PathCommandsColType, m.PathCommandsColScope},
		filterable: [3]bool{false, true, true},
		widths:     [2]float32{380, 120},
		flexMin:    pathCommandCommandMin,
		countFmt:   m.PathFavoritesCountFmt,
		divider:    hitPathFavoriteColDivider,
	})
}

// pathFavoriteRows gathers the folder favorites into one row per folder. rows is
// the tab's own slice, so a repaint reuses its memory.
func (state *State) pathFavoriteRows(rows []pathTabRow) []pathTabRow {
	m := state.messages.Tools
	for _, directory := range state.sftpLocalBookmarks {
		rows = append(rows, pathTabRow{local: true, path: directory})
	}
	find := func(directory string) int {
		for at := range rows {
			if !rows[at].local && rows[at].path == directory {
				return at
			}
		}
		return -1
	}
	global := make(map[string]bool)
	for _, bookmark := range state.sftpBookmarks {
		if !bookmark.isDirectoryFavorite() || !(bookmark.shared || bookmark.host == "") {
			continue
		}
		// One global folder: its empty scope means every server, so it is not
		// copied per host.
		global[bookmark.path] = true
		if find(bookmark.path) < 0 {
			rows = append(rows, pathTabRow{path: bookmark.path})
		}
	}
	for _, bookmark := range state.sftpBookmarks {
		if !bookmark.isDirectoryFavorite() || bookmark.shared || bookmark.host == "" {
			continue
		}
		if global[bookmark.path] {
			continue
		}
		index := find(bookmark.path)
		if index < 0 {
			rows = append(rows, pathTabRow{path: bookmark.path})
			index = len(rows) - 1
		}
		if !slices.Contains(rows[index].scope, bookmark.host) {
			rows[index].scope = append(rows[index].scope, bookmark.host)
		}
	}
	for index := range rows {
		row := &rows[index]
		row.cells[0] = row.path
		row.cells[1], row.cells[2] = m.PathFavoritesTypeRemote, state.pathCommandScopeLabel(row.scope)
		if row.local {
			row.cells[1], row.cells[2] = m.PathFavoritesTypeLocal, m.PathFavoritesScopeLocal
		}
	}
	return rows
}

// pathFavoriteEdit is the favorites editor's state. It edits a copy; nothing
// reaches the folders behind the star menu until Save.
type pathFavoriteEdit struct {
	editing bool
	// original is the row being edited: where it is kept now, which its new place
	// replaces.
	original pathTabRow

	local  bool
	path   dialogField
	pathEd text.Editor

	pathScopeField

	error string
}

func (state *State) openPathFavoriteEdit(row pathTabRow) {
	edit := &state.pathCommands.favoriteEdit
	*edit = pathFavoriteEdit{}
	if row.path != "" {
		edit.editing = true
		edit.original = copyPathTabRow(row)
		edit.local = row.local
		edit.pathEd.Insert(row.path)
		edit.scope = append([]string(nil), row.scope...)
	}
	state.modal = modalPathFavoriteEdit
}

func (state *State) declarePathFavoriteEditDialog(c ui.C) {
	if state.modal != modalPathFavoriteEdit {
		return
	}
	edit, m, pal := &state.pathCommands.favoriteEdit, state.messages.Tools, state.pal
	title := m.PathFavoritesNewTitle
	if edit.editing {
		title = m.PathFavoritesEditTitle
	}
	viewport := dialogViewport(c)
	height := min(float32(620), max(float32(380), viewport.Height-60))
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: title, Width: 520, Height: height,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitPathFavoriteDismiss, CloseID: hitPathFavoriteClose,
		InitialFocusID: hitPathFavoritePath,
	})
	dialog.Body(func() {
		ui.Scroll(c).Fill().Scrollbars().Children(func() {
			ui.Column(c).FillWidth().PadSides(16, 16, 8, 16).Gap(dialogRowGap).Children(func() {
				state.declarePathFavoriteKindRow(c, edit)
				placeholder := m.PathFavoritesPathPlaceholder
				edit.path.declare(c, state, &edit.pathEd, dialogFieldSpec{
					ID: hitPathFavoritePath, Label: m.PathCommandsColPath, Placeholder: placeholder,
					Height: dialogRowHeight(c.Theme()), Invalid: edit.error == m.PathFavoritesInvalid,
				})
				if !edit.local {
					state.declarePathScopeField(c, &edit.pathScopeField)
				}
				if edit.error != "" {
					ui.Text(c, edit.error).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.danger).LineHeight(18).MarginSides(4, 0, 0, 0)
				}
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(c,
			components.ButtonAction{ID: hitPathFavoriteCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPathFavoriteSave, Label: m.SnippetSave, Variant: components.ButtonDefault},
		)
	})
}

// declarePathFavoriteKindRow declares the row that says which kind of folder the
// editor keeps: one on this computer, or one on the servers. The chosen kind is
// the filled button.
func (state *State) declarePathFavoriteKindRow(c ui.C, edit *pathFavoriteEdit) {
	m, pal := state.messages.Tools, state.pal
	ui.Row(c).Height(32).Shrink(0).FillWidth().Items(ui.Center).Children(func() {
		ui.Text(c, m.PathFavoritesTypeField).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(20).Grow(1)
		ui.Row(c).Size(240, 32).Shrink(0).Justify(ui.End).Gap(8).Children(func() {
			local, remote := style.VariantOutline, style.VariantDefault
			if edit.local {
				local, remote = style.VariantDefault, style.VariantOutline
			}
			ui.Button(c, m.PathFavoritesTypeLocal).Height(28).Variant(local).Hit(hitPathFavoriteLocal, m.PathFavoritesTypeLocal)
			ui.Button(c, m.PathFavoritesTypeRemote).Height(28).Variant(remote).Hit(hitPathFavoriteRemote, m.PathFavoritesTypeRemote)
		})
	})
}

func (state *State) clickPathFavoriteEditDialog(id gfx.ID) {
	edit := &state.pathCommands.favoriteEdit
	switch id {
	case hitPathFavoriteClose, hitPathFavoriteCancel, hitPathFavoriteDismiss:
		state.closeModal()
	case hitPathFavoriteSave:
		state.savePathFavorite()
	case hitPathFavoriteLocal, hitPathFavoriteRemote:
		edit.local = id == hitPathFavoriteLocal
		edit.error = ""
	default:
		if id.Scope() == hitPathCommandScopeChip {
			edit.pathScopeField.remove(id)
		}
	}
}

// savePathFavorite writes the editor's row back to the folders behind the star
// menu: the local list for a folder kept on this computer, and one entry per host
// for a folder kept on the servers.
func (state *State) savePathFavorite() {
	edit, m := &state.pathCommands.favoriteEdit, state.messages.Tools
	directory := strings.TrimSpace(edit.pathEd.String())
	if directory == "" {
		edit.error = m.PathFavoritesInvalid
		return
	}
	remote := !edit.local
	if remote {
		directory = path.Clean(directory)
	} else {
		directory = filepath.Clean(directory)
	}
	if !validPathFavorite(directory, remote) {
		edit.error = m.PathFavoritesInvalid
		return
	}
	// A server still in the combobox is a choice the user selected; save it.
	edit.pick()
	scope := sanitizePathScope(edit.scope)
	local := slices.Clone(state.sftpLocalBookmarks)
	marks := slices.Clone(state.sftpBookmarks)
	// The row leaves the folders it was kept in before its new place is written:
	// the folder itself and the kind of folder may both have changed.
	if edit.editing {
		local = removeLocalFavorite(local, edit.original.path)
		marks = removeRemoteFavorite(marks, edit.original.path)
	}
	if remote {
		if len(scope) == 0 {
			// Global: one shared folder, not a copy on every server.
			bookmark := sftpBookmark{path: directory, shared: true}
			if !slices.Contains(marks, bookmark) {
				if len(marks) >= maxBookmarks {
					edit.error = m.PathFavoritesLimit
					return
				}
				marks = append(marks, bookmark)
			}
		} else {
			for _, id := range scope {
				bookmark := sftpBookmark{host: id, path: directory}
				if slices.Contains(marks, bookmark) {
					continue
				}
				if bookmarkCountForHost(marks, id) >= maxBookmarksPerHost || len(marks) >= maxBookmarks {
					edit.error = m.PathFavoritesLimit
					return
				}
				marks = append(marks, bookmark)
			}
		}
	} else if localFavoriteIndex(local, directory) < 0 {
		if len(local) >= maxBookmarksPerHost {
			edit.error = m.PathFavoritesLimit
			return
		}
		local = append(local, directory)
	}
	state.sftpLocalBookmarks, state.sftpBookmarks = local, marks
	state.pathCommands.favorites.checked.Clear()
	state.closeModal()
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// deletePathFavorites drops the rows from the folders behind the star menu.
func (state *State) deletePathFavorites(rows []pathTabRow) {
	local, marks := state.sftpLocalBookmarks, state.sftpBookmarks
	for _, row := range rows {
		if row.local {
			local = removeLocalFavorite(local, row.path)
			continue
		}
		marks = removeRemoteFavorite(marks, row.path)
	}
	state.sftpLocalBookmarks, state.sftpBookmarks = local, marks
	state.pathCommands.favorites.checked.Clear()
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// removeLocalFavorite drops a folder from the folders kept on this computer.
func removeLocalFavorite(local []string, directory string) []string {
	if directory == "" {
		return local
	}
	return slices.DeleteFunc(local, func(other string) bool { return other == directory })
}

// removeRemoteFavorite drops every host's folder favorite for a path, leaving the
// saved location profiles alone.
func removeRemoteFavorite(marks []sftpBookmark, directory string) []sftpBookmark {
	if directory == "" {
		return marks
	}
	return slices.DeleteFunc(marks, func(bookmark sftpBookmark) bool {
		return bookmark.isDirectoryFavorite() && bookmark.path == directory
	})
}

// bookmarkCountForHost counts the bookmarks kept for a host, which is what the
// per-host limit counts: the folder favorites and the location profiles alike.
func bookmarkCountForHost(marks []sftpBookmark, host string) int {
	count := 0
	for _, bookmark := range marks {
		if !bookmark.shared && bookmark.host == host {
			count++
		}
	}
	return count
}

// validPathFavorite reports whether a folder can be kept: a local one is a path of
// this computer, a remote one a path of the server.
func validPathFavorite(directory string, remote bool) bool {
	if directory == "" || len(directory) > 2048 || strings.ContainsRune(directory, 0) || strings.ContainsFunc(directory, unicode.IsControl) {
		return false
	}
	if remote {
		return path.IsAbs(directory)
	}
	return filepath.IsAbs(directory)
}
