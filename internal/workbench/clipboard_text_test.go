package workbench

import (
	"errors"
	"testing"

	"motty/internal/term"
)

func TestAsyncClipboardAIMenuCopiesSelectionAndWaitsForSuccess(t *testing.T) {
	state, _ := panelState(t, nil)
	panel := selectAnswerText(t, state, 0, 5)
	var value string
	var finish func(error)
	state.options.SetClipboardTextAsync = func(text string, done func(error)) error {
		value, finish = text, done
		return nil
	}
	state.chooseAIMenu(hitAIMenuCopy)
	if value != "alpha" || finish == nil {
		t.Fatalf("selection copy requested %q", value)
	}
	finish(nil)
	panel.contextMenu.messageText = "whole message"
	state.chooseAIMenu(hitAIMenuCopyMessage)
	if value != "whole message" || panel.copied != "" {
		t.Fatalf("message copy requested %q, acknowledged %q before completion", value, panel.copied)
	}
	finish(errors.New("denied"))
	if panel.copied != "" || state.status == "" {
		t.Fatalf("refused copy acknowledged %q, status %q", panel.copied, state.status)
	}
	state.chooseAIMenu(hitAIMenuCopyMessage)
	finish(nil)
	if panel.copied != "whole message" {
		t.Fatalf("successful retry acknowledged %q", panel.copied)
	}
}

func TestAsyncClipboardTerminalPasteKeepsReviewAndRejectsStaleReads(t *testing.T) {
	state, session, _ := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	var finish func(string, error)
	state.options.ClipboardTextAsync = func(done func(string, error)) error {
		finish = done
		return nil
	}
	state.terminalMenu.session = session.ID
	state.chooseTerminalMenu(hitTerminalMenuPaste)
	if finish == nil || shell.typed() != "" {
		t.Fatal("terminal menu did not wait for the clipboard")
	}
	session.term.folderToken = "reconnected"
	finish("old request", nil)
	state.pasteIntoTerminal(session)
	state.activeSessionID = 0
	finish("background tab", nil)
	state.activeSessionID = session.ID
	state.pasteIntoTerminal(session)
	finish("not readable", errors.New("denied"))
	state.pasteIntoTerminal(session)
	finish("first\nsecond", nil)
	if shell.typed() != "" || state.modal != modalPasteReview || state.pasteReviewText() != "first\nsecond" {
		t.Fatalf("input %q, modal %v, preview %q", shell.typed(), state.modal, state.pasteReviewText())
	}
	state.modal = modalNone
	session.term.write([]byte("\x1b[?2004h"))
	state.pasteIntoTerminal(session)
	finish("once", nil)
	if got := shell.typed(); got != "\x1b[200~once\x1b[201~" {
		t.Fatalf("bracketed paste sent %q", got)
	}
}

func TestAsyncClipboardRightClickKeepsSelectionOnFailure(t *testing.T) {
	state, session, _ := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	session.term.write([]byte("hello world"))
	selection := &session.term.selection
	selection.selectRange(session.term.screen.PointAt(term.Position{}), session.term.screen.PointAt(term.Position{Column: 4}))
	state.terminalCopyOnSelect = true
	state.options.SetClipboardTextAsync = func(string, func(error)) error { return errors.New("unavailable") }
	state.pasteFromRightClick(session)
	if !selection.selected || shell.typed() != "" {
		t.Fatal("failed write discarded the selection or pasted stale text")
	}
	var finish func(error)
	state.options.SetClipboardTextAsync = func(text string, done func(error)) error {
		if text != "hello" {
			t.Fatalf("copy requested %q", text)
		}
		finish = done
		return nil
	}
	state.pasteFromRightClick(session)
	if finish == nil || !selection.selected || shell.typed() != "" {
		t.Fatal("right-click did not wait for the clipboard")
	}
	finish(nil)
	if selection.selected || shell.typed() != "hello" {
		t.Fatalf("retry left selection=%v and sent %q", selection.selected, shell.typed())
	}
}
