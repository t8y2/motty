package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
)

var hitNotePreviewText = tree.ID(notesHits, "preview-text")

func (v *noteViewState) clearPreviewSelection() {
	v.previewSelect.Clear()
}

func (s *State) notePreviewSelectionPointer(e gfx.PointerEvent) gfx.EventResult {
	return notePreviewSelectionPointerContent(e, s.notePreviewState())
}

func notePreviewSelectionPointerContent(e gfx.PointerEvent, n *notesUI) gfx.EventResult {
	v := &n.view
	if e.Kind == gfx.PointerDown {
		// A press ends a drag whose release was never seen; only one on the
		// preview text begins another.
		v.previewSelect.EndDrag()
		if e.Target != hitNotePreviewText || e.Button == gfx.PointerButtonSecondary {
			return gfx.EventResult{}
		}
	} else if !v.previewSelect.Dragging() {
		return gfx.EventResult{}
	}
	result := v.previewSelect.Pointer(e, func(point gfx.Point) (ui.TextPoint, bool) {
		offset, ok := n.rendered.OffsetAt(point)
		return ui.TextPoint{Offset: offset}, ok
	})
	if !result.Handled {
		return gfx.EventResult{}
	}
	outcome := gfx.EventResult{Handled: true, Repaint: result.Changed}
	if e.Kind == gfx.PointerDown {
		outcome.Focus = hitNotePreviewText
	}
	return outcome
}

func (s *State) notePreviewShortcut(e gfx.KeyEvent) gfx.EventResult {
	n := s.notePreviewState()
	v := &n.view
	if !s.notesVisible() || e.Target != hitNotePreviewText || v.menu != "" || v.popup != "" || v.drawer || s.notes.confirm != "" {
		return gfx.EventResult{}
	}
	return s.notePreviewShortcutContent(e, n)
}

func (s *State) notePreviewShortcutContent(e gfx.KeyEvent, n *notesUI) gfx.EventResult {
	v := &n.view
	chord, ok := keymap.FromEvent(e)
	if !ok {
		return gfx.EventResult{}
	}
	copy := s.shortcuts.actionFor(chord) == shortcutCopy
	all := strings.EqualFold(e.Text, "a") && (e.Modifiers == gfx.ModifierMeta || e.Modifiers == gfx.ModifierControl)
	if !copy && !all {
		return gfx.EventResult{}
	}
	if !e.Release && !e.Repeat {
		if all {
			v.previewSelect.Select(ui.TextPoint{}, ui.TextPoint{Offset: n.rendered.TextLen()})
		} else {
			s.copyNotePreview(n, n.rendered.SelectedText(v.previewSelect.In(0)))
		}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (s *State) copyNotePreview(n *notesUI, value string) {
	if value == "" || s.options.SetClipboardText == nil && s.options.SetClipboardTextAsync == nil {
		return
	}
	s.writeClipboardText(value, nil, func(err error) { n.error = err.Error() })
}
