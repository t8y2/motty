package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

var (
	hitNoteSideAdd     = tree.ID(notesHits, "side-add")
	hitNoteSideOpen    = tree.ID(notesHits, "side-open")
	hitNoteSideClose   = tree.ID(notesHits, "side-close")
	hitNoteSideLinked  = tree.ID(notesHits, "side-linked")
	hitNoteSideExpand  = tree.ID(notesHits, "side-expand-all")
	hitNoteSideRowOpen = tree.Sub(notesHits, tree.Name("side-row-open"))
)

// The sidebar keeps its own browsing state; its selected note is edited through
// the library's draft, so the panel and the library never hold two copies.
type noteSidebar struct {
	open                         bool
	inputVersion                 uint64
	observedQuery                string
	queryChanged                 time.Duration
	queryDirty                   bool
	content                      notesUI
	width, fraction              float32
	lastQuery                    string
	bounds                       gfx.Rect
	widthDragging, splitDragging bool
}

// noteSidebarBlocked reports whether notes input belongs to the main window
// while the notes sidebar is hosted in its own window.
func (s *State) noteSidebarBlocked() bool {
	return s.sidePanelDetached(sidePanelNotes) && !s.moduleWindows.detachedInput
}

func (s *State) noteSidebarVisible() bool {
	if s.noteTarget != nil || s.modalBlocksPanel() || s.noteSidebarBlocked() {
		return false
	}
	return s.activeSection == sectionTerminal && s.fullscreenDesktop() == nil && s.notesPanelOpen()
}

// noteSidebarOwnsFocus reports whether id is a control of the visible notes
// sidebar that takes the keyboard for itself (its tree, preview text or source
// editor). Like the session manager's tree rows they keep the keyboard after a
// click over a remote desktop; buttons and the splitters hand it back.
func (s *State) noteSidebarOwnsFocus(id gfx.ID) bool {
	if id.IsZero() || !s.noteSidebarVisible() {
		return false
	}
	switch id {
	case hitNotePreviewText, hitNoteBody:
		return true
	}
	if _, ok := id.In(hitNoteRows); ok {
		return true
	}
	if _, ok := id.In(hitNoteFolderRows); ok {
		return true
	}
	if _, ok := id.In(hitNoteDisclosures); ok {
		return true
	}
	// The live tree names its rows and chevrons in its own bound scope, which
	// is what the pointer and focus actually carry.
	n := &s.noteSidebarState().content
	rows := n.view.treeScratch.rows
	for i := range rows {
		if id == n.page.tree.RowID(i) {
			return true
		}
		if rows[i].folder && id == n.page.tree.DisclosureID(i) {
			return true
		}
	}
	return false
}
func (s *State) noteSidebarState() *noteSidebar {
	return s.noteSidebarFor(s.deck.ActiveWorkspace())
}

func (s *State) noteSidebarFor(id layoutcore.WorkspaceID) *noteSidebar {
	if s.noteSidebars == nil {
		s.noteSidebars = make(map[layoutcore.WorkspaceID]*noteSidebar)
	}
	if s.noteSidebars[id] == nil {
		s.noteSidebars[id] = &noteSidebar{width: 400, fraction: .5, content: notesUI{
			noteDraft: &noteDraft{},
			view:      noteViewState{mode: notePreview},
		}}
		s.noteSidebars[id].content.view.expanded = map[string]bool{}
	}
	return s.noteSidebars[id]
}

func (s *State) notesPanelOpen() bool { return s.notesPanelOpenFor(s.deck.ActiveWorkspace()) }
func (s *State) notesPanelOpenFor(id layoutcore.WorkspaceID) bool {
	v := s.noteSidebars[id]
	return v != nil && v.open
}
func (s *State) notePreviewState() *notesUI {
	if s.noteTarget != nil {
		return s.noteTarget
	}
	if s.noteSidebarVisible() {
		return &s.noteSidebarState().content
	}
	return &s.notes
}
func (v *noteSidebar) stopCapture() {
	v.inputVersion++
	v.widthDragging, v.splitDragging = false, false
	v.content.view.previewSelect.EndDrag()
	v.content.view.pointerValid = false
	v.content.view.editMenu.open = false
	if v.content.owner == &v.content {
		v.content.owner = nil
	}
}
func (s *State) noteBrowserNote(note savedNote) savedNote {
	if buffer := s.notes.drafts[note.ID]; buffer != nil {
		note.Title, note.Body, note.Tags = buffer.title.String(), buffer.body.String(), noteWords(buffer.tags.String())
	} else if note.ID == s.notes.selected && s.notes.noteDraft != nil {
		note.Title, note.Body, note.Tags = s.notes.title.String(), s.notes.body.String(), noteWords(s.notes.tags.String())
	}
	return note
}

