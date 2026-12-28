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

func editUserRows(state *State) []int {
	var rows []int
	for index := range state.ai.items {
		if state.ai.items[index].kind == aiUser {
			rows = append(rows, index)
		}
	}
	return rows
}

func waitAIEditTurn(t *testing.T, state *State, wantHistory int) {
	t.Helper()
	pumpUntil(t, state, "assistant turn", func() bool {
		return state.ai.run == nil && len(state.ai.history) == wantHistory
	})
}

func TestAIEditMessageTruncatesOnSendAndRestoresDraft(t *testing.T) {
	answers := []string{"first answer", "second answer", "edited answer"}
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		if index < len(answers) {
			return textTurn(answers[index])
		}
		return textTurn("extra answer")
	}}
	state, _ := assistantTestSession(t, model)
	ask(state, "first question", agent.ModeAsk)
	waitAIEditTurn(t, state, 2)
	ask(state, "second question", agent.ModeAsk)
	waitAIEditTurn(t, state, 4)

	rows := editUserRows(state)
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
		t.Fatalf("saved messages before edit = %+v, %v", before, err)
	}
	itemsBefore := len(state.ai.items)
	state.ai.input = text.Editor{}
	state.ai.input.Insert("existing draft")
	state.ai.attachments = []aiAttachment{{path: "draft.txt"}}
	if !state.aiEditMessage(rows[1]) {
		t.Fatal("editing the latest question was refused")
	}
	if got := state.ai.input.String(); got != "second question" {
		t.Fatalf("editor value = %q, want second question", got)
	}
	if state.ai.panel.editRow != rows[1]+1 || len(state.ai.attachments) != 0 || len(state.ai.items) != itemsBefore || len(state.ai.history) != 4 {
		t.Fatalf("entering edit changed state outside the composer: row=%d attachments=%d items=%d (want %d) history=%d",
			state.ai.panel.editRow, len(state.ai.attachments), len(state.ai.items), itemsBefore, len(state.ai.history))
	}
	if stayed, err := db.Messages(conversationID); err != nil || len(stayed) != 4 {
		t.Fatalf("entering edit changed saved messages = %+v, %v", stayed, err)
	}
	if !state.aiCancelEdit() {
		t.Fatal("cancel did not leave edit mode")
	}
	if got := state.ai.input.String(); got != "existing draft" || len(state.ai.attachments) != 1 || state.ai.attachments[0].path != "draft.txt" {
		t.Fatalf("after cancel draft=%q attachments=%+v", got, state.ai.attachments)
	}
	if state.ai.panel.editRow != 0 || len(state.ai.items) != itemsBefore || len(state.ai.history) != 4 {
		t.Fatalf("cancel changed conversation: row=%d items=%d (want %d) history=%d",
			state.ai.panel.editRow, len(state.ai.items), itemsBefore, len(state.ai.history))
	}

	if !state.aiEditMessage(rows[1]) {
		t.Fatal("second edit of the latest question was refused")
	}
	state.ai.input = text.Editor{}
	state.ai.input.Insert("edited question")
	state.aiPanelSend()
	if state.ai.panel.editRow != 0 {
		t.Fatal("sending the edit left edit mode active")
	}
	if state.ai.run == nil {
		t.Fatalf("sending the edit did not start a request: %s", state.ai.notice)
	}
	if got := state.ai.input.String(); got != "existing draft" || len(state.ai.attachments) != 1 {
		t.Fatalf("after edit send draft=%q attachments=%+v, want the waiting draft back", got, state.ai.attachments)
	}
	waitAIEditTurn(t, state, 4)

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
		t.Fatalf("edited request still carried the replaced turn: %q", joined)
	}
	if requests[2].SessionID == requests[0].SessionID {
		t.Fatalf("provider session stayed %q after editing", requests[0].SessionID)
	}
	final, err := db.Messages(conversationID)
	var texts []string
	for _, message := range final {
		texts = append(texts, message.Text)
	}
	want := []string{"first question", "first answer", "edited question", "edited answer"}
	if err != nil || strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Fatalf("saved messages after edit send = %q, %v; want %q", strings.Join(texts, "|"), err, strings.Join(want, "|"))
	}
	if got := editUserRows(state); len(got) != 2 {
		t.Fatalf("remaining user rows = %v, want the first and edited questions", got)
	}
	for _, item := range state.ai.items {
		if strings.Contains(item.text, "second question") || strings.Contains(item.text, "second answer") {
			t.Fatalf("edited conversation still shows %+v", item)
		}
	}
}

