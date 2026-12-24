package workbench

import (
	"context"
	"errors"
	"sync"
	"testing"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
)

// titleSessionModel is a provider with its own agent loop that reports the
// provider-side session ID of every run and records the request title.
type titleSessionModel struct {
	mu       sync.Mutex
	requests []llm.Request
	sessions []string
}

func (model *titleSessionModel) Stream(context.Context, llm.Request) (<-chan llm.Event, error) {
	return nil, errors.New("native session required")
}

func (model *titleSessionModel) Models(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func (model *titleSessionModel) RunSession(_ context.Context, request llm.Request, _ func(context.Context, llm.ToolCall) gate.Result, emit func(llm.Event)) error {
	model.mu.Lock()
	index := len(model.requests)
	model.requests = append(model.requests, request)
	sessionID := ""
	if index < len(model.sessions) {
		sessionID = model.sessions[index]
	}
	model.mu.Unlock()
	if sessionID != "" {
		emit(llm.Event{Kind: llm.EventSession, SessionID: sessionID})
	}
	emit(llm.Event{Kind: llm.EventText, Text: "done"})
	emit(llm.Event{Kind: llm.EventDone})
	return nil
}

func TestAIConversationTitleReachesProviderAndFollowsRename(t *testing.T) {
	model := &titleSessionModel{sessions: []string{"ses_first", "ses_second", "ses_third"}}
	state, _ := assistantTestSession(t, model)
	wait := func(what string, count int) {
		pumpUntil(t, state, what, func() bool {
			model.mu.Lock()
			requests := len(model.requests)
			model.mu.Unlock()
			return requests >= count && state.ai.run == nil
		})
	}

	ask(state, "帮我检查磁盘空间", agent.ModeAsk)
	wait("first answer", 1)
	model.mu.Lock()
	firstTitle := model.requests[0].Title
	model.mu.Unlock()
	list, err := state.ai.store.Conversations("", 0)
	if err != nil || len(list) != 1 || list[0].Title == "" {
		t.Fatalf("conversations = %+v, %v", list, err)
	}
	conversation := list[0]
	if firstTitle != conversation.Title {
		t.Fatalf("provider title = %q, conversation title = %q", firstTitle, conversation.Title)
	}
	sessions, err := state.ai.store.ConversationSessions(conversation.ID)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != "ses_first" {
		t.Fatalf("recorded sessions = %+v, %v", sessions, err)
	}

	state.aiPanelLoadHistory()
	state.openAIRename(0)
	state.ai.rename.editor.Insert("新的会话标题")
	state.clickAIRenameDialog(hitAIRenameSubmit)
	renamed, err := state.ai.store.Conversation(conversation.ID)
	if err != nil || renamed.Title != "新的会话标题" {
		t.Fatalf("renamed conversation = %+v, %v", renamed, err)
	}
	if state.ai.conv != conversation.ID || state.ai.convTitle != renamed.Title {
		t.Fatalf("active title = %q, want %q", state.ai.convTitle, renamed.Title)
	}

	ask(state, "继续", agent.ModeAsk)
	wait("second answer", 2)
	model.mu.Lock()
	secondTitle := model.requests[1].Title
	model.mu.Unlock()
	if secondTitle != renamed.Title {
		t.Fatalf("provider title after rename = %q, want %q", secondTitle, renamed.Title)
	}

	state.aiNewConversation()
	state.aiOpenConversation(conversation.ID)
	ask(state, "再继续", agent.ModeAsk)
	wait("third answer", 3)
	model.mu.Lock()
	thirdTitle := model.requests[2].Title
	model.mu.Unlock()
	if thirdTitle != renamed.Title {
		t.Fatalf("provider title after reopen = %q, want %q", thirdTitle, renamed.Title)
	}
	sessions, err = state.ai.store.ConversationSessions(conversation.ID)
	if err != nil || len(sessions) != 3 {
		t.Fatalf("sessions after reopen = %+v, %v", sessions, err)
	}
}
