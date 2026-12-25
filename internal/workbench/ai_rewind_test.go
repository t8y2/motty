package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func rewindUserRows(state *State) []int {
	var rows []int
	for index := range state.ai.items {
		if state.ai.items[index].kind == aiUser {
			rows = append(rows, index)
		}
	}
	return rows
}

func waitAIRewindTurn(t *testing.T, state *State, wantHistory int) {
	t.Helper()
	pumpUntil(t, state, "assistant turn", func() bool {
		return state.ai.run == nil && len(state.ai.history) >= wantHistory
	})
}

func TestAIRewindTruncatesTailAndRestoresDraft(t *testing.T) {
	answers := []string{"first answer", "second answer", "edited answer"}
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		if index < len(answers) {
			return textTurn(answers[index])
		}
		return textTurn("extra answer")
	}}
	state, _ := assistantTestSession(t, model)
	ask(state, "first question", agent.ModeAsk)
	waitAIRewindTurn(t, state, 2)
	ask(state, "second question", agent.ModeAsk)
	waitAIRewindTurn(t, state, 4)

	rows := rewindUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("user rows = %v, want two questions", rows)
	}
	conversationID := state.ai.conv
	if conversationID == 0 {
		t.Fatal("conversation was not saved")
	}
	db := state.ai.store
	before, err := db.Messages(conversationID)
	if err != nil || len(before) != 4 {
		t.Fatalf("saved messages before rewind = %+v, %v", before, err)
	}
	state.ai.input.Insert("existing draft")
	if !state.aiRewind(rows[1]) {
		t.Fatal("rewind of the latest question was refused")
	}
	if got := state.ai.input.String(); got != "second question\nexisting draft" {
		t.Fatalf("draft after rewind = %q, want the question before the existing draft", got)
	}
	if len(state.ai.history) != 2 || state.ai.history[0].Text != "first question" || state.ai.history[1].Text != "first answer" {
		t.Fatalf("history after rewind = %+v", state.ai.history)
	}
	if len(state.ai.historyStored) != 2 || state.ai.historyStored[0] == 0 || state.ai.historyStored[1] == 0 {
		t.Fatalf("stored history IDs after rewind = %v", state.ai.historyStored)
	}
	if got := rewindUserRows(state); len(got) != 1 {
		t.Fatalf("remaining user rows = %v, want one question", got)
	}
	for _, item := range state.ai.items {
		if strings.Contains(item.text, "second question") || strings.Contains(item.text, "second answer") {
			t.Fatalf("rewound conversation still shows %+v", item)
		}
	}
	if state.ai.conv != conversationID || state.ai.session != "" || state.ai.lastRun != nil || !state.ai.panel.focusInput {
		t.Fatalf("rewind state: conv=%d (%d) session=%q lastRun=%v focusInput=%v",
			state.ai.conv, conversationID, state.ai.session, state.ai.lastRun, state.ai.panel.focusInput)
	}
	after, err := db.Messages(conversationID)
	if err != nil || len(after) != 2 || after[0].ID != before[0].ID || after[1].ID != before[1].ID {
		t.Fatalf("saved messages after rewind = %+v, %v; want the first two of %+v", after, err, before)
	}

	state.ai.input = text.Editor{}
	state.ai.input.Insert("edited question")
	if !state.aiSend() {
		t.Fatalf("edited question was not sent: %s", state.ai.notice)
	}
	waitAIRewindTurn(t, state, 4)

	model.mu.Lock()
	requests := append([]llm.Request(nil), model.requests...)
	model.mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d, want 3", len(requests))
	}
	var sent []string
	for _, message := range requests[2].Messages {
		sent = append(sent, message.Text)
	}
	joined := strings.Join(sent, "\x00")
	if !strings.Contains(joined, "first question") || !strings.Contains(joined, "first answer") || !strings.Contains(joined, "edited question") {
		t.Fatalf("edited request history = %q", joined)
	}
	if strings.Contains(joined, "second question") || strings.Contains(joined, "second answer") {
		t.Fatalf("edited request still carried the rewound turn: %q", joined)
	}
	if requests[2].SessionID == requests[0].SessionID {
		t.Fatalf("provider session stayed %q after rewind", requests[0].SessionID)
	}
	final, err := db.Messages(conversationID)
	var texts []string
	for _, message := range final {
		texts = append(texts, message.Text)
	}
	want := []string{"first question", "first answer", "edited question", "edited answer"}
	if err != nil || strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Fatalf("saved messages after resend = %q, %v; want %q", strings.Join(texts, "|"), err, strings.Join(want, "|"))
	}
}

