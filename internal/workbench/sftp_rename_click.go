package workbench

import "github.com/vivaui/viva/gfx"

// A selected row remains a drag source until the button comes up. Remember the
// file's name and folder, since a refresh can move another file into its row.
type sftpRenamePress struct {
	row                 gfx.ID
	at                  gfx.Point
	directory, original string
	local               bool
}

func (state *State) sftpSelectedRenamePointer(w *sftpWindow, view *sftpView, event gfx.PointerEvent) gfx.EventResult {
	switch event.Kind {
	case gfx.PointerDown:
		view.renamePress = sftpRenamePress{}
		if edit := view.rename; edit != nil {
			fromClick := edit.fromClick
			edit.fromClick = false
			// The first release of a double click on a selected file exposes
			// its name field. The second press still opens the file, even when
			// it now lands on that field. Later clicks edit the text normally.
			if state.sftpRenameSelectedOnClick && fromClick && event.Button == gfx.PointerButtonPrimary && event.DoubleClick() && event.Modifiers == 0 &&
				(event.Target == hitSFTPInlineRename || event.Target == edit.row) {
				folder := view.active()
				index := sftpRowNameIndex(folder.rows, edit.original)
				_, composing := edit.editor.Composition()
				if index >= 0 && view.local == edit.local && folder.path == edit.directory && !composing && edit.editor.String() == folder.displayFilename(edit.original) {
					view.rename = nil
					if w != nil {
						w.openEntry(edit.local, index)
					} else {
						folder.selectRow(index, 0)
						if view.local {
							state.openLocalSelected(view)
						} else {
							state.openSelectedSFTP(view)
						}
					}
					return gfx.EventResult{Handled: true, Repaint: true}
				}
			}
			return gfx.EventResult{}
		}
		if event.Button != gfx.PointerButtonPrimary || event.ClickCount != 1 || event.Modifiers != 0 {
			return gfx.EventResult{}
		}
		if !state.sftpRenameSelectedOnClick {
			return gfx.EventResult{}
		}
		local, folder := view.local, view.active()
		index, row := folder.listRow(event.Target)
		if w != nil {
			local, index, row = w.rowTarget(event.Target)
			folder = w.folder(local)
		}
		if !row || folder.searching() || index < 0 || index >= len(folder.rows) || !folder.rows[index].selected {
			return gfx.EventResult{}
		}
		for i := range folder.rows {
			if i != index && folder.rows[i].selected {
				return gfx.EventResult{}
			}
		}
		view.renamePress = sftpRenamePress{row: event.Target, at: gfx.Point{X: event.X, Y: event.Y}, directory: folder.path, original: folder.rows[index].entry.Name, local: local}
	case gfx.PointerMove:
		if press := view.renamePress; !press.row.IsZero() && sftpRenamePressMoved(press, event) {
			view.renamePress = sftpRenamePress{}
		}
	case gfx.PointerExit:
		view.renamePress = sftpRenamePress{}
	case gfx.PointerUp:
		press := view.renamePress
		view.renamePress = sftpRenamePress{}
		if !state.sftpRenameSelectedOnClick || press.row.IsZero() || event.Target != press.row || event.Button != gfx.PointerButtonPrimary || event.Modifiers != 0 ||
			event.DoubleClick() || sftpRenamePressMoved(press, event) || view.local != press.local || view.active().path != press.directory ||
			view.panelDrag.state.Dragging() || w != nil && w.drag.active {
			return gfx.EventResult{}
		}
		if entry, ok := state.selectedSFTPEntry(view); ok && entry.Name == press.original && state.beginSFTPRename(view) {
			view.rename.fromClick = true
			view.rename.row = press.row
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPInlineRename}
		}
	}
	return gfx.EventResult{}
}

func sftpRenamePressMoved(press sftpRenamePress, event gfx.PointerEvent) bool {
	dx, dy := event.X-press.at.X, event.Y-press.at.Y
	return dx*dx+dy*dy >= 4*4
}
