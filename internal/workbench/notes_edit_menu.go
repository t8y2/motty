package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
)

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

// notesTextInput keeps application-level clipboard bindings from reaching the
// terminal when a note field owns the keyboard.
func (s *State) notesTextInput(target gfx.ID) bool {
	if target.IsZero() || !s.notesVisible() {
		return false
	}
	n := s.noteContent()
	if part, inBar := target.In(n.editing.bar.Parts()); inBar && n.editing.findOpen {
		return part == codeeditor.PartFind || part == codeeditor.PartReplacement && n.editing.replacing
	}
	if target == hitNoteBody && n.displayMode() == notePreview {
		return false
	}
	return s.noteViewEditor(n, target, false) != nil
}

func (s *State) declareNoteSource(n *notesUI, slot ui.Box) {
	slot.Draw(n.page.drawSource)
	if !browserPlatform() {
		return
	}
	draft := n.noteDraft
	resolve := func() *text.Editor {
		if draft == nil || n.noteDraft != draft || !s.noteEditViewVisible(n) ||
			n.displayMode() == notePreview || n.confirm != "" || n.view.menu != "" || n.view.popup != "" {
			return nil
		}
		return &draft.body
	}
	if event, ok := ui.Canvas().PointerOn(hitNoteBody); ok && event.Kind == gfx.PointerDown &&
		event.Button == gfx.PointerButtonSecondary {
		if editor := resolve(); editor != nil &&
			codeeditor.PlaceMenuCaret(&n.code, editor, gfx.Point{X: event.X, Y: event.Y}) {
			n.captureNoteSelection()
		}
	}
	ui.EditorMenu(slot.LabelFor(hitNoteBody), ui.EditorMenuOptions{
		Resolve: resolve,
		Changed: func() {
			n.captureNoteSelection()
			n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
			s.invalidateNoteViews()
		},
	})
}

func (s *State) declareNoteFindMenus(n *notesUI) {
	if !browserPlatform() {
		return
	}
	edit, draft := &n.editing, n.noteDraft
	for _, part := range []int{codeeditor.PartFind, codeeditor.PartReplacement} {
		if part == codeeditor.PartReplacement && !edit.replacing {
			continue
		}
		input := &edit.find.Query
		if part == codeeditor.PartReplacement {
			input = &edit.find.Replacement
		}
		before := input.String()
		// The FindBar owns its hit geometry. This anchor names the matching
		// part without adding another focusable control.
		anchor := ui.Slot().Absolute().Size(0, 0).LabelFor(edit.bar.Parts().At(part))
		ui.EditorMenu(anchor, ui.EditorMenuOptions{
			SingleLine: true,
			Resolve: func() *text.Editor {
				if draft == nil || n.noteDraft != draft || !s.noteEditViewVisible(n) ||
					!edit.findOpen || part == codeeditor.PartReplacement && !edit.replacing {
					return nil
				}
				return input
			},
			Changed: func() { s.noteFindTextChanged(n, part, before, input) },
		})
	}
}

func (s *State) declareNotePreviewMenu(n *notesUI, target ui.Box) {
	if !browserPlatform() {
		return
	}
	ui.ContextMenu(target.LabelFor(hitNotePreviewText), func(menu *ui.MenuItems) {
		value := n.rendered.SelectedText(n.view.previewSelect.In(0))
		if menu.Item(s.messages.MenuCopy).Keys(ui.Primary, "c").Disabled(value == "").Clicked() {
			s.copyNotePreview(n, value)
			ui.Canvas().RequestFocusOnce(hitNotePreviewText)
		}
		menu.Separator()
		if menu.Item(s.messages.MenuSelectAll).Keys(ui.Primary, "a").Disabled(n.rendered.TextLen() == 0).Clicked() {
			n.view.previewSelect.Select(ui.TextPoint{}, ui.TextPoint{Offset: n.rendered.TextLen()})
			ui.Canvas().RequestFocusOnce(hitNotePreviewText)
		}
	})
}