func TestAIRewindFirstQuestionClearsConversation(t *testing.T) {
	answers := []string{"first answer", "second answer", "restart answer"}
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		if index < len(answers) {
			return textTurn(answers[index])
		}
		return textTurn("extra answer")
	}}
	state, _ := assistantTestSession(t, model)
	ask(state, "first question", agent.ModeAsk)
	waitAIRewindTurn(t, state, 2)
	ask(state, "second question", agent.ModeAsk)
	waitAIRewindTurn(t, state, 4)

	rows := rewindUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("user rows = %v, want two questions", rows)
	}
	oldConversation := state.ai.conv
	provider, modelName := state.ai.modelProvider, state.ai.modelName
	if !state.aiRewind(rows[0]) {
		t.Fatal("rewind of the first question was refused")
	}
	if len(state.ai.items) != 0 || len(state.ai.history) != 0 || state.ai.conv != 0 || state.ai.session != "" || state.ai.lastRun != nil {
		t.Fatalf("rewind to an empty conversation left items=%+v history=%+v conv=%d session=%q lastRun=%v",
			state.ai.items, state.ai.history, state.ai.conv, state.ai.session, state.ai.lastRun)
	}
	if got := state.ai.input.String(); got != "first question" {
		t.Fatalf("draft after clearing = %q, want first question", got)
	}
	if state.ai.modelProvider != provider || state.ai.modelName != modelName || !state.ai.panel.focusInput {
		t.Fatalf("model changed to %s/%s (was %s/%s), focusInput=%v",
			state.ai.modelProvider, state.ai.modelName, provider, modelName, state.ai.panel.focusInput)
	}
	db := state.ai.store
	list, err := db.Conversations("", 0)
	if err != nil || len(list) != 0 {
		t.Fatalf("conversations after clearing = %+v, %v; want none", list, err)
	}

	state.ai.input = text.Editor{}
	state.ai.input.Insert("restart question")
	if !state.aiSend() {
		t.Fatalf("restart question was not sent: %s", state.ai.notice)
	}
	waitAIRewindTurn(t, state, 2)
	if state.ai.conv == 0 || state.ai.conv == oldConversation {
		t.Fatalf("restarted conversation id = %d, old = %d", state.ai.conv, oldConversation)
	}
	list, err = db.Conversations("", 0)
	if err != nil || len(list) != 1 || list[0].Title != "restart question" {
		t.Fatalf("conversations after restart = %+v, %v", list, err)
	}
}

func TestAIRewindOpenedConversationUsesStoredIDs(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("unused") }})
	db := state.ai.store
	conversation, err := db.CreateConversation("saved", "")
	if err != nil {
		t.Fatal(err)
	}
	var stored []store.StoredMessage
	for _, entry := range []struct {
		role, text string
	}{
		{"user", "asked one"},
		{"assistant", "answered one"},
		{"user", "asked two"},
		{"assistant", "answered two"},
	} {
		message, err := db.AppendMessage(conversation.ID, store.StoredMessage{Role: entry.role, Text: entry.text})
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, message)
	}
	state.aiOpenConversation(conversation.ID)
	rows := rewindUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("opened user rows = %v, want two", rows)
	}
	if !state.aiRewind(rows[1]) {
		t.Fatal("rewind of an opened conversation was refused")
	}
	if got := state.ai.input.String(); got != "asked two" {
		t.Fatalf("draft after opened rewind = %q", got)
	}
	if len(state.ai.items) != 2 || state.ai.items[0].kind != aiUser || state.ai.items[1].kind != aiAssistant || state.ai.items[1].text != "answered one" {
		t.Fatalf("opened items after rewind = %+v", state.ai.items)
	}
	if len(state.ai.history) != 2 || state.ai.history[0].Text != "asked one" || state.ai.history[1].Text != "answered one" {
		t.Fatalf("opened history after rewind = %+v", state.ai.history)
	}
	remaining, err := db.Messages(conversation.ID)
	if err != nil || len(remaining) != 2 || remaining[0].ID != stored[0].ID || remaining[1].ID != stored[1].ID {
		t.Fatalf("opened saved messages after rewind = %+v, %v; want first two of %+v", remaining, err, stored)
	}
	if state.ai.conv != conversation.ID {
		t.Fatalf("conversation id = %d, want %d", state.ai.conv, conversation.ID)
	}
}

func TestAIRewindRefusesWhileRunActive(t *testing.T) {
	state := &State{}
	state.ai.replaceItems([]aiItem{{kind: aiUser, text: "question", historyAt: 1}, {kind: aiAssistant, text: "answer"}})
	state.ai.history = []llm.Message{{Role: llm.RoleUser, Text: "question"}, {Role: llm.RoleAssistant, Text: "answer"}}
	state.ai.historyStored = []int64{1, 2}
	state.ai.input.Insert("draft")
	check := func(name string) {
		t.Helper()
		if state.aiRewind(0) {
			t.Fatalf("%s: rewind succeeded", name)
		}
		if state.ai.input.String() != "draft" || len(state.ai.items) != 2 || len(state.ai.history) != 2 {
			t.Fatalf("%s: rewind changed draft=%q items=%d history=%d", name, state.ai.input.String(), len(state.ai.items), len(state.ai.history))
		}
	}
	state.ai.run = &aiRun{}
	check("running")
	state.ai.run = nil
	state.ai.pendingRun = &aiPendingRun{}
	check("escalation pending")
	state.ai.pendingRun = nil
	state.ai.approvals = []*aiApproval{{escalation: true}}
	check("approval open")
}

