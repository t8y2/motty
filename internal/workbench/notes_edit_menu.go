package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
	layoutcore "motty/internal/workspace"
)

var (
	hitNoteEditMenuDismiss   = tree.ID(notesHits, "edit-menu-dismiss")
	hitNoteEditMenuCut       = tree.ID(notesHits, "edit-menu-cut")
	hitNoteEditMenuCopy      = tree.ID(notesHits, "edit-menu-copy")
	hitNoteEditMenuPaste     = tree.ID(notesHits, "edit-menu-paste")
	hitNoteEditMenuSelectAll = tree.ID(notesHits, "edit-menu-select-all")
)

// noteEditMenu holds the state of the right-click context menu over a note
// text input or preview surface on platforms without native text menus (Web).
type noteEditMenu struct {
	open         bool
	seq          uint64
	revision     uint64
	at           gfx.Point
	target       gfx.ID
	preview      bool
	noteID       string
	draft        *noteDraft
	inlineID     string
	inlineNew    bool
	popup        string
	findBar      bool
	findPart     int
	findOpen     bool
	replacing    bool
	workspace    layoutcore.WorkspaceID
	sidebar      bool
	returnFocus  gfx.ID
	pendingFocus gfx.ID
}

func (s *State) noteEditMenuEnabled() bool {
	return browserPlatform()
}

func (s *State) noteEditViewVisible(n *notesUI) bool {
	if n == nil || s.closed || s.noteExit != nil {
		return false
	}
	if n.windowView {
		return s.noteWindowActive(n)
	}
	if s.modalBlocksPanel() {
		return false
	}
	if s.noteSidebarBlocked() {
		return s.activeSection == sectionNotes && &s.notes == n
	}
	if s.activeSection == sectionNotes && &s.notes == n {
		return true
	}
	return s.activeSection == sectionTerminal && s.fullscreenDesktop() == nil && s.notesPanelOpen() && &s.noteSidebarState().content == n
}

// noteTextInputTarget resolves target to a live editable note field without
// transferring draft ownership or mutating view state.
func (s *State) noteTextInputTarget(n *notesUI, target gfx.ID) (editor *text.Editor, singleLine bool, findBar bool, findPart int, ok bool) {
	if target.IsZero() || !s.noteEditViewVisible(n) || n.confirm != "" || n.view.menu != "" {
		return nil, false, false, 0, false
	}
	if n.editing.findOpen && n.selected != "" && n.noteDraft != nil && s.noteIndex(n.selected) >= 0 {
		if part, inBar := target.In(n.editing.bar.Parts()); inBar {
			switch part {
			case codeeditor.PartFind:
				return &n.editing.find.Query, true, true, part, true
			case codeeditor.PartReplacement:
				if n.editing.replacing {
					return &n.editing.find.Replacement, true, true, part, true
				}
			}
			return nil, false, false, 0, false
		}
	}
	var resolved *text.Editor
	s.withNoteView(n, func() { resolved = s.noteViewEditor(n, target, false) })
	if resolved == nil || target == hitNoteBody && n.view.mode == notePreview {
		return nil, false, false, 0, false
	}
	return resolved, target != hitNoteBody, false, 0, true
}

// notesTextInput reports whether target is a live editable note text field.
// Keeping clipboard shortcuts unhandled for these targets lets the browser
// deliver native copy/cut/paste events without losing the user gesture.
func (s *State) notesTextInput(target gfx.ID) bool {
	if !s.notesVisible() || target.IsZero() {
		return false
	}
	_, _, _, _, ok := s.noteTextInputTarget(s.noteContent(), target)
	return ok
}

