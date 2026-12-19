package workbench

import (
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitSFTPBrowseSync         = tree.ID(sftpWindowHits, "sync-browsing")
	hitSFTPBookmarkNew        = tree.ID(sftpHits, "bookmark-new")
	hitSFTPBookmarkNewProfile = tree.ID(sftpHits, "bookmark-new-profile")
	// The favorite editor's controls. They keep the file window's names so that
	// every page hosting the view, the docked panel's and a window's own,
	// routes them to the editor.
	hitSFTPBookmarkSave         = tree.ID(sftpWindowHits, "bookmark-save")
	hitSFTPBookmarkRemove       = tree.ID(sftpWindowHits, "bookmark-remove")
	hitSFTPBookmarkCancel       = tree.ID(sftpWindowHits, "bookmark-cancel")
	hitSFTPBookmarkDialog       = tree.ID(sftpWindowHits, "bookmark-editor")
	hitSFTPBookmarkFields       = tree.Sub(sftpWindowHits, tree.Name("bookmark-fields"))
	hitSFTPBookmarkBrowse       = tree.ID(sftpWindowHits, "bookmark-browse-local")
	hitSFTPBookmarkPair         = tree.ID(sftpWindowHits, "bookmark-pair")
	hitSFTPBookmarkSync         = tree.ID(sftpWindowHits, "bookmark-sync")
	hitSFTPBookmarkScope        = tree.ID(sftpWindowHits, "bookmark-scope-select")
	hitSFTPBookmarkScopeDismiss = tree.ID(sftpWindowHits, "bookmark-scope-dismiss")
	hitSFTPBookmarkScopeSite    = tree.ID(sftpWindowHits, "bookmark-scope-site")
	hitSFTPBookmarkScopeShared  = tree.ID(sftpWindowHits, "bookmark-scope-shared")
)

// sftpBookmarkEditor edits one favorite: the folder a side showed when its
// star was pressed, the other pane's folder when the pair is kept, and, for a
// favorite the connection keeps, a name of its own and the connections it is
// offered to. The view owns it, so the docked panel, a detached window and a
// file tab all open the same editor.
type sftpBookmarkEditor struct {
	open, editing bool
	// local is the side whose star was pressed; pair keeps the other side's
	// folder with it.
	local, pair bool
	// kept says the favorite being edited is one the connection keeps, and
	// original names it; otherwise originalLocal is this computer's folder.
	kept, shared, sync bool
	original           sftpBookmark
	originalLocal      string
	fields             [3]text.Editor // name, local directory, server directory
	pathFocus          pathFieldFocus // the folder field the keyboard was in
	fieldRows          [3]ui.FormFieldState
	fieldTexts         [3]ui.Field
	fieldBound         [3]bool
	scopeRow           ui.FormFieldState // the “Available to” field around the scope trigger
	errorText          string
	scopeOpen          bool
}

func cleanBookmarkName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > 256 || strings.ContainsFunc(name, unicode.IsControl) {
		return ""
	}
	return name
}

func validBookmarkLocal(directory string) bool {
	return directory == "" || filepath.IsAbs(directory) && len(directory) <= 2048 && !strings.ContainsFunc(directory, unicode.IsControl)
}