func TestHeadlessUserRewindButton(t *testing.T) {
	answers := []string{"first answer", "second answer"}
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		if index < len(answers) {
			return textTurn(answers[index])
		}
		return textTurn("extra answer")
	}}
	state, _ := assistantTestSession(t, model)
	ask(state, "first question", agent.ModeAsk)
	waitAIRewindTurn(t, state, 2)
	ask(state, "second question", agent.ModeAsk)
	waitAIRewindTurn(t, state, 4)
	state.setAIPanelOpen(true)
	rows := rewindUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("user rows = %v, want two", rows)
	}
	view := openWorkbenchHeadless(t, state)
	built := state.ai.panel.rows[rows[1]].height + aiGap
	if rows[1] == 0 {
		built += aiGap
	}
	if measured := state.ai.panel.messageList.RowHeightAt(rows[1]); measured != built {
		t.Fatalf("user row %d measured %v, built %v", rows[1], measured, built)
	}
	bubble := sessionHit(t, view, hitAIAnswerText.At(rows[1]))
	if err := view.Move(bubble.Bounds.X+bubble.Bounds.Width/2, bubble.Bounds.Y+bubble.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	button := sessionHit(t, view, hitAIRewind.At(rows[1]))
	if button.Role != gfx.RoleButton || button.Label != state.messages.AIPanel.Rewind {
		t.Fatalf("rewind button role=%v label=%q", button.Role, button.Label)
	}
	clickRectCenter(t, view, button.Bounds)
	if got := state.ai.input.String(); got != "second question" {
		t.Fatalf("clicking rewind left draft %q, want second question", got)
	}
	if len(state.ai.history) != 2 || len(rewindUserRows(state)) != 1 {
		t.Fatalf("clicking rewind left history=%+v rows=%v", state.ai.history, rewindUserRows(state))
	}
}

func TestAIRewindKeepsPreSteerRowsAndDropsOtherSteers(t *testing.T) {
	state := &State{}
	run := &aiRun{open: -1}
	state.ai.replaceItems([]aiItem{
		{kind: aiUser, text: "question", historyAt: 1},
		{kind: aiAssistant, text: "before"},
		{kind: aiUser, text: "steer", pending: aiSteerPending, sentRun: run, historyAt: 4},
		{kind: aiTool, call: llm.ToolCall{ID: "c", Name: "terminal_read"}, status: aiToolDone},
		{kind: aiUser, text: "second steer", pending: aiSteerPending, sentRun: run},
	})
	state.ai.history = []llm.Message{
		{Role: llm.RoleUser, Text: "question"},
		{Role: llm.RoleUser, Text: "before"},
		{Role: llm.RoleTool, Text: "result"},
		{Role: llm.RoleUser, Text: "steer"},
		{Role: llm.RoleAssistant, Text: "after"},
	}
	state.ai.historyStored = []int64{1, 2, 3, 4, 5}
	state.aiDeliverSteer(run)
	state.aiDeliverSteer(run)
	if !state.aiRewind(2) {
		t.Fatal("rewind of a steered message was refused")
	}
	if got := state.ai.input.String(); got != "steer" {
		t.Fatalf("draft after steered rewind = %q", got)
	}
	if len(state.ai.items) != 3 || state.ai.items[0].text != "question" || state.ai.items[1].text != "before" || state.ai.items[2].kind != aiTool {
		t.Fatalf("items after steered rewind = %+v", state.ai.items)
	}
	if len(state.ai.history) != 3 || state.ai.history[0].Text != "question" || state.ai.history[2].Text != "result" {
		t.Fatalf("history after steered rewind = %+v", state.ai.history)
	}
}

func TestAITakePendingAdjustsSteerBoundary(t *testing.T) {
	state := &State{}
	state.ai.replaceItems([]aiItem{
		{kind: aiUser, text: "question", historyAt: 1},
		{kind: aiUser, text: "steer", pending: aiSteerPending},
		{kind: aiAssistant, text: "pre"},
		{kind: aiUser, text: "queued", pending: aiQueuePending},
	})
	state.aiDeliverSteer(&aiRun{})
	pending := state.aiTakePending()
	if len(pending) != 1 || pending[0].text != "queued" {
		t.Fatalf("pending removed = %+v, want queued message", pending)
	}
	if len(state.ai.items) != 3 || state.ai.items[1].steerEnd != 3 {
		t.Fatalf("steer boundary after pending removal = %+v, want 3", state.ai.items)
	}
}
