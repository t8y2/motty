package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

// pathFieldFocus is a dialog's or panel's memory of which of its path fields the
// keyboard was in: the paint that finds the keyboard in one of them for the
// first time selects the whole path, so a press on the box can be followed by a
// paste that replaces it (#3549). A press that lands in the field while it
// already has the keyboard keeps the engine's own caret, so the user can still
// put the caret inside the path.
//
// The memory is the field's identity, not a flag: a box that holds several path
// fields (a Favorite's local and server folders) declares them in one paint, and
// only the one the keyboard is in may count as entered. forget drops the memory,
// for a box that is about to take the keyboard again after being left.
type pathFieldFocus struct {
	// entered is the path field the keyboard has entered last.
	entered gfx.ID
	// press is the field whose entry press may still place its own caret. A
	// press is a pointer's, and its caret lands after the paint that saw it, over
	// the selection made there: the paint after the press selects the path again.
	press gfx.ID
}

// track selects the whole value of editor when the keyboard has entered id, the
// field that holds it, and leaves it alone otherwise. canvas is the frame's
// surface: its pressed and focused controls say what the pointer and the
// keyboard are doing.
func (focus *pathFieldFocus) track(canvas *gfx.Canvas, id gfx.ID, editor *text.Editor) {
	focused := !id.IsZero() && canvas != nil && canvas.Focused() == id
	if !focused {
		if focus.entered == id {
			// This field lost the keyboard: the next frame that enters it
			// selects its path again.
			focus.entered, focus.press = gfx.ID{}, gfx.ID{}
		}
		return
	}
	pressed := canvas.Pressed() == id
	switch {
	case focus.entered != id:
		// The keyboard has entered the field, from a press or from Tab: the whole
		// path is selected. A press that entered the field places its own caret
		// after this paint, so the paint after the press selects the path again;
		// a field Tab entered is left as it is, even under the pointer.
		focus.entered, focus.press = id, gfx.ID{}
		if pressed {
			focus.press = id
		}
		focus.selectAll(editor)
	case focus.press == id && pressed:
		// The press is under way; its caret has not landed yet.
	case focus.press == id:
		focus.press = gfx.ID{}
		// A press that dragged, or was a shift- or double-click, made a selection
		// of its own: it is what the user asked for, and is left alone.
		if editor == nil || editor.Selection().Start == editor.Selection().End {
			focus.selectAll(editor)
		}
	}
}

// selectAll puts the whole value of editor in its selection, the caret at the end
// of it as a select-all does.
func (focus *pathFieldFocus) selectAll(editor *text.Editor) {
	if editor != nil {
		editor.SetSelection(text.Range{Start: 0, End: editor.RuneCount()})
	}
}

// forget drops the memory: the next paint that finds the keyboard in one of the
// box's path fields selects its value again.
func (focus *pathFieldFocus) forget() {
	focus.entered, focus.press = gfx.ID{}, gfx.ID{}
}
