package workbench

import "github.com/vivaui/viva/gfx"

// noteSelectionKey is the tree key a note occupies in the view's Selection.
// Folders are not selectable, so note keys are distinct from folder keys.
func (n *notesUI) noteSelectionKey(id string) int {
	if token, ok := n.view.noteTokens[id]; ok {
		return 2*token + 1
	}
	return -1
}

// resetNoteTreeSelection makes id the only selected note in view n, or clears
// the tree choice when id is empty. It does not change which note n edits.
func (s *State) resetNoteTreeSelection(n *notesUI, id string) {
	n.view.selection.Clear()
	if id == "" {
		n.page.tree.Select(-1)
		return
	}
	if key := n.noteSelectionKey(id); key >= 0 {
		n.view.selection.Add(key)
	}
	for i, e := range n.view.treeScratch.rows {
		if !e.folder && e.id == id {
			n.page.tree.Select(i)
			return
		}
	}
	n.page.tree.Select(-1)
}

// pruneNoteTreeSelection drops selected keys whose notes are no longer in the
// tree's rows: a search, a collapsed folder, or a deleted note.
func (n *notesUI) pruneNoteTreeSelection(rows []noteTreeEntry) {
	if n.view.selection.Len() == 0 {
		return
	}
	for key := range n.view.selection.All() {
		if key < 1 || key%2 != 1 {
			n.view.selection.Remove(key)
			continue
		}
		id := n.view.tokenNotes[(key-1)/2]
		visible := false
		for _, e := range rows {
			if !e.folder && e.id != "" && e.id == id {
				visible = true
				break
			}
		}
		if !visible {
			n.view.selection.Remove(key)
		}
	}
}

// seedNoteTreeSelection restores the current note to the tree choice after
// filters cleared it, and makes the tree's current row that note.
func (n *notesUI) seedNoteTreeSelection(rows []noteTreeEntry) {
	if n.selected == "" {
		return
	}
	if n.page.kind != noteSurfaceSidebar && n.view.treeFolderSelection {
		return
	}
	if n.view.selection.Len() == 0 {
		for i, e := range rows {
			if e.folder || e.id != n.selected {
				continue
			}
			if key := n.noteSelectionKey(e.id); key >= 0 {
				n.view.selection.Add(key)
				n.page.tree.Select(i)
			}
			return
		}
		return
	}
	if n.page.tree.Selected() >= 0 {
		return
	}
	if key := n.noteSelectionKey(n.selected); key < 0 || !n.view.selection.Has(key) {
		return
	}
	for i, e := range rows {
		if !e.folder && e.id == n.selected {
			n.page.tree.Select(i)
			return
		}
	}
}

// noteSelectedIDs returns the selected notes that still exist, falling back to
// the current note when the tree choice is empty.
func (s *State) noteSelectedIDs(n *notesUI) []string {
	var ids []string
	if n.view.selection.Len() > 0 {
		for _, note := range s.notes.list {
			if key := n.noteSelectionKey(note.ID); key >= 0 && n.view.selection.Has(key) {
				ids = append(ids, note.ID)
			}
		}
	}
	if len(ids) == 0 && n.selected != "" && s.noteIndex(n.selected) >= 0 {
		ids = append(ids, n.selected)
	}
	return ids
}

func (s *State) noteSelectedCount(n *notesUI) int {
	return len(s.noteSelectedIDs(n))
}

// noteTreeKeyTarget reports whether target names a row of the notes tree.
func (s *State) noteTreeKeyTarget(n *notesUI, target gfx.ID) bool {
	if target.IsZero() {
		return false
	}
	first, last := n.page.tree.Visible()
	for i := max(first, 0); i <= last; i++ {
		if n.page.tree.RowID(i) == target {
			return true
		}
	}
	return false
}