func (s *State) noteEditMenuPointer(n *notesUI, e gfx.PointerEvent) (gfx.EventResult, bool) {
	if !s.noteEditMenuEnabled() || e.Kind != gfx.PointerDown || e.Button != gfx.PointerButtonSecondary {
		return gfx.EventResult{}, false
	}
	if n.confirm != "" || n.view.menu != "" || n.view.editMenu.open {
		return gfx.EventResult{}, false
	}
	if n.view.popup != "" && e.Target != hitNotePicker {
		return gfx.EventResult{}, false
	}
	sidebar := n != &s.notes && !n.windowView
	at := gfx.Point{X: e.X, Y: e.Y}
	next := n.view.editMenu.seq + 1
	if e.Target == hitNotePreviewText {
		n.view.editMenu = noteEditMenu{
			open:        true,
			seq:         next,
			revision:    next,
			at:          at,
			target:      hitNotePreviewText,
			preview:     true,
			noteID:      n.selected,
			draft:       n.noteDraft,
			workspace:   s.deck.ActiveWorkspace(),
			sidebar:     sidebar,
			returnFocus: hitNotePreviewText,
		}
		return gfx.EventResult{Handled: true, Focus: hitNotePreviewText, Repaint: true}, true
	}
	editor, _, findBar, findPart, ok := s.noteTextInputTarget(n, e.Target)
	if !ok {
		return gfx.EventResult{}, false
	}
	if e.Target == hitNoteTitle || e.Target == hitNoteBody || e.Target == hitNoteTags {
		if !s.activateNoteView(n) {
			return gfx.EventResult{Handled: true}, true
		}
		editor, _, findBar, findPart, ok = s.noteTextInputTarget(n, e.Target)
		if !ok {
			return gfx.EventResult{Handled: true}, true
		}
	}
	if e.Target == hitNoteBody {
		placeNoteCodeCaret(n, editor, at)
	}
	n.view.editMenu = noteEditMenu{
		open:        true,
		seq:         next,
		revision:    next,
		at:          at,
		target:      e.Target,
		noteID:      n.selected,
		draft:       n.noteDraft,
		inlineID:    n.view.inlineID,
		inlineNew:   n.view.inlineNew,
		popup:       n.view.popup,
		findBar:     findBar,
		findPart:    findPart,
		findOpen:    n.editing.findOpen,
		replacing:   n.editing.replacing,
		workspace:   s.deck.ActiveWorkspace(),
		sidebar:     sidebar,
		returnFocus: e.Target,
	}
	return gfx.EventResult{Handled: true, Focus: e.Target, Repaint: true}, true
}

func placeNoteCodeCaret(n *notesUI, editor *text.Editor, at gfx.Point) {
	if _, composing := editor.Composition(); composing || editor.SelectionCount() != 1 {
		return
	}
	offset, ok := n.code.OffsetAt(at)
	if !ok {
		return
	}
	pos := editor.RuneIndex(offset)
	sel := editor.Selection()
	if pos < sel.Start || pos > sel.End {
		editor.SetSelection(text.Range{Start: pos, End: pos})
		n.captureNoteSelection()
	}
}

func (s *State) noteEditMenuTargetValid(n *notesUI, menu noteEditMenu) bool {
	if !s.noteEditViewVisible(n) || n.confirm != "" || n.view.menu != "" {
		return false
	}
	if n.view.editMenu.revision != menu.revision {
		return false
	}
	if menu.sidebar && (s.deck.ActiveWorkspace() != menu.workspace || &s.noteSidebarState().content != n) {
		return false
	}
	if !menu.sidebar && !n.windowView && (s.activeSection != sectionNotes || &s.notes != n) {
		return false
	}
	if menu.preview {
		return n.selected == menu.noteID && n.noteDraft == menu.draft && s.noteIndex(menu.noteID) >= 0
	}
	switch {
	case menu.target == hitNoteInline:
		return n.view.inlineID == menu.inlineID && n.view.inlineNew == menu.inlineNew && (menu.inlineID != "" || menu.inlineNew)
	case menu.target == hitNotePicker:
		return n.view.popup == menu.popup && menu.popup != ""
	case menu.findBar:
		return n.editing.findOpen && n.selected == menu.noteID && n.noteDraft == menu.draft && s.noteIndex(menu.noteID) >= 0 &&
			(menu.findPart != codeeditor.PartReplacement || n.editing.replacing)
	case menu.target == hitNoteBody || menu.target == hitNoteTitle || menu.target == hitNoteTags:
		return n.selected == menu.noteID && n.noteDraft == menu.draft && s.noteIndex(menu.noteID) >= 0
	case menu.target == hitNoteSearch:
		return menu.sidebar || n.view.searchOpen
	}
	return false
}