// Favorites are shared configuration. Preserve a path from another operating
// system on restore; native validation still applies before opening or saving.
func validSavedBookmarkLocal(directory string) bool {
	if directory == "" {
		return true
	}
	if len(directory) > 2048 || strings.ContainsFunc(directory, unicode.IsControl) {
		return false
	}
	if strings.HasPrefix(directory, `\\`) {
		parts := strings.Split(strings.TrimPrefix(directory, `\\`), `\`)
		return len(parts) >= 2 && parts[0] != "" && parts[1] != ""
	}
	if len(directory) >= 3 && (directory[0] >= 'A' && directory[0] <= 'Z' || directory[0] >= 'a' && directory[0] <= 'z') && directory[1] == ':' && (directory[2] == '\\' || directory[2] == '/') {
		return true
	}
	return filepath.IsAbs(directory) || path.IsAbs(directory)
}

// bookmarkBelongsTo is the one rule for which favorites the connection keeps
// that a view may offer: its own, and the ones kept for all connections.
func bookmarkBelongsTo(bookmark sftpBookmark, session *Session) bool {
	return bookmark.host == session.host.CatalogID || bookmark.shared
}

func (state *State) sftpHostBookmarks(session *Session) []sftpBookmark {
	var bookmarks []sftpBookmark
	for _, bookmark := range state.sftpBookmarks {
		if bookmarkBelongsTo(bookmark, session) {
			bookmarks = append(bookmarks, bookmark)
		}
	}
	return bookmarks
}

func (state *State) bookmarkScopeSize(host string, shared bool) int {
	count := 0
	for _, bookmark := range state.sftpBookmarks {
		if bookmark.shared == shared && (shared || bookmark.host == host) {
			count++
		}
	}
	return count
}

// pairAvailable reports whether the other side's folder can be kept with this
// one: a pair takes a folder of each side, and a local terminal's panel has
// no server.
func (w sftpPlaceBrowser) pairAvailable() bool {
	if w.view != nil && w.view.paneTab != nil {
		other := w.counterpartTab()
		if other == nil || !other.ready() || other.isLocal() == w.view.paneTab.isLocal() {
			return false
		}
		rs := w.remoteSession()
		return rs != nil && rs.hasServer()
	}
	return w.session.hasServer() && !w.view.localOnly
}

// editFolderFavorite opens the editor on the folder a side shows: on the
// favorite that keeps it already, or on a new favorite for it. The other
// pane's folder is what a pair would keep.
func (w sftpPlaceBrowser) editFolderFavorite(local bool) {
	b := &w.view.bookmark
	folder := w.folder(local)
	if folder.path == "" || w.view.dialogOpen() || w.navigationBusy() ||
		local && w.localBusy() || !local && (w.view.busy || !w.connected() || w.session.host.CatalogID == "") {
		return
	}
	w.cancelDrag()
	w.closeHeaderMenu()
	w.view.bookmarksOpen = false
	if window := w.view.detached; window != nil {
		window.ui.menuOpen = false
		if w.view.paneTab != nil {
			if side, ok := window.sideOfTab(w.view.paneTab); ok {
				window.setActiveSide(side)
			}
		}
	}
	favorite, editing := w.folderFavorite(local)
	if !editing {
		favorite = sftpFavorite{}
		if local {
			favorite.localOnly = folder.path
		} else {
			favorite.bookmark = sftpBookmark{path: folder.path}
		}
	}
	localFolder, serverFolder := favorite.folder(true), favorite.folder(false)
	pair := favorite.paired()
	if !pair && w.pairAvailable() {
		// A new favorite offers the pair with the folders the panes show.
		if local {
			serverFolder = w.folder(false).path
		} else {
			localFolder = w.folder(true).path
		}
	}
	*b = sftpBookmarkEditor{
		open: true, editing: editing, local: local, pair: pair,
		kept: editing && favorite.localOnly == "", shared: favorite.bookmark.shared,
		sync: pair && favorite.bookmark.sync, original: favorite.bookmark, originalLocal: favorite.localOnly,
		fields: [3]text.Editor{*text.NewEditor(favorite.bookmark.name), *text.NewEditor(localFolder), *text.NewEditor(serverFolder)},
	}
}

// editNewProfile opens the favorite editor on a new paired favorite, with both
// panes' folders filled in: the places menu's location profile entry, beside
// pressing a pane's star and choosing to keep the other side.
func (w sftpPlaceBrowser) editNewProfile(local bool) {
	if !w.pairAvailable() {
		return
	}
	b := &w.view.bookmark
	if w.view.dialogOpen() || w.navigationBusy() || local && w.localBusy() ||
		!local && (w.view.busy || !w.connected() || w.session.host.CatalogID == "") {
		return
	}
	w.cancelDrag()
	w.closeHeaderMenu()
	w.view.bookmarksOpen = false
	if window := w.view.detached; window != nil {
		window.ui.menuOpen = false
		if w.view.paneTab != nil {
			if side, ok := window.sideOfTab(w.view.paneTab); ok {
				window.setActiveSide(side)
			}
		}
	}
	*b = sftpBookmarkEditor{
		open: true, local: local, pair: true,
		fields: [3]text.Editor{*text.NewEditor(""), *text.NewEditor(w.folder(true).path), *text.NewEditor(w.folder(false).path)},
	}
}

// saveBookmark keeps what the editor shows, in place of the favorite being
// edited when there is one. A favorite with a server folder is the
// connection's; this computer's folder on its own is kept for every session.
// Saving never moves the panes.
func (w sftpPlaceBrowser) saveBookmark() {
	b, m := &w.view.bookmark, w.owner.messages.SFTPWindow
	for i := range b.fields {
		if _, composing := b.fields[i].Composition(); composing {
			return
		}
	}
	local, server := strings.TrimSpace(b.fields[1].String()), strings.TrimSpace(b.fields[2].String())
	if !b.pair {
		// Without the pair only the side whose star was pressed is kept.
		if b.local {
			server = ""
		} else {
			local = ""
		}
	}
	if !validFavoriteFolders(local, server, b.sync) {
		b.errorText = m.FavoriteInvalid
		return
	}
	if local != "" {
		local = filepath.Clean(local)
	}
	if server == "" {
		w.saveLocalFavorite(local)
		return
	}
	catalogID := ""
	if rs := w.remoteSession(); rs != nil {
		catalogID = rs.host.CatalogID
	}
	w.saveConnectionFavorite(sftpBookmark{
		host: catalogID, path: path.Clean(server), name: cleanBookmarkName(b.fields[0].String()),
		local: local, shared: b.shared, sync: b.sync,
	})
}

// validFavoriteFolders says whether a favorite may keep the folders the editor
// shows: at least one, each an absolute path of its side's rules, and both
// when it restores synchronized browsing.
func validFavoriteFolders(local, server string, sync bool) bool {
	return (local != "" || server != "") && validBookmarkLocal(local) &&
		(server == "" || validSyncDirectory(server) && len(server) <= 2048) &&
		!(sync && (local == "" || server == ""))
}

// saveConnectionFavorite keeps a favorite of the connection. One edited in
// place replaces itself; a new one, or one moved to another scope, needs room
// there.
func (w sftpPlaceBrowser) saveConnectionFavorite(bookmark sftpBookmark) {
	b, state, m := &w.view.bookmark, w.owner, w.owner.messages.SFTPWindow
	if bookmark.shared {
		bookmark.host = ""
	}
	if bookmark.host == "" && !bookmark.shared {
		b.errorText = m.FavoriteInvalid
		return
	}
	index := -1
	if b.editing && b.kept {
		index = slices.Index(state.sftpBookmarks, b.original)
	}
	changingScope := index >= 0 && (b.original.shared != bookmark.shared || b.original.host != bookmark.host)
	if (index < 0 || changingScope) && state.bookmarkScopeSize(bookmark.host, bookmark.shared) >= maxBookmarksPerHost ||
		index < 0 && len(state.sftpBookmarks) >= maxBookmarks {
		b.errorText = m.FavoriteLimit
		return
	}
	if b.editing && !b.kept {
		// The favorite was this computer's folder on its own; the connection keeps it now.
		w.forgetLocalFavorite(b.originalLocal)
	}
	if index >= 0 {
		state.sftpBookmarks[index] = bookmark
	} else {
		state.sftpBookmarks = append(state.sftpBookmarks, bookmark)
	}
	w.favoriteSaved()
}

// saveLocalFavorite keeps directory as one of this computer's folders on its
// own. A folder kept already needs no second entry: an edited favorite then
// gives way to it.
func (w sftpPlaceBrowser) saveLocalFavorite(directory string) {
	b, state := &w.view.bookmark, w.owner
	// The favorite edited: a record of the connection's, or this computer's
	// own entry, which keeps its place in the list.
	connection, index := -1, -1
	if b.editing && b.kept {
		connection = slices.Index(state.sftpBookmarks, b.original)
	} else if b.editing {
		index = localFavoriteIndex(state.sftpLocalBookmarks, b.originalLocal)
	}
	kept := localFavoriteIndex(state.sftpLocalBookmarks, directory)
	if index < 0 && kept < 0 && len(state.sftpLocalBookmarks) >= maxBookmarksPerHost {
		b.errorText = w.owner.messages.SFTPWindow.FavoriteLimit
		return
	}
	if connection >= 0 {
		state.sftpBookmarks = slices.Delete(state.sftpBookmarks, connection, connection+1)
	}
	switch {
	case index < 0 && kept < 0:
		state.sftpLocalBookmarks = append(state.sftpLocalBookmarks, directory)
	case index >= 0 && kept >= 0 && kept != index:
		state.sftpLocalBookmarks = slices.Delete(state.sftpLocalBookmarks, index, index+1)
	case index >= 0:
		state.sftpLocalBookmarks[index] = directory
	}
	w.favoriteSaved()
}

func (w sftpPlaceBrowser) forgetLocalFavorite(directory string) {
	if index := localFavoriteIndex(w.owner.sftpLocalBookmarks, directory); index >= 0 {
		w.owner.sftpLocalBookmarks = slices.Delete(w.owner.sftpLocalBookmarks, index, index+1)
	}
}

// favoriteSaved ends a saved edit: the favorites are kept and the editor
// closes.
func (w sftpPlaceBrowser) favoriteSaved() {
	w.owner.save()
	w.view.bookmark.open = false
	if w.owner.options.Invalidate != nil {
		w.owner.options.Invalidate()
	}
}

// removeBookmark forgets the favorite being edited and closes the editor.
func (w sftpPlaceBrowser) removeBookmark() {
	b := &w.view.bookmark
	if !b.open || !b.editing {
		return
	}
	w.removeFavorite(sftpFavorite{localOnly: b.originalLocal, bookmark: b.original})
	b.open = false
	if w.owner.options.Invalidate != nil {
		w.owner.options.Invalidate()
	}
}

func (w sftpPlaceBrowser) clickBookmarkEditor(id gfx.ID) {
	b, m := &w.view.bookmark, w.owner.messages.SFTPWindow
	switch id {
	case hitSFTPBookmarkCancel:
		b.open = false
	case hitSFTPBookmarkSave:
		w.saveBookmark()
	case hitSFTPBookmarkRemove:
		w.removeBookmark()
	case hitSFTPBookmarkPair:
		// Synchronized browsing needs both folders.
		b.pair, b.sync, b.errorText = !b.pair, b.sync && !b.pair, ""
	case hitSFTPBookmarkSync:
		b.sync = !b.sync
	case hitSFTPBookmarkScope:
		b.scopeOpen = !b.scopeOpen
	case hitSFTPBookmarkScopeDismiss:
		b.scopeOpen = false
	case hitSFTPBookmarkScopeSite, hitSFTPBookmarkScopeShared:
		// A host that was never saved has no connection to keep the favorite for.
		if id == hitSFTPBookmarkScopeSite && w.session.host.CatalogID == "" {
			return
		}
		b.shared = id == hitSFTPBookmarkScopeShared
		b.scopeOpen = false
		b.errorText = ""
	case hitSFTPBookmarkBrowse:
		directory, err := w.owner.options.OpenDirectory(app.OpenDirectoryOptions{Title: m.FavoriteLocal})
		if err == nil {
			b.fields[1] = *text.NewEditor(directory)
		} else if !errors.Is(err, app.ErrCanceled) {
			w.owner.fileOpenNotice(w.view.detached, m.DirectoryFavorites, err.Error(), components.ToastError)
		}
	}
}

// bookmarkPage is the page that declares the favorite editor: the window's
// own, or the workbench page when the file manager is a tab.
func (w *sftpWindow) bookmarkPage() *ui.Page {
	return w.owner.windowPage()
}

// dialogOpen reports whether a dialog of the view is open: one of its file
// dialogs, or the favorite editor. Both are modal for the view: a shortcut
// or a second dialog that waits for a file dialog waits for the editor too.
func (view *sftpView) dialogOpen() bool {
	return view.dialog != sftpDialogNone || view.bookmark.open
}

// declareSFTPBookmarkDialog declares the docked panel's favorite editor, when
// the panel's star opened it, on the workbench page that hosts the panel.
func (state *State) declareSFTPBookmarkDialog(session *Session) {
	if session == nil || session.files == nil || !session.files.bookmark.open {
		return
	}
	sftpPlaceBrowser{owner: state, session: session, view: session.files}.declareBookmarkDialog()
}

// sftpBookmarkKey routes the keys of the docked panel's favorite editor, which
// the workbench page declares with the file window's identities.
func (state *State) sftpBookmarkKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if state.activeSection != sectionTerminal || !ok || session.files == nil || !session.files.bookmark.open {
		return gfx.EventResult{}, false
	}
	return sftpPlaceBrowser{owner: state, session: session, view: session.files}.bookmarkKey(event)
}

// bookmarkEditorField is the editor's field a target names, when the editor
// is open on the view: what the page's text fields, the shortcuts and the
// native text input of the docked panel resolve to.
func (view *sftpView) bookmarkEditorField(target gfx.ID) (int, bool) {
	if !view.bookmark.open {
		return 0, false
	}
	index, ok := target.In(hitSFTPBookmarkFields)
	return index, ok && index < len(view.bookmark.fields)
}

// declareBookmarkDialog declares the favorite editor as a dialog of the page
// that hosts the view: the docked panel's workbench page, the standalone
// window's page, or the workbench page's file tab. Its fields and buttons
// keep the application's identities, so each host dispatches them the same way.
func (w sftpPlaceBrowser) declareBookmarkDialog() {
	b, m := &w.view.bookmark, w.owner.messages.SFTPWindow
	title, side := m.FavoriteAdd, 2
	if b.editing {
		title = m.FavoriteEdit
	}
	if b.pair {
		title = m.FavoriteProfileTitle
	}
	if b.local {
		side = 1
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 520, Layer: dialogLayer,
		Scope: hitSFTPBookmarkDialog, CloseID: hitSFTPBookmarkCancel, InitialFocusID: hitSFTPBookmarkFields.At(side),
	})
	dialog.Body(func() {
		w.declareBookmarkBody()
	})
	dialog.Footer(func() {
		row := ui.Row().Fill().Gap((*ui.PageTheme()).Metrics.GapItem).Items(ui.Center)
		row.Children(func() {
			if b.editing {
				ui.Button(m.FavoriteRemove).Danger().Hit(hitSFTPBookmarkRemove, m.FavoriteRemove).Shrink(0)
			}
			ui.Spacer().Grow(1)
			ui.Button(w.owner.messages.Cancel).Secondary().Hit(hitSFTPBookmarkCancel, w.owner.messages.Cancel).Shrink(0)
			ui.Button(m.FavoriteSave).Primary().Hit(hitSFTPBookmarkSave, m.FavoriteSave).Shrink(0)
		})
	})
}

// declareBookmarkBody declares the editor's fields and switches: the folder
// the star was pressed on, whether the other side's folder is kept with it,
// and what a favorite of the connection is called and offered to. They are
// page controls: the host's click handler dispatches their identities, and
// the page owns their keys and wheel.
func (w sftpPlaceBrowser) declareBookmarkBody() {
	b, theme, m := &w.view.bookmark, *ui.PageTheme(), w.owner.messages.SFTPWindow
	canvas := ui.Canvas()
	// Only a favorite with a server folder is the connection's, so only that
	// one has a name and connections to be offered to.
	connection := !b.local || b.pair
	ui.Column().Fill().Gap(8).Children(func() {
		w.declareBookmarkFolder(b.local)
		if w.pairAvailable() {
			pair := m.FavoritePairLocal
			if b.local {
				pair = m.FavoritePairRemote
			}
			ui.Row().Height(32).Items(ui.Center).Children(func() {
				ui.Checkbox(w.owner.pageFlag(b.pair), pair).Hit(hitSFTPBookmarkPair, pair).Grow(1)
			})
		}
		if b.pair {
			w.declareBookmarkFolder(!b.local)
			ui.Row().Height(32).Items(ui.Center).Children(func() {
				ui.Checkbox(w.owner.pageFlag(b.sync), m.FavoriteSync).Hit(hitSFTPBookmarkSync, m.FavoriteSync).Grow(1)
			})
		}
		if connection {
			ui.Row().Height(56).Gap(8).Items(ui.End).Children(func() {
				w.declareBookmarkField(0).Grow(1)
				scopeWidth := max(canvas.TextWidth(m.FavoriteSite, theme.Metrics.FontSizeM), canvas.TextWidth(m.FavoriteShared, theme.Metrics.FontSizeM)) + 36
				value := m.FavoriteSite
				if b.shared {
					value = m.FavoriteShared
				}
				b.scopeRow.For = hitSFTPBookmarkScope
				scopeField := ui.FormField(&b.scopeRow, m.FavoriteScope).
					Width(max(132, scopeWidth)).Height(56).Shrink(0)
				scopeField.Children(func() {
					trigger := ui.Button(value).Small().Outline().Hit(hitSFTPBookmarkScope, value).Height(32)
					w.declareBookmarkScopeMenu(trigger)
				})
			})
		}
		if b.errorText != "" {
			ui.Text(b.errorText).FontSize(theme.Metrics.FontSizeS).Color(w.owner.pal.danger)
		}
	})
}

// declareBookmarkFolder declares the field of the folder on one side. This
// computer's also gets the button that chooses a folder.
func (w sftpPlaceBrowser) declareBookmarkFolder(local bool) {
	m := w.owner.messages.SFTPWindow
	if !local {
		w.declareBookmarkField(2)
		return
	}
	ui.Row().Height(56).Gap(8).Items(ui.End).Children(func() {
		w.declareBookmarkField(1).Grow(1)
		w.owner.declareIconButton(hitSFTPBookmarkBrowse, iconFolderOpen, m.FavoriteChooseLocal, false, iconButtonQuiet).Size(32, 32)
	})
}

// declareBookmarkScopeMenu declares the scope choice's popup under its trigger:
// this connection's favorites, or the ones kept for all connections.
func (w sftpPlaceBrowser) declareBookmarkScopeMenu(trigger ui.Box) {
	b, m := &w.view.bookmark, w.owner.messages.SFTPWindow
	var rows menuRows
	rs := w.remoteSession()
	rows.add(components.ContextMenuItem{ID: hitSFTPBookmarkScopeSite, Label: m.FavoriteSite, Kind: components.ContextMenuRadio, Selected: !b.shared, Disabled: rs == nil || rs.host.CatalogID == ""})
	rows.add(components.ContextMenuItem{ID: hitSFTPBookmarkScopeShared, Label: m.FavoriteShared, Kind: components.ContextMenuRadio, Selected: b.shared})
	ui.Menu(trigger, &b.scopeOpen, func(menu *ui.MenuItems) {
		rows.declare(w.owner.after, menu, func(id gfx.ID) { w.clickBookmarkEditor(id) })
	})
}

// declareBookmarkField declares text field i of the editor (name, local
// directory, server directory): a labelled row around a page text bound to the
// editor, whose title is the field's label.
func (w sftpPlaceBrowser) declareBookmarkField(i int) ui.Box {
	b, m := &w.view.bookmark, w.owner.messages.SFTPWindow
	label := [3]string{m.FavoriteName, m.FavoriteLocal, m.FavoriteRemote}[i]
	id := hitSFTPBookmarkFields.At(i)
	if !b.fieldBound[i] {
		b.fieldTexts[i].Bind(&b.fields[i])
		b.fieldBound[i] = true
	}
	b.fieldRows[i].For = id
	if i != 0 {
		// The two folder fields hold paths: the press that puts the keyboard in
		// one selects the whole folder, so a paste replaces it (#3549).
		b.pathFocus.track(ui.Canvas(), id, &b.fields[i])
	}
	field := ui.FormField(&b.fieldRows[i], label).FillWidth().Height(56)
	field.Children(func() { ui.TextField(&b.fieldTexts[i], label, "", ui.WithID(id)) })
	return field
}

// bookmarkKey handles the keys of the open editor: Escape closes it without
// saving, Enter saves from a field or the Save button, and Enter and Space
// turn a switch that has the keys. The scope menu's own keys stay the page's.
func (w sftpPlaceBrowser) bookmarkKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	b := &w.view.bookmark
	if !b.open {
		return gfx.EventResult{}, false
	}
	// The open scope menu's focus trap owns Escape: let it dismiss the menu
	// and leave the editor open.
	if b.scopeOpen && event.Key == gfx.KeyEscape {
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if !event.Release && !event.Repeat && event.Modifiers == 0 && (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) &&
		(event.Target == hitSFTPBookmarkPair || event.Target == hitSFTPBookmarkSync) {
		w.clickBookmarkEditor(event.Target)
		return handled, true
	}
	if index, ok := event.Target.In(hitSFTPBookmarkFields); ok && index < len(b.fields) {
		if _, composing := b.fields[index].Composition(); composing {
			return gfx.EventResult{}, false
		}
	}
	if event.Release || event.Repeat || event.Modifiers != 0 {
		return gfx.EventResult{}, false
	}
	switch event.Key {
	case gfx.KeyEscape:
		b.open = false
		return handled, true
	case gfx.KeyEnter:
		if _, field := event.Target.In(hitSFTPBookmarkFields); field || event.Target == hitSFTPBookmarkSave {
			w.saveBookmark()
			return handled, true
		}
	}
	return gfx.EventResult{}, false
}
