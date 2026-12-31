package workbench

import (
	"fmt"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/text/find"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
)

var (
	hitNoteFind         = tree.ID(notesHits, "find-in-note")
	hitNoteReplace      = tree.ID(notesHits, "replace-in-note")
	hitNoteFindNext     = tree.ID(notesHits, "find-next")
	hitNoteFindPrevious = tree.ID(notesHits, "find-previous")
	hitNoteFindClose    = tree.ID(notesHits, "find-close")
	hitNoteFindCase     = tree.ID(notesHits, "find-case")
	hitNoteFindWord     = tree.ID(notesHits, "find-word")
	hitNoteFindRegexp   = tree.ID(notesHits, "find-regexp")
	hitNoteFindToggle   = tree.ID(notesHits, "find-toggle")
	hitNoteReplaceOne   = tree.ID(notesHits, "replace-one")
	hitNoteReplaceAll   = tree.ID(notesHits, "replace-all")
)

const noteFontSize float32 = 14

type noteEditing struct {
	find       find.Session
	findOpen   bool
	findFocus  bool
	replacing  bool
	notice     string
	noticeText string

	bar           codeeditor.FindBar
	barWired      bool
	findInput     app.TextInput
	replaceInput  app.TextInput
	findScroll    base.InputScroll
	replaceScroll base.InputScroll
	findBlink     components.CaretBlink
	replaceBlink  components.CaretBlink
}

type notePreviewLayout struct {
	assetVersion uint64
	// mermaid is the version of the note's diagrams the layout drew.
	mermaid uint64
	ready   bool
	source  string
	// width is the width the text is laid out in, after the content inset; the
	// page measured it and paints at that width.
	width, height float32
	// declared is the width the page passed, before the inset, so that a draw
	// that finds the text changed can lay it out again at the same width.
	declared float32
	face     gfx.MonoFace
	// main and bold are the weights the face is drawn at: the same source wraps
	// differently under another weight, so a layout made at one is not kept for
	// the other.
	main, bold int
}

func (s *State) configureNoteEditor(e *text.Editor) {
	e.SetCode(text.CodeOptions{TabWidth: 4, AutoIndent: true, AutoClose: true})
}

func (s *State) stepNoteFind(n *notesUI, forward bool) {
	if !s.activateNoteView(n) || n.composing() {
		return
	}
	n.editing.find.Update(n.body.String())
	if n.editing.find.Step(&n.body, forward) {
		n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
		n.captureNoteSelection()
	}
}

func (s *State) openNoteFind(n *notesUI, replacing bool) {
	if n.selected == "" || !s.activateNoteView(n) || n.composing() {
		return
	}
	if n.displayMode() == notePreview {
		n.view.mode = noteSource
	}
	edit := &n.editing
	r := n.body.Selection()
	if r.Start != r.End && edit.find.Query.RuneCount() == 0 {
		value := []rune(n.body.String())
		edit.find.Query = *text.NewEditor(string(value[min(r.Start, r.End):max(r.Start, r.End)]))
		edit.findScroll.Rest()
	}
	edit.find.Query.SetSelection(text.Range{End: edit.find.Query.RuneCount()})
	edit.findOpen, edit.findFocus = true, true
	edit.replacing = replacing
	edit.notice = ""
	edit.find.Update(n.body.String())
}

func (s *State) closeNoteFind(n *notesUI) gfx.EventResult {
	n.editing.findOpen, n.editing.findFocus = false, false
	n.editing.notice = ""
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitNoteBody}
}

func (s *State) replaceNoteCurrent(n *notesUI) {
	if !s.activateNoteView(n) || n.composing() {
		return
	}
	n.editing.find.Update(n.body.String())
	replaced := n.editing.find.ReplaceCurrent(&n.body)
	n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
	n.captureNoteSelection()
	if replaced {
		s.invalidateNoteViews()
	}
}

func (s *State) replaceNoteAll(n *notesUI) {
	if !s.activateNoteView(n) || n.composing() {
		return
	}
	n.editing.find.Update(n.body.String())
	count := n.editing.find.ReplaceAll(&n.body)
	if count == 0 {
		return
	}
	n.editing.notice = fmt.Sprintf(s.messages.CodeEditor.FindReplacedFmt, count)
	n.editing.noticeText = n.body.String()
	n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
	n.captureNoteSelection()
	s.invalidateNoteViews()
}

