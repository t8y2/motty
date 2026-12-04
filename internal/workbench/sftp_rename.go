package workbench

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

var (
	hitSFTPInlineRename          = tree.ID(sftpWindowHits, "inline-rename")
	hitSettingsSFTPRenameOnClick = tree.ID(settingsHits, "sftp-rename-on-click")
)

// The draft identifies a file by directory and name. Sorting or a background
// refresh can change the index of the row without changing what Enter renames.
// local says which folder of the panel the draft belongs to, since both sides
// hold rows of their own.
type sftpInlineRename struct {
	directory, original string
	local               bool
	editor              text.Editor
	field               ui.Field
	input               app.TextInput
	row                 gfx.ID
	focus               bool
	scroll              float32
	rejectedName        string
	keepSelection       bool
}

func (state *State) beginSFTPRename(view *sftpView) bool {
	folder, busy := &view.sftpFolder, view.busy
	if view.local {
		folder, busy = &view.lfolder, view.localBusy
	} else if view.worker == nil {
		return false
	}
	directory := view.menuEntryDirectory(view.local, folder.path)
	if view.rename != nil || busy || directory == "" || folder.searching() ||
		view.dialog != sftpDialogNone || view.editPath != "" {
		return false
	}
	if w := view.detached; w != nil {
		// A local side needs no server, so only the window's own state can
		// keep it from renaming.
		if w.closed || w.navigationBusy() || !view.local && !w.connected() {
			return false
		}
		w.cancelDrag()
	}
	view.cancelPanelDrag()
	entry, ok := state.selectedSFTPEntry(view)
	if !ok {
		return false
	}
	edit := &sftpInlineRename{directory: directory, original: entry.Name, local: view.local, focus: true}
	name := folder.displayFilename(entry.Name)
	edit.editor.Insert(name)
	stem := name
	if !entry.IsDir() {
		if dot := strings.LastIndexByte(stem, '.'); dot > 0 && dot < len(stem)-1 {
			stem = stem[:dot]
		}
	}
	edit.editor.SetSelection(text.Range{End: utf8.RuneCountInString(stem)})
	edit.field.Bind(&edit.editor)
	edit.input.Editor = &edit.editor
	view.rename = edit
	// Tree mode paints no list rows: the entry may live in the tree only, and
	// the editor then rides the tree row that declares it.
	if index := sftpRowNameIndex(folder.rows, entry.Name); index >= 0 {
		folder.list.ScrollIntoView(index)
	}
	return true
}

// reconcileSFTPRename drops a draft the panel can no longer paint: the side it
// belongs to is not the one on show, its folder was left, or something the
// window does (blocked) has taken the page. Every condition is read from the
// side the draft named, so a busy server does not close a local draft.
func (view *sftpView) reconcileSFTPRename(canvas *gfx.Canvas, blocked bool) {
	edit := view.rename
	if edit == nil {
		return
	}
	folder, busy := &view.sftpFolder, view.busy
	if edit.local {
		folder, busy = &view.lfolder, view.localBusy
	}
	if blocked || busy || view.local != edit.local || view.dialog != sftpDialogNone ||
		edit.directory != folder.path && !view.directoryTreeHasEntry(edit.local, edit.directory, edit.original) || folder.searching() ||
		(!edit.focus && canvas.Focused() != hitSFTPInlineRename) ||
		sftpRowNameIndex(folder.rows, edit.original) < 0 && !view.directoryTreeHasEntry(edit.local, edit.directory, edit.original) {
		view.rename = nil
	}
}

func (state *State) declareSFTPRename(c ui.C, view *sftpView, row gfx.ID, entry sftpclient.Entry, local bool) bool {
	edit := view.rename
	if edit == nil || edit.original != entry.Name || edit.local != local {
		return false
	}
	edit.row = row
	ui.Slot(c).Grow(1).Height(26).Draw(func(d *ui.DrawContext) {
		edit.paint(d, state.messages.SFTPNewName)
	})
	if edit.focus {
		c.Canvas().RequestFocusOnce(hitSFTPInlineRename)
		edit.focus = false
	}
	return true
}

const sftpRenameInset = float32(4)

func (edit *sftpInlineRename) paint(d *ui.DrawContext, label string) {
	canvas, bounds := d.Canvas, d.Rect
	if edit.field.Invalid && edit.editor.String() != edit.rejectedName {
		edit.field.Invalid = false
	}
	snapshot := edit.field.Snapshot(d.Frame, hitSFTPInlineRename, label, "")
	look := components.TextEntryRecipe(*d.Theme, gfx.State{
		Focused: snapshot.Focused, Invalid: snapshot.Invalid, Hovered: canvas.Hovered() == snapshot.ID,
	})
	canvas.RoundedBorder(bounds, look.Radius, look.BorderWidth, look.Border, look.Fill)
	viewport := bounds.Inset(gfx.Insets{Left: sftpRenameInset, Right: sftpRenameInset})
	if viewport.Width <= 0 {
		return
	}

	// Keep the full shaped line at a shifted origin. Its clipped text and the
	// text bounds reported to the platform then share the same mouse geometry.
	style := snapshot.Text.TextStyle(d.Theme)
	line := viewport
	line.Width = max(viewport.Width, canvas.TextWidthStyle(snapshot.Value, style)+1)
	caret := canvas.LabelOrigin(snapshot.Value, line, style, gfx.AlignStart) - line.X +
		canvas.TextCaretStyle(snapshot.Value, style, snapshot.Caret)
	edit.scroll = min(edit.scroll, caret)
	edit.scroll = max(edit.scroll, caret-viewport.Width+1)
	edit.scroll = min(max(edit.scroll, 0), line.Width-viewport.Width)
	line.X -= edit.scroll
	canvas.Clip(viewport)
	components.PaintInputContent(canvas, *d.Theme, bounds, line, snapshot)
	canvas.Unclip()
}

