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
	if s.sideDrawer.enabled && !s.terminalOnly {
		return s.sideDrawerHostingFor(id, drawerTabNotes)
	}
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
		n.clearNoteImages()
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
		n.clearNoteImages()
		return
	}
	if !n.changed() && !n.composing() && string(mustNoteJSON(incoming)) != string(mustNoteJSON(n.draft)) {
		applyNoteIncoming(n.noteDraft, incoming)
	}
}
func (s *State) clickNoteSidebar(id gfx.ID) bool {
	if id == hitNoteSideClose {
		if s.sideDrawerHosting(drawerTabNotes) {
			s.closeSideDrawer()
			return true
		}
		if s.notesPanelOpen() {
			s.clickNotes(hitNotesPanel)
		}
		return true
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
	n := &s.noteSidebarState().content
	if id == hitNoteSideAdd {
		s.addNote(n)
		return true
	}
	if s.clickNoteLink(id) || s.clickNoteFindActions(id) {
		return true
	}
	if i, ok := id.In(hitNoteModes); ok {
		n.view.mode = []noteMode{noteSource, notePreview, noteSplit}[min(i, 2)]
		n.view.focus = hitNoteBody
		if n.view.mode == notePreview {
			n.view.focus = id
		}
		s.save()
		return true
	}
	if i, ok := id.In(hitNoteFormats); ok {
		s.formatNote(i)
		return true
	}
	if id == hitNoteSideExpand {
		if n.query.String() == "" {
			expand := s.noteSidebarCanExpandAll()
			for _, folder := range s.notes.folders {
				n.view.expanded[folder.ID] = expand
			}
		}
		return true
	}
	if token, ok := id.In(hitNoteSideRowOpen); ok {
		s.openNoteWindow(s.notes.view.tokenNotes[token])
		return true
	}
	if s.clickNoteCodeCopy(id, n) {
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
		if path := s.notes.view.tokenFolders[token]; path != "" {
			n.view.expanded[path] = !n.view.expanded[path]
		}
		return true
	}
	if token, ok := id.In(hitNoteRows); ok {
		key := s.notes.view.tokenNotes[token]
		if s.noteIndex(key) >= 0 && key != n.selected {
			n.clearNoteImages()
			n.error = ""
			n.view.codeActions.source = ""
			n.view.codeActions.targets = nil
			n.selected = key
			n.previewScroll = 0
			n.view.clearPreviewSelection()
			s.syncNoteSidebar()
		}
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
	if e.Key == gfx.KeyEscape && e.Target == hitNotePreviewText {
		n.view.clearPreviewSelection()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}
