package workbench

import (
	"context"
	"strings"
	"testing"

	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// The model keeps both responses open until the test advances each stream.
type conversationStreams struct {
	quietModel
	streams map[string]chan llm.Event
}

func (m *conversationStreams) Stream(ctx context.Context, r llm.Request) (<-chan llm.Event, error) {
	ch := m.streams[r.Title]
	if ch == nil {
		return m.quietModel.Stream(ctx, r)
	}
	return ch, nil
}

func openHistoryTitle(t *testing.T, s *State, title string) {
	t.Helper()
	if !s.ai.panel.history {
		s.toggleAIHistory()
	}
	for i, row := range s.ai.conversations {
		if row.Title == title {
			s.aiPanelClick(hitAIHistoryOpen.At(i))
			if s.ai.panel.history || s.ai.convTitle != title {
				t.Fatalf("failed to open %q", title)
			}
			return
		}
	}
	t.Fatalf("missing %q in history: %v", title, s.ai.conversations)
}

func TestAIConcurrentConversations(t *testing.T) {
	first, second := make(chan llm.Event, 4), make(chan llm.Event, 4)
	model := &conversationStreams{streams: map[string]chan llm.Event{"A": first, "B": second}}
	s, _ := assistantTestSession(t, model)
	s.setAIPanelVisibility(true)
	ask(s, "A", agent.ModeAsk)
	first <- llm.Event{Kind: llm.EventText, Text: "part"}
	pumpUntil(t, s, "first partial answer", func() bool { return s.ai.items[len(s.ai.items)-1].text == "part" })
	s.aiSetAutoUpTo(risk.High)
	s.ai.input.Insert("draft A")
	s.aiNewConversation()
	if s.ai.run != nil || s.ai.input.String() != "" || s.ai.autoUpTo != nil {
		t.Fatal("new conversation inherited A")
	}
	ask(s, "B", agent.ModeAsk)
	second <- llm.Event{Kind: llm.EventText, Text: "answer B"}
	pumpUntil(t, s, "second partial answer", func() bool { return s.ai.items[len(s.ai.items)-1].text == "answer B" })
	s.ai.input.Insert("draft B")
	openHistoryTitle(t, s, "A")
	if s.ai.input.String() != "draft A" || s.aiAutoUpTo() != risk.High {
		t.Fatal("lost A's draft or scope")
	}
	openHistoryTitle(t, s, "B")
	first <- llm.Event{Kind: llm.EventText, Text: " A"}
	first <- llm.Event{Kind: llm.EventDone}
	close(first)
	pumpUntil(t, s, "background A", func() bool { cs, _ := s.ai.store.Conversations("", 10); return len(cs) == 1 })
	if s.ai.run == nil || s.ai.input.String() != "draft B" || s.ai.items[len(s.ai.items)-1].text != "answer B" {
		t.Fatal("A replaced B")
	}
	second <- llm.Event{Kind: llm.EventDone}
	close(second)
	pumpUntil(t, s, "B", func() bool { return s.ai.run == nil })
	s.toggleAIHistory()
	if len(s.ai.conversations) != 2 {
		t.Fatalf("duplicate or missing conversations: %v", s.ai.conversations)
	}
	for _, row := range s.ai.conversations {
		msgs, err := s.ai.store.Messages(row.id())
		want := map[string]string{"A": "part A", "B": "answer B"}[row.Title]
		if err != nil || len(msgs) != 2 || stripContext(msgs[0].Text) != row.Title || msgs[1].Text != want {
			t.Fatalf("history for %q: %v %v", row.Title, msgs, err)
		}
	}
}

func TestAIHistorySwitchDuringRun(t *testing.T) {
	stream := make(chan llm.Event, 4)
	model := &conversationStreams{streams: map[string]chan llm.Event{"existing": stream}}
	s, _ := assistantTestSession(t, model)
	s.setAIPanelVisibility(true)
	a, err := s.ai.store.CreateConversation("existing", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ai.store.CreateConversation("other", ""); err != nil {
		t.Fatal(err)
	}
	s.aiOpenConversation(a.ID)
	ask(s, "question", agent.ModeAsk)
	openHistoryTitle(t, s, "other")
	if s.ai.run != nil || len(s.ai.items) != 0 {
		t.Fatal("opened the wrong conversation")
	}
	s.aiClearHistory()
	openHistoryTitle(t, s, "existing")
	openHistoryTitle(t, s, "existing")
	if s.ai.run == nil || len(s.ai.items) == 0 {
		t.Fatal("reloaded an unfinished turn from storage")
	}
	s.toggleAIHistory()
	stream <- llm.Event{Kind: llm.EventText, Text: "finished"}
	stream <- llm.Event{Kind: llm.EventDone}
	close(stream)
	pumpUntil(t, s, "finish while history open", func() bool { return s.ai.run == nil })
	openHistoryTitle(t, s, "existing")
	if s.ai.items[len(s.ai.items)-1].text != "finished" {
		t.Fatal("lost completed answer")
	}
}

func TestAIBackgroundApprovalAndStop(t *testing.T) {
	first, second := make(chan llm.Event, 4), make(chan llm.Event, 4)
	model := &conversationStreams{streams: map[string]chan llm.Event{"A": first, "B": second}}
	s, _ := assistantTestSession(t, model)
	s.setAIPanelVisibility(true)
	s.ai.settings.keepHistory = false
	ask(s, "A", agent.ModeAgent)
	s.aiNewConversation()
	ask(s, "B", agent.ModeAsk)
	first <- toolTurn(tools.NameWebSearch, `{"query":"approval A"}`)[0]
	first <- llm.Event{Kind: llm.EventDone}
	pumpUntil(t, s, "approval for A", func() bool { return len(s.ai.background) > 0 && len(s.ai.background[0].approvals) > 0 })
	if len(s.ai.approvals) != 0 {
		t.Fatal("approval exposed in B")
	}
	s.aiStop()
	close(second)
	pumpUntil(t, s, "stop B", func() bool { return s.ai.run == nil })
	openHistoryTitle(t, s, "A")
	if s.ai.run == nil || len(s.ai.approvals) != 1 || !strings.Contains(s.ai.approvals[0].request.Summary, "approval A") {
		t.Fatal("stop B affected A")
	}
	s.aiAnswerApproval(false)
	first <- llm.Event{Kind: llm.EventText, Text: "A after denial"}
	first <- llm.Event{Kind: llm.EventDone}
	close(first)
	pumpUntil(t, s, "finish A", func() bool { return s.ai.run == nil })
	if rows, err := s.ai.store.Conversations("", 10); err != nil || len(rows) != 0 {
		t.Fatalf("history disabled: %v %v", rows, err)
	}
	if s.ai.items[len(s.ai.items)-1].text != "A after denial" {
		t.Fatal("A did not resume")
	}
}

func TestAIQueuedMessageStaysInBackgroundConversation(t *testing.T) {
	first := make(chan llm.Event, 4)
	model := &conversationStreams{streams: map[string]chan llm.Event{"A": first}}
	s, _ := assistantTestSession(t, model)
	ask(s, "A", agent.ModeAsk)
	s.ai.input.Insert("follow up")
	if !s.aiSend() {
		t.Fatal("interjection was not queued")
	}
	s.aiNewConversation()
	s.ai.input.Insert("unrelated draft")
	first <- llm.Event{Kind: llm.EventText, Text: "answer one"}
	first <- llm.Event{Kind: llm.EventDone}
	first <- llm.Event{Kind: llm.EventText, Text: "answer two"}
	first <- llm.Event{Kind: llm.EventDone}
	close(first)
	pumpUntil(t, s, "background follow-up", func() bool { return !s.ai.anyBusy() })
	if s.ai.input.String() != "unrelated draft" || len(s.ai.items) != 0 {
		t.Fatal("background send changed the visible draft or transcript")
	}
	rows, err := s.ai.store.Conversations("", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("queued conversation: %v, %v", rows, err)
	}
	msgs, err := s.ai.store.Messages(rows[0].ID)
	if err != nil || len(msgs) != 4 || stripContext(msgs[2].Text) != "follow up" || msgs[3].Text != "answer two" {
		t.Fatalf("queued history: %v, %v", msgs, err)
	}
}

func TestAICloseCancelsAllConversations(t *testing.T) {
	s, _ := panelState(t, nil)
	first, stopA := context.WithCancel(t.Context())
	defer stopA()
	second, stopB := context.WithCancel(t.Context())
	defer stopB()
	s.ai.run = &aiRun{cancel: stopA}
	s.aiNewConversation()
	if first.Err() != nil {
		t.Fatal("new conversation cancelled the active request")
	}
	s.ai.run = &aiRun{cancel: stopB}
	s.Close()
	if first.Err() == nil || second.Err() == nil {
		t.Fatal("closing the window left an active request")
	}
}