func TestAIEditFirstQuestionClearsConversationOnSend(t *testing.T) {
	answers := []string{"first answer", "second answer", "restarted answer"}
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		if index < len(answers) {
			return textTurn(answers[index])
		}
		return textTurn("extra answer")
	}}
	state, _ := assistantTestSession(t, model)
	ask(state, "first question", agent.ModeAsk)
	waitAIEditTurn(t, state, 2)
	ask(state, "second question", agent.ModeAsk)
	waitAIEditTurn(t, state, 4)

	rows := editUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("user rows = %v, want two questions", rows)
	}
	oldConversation := state.ai.conv
	provider, modelName := state.ai.modelProvider, state.ai.modelName
	itemsBefore := len(state.ai.items)
	if !state.aiEditMessage(rows[0]) {
		t.Fatal("editing the first question was refused")
	}
	if len(state.ai.items) != itemsBefore || len(state.ai.history) != 4 || state.ai.conv != oldConversation {
		t.Fatalf("entering edit changed conversation: items=%d (want %d) history=%d conv=%d",
			len(state.ai.items), itemsBefore, len(state.ai.history), state.ai.conv)
	}
	state.ai.input = text.Editor{}
	state.ai.input.Insert("restarted question")
	state.aiPanelSend()
	if state.ai.panel.editRow != 0 || state.ai.run == nil {
		t.Fatalf("sending the edited first question failed: row=%d run=%v notice=%q",
			state.ai.panel.editRow, state.ai.run != nil, state.ai.notice)
	}
	waitAIEditTurn(t, state, 2)
	if len(editUserRows(state)) != 1 || len(state.ai.history) != 2 || state.ai.conv == 0 || state.ai.conv == oldConversation {
		t.Fatalf("edited first question left rows=%v history=%d conv=%d old=%d",
			editUserRows(state), len(state.ai.history), state.ai.conv, oldConversation)
	}
	if state.ai.modelProvider != provider || state.ai.modelName != modelName || !state.ai.panel.focusInput {
		t.Fatalf("model changed to %s/%s (was %s/%s), focusInput=%v",
			state.ai.modelProvider, state.ai.modelName, provider, modelName, state.ai.panel.focusInput)
	}
	db := state.ai.store
	list, err := db.Conversations("", 0)
	if err != nil || len(list) != 1 || list[0].Title != "restarted question" {
		t.Fatalf("conversations after editing the first question = %+v, %v", list, err)
	}
	if list[0].ID == oldConversation {
		t.Fatalf("restarted conversation reused old id %d", oldConversation)
	}
}

func TestAIEditOpenedConversationUsesStoredIDs(t *testing.T) {
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("edited answer") }}
	state, _ := assistantTestSession(t, model)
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
	rows := editUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("opened user rows = %v, want two", rows)
	}
	if !state.aiEditMessage(rows[1]) {
		t.Fatal("editing an opened conversation was refused")
	}
	if got := state.ai.input.String(); got != "asked two" {
		t.Fatalf("editor value after opening = %q", got)
	}
	state.ai.input = text.Editor{}
	state.ai.input.Insert("asked two edited")
	state.aiPanelSend()
	if state.ai.panel.editRow != 0 || state.ai.run == nil {
		t.Fatalf("sending the opened edit failed: row=%d run=%v notice=%q",
			state.ai.panel.editRow, state.ai.run != nil, state.ai.notice)
	}
	waitAIEditTurn(t, state, 4)
	remaining, err := db.Messages(conversation.ID)
	if err != nil || len(remaining) != 4 {
		t.Fatalf("opened saved messages after edit send = %+v, %v", remaining, err)
	}
	if remaining[0].ID != stored[0].ID || remaining[1].ID != stored[1].ID {
		t.Fatalf("opened saved messages lost their original prefix: %+v, want %+v", remaining[:2], stored[:2])
	}
	if remaining[2].Text != "asked two edited" || remaining[3].Text != "edited answer" {
		t.Fatalf("opened saved messages after edit send = %+v", remaining)
	}
	if state.ai.conv != conversation.ID {
		t.Fatalf("conversation id = %d, want %d", state.ai.conv, conversation.ID)
	}
}