// noteTreeDeleteKey asks for confirmation to delete the selected notes when
// Delete is pressed on a tree row.
func (s *State) noteTreeDeleteKey(n *notesUI, e gfx.KeyEvent) gfx.EventResult {
	if e.Release || e.Repeat || e.Key != gfx.KeyDelete || e.Modifiers != 0 {
		return gfx.EventResult{}
	}
	if n.confirm != "" || n.view.menu != "" || n.view.popup != "" {
		return gfx.EventResult{}
	}
	if !s.noteTreeKeyTarget(n, e.Target) || s.noteSelectedCount(n) == 0 {
		return gfx.EventResult{}
	}
	n.confirm = "note"
	return gfx.EventResult{Handled: true, Repaint: true}
}

// noteMenuTarget makes id the note a row menu acts on. When id is already part
// of a multiple selection the selection is kept; otherwise the selection
// collapses to id alone.
func (s *State) noteMenuTarget(n *notesUI, id string, side bool) {
	if key := n.noteSelectionKey(id); key >= 0 && n.view.selection.Has(key) {
		if side {
			s.storeNoteSidebarSelection(n, id)
		} else if s.notes.selected != id && s.flushNoteDraft() {
			s.save()
			s.storeNoteSelection(id)
		}
		if !side {
			n.view.treeFolderSelection = false
		}
		return
	}
	if side {
		s.selectNoteSidebarContent(n, id)
	} else {
		s.selectNote(id)
		n.view.treeFolderSelection = false
	}
}

// storeNoteTreeSelection updates the edited note of view n from the tree's
// choice without resetting that choice. It is the note-editing side of a
// selection change; the tree already holds the chosen keys.
func (s *State) storeNoteTreeSelection(n *notesUI, id string) bool {
	if id == "" || s.noteIndex(id) < 0 {
		if n == &s.notes {
			if s.notes.selected != "" && s.flushNoteDraft() {
				s.save()
				s.storeNoteSelection("")
			}
			return true
		}
		if n.selected != "" {
			n.selected = ""
			n.noteDraft = &noteDraft{}
			n.clearNotePreview()
			n.view.clearPreviewSelection()
		}
		return true
	}
	if n == &s.notes {
		if s.notes.selected == id {
			return true
		}
		if !s.flushNoteDraft() {
			return false
		}
		s.save()
		s.storeNoteSelection(id)
		return true
	}
	return s.storeNoteSidebarSelection(n, id)
}

// noteTreeSelectionChanged applies a choice made in the notes tree: the tree's
// Selection holds the chosen notes, and this keeps the edited note and the
// library's folder state in step with it.
func (s *State) noteTreeSelectionChanged(n *notesUI, rows []noteTreeEntry, side bool) {
	p := &n.page
	count := 0
	first, hasCurrent, currentSelected := "", false, false
	currentRow := p.tree.Selected()
	for i, e := range rows {
		if e.folder || e.id == "" || s.noteIndex(e.id) < 0 {
			continue
		}
		if key := n.noteSelectionKey(e.id); key >= 0 && n.view.selection.Has(key) {
			count++
			if first == "" {
				first = e.id
			}
			if e.id == n.selected {
				hasCurrent = true
			}
			if i == currentRow {
				currentSelected = true
			}
		}
	}
	if count == 0 {
		if i, ok := p.tree.Chosen(); ok && i >= 0 && i < len(rows) && rows[i].folder {
			return
		}
		s.storeNoteTreeSelection(n, "")
		return
	}
	target := ""
	if currentSelected && currentRow >= 0 && currentRow < len(rows) {
		target = rows[currentRow].id
	} else if hasCurrent {
		target = n.selected
	} else {
		target = first
	}
	if target == "" {
		return
	}
	if !s.storeNoteTreeSelection(n, target) {
		return
	}
	if n == &s.notes {
		n.view.treeFolderSelection = false
		if at := s.noteIndex(s.notes.selected); at >= 0 {
			n.folder = n.list[at].Folder
		}
	}
}