func (s *State) syncNoteSidebar() {
	s.syncNoteSidebarContent(&s.noteSidebarState().content)
}
func (s *State) syncNoteSidebarContent(n *notesUI) {
	if n.selected == "" {
		return
	}
	i := s.noteIndex(n.selected)
	if i < 0 {
		n.selected = ""
		n.noteDraft = &noteDraft{}
		n.view.clearPreviewSelection()
		n.clearNotePreview()
		return
	}
	incoming := s.notes.list[i]
	if n.noteDraft == nil || n.draft.ID != n.selected || s.notes.drafts[n.selected] != n.noteDraft {
		// The panel edits the library's own draft, so text typed in either one
		// is the same note with one undo history. A draft map that was reset
		// (discarding changes on exit) leaves the panel holding an orphan; the
		// identity check puts it back on the note the library now has.
		n.noteDraft = s.noteBuffer(n.selected)
		n.view.clearPreviewSelection()
		n.clearNotePreview()
		return
	}
	if !n.changed() && !n.composing() && string(mustNoteJSON(incoming)) != string(mustNoteJSON(n.draft)) {
		applyNoteIncoming(n.noteDraft, incoming)
	}
}

// selectNoteSidebarContent switches the notes panel to note id as a single
// selection, keeping its editing state with the shared draft.
func (s *State) selectNoteSidebarContent(n *notesUI, id string) bool {
	if !s.storeNoteSidebarSelection(n, id) {
		return false
	}
	s.resetNoteTreeSelection(n, id)
	return true
}