func TestAIEditRefusesWhileRunActive(t *testing.T) {
	state := &State{}
	state.initAI()
	state.ai.replaceItems([]aiItem{
		{kind: aiUser, text: "question", historyAt: 1},
		{kind: aiAssistant, text: "answer"},
		{kind: aiUser, text: "later question", historyAt: 3},
	})
	state.ai.history = []llm.Message{
		{Role: llm.RoleUser, Text: "question"},
		{Role: llm.RoleAssistant, Text: "answer"},
		{Role: llm.RoleUser, Text: "later question"},
	}
	state.ai.historyStored = []int64{1, 2, 3}
	state.ai.input.Insert("draft")
	check := func(name string) {
		t.Helper()
		if state.aiEditMessage(0) {
			t.Fatalf("%s: edit succeeded", name)
		}
		if state.ai.input.String() != "draft" || len(state.ai.items) != 3 || len(state.ai.history) != 3 || state.ai.panel.editRow != 0 {
			t.Fatalf("%s: refused edit changed draft=%q items=%d history=%d row=%d",
				name, state.ai.input.String(), len(state.ai.items), len(state.ai.history), state.ai.panel.editRow)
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
	state.ai.approvals = nil
	state.ai.attaching = 1
	check("attachments reading")
	state.ai.attaching = 0
	if !state.aiEditMessage(0) {
		t.Fatal("edit was refused once the conversation was settled")
	}
	if state.aiEditMessage(2) {
		t.Fatal("a second message could be edited while one was open")
	}
	if got := state.ai.input.String(); got != "question" {
		t.Fatalf("editor value = %q, want question", got)
	}
	if !state.aiCancelEdit() || state.ai.input.String() != "draft" || state.ai.panel.editRow != 0 {
		t.Fatalf("cancel left draft=%q row=%d", state.ai.input.String(), state.ai.panel.editRow)
	}
}

func TestHeadlessUserEditMessage(t *testing.T) {
	answers := []string{"first answer", "second answer", "edited answer"}
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		if index < len(answers) {
			return textTurn(answers[index])
		}
		return textTurn("extra answer")
	}}
	state, _ := assistantTestSession(t, model)
	ask(state, "first question", agent.ModeAsk)
	waitAIEditTurn(t, state, 2)
	ask(state, "second question", agent.ModeAsk)
	waitAIEditTurn(t, state, 4)
	state.ai.input = text.Editor{}
	state.ai.input.Insert("draft")
	state.setAIPanelOpen(true)
	rows := editUserRows(state)
	if len(rows) != 2 {
		t.Fatalf("user rows = %v, want two", rows)
	}
	itemsBefore := len(state.ai.items)
	view := openWorkbenchHeadless(t, state)
	built := state.ai.panel.rows[rows[1]].height + aiGap
	if rows[1] == 0 {
		built += aiGap
	}
	if measured := state.ai.panel.messageList.RowHeightAt(rows[1]); measured != built {
		t.Fatalf("user row %d measured %v, built %v", rows[1], measured, built)
	}
	openEdit := func() {
		t.Helper()
		bubble := sessionHit(t, view, hitAIAnswerText.At(rows[1]))
		if err := view.Move(bubble.Bounds.X+bubble.Bounds.Width/2, bubble.Bounds.Y+bubble.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		button := sessionHit(t, view, hitAIEdit.At(rows[1]))
		if button.Role != gfx.RoleButton || button.Label != state.messages.AIPanel.EditMessage {
			t.Fatalf("edit button role=%v label=%q", button.Role, button.Label)
		}
		clickRectCenter(t, view, button.Bounds)
		if state.ai.panel.editRow != rows[1]+1 {
			t.Fatalf("edit row = %d, want %d", state.ai.panel.editRow, rows[1]+1)
		}
		if got := state.ai.input.String(); got != "second question" {
			t.Fatalf("editor value = %q, want second question", got)
		}
		if len(state.ai.items) != itemsBefore || len(state.ai.history) != 4 {
			t.Fatalf("edit changed conversation before send: items=%d (want %d) history=%d", len(state.ai.items), itemsBefore, len(state.ai.history))
		}
	}
	openEdit()
	var painted strings.Builder
	for _, item := range view.Snapshot().Texts {
		painted.WriteString(item.Value)
		painted.WriteByte('\n')
	}
	if !strings.Contains(painted.String(), state.messages.AIPanel.EditNotice) && !strings.Contains(painted.String(), "Sending this edit") {
		t.Fatalf("edit notice %q was not painted; texts: %q", state.messages.AIPanel.EditNotice, painted.String())
	}
	cancel := sessionHit(t, view, hitAIEditCancel)
	if cancel.Role != gfx.RoleButton || cancel.Label != state.messages.Cancel {
		t.Fatalf("cancel button role=%v label=%q", cancel.Role, cancel.Label)
	}
	send := sessionHit(t, view, hitAIEditSend)
	if send.Role != gfx.RoleButton || send.Label != state.messages.AIPanel.Send {
		t.Fatalf("send button role=%v label=%q", send.Role, send.Label)
	}
	clickRectCenter(t, view, cancel.Bounds)
	if state.ai.panel.editRow != 0 || state.ai.input.String() != "draft" || len(state.ai.history) != 4 || len(state.ai.items) != itemsBefore {
		t.Fatalf("cancel left row=%d draft=%q items=%d history=%d", state.ai.panel.editRow, state.ai.input.String(), len(state.ai.items), len(state.ai.history))
	}

	openEdit()
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.ai.panel.editRow != 0 || state.ai.input.String() != "draft" || len(state.ai.history) != 4 || len(state.ai.items) != itemsBefore {
		t.Fatalf("escape left row=%d draft=%q items=%d history=%d", state.ai.panel.editRow, state.ai.input.String(), len(state.ai.items), len(state.ai.history))
	}

	openEdit()
	state.ai.input = text.Editor{}
	state.ai.input.Insert("third question")
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	clickRectCenter(t, view, sessionHit(t, view, hitAIEditSend).Bounds)
	pumpUntil(t, state, "edited turn", func() bool {
		return state.ai.run == nil && len(state.ai.history) == 4
	})
	if state.ai.panel.editRow != 0 || state.ai.input.String() != "draft" {
		t.Fatalf("after edit send row=%d draft=%q", state.ai.panel.editRow, state.ai.input.String())
	}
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
	if !strings.Contains(joined, "third question") || strings.Contains(joined, "second question") {
		t.Fatalf("edited request history = %q", joined)
	}
}

func TestAIEditTruncatesSteeredMessage(t *testing.T) {
	state := &State{}
	state.initAI()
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
	state.ai.input.Insert("draft")
	state.ai.aiDeliverSteer(run)
	state.ai.aiDeliverSteer(run)
	if !state.aiTruncateFrom(2) {
		t.Fatal("truncating to a steered message was refused")
	}
	if got := state.ai.input.String(); got != "draft" {
		t.Fatalf("truncation changed draft = %q", got)
	}
	if len(state.ai.items) != 3 || state.ai.items[0].text != "question" || state.ai.items[1].text != "before" || state.ai.items[2].kind != aiTool {
		t.Fatalf("items after steered truncation = %+v", state.ai.items)
	}
	if len(state.ai.history) != 3 || state.ai.history[0].Text != "question" || state.ai.history[2].Text != "result" {
		t.Fatalf("history after steered truncation = %+v", state.ai.history)
	}
}

func TestAITakePendingAdjustsSteerBoundary(t *testing.T) {
	state := &State{}
	state.initAI()
	state.ai.replaceItems([]aiItem{
		{kind: aiUser, text: "question", historyAt: 1},
		{kind: aiUser, text: "steer", pending: aiSteerPending},
		{kind: aiAssistant, text: "pre"},
		{kind: aiUser, text: "queued", pending: aiQueuePending},
	})
	state.ai.aiDeliverSteer(&aiRun{})
	pending := state.aiTakePending()
	if len(pending) != 1 || pending[0].text != "queued" {
		t.Fatalf("pending removed = %+v, want queued message", pending)
	}
	if len(state.ai.items) != 3 || state.ai.items[1].steerEnd != 3 {
		t.Fatalf("steer boundary after pending removal = %+v, want 3", state.ai.items)
	}
}

func TestAIEditMenuEntersEditMode(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{
		{kind: aiUser, text: "question"},
		{kind: aiAssistant, text: "reply"},
	}
	canvas, _ := paintAt(state, panelWide)
	at := hitCenter(t, canvas, hitAIAnswerText.At(0))
	if result := aiMenuRightClick(state, at, hitAIAnswerText.At(0)); !result.Handled || !state.ai.panel.contextMenu.open {
		t.Fatalf("right-click on a question = %+v, open=%v", result, state.ai.panel.contextMenu.open)
	}
	canvas, _ = paintAt(state, panelWide)
	item, ok := menuHit(canvas, state, hitAIMenuEdit)
	if !ok || item.Disabled || item.Label != state.messages.AIPanel.EditMessage {
		t.Fatalf("context menu edit item = %+v, ok=%v; want enabled %q", item, ok, state.messages.AIPanel.EditMessage)
	}
	chooseMenu(t, state, hitAIMenuEdit)
	if state.ai.panel.editRow != 1 || state.ai.input.String() != "question" {
		t.Fatalf("menu edit left row=%d draft=%q", state.ai.panel.editRow, state.ai.input.String())
	}
}