func (s *State) toggleNoteFindOption(n *notesUI, part int) {
	edit := &n.editing
	switch part {
	case codeeditor.PartMatchCase:
		edit.find.Options.CaseSensitive = !edit.find.Options.CaseSensitive
	case codeeditor.PartWholeWord:
		edit.find.Options.WholeWord = !edit.find.Options.WholeWord
	case codeeditor.PartRegexp:
		edit.find.Options.Regexp = !edit.find.Options.Regexp
	}
	edit.notice = ""
	edit.find.Update(n.body.String())
}

// noteFindBarPointer handles the bar's buttons. A click on a field is left to
// the page, which focuses it.
func (s *State) noteFindBarPointer(n *notesUI, event gfx.PointerEvent) gfx.EventResult {
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}
	}
	part, ok := event.Target.In(n.editing.bar.Parts())
	if !ok {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	findFocus := n.editing.bar.Parts().At(codeeditor.PartFind)
	switch part {
	case codeeditor.PartFind, codeeditor.PartReplacement:
		return gfx.EventResult{Repaint: true}
	case codeeditor.PartPrevious:
		s.stepNoteFind(n, false)
		handled.Focus = findFocus
	case codeeditor.PartNext:
		s.stepNoteFind(n, true)
		handled.Focus = findFocus
	case codeeditor.PartClose:
		return s.closeNoteFind(n)
	case codeeditor.PartMatchCase, codeeditor.PartWholeWord, codeeditor.PartRegexp:
		s.toggleNoteFindOption(n, part)
		handled.Focus = findFocus
	case codeeditor.PartToggleReplace:
		n.editing.replacing = !n.editing.replacing
		n.editing.notice = ""
		handled.Focus = findFocus
	case codeeditor.PartReplaceOne:
		s.replaceNoteCurrent(n)
		handled.Focus = n.editing.bar.Parts().At(codeeditor.PartReplacement)
	case codeeditor.PartReplaceAll:
		s.replaceNoteAll(n)
		handled.Focus = n.editing.bar.Parts().At(codeeditor.PartReplacement)
	default:
		return gfx.EventResult{}
	}
	return handled
}

// noteFindBarKey handles the keys pressed with the bar or one of its controls
// focused.
func (s *State) noteFindBarKey(n *notesUI, event gfx.KeyEvent) gfx.EventResult {
	if event.Release {
		return gfx.EventResult{}
	}
	part, ok := event.Target.In(n.editing.bar.Parts())
	if !ok {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if event.Key == gfx.KeyEscape {
		return s.closeNoteFind(n)
	}
	if runtime.GOOS != "darwin" && event.Modifiers == gfx.ModifierControl && strings.EqualFold(event.Text, "h") {
		if event.Repeat {
			return handled
		}
		s.openNoteFind(n, true)
		return handled
	}
	inField := part == codeeditor.PartFind || part == codeeditor.PartReplacement
	if command, ok := components.FindBarCommandForKey(event, inField); ok {
		switch command {
		case components.FindBarOpen:
			if event.Repeat {
				return handled
			}
			s.openNoteFind(n, false)
		case components.FindBarOpenReplace:
			if event.Repeat {
				return handled
			}
			s.openNoteFind(n, true)
		case components.FindBarNext:
			if part == codeeditor.PartReplacement {
				s.replaceNoteCurrent(n)
			} else {
				s.stepNoteFind(n, true)
			}
		case components.FindBarPrevious:
			s.stepNoteFind(n, false)
		case components.FindBarCloseCommand:
			return s.closeNoteFind(n)
		}
		return handled
	}
	if event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace {
		switch part {
		case codeeditor.PartPrevious:
			s.stepNoteFind(n, false)
		case codeeditor.PartNext:
			s.stepNoteFind(n, true)
		case codeeditor.PartClose:
			return s.closeNoteFind(n)
		case codeeditor.PartMatchCase, codeeditor.PartWholeWord, codeeditor.PartRegexp:
			s.toggleNoteFindOption(n, part)
		case codeeditor.PartToggleReplace:
			n.editing.replacing = !n.editing.replacing
			n.editing.notice = ""
		case codeeditor.PartReplaceOne:
			s.replaceNoteCurrent(n)
		case codeeditor.PartReplaceAll:
			s.replaceNoteAll(n)
		default:
			return gfx.EventResult{}
		}
		return handled
	}
	return gfx.EventResult{}
}

// noteFindBarText gives the platform the editor of the bar field context names.
func (s *State) noteFindBarText(n *notesUI, context app.TextInputContext) *app.TextInput {
	if s.noteExit != nil || !n.editing.findOpen || n.selected == "" || s.noteIndex(n.selected) < 0 || n.noteDraft == nil {
		return nil
	}
	part, ok := context.ID.In(n.editing.bar.Parts())
	if !ok {
		return nil
	}
	edit := &n.editing
	var editor *text.Editor
	var input *app.TextInput
	switch part {
	case codeeditor.PartFind:
		editor, input = &edit.find.Query, &edit.findInput
	case codeeditor.PartReplacement:
		if !edit.replacing {
			return nil
		}
		editor, input = &edit.find.Replacement, &edit.replaceInput
	default:
		return nil
	}
	id, buffer := n.selected, n.noteDraft
	*input = app.TextInput{State: app.TextStateOf(editor)}
	input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
		if s.noteExit != nil || !n.editing.findOpen || n.selected != id || n.noteDraft != buffer || s.noteIndex(id) < 0 || (n.windowView && !s.noteWindowActive(n)) {
			return app.TextState{}, nil
		}
		before := editor.String()
		if event.Kind == app.TextInsert || event.Kind == app.TextPaste {
			event.Text = text.SingleLine(event.Text)
		}
		event.Apply(editor)
		s.noteFindTextChanged(n, part, before, editor)
		return app.TextStateOf(editor), nil
	}
	return input
}