// storeNoteSidebarSelection switches the panel's edited note without changing
// the tree's multiple selection.
func (s *State) storeNoteSidebarSelection(n *notesUI, id string) bool {
	if s.noteIndex(id) < 0 {
		return false
	}
	if n.selected == id {
		return true
	}
	n.clearNotePreview()
	n.error = ""
	n.view.codeActions.source = ""
	n.view.codeActions.targets = nil
	n.selected = id
	n.setPreviewScroll(0)
	n.view.clearPreviewSelection()
	n.view.editMenu.open = false
	s.syncNoteSidebarContent(n)
	return true
}
func (s *State) clickNoteSidebar(id gfx.ID) bool {
	if id == hitNoteSideClose {
		if s.notesPanelOpen() {
			s.clickNotes(hitNotesPanel)
		}
		return true
	}
	n := &s.noteSidebarState().content
	v := &n.view
	if id == hitNotes {
		if !s.flushNoteDraft() {
			return true
		}
		s.noteLinksRecheck()
		s.setActiveSection(sectionNotes)
		s.refreshNoteHosts()
		s.save()
		return true
	}
	if n.confirm != "" {
		switch id {
		case hitNoteCancel:
			n.confirm = ""
		case hitNoteConfirm:
			s.deleteNoteSelection(n, false)
		case hitNoteDeleteAll:
			s.deleteNoteSelection(n, true)
		}
		return id.Scope() == notesHits
	}
	defer func() {
		if id == hitNoteSideExpand || id == hitNoteSideLinked {
			s.save()
			return
		}
		if _, ok := id.In(hitNoteDisclosures); ok {
			s.save()
			return
		}
		if _, ok := id.In(hitNoteFolderRows); ok {
			s.save()
			return
		}
		if _, ok := id.In(hitNoteRows); ok {
			s.save()
		}
	}()
	if v.menu == "note" || v.menu == "folder" {
		switch id {
		case hitNoteRename, hitNotePin, hitNoteDelete, hitNoteExport, hitNoteLinkUnlink, hitNoteFolderRemove, hitNoteFolderUnlink:
			if v.menuFolder {
				n.folder = v.menuID
				v.treeFolderSelection = true
			} else if !(id == hitNoteDelete && s.noteSelectedCount(n) > 1) && !s.selectNoteSidebarContent(n, v.menuID) {
				v.menu = ""
				return true
			}
		}
		v.menu = ""
	}
	if id == hitNoteSideAdd {
		s.addNote(n)
		return true
	}
	if s.clickNoteLink(id) {
		return true
	}
	if token, ok := id.In(hitNoteRowMore); ok {
		noteID := v.tokenNotes[token]
		if s.noteIndex(noteID) >= 0 {
			s.noteMenuTarget(n, noteID, true)
			v.menu = "note"
			v.menuID = noteID
			v.menuFolder = false
			v.overlayFrom = id
			s.save()
		}
		return true
	}
	if token, ok := id.In(hitNoteFolderMore); ok {
		folder := v.tokenFolders[token]
		if folder != "" {
			v.menu = "folder"
			v.menuID = folder
			v.menuFolder = true
			v.overlayFrom = id
			n.folder = folder
			v.treeFolderSelection = true
			s.save()
		}
		return true
	}
	if i, ok := id.In(hitNoteModes); ok {
		v.mode = []noteMode{noteSource, notePreview, noteSplit}[min(i, 2)]
		v.focus = hitNoteBody
		if v.mode == notePreview {
			v.focus = id
		}
		s.save()
		return true
	}
	if i, ok := id.In(hitNoteFormats); ok {
		s.formatNote(i)
		return true
	}
	switch id {
	case hitNoteRename:
		s.beginNoteInline(n, v.menuID, v.menuFolder, false)
		return true
	case hitNoteDelete:
		if s.noteSelectedCount(n) > 0 {
			n.confirm = "note"
		}
		return true
	case hitNotePin:
		s.toggleNotePin(n)
		return true
	case hitNoteExport:
		s.exportNotesFor(n, false)
		return true
	case hitNoteFolderRemove:
		if n.folder != "" {
			n.confirm = "folder"
		}
		return true
	case hitNoteFolderUnlink:
		s.noteFolderUnlink(n.folder)
		return true
	}
	if id == hitNoteSideExpand {
		if n.query.String() == "" {
			expand := s.noteSidebarCanExpandAll()
			for _, folder := range s.notes.folders {
				v.expanded[folder.ID] = expand
			}
		}
		return true
	}
	if token, ok := id.In(hitNoteSideRowOpen); ok {
		s.openNoteWindow(v.tokenNotes[token])
		return true
	}
	if s.clickNoteCodeCopy(id, n) {
		return true
	}
	if id == hitNoteOutline {
		n.openNoteOutline()
		return true
	}
	if id == hitNoteSideOpen {
		s.openNoteWindow(n.selected)
		return true
	}
	if id == hitNoteSideLinked {
		n.sideAll = !n.sideAll
		return true
	}
	if id == hitNoteLoadImages {
		s.syncNoteSidebar()
		if n.selected != "" {
			s.loadNoteImagesContent(n, true)
		}
		return true
	}
	token, ok := id.In(hitNoteDisclosures)
	if !ok {
		token, ok = id.In(hitNoteFolderRows)
	}
	if ok {
		if path := v.tokenFolders[token]; path != "" {
			v.expanded[path] = !v.expanded[path]
		}
		return true
	}
	if token, ok := id.In(hitNoteRows); ok {
		s.selectNoteSidebarContent(n, v.tokenNotes[token])
		return true
	}
	if i, ok := id.In(hitNoteLinks); ok {
		if url := n.rendered.Link(i); url != "" && s.options.OpenURL != nil {
			if err := s.options.OpenURL(url); err != nil {
				n.error = err.Error()
			}
		}
		return true
	}
	// Stale editing hits must never fall through to the main editor.
	return tree.Within(id.Scope(), notesHits)
}
func (s *State) noteSidebarPointer(e gfx.PointerEvent) gfx.EventResult {
	v := s.noteSidebarState()
	n := &v.content
	n.view.pointer = gfx.Point{X: e.X, Y: e.Y}
	n.view.pointerValid = e.Kind != gfx.PointerExit
	if n.confirm != "" || n.view.menu != "" || n.view.editMenu.open {
		return gfx.EventResult{}
	}
	if n.view.popup != "" {
		if e.Target == hitNotePicker {
			if r, ok := s.noteEditMenuPointer(n, e); ok {
				return r
			}
		}
		return gfx.EventResult{}
	}
	if r, ok := s.noteEditMenuPointer(n, e); ok {
		return r
	}
	if e.Kind == gfx.PointerDown && e.Button == gfx.PointerButtonSecondary {
		rows := n.view.treeScratch.rows
		first, last := n.page.tree.Visible()
		for i := max(first, 0); i <= last && i < len(rows); i++ {
			if n.page.tree.RowID(i) != e.Target || rows[i].id == "" {
				continue
			}
			row := rows[i]
			n.view.menuFolder = row.folder
			n.view.menuID = row.id
			if row.folder {
				n.view.menu = "folder"
				n.view.overlayFrom = hitNoteFolderMore.At(n.view.folderTokens[row.id])
				n.folder = row.id
				n.view.treeFolderSelection = true
			} else {
				n.view.menu = "note"
				n.view.overlayFrom = hitNoteRowMore.At(n.view.noteTokens[row.id])
				s.noteMenuTarget(n, row.id, true)
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	if e.Kind == gfx.PointerDown && (n.view.inlineID != "" || n.view.inlineNew) && e.Target != hitNoteInline {
		if !s.commitNoteInline(n) {
			return gfx.EventResult{Handled: true, Focus: hitNoteInline, Repaint: true}
		}
	}
	if e.Kind == gfx.PointerDown && (e.Button == gfx.PointerButtonPrimary || e.Button == gfx.PointerButtonNone) && e.ClickCount == 2 {
		rows := n.view.treeScratch.rows
		first, last := n.page.tree.Visible()
		for i := max(first, 0); i <= last && i < len(rows); i++ {
			if n.page.tree.RowID(i) == e.Target && !rows[i].folder && rows[i].id != "" {
				s.openNoteWindow(rows[i].id)
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
	}
	if e.Kind == gfx.PointerDown && (e.Target == hitNoteTitle || e.Target == hitNoteBody) && !s.activateNoteView(n) {
		return gfx.EventResult{Handled: true}
	}
	if r := s.notePreviewSelectionPointer(e); r.Handled {
		return r
	}
	if r := n.code.Pointer(e); r.Handled {
		return r
	}
	if pointInRect(e.X, e.Y, v.bounds) || e.Kind == gfx.PointerExit {
		// Native controls activate on an unconsumed pointer-up.
		// Moves of a press held on a control (the width splitter dragged back
		// across the panel) belong to that control; only hover is swallowed so
		// it does not reach the terminal beneath.
		return gfx.EventResult{Handled: e.Kind == gfx.PointerMove && !e.Captured || e.Kind == gfx.PointerExit || e.Target.IsZero(), Repaint: true}
	}
	return gfx.EventResult{}
}
func (s *State) noteSidebarScroll(e gfx.ScrollEvent) gfx.EventResult {
	n := &s.noteSidebarState().content
	if n.confirm != "" {
		return gfx.EventResult{Handled: true}
	}
	if n.view.menu != "" {
		if r, ok := s.menuWheel(e); ok {
			return r
		}
		return gfx.EventResult{Handled: true}
	}
	if n.view.popup != "" {
		return gfx.EventResult{Handled: true}
	}
	if n.sourceBounds.Width > 0 && pointInRect(e.X, e.Y, n.sourceBounds) {
		step := e.DeltaY
		if e.Pages != 0 {
			step = e.StepYIn(1, n.sourceBounds.Height)
		}
		n.code.ScrollBy(0, step)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	// The tree and the preview are the page's scroll areas: WindowConfig gives
	// the wheel to them before it reaches here.
	return gfx.EventResult{}
}
func (s *State) noteSidebarKey(e gfx.KeyEvent) gfx.EventResult {
	v := s.noteSidebarState()
	n := &v.content
	p := &n.page
	if result := p.side.Key(e); result.Handled {
		s.noteSidebarAfterLayout(n)
		s.save()
		return result
	}
	if result := s.noteTreeDeleteKey(n, e); result.Handled {
		return result
	}
	return s.noteViewKey(n, e)
}
