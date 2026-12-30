package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/cmdhistory"
)

// Keep the original editor, including its caret and undo stack. Browsing
// should neither turn each Up into an edit nor send anything to the shell.
type draftRecall struct {
	original      *text.Editor
	host, command string
	index         int
}

func (t *terminal) restoreDraft() {
	r := t.draftRecall
	if r == nil {
		return
	}
	t.draftRecall = nil
	if !t.commandDraft.GetEditor().CompositionActive() && t.commandDraft.Text() == r.command {
		t.commandDraft.Bind(r.original)
	}
}

func (state *State) composerHistory(s *Session) []cmdhistory.Entry {
	if !state.historySuggestionsAvailable(s) {
		return nil
	}
	key := historyKey(s)
	// The empty key merges every host.
	if key == "" {
		return nil
	}
	return state.suggestionHistory(key)
}

func (state *State) composerHistoryKey(event gfx.KeyEvent) gfx.EventResult {
	if event.Modifiers != 0 || event.Release || (event.Key != gfx.KeyUp && event.Key != gfx.KeyDown) ||
		state.modal != modalNone || !state.commands.composer.open {
		return gfx.EventResult{}
	}
	s := state.composerSession()
	if s == nil || event.Target != hitComposeInput.At(int(s.ID)) {
		return gfx.EventResult{}
	}
	t := s.term
	field := t.draftField()
	editor, area := field.GetEditor(), field.GetArea()
	if editor == nil || area == nil || editor.CompositionActive() {
		return gfx.EventResult{}
	}
	if selection := editor.Selection(); selection.Start != selection.End {
		return gfx.EventResult{}
	}
	up := event.Key == gfx.KeyUp
	row := area.RowOf(editor.ByteOffset(editor.Caret()))
	if (up && row > 0) || (!up && row+1 < len(area.Rows)) {
		return gfx.EventResult{}
	}

	r := t.draftRecall
	if r != nil && (r.host != historyKey(s) || r.command != field.Text()) {
		// Editing a recalled command makes it the new draft.
		t.draftRecall, r = nil, nil
	}
	if !up && r == nil {
		return gfx.EventResult{}
	}
	entries := state.composerHistory(s)
	if len(entries) == 0 {
		return gfx.EventResult{}
	}
	if r == nil {
		r = &draftRecall{original: editor, host: historyKey(s), index: -1}
		t.draftRecall = r
	} else if r.index >= len(entries) || entries[r.index].Command != r.command {
		// Another pane may have inserted or promoted a command.
		r.index = -1
		for i := range entries {
			if entries[i].Command == r.command {
				r.index = i
				break
			}
		}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	if up {
		if r.index+1 >= len(entries) {
			return result
		}
		r.index++
	} else {
		if r.index <= 0 {
			t.restoreDraft()
			return result
		}
		r.index--
	}
	r.command = entries[r.index].Command
	field.Bind(text.NewEditor(r.command))
	return result
}
