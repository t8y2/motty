package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/term"
)

func TestTerminalSelectionAIShortcut(t *testing.T) {
	s, shell := panelState(t, nil)
	chord := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'u'}
	if s.shortcuts.actionFor(chord) != shortcutAddSelectionToAI || s.shortcutActionLabel(shortcutAddSelectionToAI) != s.messages.AIPanel.MenuAddSelection {
		t.Fatal("missing default shortcut or menu label")
	}
	press := gfx.KeyEvent{Target: terminalHit(s, 0), Modifiers: chord.Modifiers, Text: "u"}
	if s.Shortcut(press).Handled || s.shortcutBound(press) {
		t.Fatal("reserved a shell key with no selection")
	}
	shell.say("\x1b[2J\x1b[Hfirst\r\n  second")
	s.Wake()
	session := &s.sessions[0]
	screen := session.term.screen
	session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Row: 1, Column: 7}))
	for _, target := range []gfx.ID{hitAIInput, hitAIHistorySearch} {
		event := press
		event.Target = target
		if s.Shortcut(event).Handled {
			t.Fatal("took a shortcut outside the terminal")
		}
	}
	s.elevated = true
	if s.Shortcut(press).Handled || s.aiPanelVisible() {
		t.Fatal("elevated terminal opened the assistant")
	}
	s.elevated = false
	s.ai.input.Insert("draft")
	if !s.Shortcut(press).Handled {
		t.Fatal("shortcut declined a terminal selection")
	}
	repeat, release := press, press
	repeat.Repeat, release.Release = true, true
	if r, l := s.Shortcut(repeat), s.Shortcut(release); !r.Handled || !l.Handled {
		t.Fatalf("repeat %+v release %+v selected=%v visible=%v draft %q attachments=%v", r, l, session.term.selection.selected, s.aiPanelVisible(), s.ai.input.String(), s.ai.attachments)
	}
	if !s.aiPanelVisible() || !s.ai.targetSet || s.ai.target.ID != sessionHandle(session.ID) || s.ai.input.String() != "draft" ||
		len(s.ai.attachments) != 1 || s.ai.attachments[0].file.Text != "first\n  second" || s.ai.run != nil {
		t.Fatalf("target %+v draft %q attachments %+v", s.ai.target, s.ai.input.String(), s.ai.attachments)
	}

	custom := keymap.Chord{Key: gfx.KeyF9}
	session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Row: 1, Column: 7}))
	if _, ok := s.shortcuts.bind(shortcutAddSelectionToAI, custom); !ok || s.Shortcut(press).Handled {
		t.Fatal("rebind did not release the default")
	}
	s.save()
	restored := newTestState(t, s.options)
	defer restored.Close()
	if restored.shortcuts.chords.Chord(shortcutAddSelectionToAI) != custom {
		t.Fatal("lost custom binding")
	}
	older := restoreShortcuts(nil, snippet{Shortcut: chord})
	if older.chords.Chord(shortcutAddSelectionToAI).Valid() {
		t.Fatal("default displaced an existing snippet")
	}
	if !s.Shortcut(gfx.KeyEvent{Key: gfx.KeyF9, Target: press.Target}).Handled || len(s.ai.attachments) != 2 {
		t.Fatal("rebound shortcut did not attach")
	}
}

func TestTerminalSelectionAIPaneDrafts(t *testing.T) {
	s, left, right := twoLivePanes(t)
	defer s.Close()
	s.setAIPanelOpen(true)
	s.Paint(&gfx.Canvas{}, panelWide)
	left.say("\x1b[2J\x1b[Hleft")
	right.say("\x1b[2J\x1b[Hright")
	s.Wake()
	a, b := &s.sessions[0], &s.sessions[1]
	for _, session := range []*Session{a, b} {
		screen := session.term.screen
		session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Column: 6}))
	}
	s.aiSetSelected([]uint32{b.ID, a.ID})
	original := s.ai.selected
	s.ai.input.Insert("B")
	s.ai.attaching = 1
	s.addTerminalSelectionToAI(a)
	first := s.ai.selected
	if first == original || first.target.ID != sessionHandle(a.ID) || first.input.String() != "left" || len(first.extras) != 0 {
		t.Fatalf("original=%v target=%+v first=%q extras=%v expected id=%d visible=%q", first == original, first.target, first.input.String(), first.extras, a.ID, a.term.selection.visibleText(a.term))
	}
	s.addTerminalSelectionToAI(b)
	if s.ai.selected != original || s.ai.input.String() != "B\n\nright" || s.ai.attaching != 1 || len(s.ai.extras) != 1 {
		t.Fatal("lost the original target's draft, references or in-flight file")
	}
	s.addTerminalSelectionToAI(a)
	if s.ai.selected != first || first.input.String() != "left\n\nleft" || len(s.ai.background) != 1 {
		t.Fatal("failed to reuse the first pane's conversation")
	}
	s.aiForgetClosedSession(b.ID)
	if s.ai.terminalConversation(sessionHandle(b.ID)) != nil {
		t.Fatal("kept a closed connection binding")
	}
	s.toggleAIHistory()
	if len(s.ai.conversations) != 1 || s.ai.conversations[0].live != original || s.ai.conversations[0].Title == "" {
		t.Fatal("parked draft unreachable from history")
	}
	s.aiClearHistory()
	if len(s.ai.background) != 1 || s.ai.background[0] != original || original.attaching != 1 || original.input.String() != "B\n\nright" {
		t.Fatal("clearing history discarded a parked draft")
	}
}