func (s *State) noteFindTextChanged(n *notesUI, part int, before string, editor *text.Editor) {
	if editor.String() == before {
		return
	}
	if part == codeeditor.PartFind {
		n.editing.notice = ""
		n.editing.find.Update(n.body.String())
		if s.activateNoteView(n) && !n.composing() && n.editing.find.Seek(&n.body) {
			n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
		}
	}
	n.captureNoteSelection()
	s.invalidateNoteViews()
}

// noteWindowActive reports whether the window that shows n is the active note
// window or document tab.
func (s *State) noteWindowActive(n *notesUI) bool {
	for _, d := range s.fileWindows.documents {
		if d != nil && d.note != nil && &d.note.content == n {
			return !d.closed && !d.note.missing && d.isActive()
		}
	}
	return false
}

// Run before native text shortcuts, and from the ordinary key handler for Tab
// and visual-row navigation. Commands act on the shared draft's active view.
func (s *State) noteEditingKey(e gfx.KeyEvent) gfx.EventResult {
	n := s.noteContent()
	if !s.notesVisible() || n.selected == "" || n.view.menu != "" || n.view.popup != "" || n.confirm != "" || e.Release {
		return gfx.EventResult{}
	}
	part, inBar := e.Target.In(n.editing.bar.Parts())
	inField := n.editing.findOpen && inBar && (part == codeeditor.PartFind || part == codeeditor.PartReplacement)
	command, hasCommand := components.FindBarCommandForKey(e, inField)
	openToggle := hasCommand && command == components.FindBarOpen && (inBar || tree.Within(e.Target.Scope(), notesHits))
	replaceToggle := hasCommand && command == components.FindBarOpenReplace && (inBar || tree.Within(e.Target.Scope(), notesHits))
	findControl := n.editing.findOpen && inBar
	if e.Target != hitNoteBody && e.Target != hitNotePreviewText && !findControl && !openToggle && !replaceToggle {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if e.Key == gfx.KeyEscape && n.editing.findOpen {
		return s.closeNoteFind(n)
	}
	if hasCommand {
		switch command {
		case components.FindBarOpen:
			if e.Repeat {
				return handled
			}
			s.openNoteFind(n, false)
		case components.FindBarOpenReplace:
			if e.Repeat {
				return handled
			}
			s.openNoteFind(n, true)
		case components.FindBarNext, components.FindBarPrevious:
			if !n.editing.findOpen {
				return gfx.EventResult{}
			}
			if inField && part == codeeditor.PartReplacement && command == components.FindBarNext {
				s.replaceNoteCurrent(n)
			} else {
				s.stepNoteFind(n, command == components.FindBarNext)
			}
		case components.FindBarCloseCommand:
			if !n.editing.findOpen {
				return gfx.EventResult{}
			}
			return s.closeNoteFind(n)
		default:
			return gfx.EventResult{}
		}
		return handled
	}
	if runtime.GOOS != "darwin" && e.Modifiers == gfx.ModifierControl && strings.EqualFold(e.Text, "h") {
		if e.Repeat {
			return handled
		}
		s.openNoteFind(n, true)
		return handled
	}
	if e.Target != hitNoteBody || !s.activateNoteView(n) || n.composing() {
		return gfx.EventResult{}
	}
	s.configureNoteEditor(&n.body)
	if command, ok := components.CodeEditorCommandForKey(e); ok {
		if !command.Apply(&n.body) {
			return gfx.EventResult{}
		}
		n.code.Reveal(n.body.ByteOffset(n.body.Caret()))
		n.captureNoteSelection()
		s.invalidateNoteViews()
		return handled
	}
	if movement, extend := components.TextareaMovementForKey(e.Key, e.Modifiers); movement != components.TextareaMoveNone {
		value := n.body.String()
		offset := n.code.Move(value, n.body.ByteOffset(n.body.Caret()), movement)
		n.body.MoveTo(utf8.RuneCountInString(value[:offset]), extend)
		n.captureNoteSelection()
		return handled
	}
	return gfx.EventResult{}
}

// declareNoteFindBar declares the find and replace bar over the note's source
// through Viva's page control, which owns the bar's hits and input routing.
func (s *State) declareNoteFindBar(n *notesUI) {
	edit := &n.editing
	if !edit.barWired {
		edit.barWired = true
		edit.bar.Key = func(event gfx.KeyEvent) gfx.EventResult { return s.noteFindBarKey(n, event) }
		edit.bar.Pointer = func(event gfx.PointerEvent) gfx.EventResult { return s.noteFindBarPointer(n, event) }
		edit.bar.Text = func(context app.TextInputContext) *app.TextInput { return s.noteFindBarText(n, context) }
	}
	f := &edit.find
	f.Update(n.body.String())
	current, total := f.Position(&n.body)
	code := s.messages.CodeEditor
	status, none := "", false
	switch {
	case f.Err() != nil:
		status, none = code.FindInvalid, true
	case f.Empty():
	case edit.notice != "" && edit.noticeText == n.body.String():
		status = edit.notice
	case total == 0:
		status, none = code.FindNone, true
	case f.Truncated():
		status = fmt.Sprintf(code.FindMoreFmt, total)
	case current == 0:
		status = fmt.Sprintf(code.FindTotalFmt, total)
	default:
		status = fmt.Sprintf(code.FindCountFmt, current, total)
	}
	edit.bar.Snapshot = components.FindBarSnapshot{
		Find:        editorField(ui.Canvas(), hitNoteFind, s.noteText("Find in note", "在当前笔记中查找", "Найти в заметке"), s.noteText("Find", "查找", "Найти"), &f.Query, &edit.findScroll, &edit.findBlink, false),
		Replacement: editorField(ui.Canvas(), hitNoteReplace, code.ReplaceLabel, code.ReplacePlaceholder, &f.Replacement, &edit.replaceScroll, &edit.replaceBlink, false),
		Replacing:   edit.replacing, CompactReplacement: true,
		PreviousID: hitNoteFindPrevious, NextID: hitNoteFindNext, CloseID: hitNoteFindClose,
		MatchCaseID: hitNoteFindCase, WholeWordID: hitNoteFindWord, RegexpID: hitNoteFindRegexp,
		ToggleReplaceID: hitNoteFindToggle, ReplaceOneID: hitNoteReplaceOne, ReplaceAllID: hitNoteReplaceAll,
		MatchCase: f.Options.CaseSensitive, WholeWord: f.Options.WholeWord, Regexp: f.Options.Regexp,
		Status: status, NoResults: none, Disabled: total == 0 || f.Err() != nil,
		Labels: components.FindBarLabels{
			Previous: s.noteText("Previous match", "上一个匹配", "Предыдущее совпадение"), Next: s.noteText("Next match", "下一个匹配", "Следующее совпадение"), Close: s.noteText("Close find", "关闭查找", "Закрыть поиск"),
			MatchCase: code.FindMatchCase, WholeWord: code.FindWholeWord, Regexp: code.FindRegexp,
			ToggleReplace: code.FindToggleReplace, ReplaceOne: code.FindReplaceOne, ReplaceAll: code.FindReplaceAll,
		},
		ReplaceOneText: code.FindReplaceOne, ReplaceAllText: code.FindReplaceAll,
	}
	codeeditor.FindBarView(s.noteText("Find in note", "在当前笔记中查找", "Найти в заметке"), &edit.bar).
		FillWidth().MarginSides(0, 16, 6, 16)
	s.declareNoteFindMenus(n)
	if edit.findFocus {
		ui.Canvas().RequestFocusOnce(edit.bar.Parts().At(codeeditor.PartFind))
		edit.findFocus = false
	}
}