func (s *State) declareNoteEditMenu(n *notesUI) {
	menu := &n.view.editMenu
	if focus := menu.pendingFocus; !focus.IsZero() {
		ui.Canvas().RequestFocusOnce(focus)
		menu.pendingFocus = gfx.ID{}
	}
	if !menu.open {
		return
	}
	if !s.noteEditMenuEnabled() || !s.noteEditMenuTargetValid(n, *menu) {
		menu.open = false
		return
	}
	messages := s.messages
	canWrite := s.options.SetClipboardText != nil || s.options.SetClipboardTextAsync != nil
	canRead := s.options.ClipboardText != nil || s.options.ClipboardTextAsync != nil
	var rows menuRows
	if menu.preview {
		hasSelection := n.rendered.SelectedText(n.view.previewSelect.In(0)) != ""
		rows.add(components.ContextMenuItem{
			ID: hitNoteEditMenuCopy, Label: messages.MenuCopy, Icon: lucideIcons[iconCopy], Disabled: !hasSelection || !canWrite,
		})
		rows.chord(keymap.Chord{Modifiers: keymap.Primary, Char: 'c'})
		rows.separate()
		rows.add(components.ContextMenuItem{
			ID: hitNoteEditMenuSelectAll, Label: messages.MenuSelectAll, Icon: lucideIcons[iconSelectAll], Disabled: n.rendered.TextLen() == 0,
		})
		rows.chord(keymap.Chord{Modifiers: keymap.Primary, Char: 'a'})
	} else {
		editor, _, _, _, ok := s.noteTextInputTarget(n, menu.target)
		if !ok {
			menu.open = false
			return
		}
		_, composing := editor.Composition()
		sel := editor.Selection()
		selected := !composing && editor.SelectionCount() == 1 && sel.Start != sel.End
		rows.add(components.ContextMenuItem{
			ID: hitNoteEditMenuCut, Label: messages.MenuCut, Disabled: !selected || !canWrite,
		})
		rows.chord(keymap.Chord{Modifiers: keymap.Primary, Char: 'x'})
		rows.add(components.ContextMenuItem{
			ID: hitNoteEditMenuCopy, Label: messages.MenuCopy, Icon: lucideIcons[iconCopy], Disabled: !selected || !canWrite,
		})
		rows.chord(keymap.Chord{Modifiers: keymap.Primary, Char: 'c'})
		rows.add(components.ContextMenuItem{
			ID: hitNoteEditMenuPaste, Label: messages.MenuPaste, Icon: lucideIcons[iconPaste], Disabled: composing || !canRead,
		})
		rows.chord(keymap.Chord{Modifiers: keymap.Primary, Char: 'v'})
		rows.separate()
		rows.add(components.ContextMenuItem{
			ID: hitNoteEditMenuSelectAll, Label: messages.MenuSelectAll, Icon: lucideIcons[iconSelectAll], Disabled: composing || editor.RuneCount() == 0,
		})
		rows.chord(keymap.Chord{Modifiers: keymap.Primary, Char: 'a'})
	}
	snapshot := *menu
	s.declareRowsMenu(&menu.open, menu.at, hitNoteEditMenuDismiss, &rows, func(id gfx.ID) {
		s.chooseNoteEditMenu(n, snapshot, id)
	})
}

func (s *State) resolveNoteEditMenuEditor(n *notesUI, menu noteEditMenu) (*text.Editor, bool, bool) {
	if !s.noteEditMenuTargetValid(n, menu) {
		return nil, false, false
	}
	if menu.target == hitNoteBody || menu.target == hitNoteTitle || menu.target == hitNoteTags {
		if !s.activateNoteView(n) {
			return nil, false, false
		}
	}
	editor, singleLine, _, _, ok := s.noteTextInputTarget(n, menu.target)
	if !ok {
		return nil, false, false
	}
	if _, composing := editor.Composition(); composing {
		return nil, false, false
	}
	return editor, singleLine, true
}