func TestTerminalSelectionAIRecentConversation(t *testing.T) {
	s, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	shell.say("\x1b[2J\x1b[Hhello")
	s.Wake()
	session := &s.sessions[0]
	screen := session.term.screen
	session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Column: 4}))
	ask(s, "older", agent.ModeAsk)
	waitAIEditTurn(t, s, 2)
	s.aiNewConversation()
	ask(s, "newer", agent.ModeAsk)
	waitAIEditTurn(t, s, 2)
	newer := s.ai.selected
	s.aiNewConversation()
	s.settleAllAIHistory()
	s.addTerminalSelectionToAI(session)
	if s.ai.selected != newer || s.ai.input.String() != "hello" || len(s.ai.history) != 2 || s.ai.run != nil {
		t.Fatal("did not resume the most recent live binding")
	}
	if !s.aiEditMessage(editUserRows(s)[0]) {
		t.Fatal("cannot edit")
	}
	s.ai.input.Insert(" editing")
	s.addTerminalSelectionToAI(session)
	if s.ai.panel.editRow == 0 || s.ai.input.String() != "newer editing" {
		t.Fatal("selection changed an in-progress edit")
	}
	s.aiCancelEdit()
	id := newer.conv
	s.aiClearHistory()
	if s.ai.byID(id) != nil || len(s.ai.history) != 0 || s.ai.input.String() != "hello" {
		t.Fatal("clearing history resurrected an old conversation")
	}
}

func TestTerminalSelectionAIStaysOutOfQueuedSend(t *testing.T) {
	stream := make(chan llm.Event, 4)
	model := &conversationStreams{streams: map[string]chan llm.Event{"first": stream}}
	s, shell := assistantTestSession(t, model)
	s.setAIPanelOpen(true)
	ask(s, "first", agent.ModeAgent)
	s.aiPasteText("file to remove")
	s.aiPasteText("approved attachment")
	s.ai.input.Insert("queued")
	if !s.aiSend() {
		t.Fatal("follow-up did not queue")
	}
	s.aiRemoveAttachment(0)
	shell.say("\x1b[2J\x1b[Hprivate\r\noutput")
	s.Wake()
	session := &s.sessions[0]
	screen := session.term.screen
	session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Row: 1, Column: 5}))
	s.aiNewConversation()
	s.addTerminalSelectionToAI(session)
	if s.ai.run == nil || len(s.ai.attachments) != 2 {
		t.Fatal("did not resume the running conversation")
	}
	stream <- llm.Event{Kind: llm.EventText, Text: "one"}
	stream <- llm.Event{Kind: llm.EventDone}
	stream <- llm.Event{Kind: llm.EventText, Text: "two"}
	stream <- llm.Event{Kind: llm.EventDone}
	close(stream)
	pumpUntil(t, s, "queued answer", func() bool { return s.ai.run == nil })
	if len(s.ai.history) != 4 || !strings.Contains(s.ai.history[2].Text, "approved attachment") || strings.Contains(s.ai.history[2].Text, "private") || strings.Contains(s.ai.history[2].Text, "file to remove") {
		t.Fatal("queued send did not respect the submitted attachments")
	}
	if len(s.ai.attachments) != 1 || s.ai.attachments[0].file.Text != "private\noutput" {
		t.Fatal("queued send consumed the new terminal selection")
	}
}