// An outside press can confirm a rename before it activates another row or
// control. Losing focus for other reasons still discards the draft.
func (state *State) sftpRenameClick(w *sftpWindow, event gfx.PointerEvent) gfx.EventResult {
	if !state.sftpRenameOnClick || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary || event.Target == hitSFTPInlineRename {
		return gfx.EventResult{}
	}
	if w == nil {
		if state.modal != modalNone {
			return gfx.EventResult{}
		}
		w = state.activeSFTPWindow()
	}
	var view *sftpView
	if w != nil {
		if w.localListBlocked() {
			return gfx.EventResult{}
		}
		view = w.view
	} else if session := state.contextSession(); session != nil && state.filesPanelShown() {
		view = session.files
	}
	if view == nil || view.rename == nil {
		return gfx.EventResult{}
	}
	edit := view.rename
	keepEditing := gfx.EventResult{Handled: true, Focus: hitSFTPInlineRename, Repaint: true}
	if _, composing := edit.editor.Composition(); composing {
		return keepEditing
	}
	folder := view.active()
	index, row := folder.listRow(event.Target)
	blank := event.Target == hitSFTPListBackground || w != nil && event.Target == sftpWindowList[sideIndex(edit.local)]
	edit.keepSelection = blank || row && folder.rows[index].entry.Name != edit.original
	// Select on the original list: a synchronous local rename can move the
	// clicked entry to another index before the List receives this press.
	var previous sftpPlace
	if row || blank {
		previous = folder.place()
		if blank {
			folder.clearSelection()
		} else {
			folder.selectRow(index, event.Modifiers)
		}
	}
	if !state.submitSFTPRename(view, edit) {
		if row || blank {
			folder.restorePlace(previous)
		}
		edit.keepSelection = false
		return keepEditing
	}
	view.rename = nil
	if row || blank {
		if w != nil {
			w.selectionChanged(edit.local)
		}
		result := gfx.EventResult{Handled: true, Repaint: true}
		if row && folder.selected >= 0 {
			result.Focus = folder.listRowsScope.At(folder.selected)
		}
		return result
	}
	return gfx.EventResult{}
}

func (state *State) sftpRenameKey(view *sftpView, event gfx.KeyEvent) gfx.EventResult {
	edit := view.rename
	if edit == nil || event.Target != hitSFTPInlineRename || event.Release || event.Modifiers != 0 {
		return gfx.EventResult{}
	}
	if event.Key != gfx.KeyEnter && event.Key != gfx.KeyEscape {
		return gfx.EventResult{}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	if _, composing := edit.editor.Composition(); composing || event.Repeat {
		return result
	}
	if event.Key == gfx.KeyEnter && !state.submitSFTPRename(view, edit) {
		result.Focus = hitSFTPInlineRename
		return result
	}
	view.rename = nil
	result.Focus, result.FocusVisible = edit.row, true
	return result
}

// submitSFTPRename reports whether the field can close. Validation and a busy
// queue leave the draft available for correction. Only a server result can
// announce a successful remote rename; a local one is done here and now.
func (state *State) submitSFTPRename(view *sftpView, edit *sftpInlineRename) bool {
	name := edit.editor.String()
	var folder *sftpFolder
	if edit.local {
		folder = &view.lfolder
	} else {
		folder = &view.sftpFolder
	}
	if name == folder.displayFilename(edit.original) || folder.path != edit.directory && !view.directoryTreeHasEntry(edit.local, edit.directory, edit.original) ||
		sftpRowNameIndex(folder.rows, edit.original) < 0 && !view.directoryTreeHasEntry(edit.local, edit.directory, edit.original) {
		return true
	}
	fail := func(detail string) bool {
		edit.field.Invalid = true
		edit.rejectedName = name
		state.fileOpenNotice(view.detached, state.messages.SFTPRename, detail, components.ToastError)
		return false
	}
	if strings.TrimSpace(name) == "" || !validRemoteBaseName(name) || strings.ContainsAny(name, "\r\n") {
		return fail(state.messages.SFTPErrRenameInvalid)
	}
	encoded, err := charset.EncodeFilename(name, folder.filenameEncoding)
	if err != nil {
		return fail(err.Error())
	}
	if folder.hasEntry(encoded) {
		return fail(state.messages.SFTPErrDirectoryExists)
	}
	if edit.local {
		return state.submitLocalRename(view, edit, name, fail)
	}
	if view.worker == nil || view.busy || !view.worker.Rename(path.Join(edit.directory, edit.original), path.Join(edit.directory, encoded)) {
		return fail(state.messages.SFTPUnavailable)
	}
	view.busy, view.operation = true, sftpclient.OperationRename
	view.keepRenameSelection = edit.keepSelection
	view.moveAfterRename = false
	view.status = fmt.Sprintf(state.messages.SFTPRenamingFmt, folder.displayFilename(edit.original))
	view.errorText = ""
	return true
}