func (s *State) chooseNoteEditMenu(n *notesUI, menu noteEditMenu, id gfx.ID) {
	if !s.noteEditMenuTargetValid(n, menu) {
		return
	}
	n.view.editMenu.pendingFocus = menu.returnFocus
	if menu.preview {
		switch id {
		case hitNoteEditMenuCopy:
			if value := n.rendered.SelectedText(n.view.previewSelect.In(0)); value != "" {
				s.writeClipboardText(value, nil, func(err error) { n.error = err.Error() })
			}
		case hitNoteEditMenuSelectAll:
			n.view.previewSelect.Select(ui.TextPoint{}, ui.TextPoint{Offset: n.rendered.TextLen()})
		}
		return
	}
	editor, _, ok := s.resolveNoteEditMenuEditor(n, menu)
	if !ok {
		return
	}
	switch id {
	case hitNoteEditMenuSelectAll:
		editor.SetSelection(text.Range{End: editor.RuneCount()})
		n.captureNoteSelection()
	case hitNoteEditMenuCopy:
		if value := editorSelectedText(editor); value != "" {
			s.writeClipboardText(value, nil, func(err error) { n.error = err.Error() })
		}
	case hitNoteEditMenuCut:
		if editor.SelectionCount() != 1 {
			return
		}
		sel := editor.Selection()
		caret := editor.Caret()
		value := editorSelectedText(editor)
		if value == "" {
			return
		}
		before := editor.String()
		s.writeClipboardText(value, func() {
			current, _, ready := s.resolveNoteEditMenuEditor(n, menu)
			if !ready || !noteEditMatches(current, before, sel, caret) {
				return
			}
			current.Paste("")
			s.afterNoteEditMenuChange(n, menu, before, current)
		}, func(err error) {
			n.error = err.Error()
		})
	case hitNoteEditMenuPaste:
		if editor.SelectionCount() != 1 {
			return
		}
		sel := editor.Selection()
		caret := editor.Caret()
		before := editor.String()
		applyPaste := func(value string) {
			current, singleLine, ready := s.resolveNoteEditMenuEditor(n, menu)
			if !ready || !noteEditMatches(current, before, sel, caret) {
				return
			}
			if singleLine {
				value = text.SingleLine(value)
			}
			if value == "" {
				return
			}
			current.Paste(value)
			s.afterNoteEditMenuChange(n, menu, before, current)
		}
		if read := s.options.ClipboardTextAsync; read != nil {
			finish := func(value string, err error) {
				if err != nil {
					s.showActionFailure(s.messages.MenuPaste, err, s.messages.ActionFeedback.WebClipboardFailed)
					return
				}
				applyPaste(value)
				s.invalidateWindow()
			}
			if err := read(finish); err != nil {
				finish("", err)
			}
			return
		}
		if s.options.ClipboardText == nil {
			return
		}
		value, err := s.options.ClipboardText()
		if err != nil {
			n.error = err.Error()
			return
		}
		applyPaste(value)
	}
}

func noteEditMatches(editor *text.Editor, before string, sel text.Range, caret int) bool {
	return editor.SelectionCount() == 1 &&
		editor.Selection() == sel &&
		editor.Caret() == caret &&
		editor.String() == before
}

func (s *State) afterNoteEditMenuChange(n *notesUI, menu noteEditMenu, before string, current *text.Editor) {
	if menu.findBar && menu.findPart == codeeditor.PartFind && current.String() != before {
		n.editing.notice = ""
		n.editing.find.Update(n.body.String())
		if s.activateNoteView(n) && !n.composing() && n.editing.find.Seek(&n.body) {
			n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
		}
	}
	if menu.target == hitNoteBody {
		n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
	}
	n.captureNoteSelection()
	s.invalidateNoteViews()
}
