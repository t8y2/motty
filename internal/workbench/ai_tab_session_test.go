package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// gatedTestModel lets a test control when each model stream emits text, tool
// calls, and completion, keyed in arrival order or by user prompt text.
type gatedTestModel struct {
	mu      sync.Mutex
	handler func(ctx context.Context, req llm.Request) (<-chan llm.Event, error)
}

func (m *gatedTestModel) Stream(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
	m.mu.Lock()
	h := m.handler
	m.mu.Unlock()
	return h(ctx, req)
}

func (*gatedTestModel) Models(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func addSecondTabSession(t *testing.T, state *State, id uint32, title, address string) (layoutcore.WorkspaceID, *Session) {
	t.Helper()
	ws, session := addConnectedTestSession(t, state, id, title, address)
	session.term = newTerminal(80, 24)
	session.term.shell = &fakeShell{}
	session.term.live = true
	return ws, session
}

func TestAITabSessionFollowsTabSwitchWithDraftsAndHistory(t *testing.T) {
	model := &gatedTestModel{
		handler: func(_ context.Context, req llm.Request) (<-chan llm.Event, error) {
			var prompt string
			for _, msg := range req.Messages {
				if msg.Role == llm.RoleUser {
					prompt = msg.Text
				}
			}
			reply := "reply-default"
			if strings.Contains(prompt, "question-A") {
				reply = "answer-for-A"
			} else if strings.Contains(prompt, "question-B") {
				reply = "answer-for-B"
			}
			out := make(chan llm.Event, 2)
			out <- llm.Event{Kind: llm.EventText, Text: reply}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		},
	}
	state, _ := panelState(t, model)
	withModel(t, state)
	if !state.ai.settings.followTab {
		t.Fatal("expected followTab to default to true")
	}

	wsA := state.deck.ActiveWorkspace()
	sessionA := state.sessions[0]
	wsB, sessionB := addSecondTabSession(t, state, 200, "prod-b", "10.0.0.2")

	// Start on tab A: default target is A.
	state.activateWorkspace(wsA)
	if got := state.aiTarget().ID; got != sessionHandle(sessionA.ID) {
		t.Fatalf("tab A initial target = %q, want %q", got, sessionHandle(sessionA.ID))
	}

	// Send question on tab A and leave an unsent draft.
	state.ai.input.Insert("question-A")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	convA := state.ai.conv
	if convA == 0 {
		t.Fatal("tab A conversation was not persisted")
	}
	state.ai.input.Insert("draft-on-A")

	// Switch to tab B: clean session, empty draft, default target is B.
	state.activateWorkspace(wsB)
	if got := state.aiTarget().ID; got != sessionHandle(sessionB.ID) {
		t.Fatalf("tab B target = %q, want %q", got, sessionHandle(sessionB.ID))
	}
	if state.ai.targetSet {
		t.Fatal("tab B should start with targetSet=false so it follows tab B")
	}
	if len(state.ai.items) != 0 || len(state.ai.history) != 0 || state.ai.conv != 0 {
		t.Fatalf("tab B inherited tab A conversation: items=%d history=%d conv=%d", len(state.ai.items), len(state.ai.history), state.ai.conv)
	}
	if got := state.ai.input.String(); got != "" {
		t.Fatalf("tab B inherited tab A draft %q", got)
	}

	// Send question on tab B and leave an unsent draft.
	state.ai.input.Insert("question-B")
	if !state.aiSend() {
		t.Fatalf("tab B send failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	convB := state.ai.conv
	if convB == 0 || convB == convA {
		t.Fatalf("tab B conv = %d, want distinct non-zero id (tab A = %d)", convB, convA)
	}
	state.ai.input.Insert("draft-on-B")

	// Switch back to tab A: restore conversation A, history, target A, and draft A.
	state.activateWorkspace(wsA)
	if state.ai.conv != convA {
		t.Fatalf("restored tab A conv = %d, want %d", state.ai.conv, convA)
	}
	if got := state.ai.input.String(); got != "draft-on-A" {
		t.Fatalf("restored tab A draft = %q, want %q", got, "draft-on-A")
	}
	if got := state.aiTarget().ID; got != sessionHandle(sessionA.ID) {
		t.Fatalf("restored tab A target = %q, want %q", got, sessionHandle(sessionA.ID))
	}
	if !slices.ContainsFunc(state.ai.items, func(it aiItem) bool { return it.kind == aiAssistant && it.text == "answer-for-A" }) {
		t.Fatalf("tab A items missing answer-for-A: %+v", state.ai.items)
	}

	// Switch back to tab B: restore conversation B, target B, and draft B.
	state.activateWorkspace(wsB)
	if state.ai.conv != convB {
		t.Fatalf("restored tab B conv = %d, want %d", state.ai.conv, convB)
	}
	if got := state.ai.input.String(); got != "draft-on-B" {
		t.Fatalf("restored tab B draft = %q, want %q", got, "draft-on-B")
	}
	if got := state.aiTarget().ID; got != sessionHandle(sessionB.ID) {
		t.Fatalf("restored tab B target = %q, want %q", got, sessionHandle(sessionB.ID))
	}
	if !slices.ContainsFunc(state.ai.items, func(it aiItem) bool { return it.kind == aiAssistant && it.text == "answer-for-B" }) {
		t.Fatalf("tab B items missing answer-for-B: %+v", state.ai.items)
	}
}

func TestAITabSessionBackgroundRunContinuesUninterruptedAcrossTabSwitch(t *testing.T) {
	startedA := make(chan struct{}, 1)
	releaseA := make(chan struct{})
	var mu sync.Mutex
	seenSystems := map[string]string{}

	model := &gatedTestModel{
		handler: func(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
			var prompt string
			for _, msg := range req.Messages {
				if msg.Role == llm.RoleUser {
					prompt = msg.Text
				}
			}
			out := make(chan llm.Event, 4)
			if strings.Contains(prompt, "long-task-A") {
				mu.Lock()
				seenSystems["A"] = req.System
				mu.Unlock()
				select {
				case startedA <- struct{}{}:
				default:
				}
				go func() {
					defer close(out)
					select {
					case <-releaseA:
					case <-ctx.Done():
						return
					}
					out <- llm.Event{Kind: llm.EventText, Text: "finished-on-A"}
					out <- llm.Event{Kind: llm.EventDone}
				}()
				return out, nil
			}
			mu.Lock()
			seenSystems["B"] = req.System
			mu.Unlock()
			out <- llm.Event{Kind: llm.EventText, Text: "finished-on-B"}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		},
	}

	state, _ := panelState(t, model)
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	sessionA := state.sessions[0]
	wsB, sessionB := addSecondTabSession(t, state, 201, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	state.ai.input.Insert("long-task-A")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}
	<-startedA

	// Switch to tab B while tab A's run is still in flight.
	state.activateWorkspace(wsB)
	if state.ai.run != nil {
		t.Fatal("tab B unexpectedly shows tab A's running task")
	}
	if !state.aiAnyRunActive() {
		t.Fatal("aiAnyRunActive() should report true while tab A's background run is active")
	}

	// Start and complete an independent run on tab B while A is still running.
	state.ai.input.Insert("quick-task-B")
	if !state.aiSend() {
		t.Fatalf("tab B send failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	if !slices.ContainsFunc(state.ai.items, func(it aiItem) bool { return it.kind == aiAssistant && it.text == "finished-on-B" }) {
		t.Fatalf("tab B missing its own answer: %+v", state.ai.items)
	}

	// Release tab A's background run while tab B is still active.
	close(releaseA)
	pumpWindow(t, state, func() bool { return !state.aiAnyRunActive() })

	// Tab B must remain completely untouched by tab A's background completion.
	if slices.ContainsFunc(state.ai.items, func(it aiItem) bool { return strings.Contains(it.text, "finished-on-A") }) {
		t.Fatalf("tab A's background answer leaked into tab B: %+v", state.ai.items)
	}
	if got := state.aiTarget().ID; got != sessionHandle(sessionB.ID) {
		t.Fatalf("tab B target changed to %q, want %q", got, sessionHandle(sessionB.ID))
	}

	// Switch back to tab A and verify its completed result and locked target.
	state.activateWorkspace(wsA)
	if state.ai.run != nil {
		t.Fatal("tab A run did not finish")
	}
	if got := state.aiTarget().ID; got != sessionHandle(sessionA.ID) {
		t.Fatalf("tab A target = %q, want %q", got, sessionHandle(sessionA.ID))
	}
	if !slices.ContainsFunc(state.ai.items, func(it aiItem) bool { return it.kind == aiAssistant && it.text == "finished-on-A" }) {
		t.Fatalf("tab A missing background-completed answer: %+v", state.ai.items)
	}
	mu.Lock()
	sysA, sysB := seenSystems["A"], seenSystems["B"]
	mu.Unlock()
	if !strings.Contains(sysA, "session "+sessionHandle(sessionA.ID)+":") {
		t.Fatalf("tab A run did not target session A: %s", sysA)
	}
	if !strings.Contains(sysB, "session "+sessionHandle(sessionB.ID)+":") {
		t.Fatalf("tab B run did not target session B: %s", sysB)
	}
}

func TestAITabSessionBackgroundApprovalRoutesToOriginTab(t *testing.T) {
	releaseTool := make(chan struct{})
	var calls int
	model := &gatedTestModel{
		handler: func(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
			calls++
			out := make(chan llm.Event, 4)
			if calls == 1 {
				go func() {
					defer close(out)
					select {
					case <-releaseTool:
					case <-ctx.Done():
						return
					}
					out <- llm.Event{
						Kind: llm.EventToolCall,
						ToolCall: &llm.ToolCall{
							ID:        "call-1",
							Name:      "terminal_exec",
							Arguments: `{"command":"sudo systemctl restart nginx"}`,
						},
					}
					out <- llm.Event{Kind: llm.EventDone}
				}()
				return out, nil
			}
			out <- llm.Event{Kind: llm.EventText, Text: "handled-after-approval"}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		},
	}

	state, _ := panelState(t, model)
	withModel(t, state)
	state.setAIMode(agent.ModeAgent)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 202, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	state.ai.input.Insert("restart nginx")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}

	// Switch to tab B before the approval request arrives.
	state.activateWorkspace(wsB)
	close(releaseTool)

	// Wait for the approval to arrive in tab A's parked slot.
	deadline := time.Now().Add(10 * time.Second)
	for {
		state.Wake()
		slot := state.ai.slots[wsA]
		if slot != nil && len(slot.approvals) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for background approval on tab A")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Tab B must not show tab A's approval.
	if len(state.ai.approvals) != 0 {
		t.Fatalf("tab B unexpectedly received %d approvals", len(state.ai.approvals))
	}

	// Switch back to tab A and decline the approval so the run completes cleanly.
	state.activateWorkspace(wsA)
	if len(state.ai.approvals) != 1 {
		t.Fatalf("tab A approvals = %d, want 1", len(state.ai.approvals))
	}
	state.aiAnswerApproval(false)
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	if !slices.ContainsFunc(state.ai.items, func(it aiItem) bool { return it.kind == aiAssistant && it.text == "handled-after-approval" }) {
		t.Fatalf("tab A did not complete after approval response: %+v", state.ai.items)
	}
}

func TestAITabSessionManualTargetAndCrossHostPreservedPerTab(t *testing.T) {
	state, _ := panelState(t, quietModel{answer: "ok"})
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	sessionA := state.sessions[0]
	wsB, sessionB := addSecondTabSession(t, state, 203, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	// Manually select both A and B on tab A for cross-host operations.
	state.aiSetSelected([]uint32{sessionA.ID, sessionB.ID})
	if got := state.aiSelectedIDs(); !slices.Equal(got, []uint32{sessionA.ID, sessionB.ID}) {
		t.Fatalf("tab A selected = %v, want [%d %d]", got, sessionA.ID, sessionB.ID)
	}

	// Switch to tab B: defaults only to B.
	state.activateWorkspace(wsB)
	if got := state.aiSelectedIDs(); !slices.Equal(got, []uint32{sessionB.ID}) {
		t.Fatalf("tab B selected = %v, want [%d]", got, sessionB.ID)
	}

	// Switch back to tab A: manual cross-host selection is preserved.
	state.activateWorkspace(wsA)
	if got := state.aiSelectedIDs(); !slices.Equal(got, []uint32{sessionA.ID, sessionB.ID}) {
		t.Fatalf("restored tab A selected = %v, want [%d %d]", got, sessionA.ID, sessionB.ID)
	}
}

func TestAITabSessionSharedModeSettingPersistsAndSharesConversation(t *testing.T) {
	state, _ := panelState(t, quietModel{answer: "shared-answer"})
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	sessionA := state.sessions[0]
	wsB, sessionB := addSecondTabSession(t, state, 204, "prod-b", "10.0.0.2")

	// Disable follow-tab via persisted setting.
	if !state.aiPut("ai.follow_tab", "off") {
		t.Fatalf("aiPut follow_tab off failed: %s", state.ai.cfg.notice)
	}
	if state.ai.settings.followTab {
		t.Fatal("followTab remained true after turning off")
	}
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := loadAISettings(db)
	if err != nil || loaded.followTab {
		t.Fatalf("reloaded followTab = %v (err=%v), want false", loaded.followTab, err)
	}

	// Send on tab A and leave a draft.
	state.activateWorkspace(wsA)
	state.ai.input.Insert("shared question")
	if !state.aiSend() {
		t.Fatalf("send in shared mode failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	convShared := state.ai.conv
	state.ai.input.Insert("shared draft")

	// Switch to tab B: conversation, draft, and locked target stay shared.
	state.activateWorkspace(wsB)
	if state.ai.conv != convShared {
		t.Fatalf("shared mode switched conv to %d, want %d", state.ai.conv, convShared)
	}
	if got := state.ai.input.String(); got != "shared draft" {
		t.Fatalf("shared mode draft = %q, want %q", got, "shared draft")
	}
	if got := state.aiTarget().ID; got != sessionHandle(sessionA.ID) {
		t.Fatalf("shared mode target = %q, want %q", got, sessionHandle(sessionA.ID))
	}

	// Re-enable follow-tab: switching tabs isolates conversations again.
	if !state.aiPut("ai.follow_tab", "on") {
		t.Fatalf("aiPut follow_tab on failed: %s", state.ai.cfg.notice)
	}
	if !state.ai.settings.followTab {
		t.Fatal("followTab remained false after turning on")
	}
	// Switching from B to A now separates them.
	state.activateWorkspace(wsA)
	if state.ai.conv == convShared {
		t.Fatal("tab A unexpectedly shared tab B's adopted conversation after re-enabling follow-tab")
	}
	if got := state.aiTarget().ID; got != sessionHandle(sessionA.ID) {
		t.Fatalf("tab A target = %q, want %q", got, sessionHandle(sessionA.ID))
	}
	_ = sessionB
}

func TestAITabSessionCloseTabCleansUpAndNonTerminalSectionIsolates(t *testing.T) {
	state, _ := panelState(t, quietModel{answer: "ok"})
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 205, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	state.ai.input.Insert("draft-A")

	// Switching to a non-terminal section uses slot 0 without losing tab A's draft.
	state.setActiveSection(sectionHosts)
	if state.ai.activeSlot != 0 {
		t.Fatalf("hosts section activeSlot = %d, want 0", state.ai.activeSlot)
	}
	if got := state.ai.input.String(); got != "" {
		t.Fatalf("hosts section inherited tab A draft %q", got)
	}
	state.ai.input.Insert("hosts-draft")

	// Returning to tab A restores tab A's draft.
	state.activateWorkspace(wsA)
	if got := state.ai.input.String(); got != "draft-A" {
		t.Fatalf("returned tab A draft = %q, want %q", got, "draft-A")
	}

	// Switch to tab B and close tab A: tab A's parked slot is removed.
	state.activateWorkspace(wsB)
	state.ai.input.Insert("draft-B")
	if _, ok := state.ai.slots[wsA]; !ok {
		t.Fatal("expected tab A slot to be parked before closing")
	}
	state.closeWorkspaceNow(wsA)
	if _, ok := state.ai.slots[wsA]; ok {
		t.Fatal("closed tab A slot was not cleaned up")
	}
	if got := state.ai.input.String(); got != "draft-B" {
		t.Fatalf("tab B draft after closing tab A = %q, want %q", got, "draft-B")
	}
}

func TestAITabSessionSavedConversationSingleLiveOwner(t *testing.T) {
	model := &gatedTestModel{
		handler: func(_ context.Context, req llm.Request) (<-chan llm.Event, error) {
			reply := "reply-1"
			if len(req.Messages) > 1 {
				reply = "reply-2"
			}
			out := make(chan llm.Event, 2)
			out <- llm.Event{Kind: llm.EventText, Text: reply}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		},
	}
	state, _ := panelState(t, model)
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 206, "prod-b", "10.0.0.2")

	// Create a saved conversation on tab A.
	state.activateWorkspace(wsA)
	state.ai.input.Insert("first question")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	convID := state.ai.conv
	if convID == 0 {
		t.Fatal("expected saved conversation ID")
	}
	// Leave a pre-edit draft and attachment, then enter edit mode and modify
	// the first question without sending.
	state.ai.input.Insert("pre-edit draft")
	draftAttach := filepath.Join(t.TempDir(), "draft.txt")
	if err := os.WriteFile(draftAttach, []byte("draft attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.aiAttachPaths([]string{draftAttach})
	pumpWindow(t, state, func() bool { return state.ai.attaching == 0 })

	userRow := slices.IndexFunc(state.ai.items, func(it aiItem) bool { return it.kind == aiUser })
	if userRow < 0 || !state.aiEditMessage(userRow) {
		t.Fatalf("expected tab A user message to be editable (userRow=%d)", userRow)
	}
	state.ai.input.Insert(" (edited)")

	// Opening the same saved conversation on tab B while tab A is editing must
	// be blocked so tab A's modified unsent question is not lost.
	state.activateWorkspace(wsB)
	state.aiOpenConversation(convID)
	if state.ai.conv == convID {
		t.Fatal("tab B should not take over a conversation currently being edited in tab A")
	}
	if state.ai.notice == "" {
		t.Fatal("expected notice explaining conversation is being edited in another tab")
	}

	// Returning to tab A must preserve the modified edit text and editRow.
	state.activateWorkspace(wsA)
	if state.ai.panel.editRow == 0 {
		t.Fatal("tab A lost edit mode after blocked takeover")
	}
	if got := state.ai.input.String(); got != "first question (edited)" {
		t.Fatalf("tab A modified edit text = %q, want %q", got, "first question (edited)")
	}

	// Canceling edit restores the pre-edit draft and attachment; once out of
	// edit mode, tab B can take sole live ownership without discarding tab A's draft.
	if !state.aiCancelEdit() {
		t.Fatal("expected aiCancelEdit on tab A to succeed")
	}
	if got := state.ai.input.String(); got != "pre-edit draft" {
		t.Fatalf("tab A restored draft = %q, want %q", got, "pre-edit draft")
	}
	if len(state.ai.attachments) != 1 || state.ai.attachments[0].path != draftAttach {
		t.Fatalf("tab A restored attachments = %+v, want [%s]", state.ai.attachments, draftAttach)
	}
	state.activateWorkspace(wsB)
	state.aiOpenConversation(convID)
	if state.ai.conv != convID {
		t.Fatalf("tab B conv = %d, want %d", state.ai.conv, convID)
	}
	// Tab A must no longer hold a live copy for convID.
	if owner := state.ai.slots[wsA]; owner != nil && (owner.conv == convID || len(owner.items) > 0 || owner.editRow != 0) {
		t.Fatalf("tab A still holds stale ownership of conv %d: conv=%d items=%d editRow=%d", convID, owner.conv, len(owner.items), owner.editRow)
	}

	// Append a second turn on tab B.
	state.ai.input.Insert("second question on B")
	if !state.aiSend() {
		t.Fatalf("tab B follow-up send failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })

	// Returning to tab A must show a clean conversation (cannot truncate tab B's newer messages).
	state.activateWorkspace(wsA)
	if state.ai.conv != 0 || len(state.ai.items) != 0 || state.ai.panel.editRow != 0 {
		t.Fatalf("tab A kept stale conversation state: conv=%d items=%d editRow=%d", state.ai.conv, len(state.ai.items), state.ai.panel.editRow)
	}
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := db.Messages(convID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("persisted messages = %d, want 4", len(msgs))
	}
}

func TestAITabSessionCannotOpenConversationRunningInAnotherTab(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls int
	model := &gatedTestModel{
		handler: func(ctx context.Context, _ llm.Request) (<-chan llm.Event, error) {
			calls++
			out := make(chan llm.Event, 2)
			if calls == 1 {
				out <- llm.Event{Kind: llm.EventText, Text: "initial"}
				out <- llm.Event{Kind: llm.EventDone}
				close(out)
				return out, nil
			}
			select {
			case started <- struct{}{}:
			default:
			}
			go func() {
				defer close(out)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
				out <- llm.Event{Kind: llm.EventText, Text: "second"}
				out <- llm.Event{Kind: llm.EventDone}
			}()
			return out, nil
		},
	}
	state, _ := panelState(t, model)
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 207, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	state.ai.input.Insert("turn 1")
	if !state.aiSend() {
		t.Fatalf("turn 1 failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	convID := state.ai.conv

	// Start turn 2 on tab A and leave it running.
	state.ai.input.Insert("turn 2")
	if !state.aiSend() {
		t.Fatalf("turn 2 failed: %s", state.ai.notice)
	}
	<-started

	// Tab B tries to open the running conversation: refused with notice, tab A untouched.
	state.activateWorkspace(wsB)
	state.aiOpenConversation(convID)
	if state.ai.conv != 0 {
		t.Fatalf("tab B unexpectedly opened running conv %d", state.ai.conv)
	}
	if state.ai.notice == "" {
		t.Fatal("expected notice when opening a conversation running in another tab")
	}

	close(release)
	pumpWindow(t, state, func() bool { return !state.aiAnyRunActive() })
	state.activateWorkspace(wsA)
	if state.ai.conv != convID {
		t.Fatalf("tab A lost ownership of conv %d (got %d)", convID, state.ai.conv)
	}
}

func TestAITabSessionAttachmentRoutesAcrossFollowTabToggle(t *testing.T) {
	state, _ := panelState(t, quietModel{answer: "ok"})
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	state.activateWorkspace(wsA)

	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("hello attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.aiAttachPaths([]string{path})
	if state.ai.attaching != 1 {
		t.Fatalf("attaching = %d, want 1", state.ai.attaching)
	}

	// Toggle Follow terminal tabs OFF while the attachment read is in flight
	// (adopting the conversation from wsA into slot 0).
	if !state.aiPut("ai.follow_tab", "off") {
		t.Fatalf("aiPut follow_tab off failed: %s", state.ai.cfg.notice)
	}
	if state.ai.activeSlot != 0 {
		t.Fatalf("activeSlot = %d after disabling followTab, want 0", state.ai.activeSlot)
	}

	// Wait for the attachment callback to arrive and decrement attaching.
	pumpWindow(t, state, func() bool { return state.ai.attaching == 0 })
	if len(state.ai.attachments) != 1 || state.ai.attachments[0].path != path {
		t.Fatalf("attachments after followTab toggle = %+v, want [%s]", state.ai.attachments, path)
	}
}

func TestAITabSessionFollowTabToggleFromSettingsReconcilesConversation(t *testing.T) {
	state, _ := panelState(t, quietModel{answer: "ok"})
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 208, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	state.ai.input.Insert("hello from tab A")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	convA := state.ai.conv
	state.ai.input.Insert("draft-A")

	// Open Settings and disable Follow terminal tabs.
	state.setActiveSection(sectionSettings)
	if !state.aiPut("ai.follow_tab", "off") {
		t.Fatalf("aiPut follow_tab off failed: %s", state.ai.cfg.notice)
	}

	// Returning to tab A (or switching to tab B) in shared mode keeps tab A's conversation.
	state.activateWorkspace(wsA)
	if state.ai.conv != convA || state.ai.input.String() != "draft-A" {
		t.Fatalf("after disabling followTab from Settings: conv=%d draft=%q, want conv=%d draft=%q", state.ai.conv, state.ai.input.String(), convA, "draft-A")
	}
	state.activateWorkspace(wsB)
	if state.ai.conv != convA {
		t.Fatalf("shared mode on tab B conv = %d, want %d", state.ai.conv, convA)
	}

	// Open Settings and re-enable Follow terminal tabs: active workspace (wsB) inherits the shared chat.
	state.setActiveSection(sectionSettings)
	if !state.aiPut("ai.follow_tab", "on") {
		t.Fatalf("aiPut follow_tab on failed: %s", state.ai.cfg.notice)
	}
	state.activateWorkspace(wsB)
	if state.ai.conv != convA || state.ai.input.String() != "draft-A" {
		t.Fatalf("after re-enabling followTab from Settings: conv=%d draft=%q, want conv=%d draft=%q", state.ai.conv, state.ai.input.String(), convA, "draft-A")
	}
}

func TestAITabSessionAppLockCancelsRunsInAllTabs(t *testing.T) {
	startedA := make(chan struct{}, 1)
	startedB := make(chan struct{}, 1)
	canceledA := make(chan struct{}, 1)
	canceledB := make(chan struct{}, 1)

	model := &gatedTestModel{
		handler: func(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
			var prompt string
			for _, msg := range req.Messages {
				if msg.Role == llm.RoleUser {
					prompt = msg.Text
				}
			}
			out := make(chan llm.Event)
			go func() {
				defer close(out)
				if strings.Contains(prompt, "run-A") {
					startedA <- struct{}{}
					<-ctx.Done()
					canceledA <- struct{}{}
					return
				}
				startedB <- struct{}{}
				<-ctx.Done()
				canceledB <- struct{}{}
			}()
			return out, nil
		},
	}

	state, _ := panelState(t, model)
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 209, "prod-b", "10.0.0.2")

	// Start run on tab A, then switch to tab B and start run on tab B.
	state.activateWorkspace(wsA)
	state.ai.input.Insert("run-A")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}
	<-startedA

	state.activateWorkspace(wsB)
	state.ai.input.Insert("run-B")
	if !state.aiSend() {
		t.Fatalf("tab B send failed: %s", state.ai.notice)
	}
	<-startedB

	// Lock the application: both tab B (active) and tab A (background) must be cancelled.
	state.sealProfile()
	select {
	case <-canceledA:
	case <-time.After(5 * time.Second):
		t.Fatal("background tab A run was not cancelled on app lock")
	}
	select {
	case <-canceledB:
	case <-time.After(5 * time.Second):
		t.Fatal("active tab B run was not cancelled on app lock")
	}
	pumpWindow(t, state, func() bool { return !state.aiAnyRunActive() })
}

func TestAITabSessionBackgroundSettingsApprovalRoutesToOriginTab(t *testing.T) {
	release := make(chan struct{})
	var calls int
	model := &gatedTestModel{
		handler: func(ctx context.Context, _ llm.Request) (<-chan llm.Event, error) {
			calls++
			out := make(chan llm.Event, 2)
			if calls == 1 {
				go func() {
					defer close(out)
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
					out <- llm.Event{
						Kind: llm.EventToolCall,
						ToolCall: &llm.ToolCall{
							ID:        "settings-1",
							Name:      "settings_set",
							Arguments: `{"id":"ai_redact","value":false,"expected_current":true}`,
						},
					}
					out <- llm.Event{Kind: llm.EventDone}
				}()
				return out, nil
			}
			out <- llm.Event{Kind: llm.EventText, Text: "done"}
			out <- llm.Event{Kind: llm.EventDone}
			close(out)
			return out, nil
		},
	}

	state, _ := panelState(t, model)
	withModel(t, state)
	state.setAIMode(agent.ModeAgent)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 210, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	state.ai.input.Insert("disable redact")
	if !state.aiSend() {
		t.Fatalf("tab A send failed: %s", state.ai.notice)
	}
	state.activateWorkspace(wsB)
	close(release)

	deadline := time.Now().Add(10 * time.Second)
	for {
		state.Wake()
		if slot := state.ai.slots[wsA]; slot != nil && len(slot.approvals) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for background settings_set approval on tab A")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if len(state.ai.approvals) != 0 {
		t.Fatalf("tab B unexpectedly received settings_set approval (%d)", len(state.ai.approvals))
	}
	state.activateWorkspace(wsA)
	if len(state.ai.approvals) != 1 {
		t.Fatalf("tab A approvals = %d, want 1", len(state.ai.approvals))
	}
	state.aiAnswerApproval(false)
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
}

func TestAITabSessionRouteCountdownPausesWhenParkedInBackground(t *testing.T) {
	state, a, b := routeTestWindow(t)
	wsA := state.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, state, 211, "prod-b", "10.0.0.2")

	state.activateWorkspace(wsA)
	r := &state.ai.routes
	r.Policy.Delay = 1
	q := &routePrompt{kind: "time", source: a, target: b}
	r.pending = q
	state.routeStartCountdown(q)
	if q.remaining != 1 {
		t.Fatalf("countdown remaining = %d, want 1", q.remaining)
	}

	// Switch to tab B while the countdown is active on tab A.
	state.activateWorkspace(wsB)
	deadline := time.Now().Add(5 * time.Second)
	for q.remaining > 0 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if q.remaining != 0 {
		t.Fatalf("parked tab countdown remained stuck at %d", q.remaining)
	}
	if q.manualReason == "" {
		t.Fatal("expected parked tab countdown to record manualReason when paused")
	}
	state.activateWorkspace(wsA)
	if state.ai.routes.pending != q || state.routeCurrent() != a {
		t.Fatalf("expected paused prompt on tab A without auto-switching: pending=%v current=%v", state.ai.routes.pending, state.routeCurrent())
	}
}

func newGroupPanelWindow(t *testing.T, group *Group, storePath string, model llm.Provider) *State {
	t.Helper()
	world, options := newWorld(t)
	options.Group = group
	options.Invalidate = func() {}
	options.AIStorePath = storePath
	if model != nil {
		options.AIProvider = func(store.Provider) llm.Provider { return model }
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	state.Paint(&gfx.Canvas{}, panelWide)
	return state
}

func TestAITabSessionMoveToAnotherWindowPreservesDraftAttachmentsAndTarget(t *testing.T) {
	group := NewGroup()
	storePath := filepath.Join(t.TempDir(), "ai.db")
	src := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-A"})
	dst := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-dst"})
	withModel(t, src)
	withModel(t, dst)

	wsA := src.deck.ActiveWorkspace()
	wsB, _ := addSecondTabSession(t, src, 301, "src-b", "10.0.0.2")
	wsC := dst.deck.ActiveWorkspace()

	// Seed peer window's existing tab C with its own draft.
	dst.activateWorkspace(wsC)
	dst.ai.input.Insert("peer-draft")

	// Seed source tab B with its own draft.
	src.activateWorkspace(wsB)
	src.ai.input.Insert("src-b-draft")

	// On source tab A, open the AI panel, send a message (locking target), leave an unsent draft and attachment.
	src.activateWorkspace(wsA)
	src.setAIPanelOpen(true)
	src.ai.input.Insert("first on A")
	if !src.aiSend() {
		t.Fatalf("tab A send failed: %s", src.ai.notice)
	}
	pumpWindow(t, src, func() bool { return src.ai.run == nil })
	convA := src.ai.conv
	oldSessionA := src.activeSessionID

	src.ai.input.Insert("unsent-draft-A")
	attachPath := filepath.Join(t.TempDir(), "debug.log")
	if err := os.WriteFile(attachPath, []byte("error: disk full"), 0o600); err != nil {
		t.Fatal(err)
	}
	src.aiAttachPaths([]string{attachPath})
	pumpWindow(t, src, func() bool { return src.ai.attaching == 0 })
	if len(src.ai.attachments) != 1 {
		t.Fatalf("tab A attachments before move = %d, want 1", len(src.ai.attachments))
	}

	// Drag tab A from src to dst.
	src.moveTabOut(tabDrag{
		workspace: wsA,
		outside:   true,
		peer:      dst,
		drop:      tabDrop{kind: dropReorder, boundary: len(dst.workspaceTabs)},
	})

	// Destination window must show the moved tab's draft, attachment, conversation, panel visibility, and remapped target.
	if got := dst.ai.input.String(); got != "unsent-draft-A" {
		t.Fatalf("dst draft = %q, want %q", got, "unsent-draft-A")
	}
	if len(dst.ai.attachments) != 1 || dst.ai.attachments[0].path != attachPath {
		t.Fatalf("dst attachments = %+v, want [%s]", dst.ai.attachments, attachPath)
	}
	if dst.ai.conv != convA {
		t.Fatalf("dst conv = %d, want %d", dst.ai.conv, convA)
	}
	if !dst.aiPanelVisible() {
		t.Fatal("dst AI panel visibility was not preserved on moved tab")
	}
	wantTarget := sessionHandle(dst.activeSessionID)
	if got := dst.aiTarget().ID; got != wantTarget {
		t.Fatalf("dst remapped target = %q, want %q (old was %q)", got, wantTarget, sessionHandle(oldSessionA))
	}

	// Destination's original tab C must keep its own draft untouched.
	dst.activateWorkspace(wsC)
	if got := dst.ai.input.String(); got != "peer-draft" {
		t.Fatalf("dst tab C draft = %q, want %q", got, "peer-draft")
	}

	// Source window must switch cleanly to tab B and keep tab B's draft without retaining tab A's state.
	if got := src.ai.input.String(); got != "src-b-draft" {
		t.Fatalf("src remaining tab B draft = %q, want %q", got, "src-b-draft")
	}
	if _, leaked := src.ai.slots[wsA]; leaked {
		t.Fatal("src retained detached tab A slot")
	}
}

func TestAITabSessionTearOffAndRollbackPreserveDraftAndAttachments(t *testing.T) {
	t.Run("tear off into new window", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		src := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		withModel(t, src)

		wsA := src.deck.ActiveWorkspace()
		_, _ = addSecondTabSession(t, src, 302, "src-b", "10.0.0.2")
		src.activateWorkspace(wsA)
		src.setAIPanelOpen(true)
		src.ai.input.Insert("tear-off-draft")
		attachPath := filepath.Join(t.TempDir(), "tearoff.txt")
		if err := os.WriteFile(attachPath, []byte("tear-off content"), 0o600); err != nil {
			t.Fatal(err)
		}
		src.aiAttachPaths([]string{attachPath})
		pumpWindow(t, src, func() bool { return src.ai.attaching == 0 })

		var torn *State
		src.options.TearOff = func(_ gfx.Point, attach func(*State)) error {
			_, opts := newWorld(t)
			opts.Group = group
			opts.Invalidate = func() {}
			opts.AIStorePath = storePath
			torn = newTestState(t, opts)
			t.Cleanup(torn.Close)
			attach(torn)
			return nil
		}

		src.tearOffTab(wsA, gfx.Point{X: 100, Y: 100})
		if torn == nil {
			t.Fatal("tear-off window was not created")
		}
		if got := torn.ai.input.String(); got != "tear-off-draft" {
			t.Fatalf("torn window draft = %q, want %q", got, "tear-off-draft")
		}
		if len(torn.ai.attachments) != 1 || torn.ai.attachments[0].path != attachPath {
			t.Fatalf("torn window attachments = %+v, want [%s]", torn.ai.attachments, attachPath)
		}
		if !torn.aiPanelVisible() {
			t.Fatal("torn window did not preserve AI panel visibility")
		}
	})

	t.Run("rollback when tear off fails", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		src := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		withModel(t, src)

		wsA := src.deck.ActiveWorkspace()
		src.activateWorkspace(wsA)
		src.setAIPanelOpen(true)
		src.ai.input.Insert("question before failed tear-off")
		if !src.aiSend() {
			t.Fatalf("send failed: %s", src.ai.notice)
		}
		pumpWindow(t, src, func() bool { return src.ai.run == nil })
		convA := src.ai.conv

		src.ai.input.Insert("rollback-draft")
		attachPath := filepath.Join(t.TempDir(), "rollback.txt")
		if err := os.WriteFile(attachPath, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
		src.aiAttachPaths([]string{attachPath})
		pumpWindow(t, src, func() bool { return src.ai.attaching == 0 })

		src.options.TearOff = func(gfx.Point, func(*State)) error {
			return errors.New("window creation failed")
		}

		src.tearOffTab(wsA, gfx.Point{X: 100, Y: 100})
		if got := src.ai.input.String(); got != "rollback-draft" {
			t.Fatalf("rolled-back draft = %q, want %q", got, "rollback-draft")
		}
		if len(src.ai.attachments) != 1 || src.ai.attachments[0].path != attachPath {
			t.Fatalf("rolled-back attachments = %+v, want [%s]", src.ai.attachments, attachPath)
		}
		if src.ai.conv != convA {
			t.Fatalf("rolled-back conv = %d, want %d", src.ai.conv, convA)
		}
		if !src.aiPanelVisible() {
			t.Fatal("rolled-back tab lost AI panel visibility")
		}
		if got := src.aiTarget().ID; got != sessionHandle(src.activeSessionID) {
			t.Fatalf("rolled-back target = %q, want %q", got, sessionHandle(src.activeSessionID))
		}
	})

	t.Run("rollback when peer attach fails", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		src := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		peer := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		withModel(t, src)
		withModel(t, peer)

		// Force peer dropDock to fail inside deck.Dock with an invalid target pane.
		wsA := src.deck.ActiveWorkspace()
		wsB, _ := addSecondTabSession(t, src, 303, "src-b", "10.0.0.2")
		src.activateWorkspace(wsB)
		src.ai.input.Insert("tab-b-draft")

		src.activateWorkspace(wsA)
		src.ai.input.Insert("peer-rollback-draft")
		attachPath := filepath.Join(t.TempDir(), "peer-rollback.txt")
		if err := os.WriteFile(attachPath, []byte("peer rollback"), 0o600); err != nil {
			t.Fatal(err)
		}
		src.aiAttachPaths([]string{attachPath})
		pumpWindow(t, src, func() bool { return src.ai.attaching == 0 })

		src.moveTabOut(tabDrag{
			workspace: wsA,
			outside:   true,
			peer:      peer,
			drop:      tabDrop{kind: dropDock, pane: layoutcore.PaneID(999999), edge: dockRight},
		})
		if got := len(peer.deck.Workspaces(nil)); got != 1 {
			t.Fatalf("peer workspaces after failed dock = %d, want 1", got)
		}

		if got := src.ai.input.String(); got != "peer-rollback-draft" {
			t.Fatalf("peer-rollback draft = %q, want %q", got, "peer-rollback-draft")
		}
		if len(src.ai.attachments) != 1 || src.ai.attachments[0].path != attachPath {
			t.Fatalf("peer-rollback attachments = %+v, want [%s]", src.ai.attachments, attachPath)
		}
		src.activateWorkspace(wsB)
		if got := src.ai.input.String(); got != "tab-b-draft" {
			t.Fatalf("tab B draft after peer rollback = %q, want %q", got, "tab-b-draft")
		}
	})
}

func TestAITabSessionBusyRunBlocksTabMove(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	model := &gatedTestModel{
		handler: func(ctx context.Context, _ llm.Request) (<-chan llm.Event, error) {
			out := make(chan llm.Event, 2)
			started <- struct{}{}
			go func() {
				defer close(out)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
				out <- llm.Event{Kind: llm.EventText, Text: "done"}
				out <- llm.Event{Kind: llm.EventDone}
			}()
			return out, nil
		},
	}
	state, _ := panelState(t, model)
	withModel(t, state)
	wsA := state.deck.ActiveWorkspace()
	state.activateWorkspace(wsA)
	state.ai.input.Insert("busy task")
	if !state.aiSend() {
		t.Fatalf("send failed: %s", state.ai.notice)
	}
	<-started

	if payload, ok := state.detachWorkspace(wsA); ok || payload != nil {
		t.Fatal("detachWorkspace should refuse a tab with an active AI run")
	}
	if state.status != state.messages.Tools.TabMoveBusy {
		t.Fatalf("status = %q, want %q", state.status, state.messages.Tools.TabMoveBusy)
	}
	close(release)
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
}

func TestAITabSessionDockStopsBeforeDiscardingDraftsAndAttachments(t *testing.T) {
	t.Run("same-window dock stops with two non-empty drafts and attachments", func(t *testing.T) {
		state, _ := panelState(t, quietModel{answer: "reply-A"})
		withModel(t, state)
		wsA := state.deck.ActiveWorkspace()
		wsB, _ := addSecondTabSession(t, state, 310, "prod-b", "10.0.0.2")

		// Seed tab B with an unsent draft and attachment.
		state.activateWorkspace(wsB)
		state.ai.input.Insert("draft-src")
		srcAttach := filepath.Join(t.TempDir(), "src.log")
		if err := os.WriteFile(srcAttach, []byte("source attachment"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.aiAttachPaths([]string{srcAttach})
		pumpWindow(t, state, func() bool { return state.ai.attaching == 0 })

		// Seed tab A with a conversation, unsent draft, and attachment.
		state.activateWorkspace(wsA)
		state.ai.input.Insert("conversation on A")
		if !state.aiSend() {
			t.Fatalf("tab A send failed: %s", state.ai.notice)
		}
		pumpWindow(t, state, func() bool { return state.ai.run == nil })
		convA := state.ai.conv
		state.ai.input.Insert("draft-dst")
		dstAttach := filepath.Join(t.TempDir(), "dst.log")
		if err := os.WriteFile(dstAttach, []byte("dest attachment"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.aiAttachPaths([]string{dstAttach})
		pumpWindow(t, state, func() bool { return state.ai.attaching == 0 })

		paneA := state.deck.Panes(wsA, nil)[0].ID
		if state.dockWorkspace(wsB, paneA, dockRight) {
			t.Fatal("same-window dock should stop when both tabs have non-empty AI drafts/conversations")
		}
		if state.status == "" {
			t.Fatal("expected status message explaining why dock was stopped")
		}
		if got := len(state.deck.Workspaces(nil)); got != 2 {
			t.Fatalf("workspaces = %d, want 2", got)
		}
		if got := len(state.deck.Panes(wsA, nil)); got != 1 {
			t.Fatalf("wsA panes = %d, want 1", got)
		}
		if state.ai.conv != convA || state.ai.input.String() != "draft-dst" {
			t.Fatalf("wsA state after blocked dock: conv=%d draft=%q, want conv=%d draft=%q", state.ai.conv, state.ai.input.String(), convA, "draft-dst")
		}
		if len(state.ai.attachments) != 1 || state.ai.attachments[0].path != dstAttach {
			t.Fatalf("wsA attachments = %+v, want [%s]", state.ai.attachments, dstAttach)
		}

		state.activateWorkspace(wsB)
		if got := state.ai.input.String(); got != "draft-src" {
			t.Fatalf("wsB draft after blocked dock = %q, want %q", got, "draft-src")
		}
		if len(state.ai.attachments) != 1 || state.ai.attachments[0].path != srcAttach {
			t.Fatalf("wsB attachments = %+v, want [%s]", state.ai.attachments, srcAttach)
		}
	})

	t.Run("cross-window dock stops and rolls back with two non-empty drafts and attachments", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		src := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-src"})
		dst := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-dst"})
		withModel(t, src)
		withModel(t, dst)

		wsA := src.deck.ActiveWorkspace()
		_, _ = addSecondTabSession(t, src, 311, "src-b", "10.0.0.2")
		wsC := dst.deck.ActiveWorkspace()

		// Seed destination tab C with a conversation, draft, and attachment.
		dst.activateWorkspace(wsC)
		dst.ai.input.Insert("existing chat on C")
		if !dst.aiSend() {
			t.Fatalf("dst send failed: %s", dst.ai.notice)
		}
		pumpWindow(t, dst, func() bool { return dst.ai.run == nil })
		convC := dst.ai.conv
		dst.ai.input.Insert("draft-dst")
		dstAttach := filepath.Join(t.TempDir(), "dst-cross.log")
		if err := os.WriteFile(dstAttach, []byte("dst cross"), 0o600); err != nil {
			t.Fatal(err)
		}
		dst.aiAttachPaths([]string{dstAttach})
		pumpWindow(t, dst, func() bool { return dst.ai.attaching == 0 })

		// Seed source tab A with a draft and attachment.
		src.activateWorkspace(wsA)
		src.ai.input.Insert("draft-src")
		srcAttach := filepath.Join(t.TempDir(), "src-cross.log")
		if err := os.WriteFile(srcAttach, []byte("src cross"), 0o600); err != nil {
			t.Fatal(err)
		}
		src.aiAttachPaths([]string{srcAttach})
		pumpWindow(t, src, func() bool { return src.ai.attaching == 0 })

		paneC := dst.deck.Panes(wsC, nil)[0].ID
		src.moveTabOut(tabDrag{
			workspace: wsA,
			outside:   true,
			peer:      dst,
			drop:      tabDrop{kind: dropDock, pane: paneC, edge: dockRight},
		})

		// Destination must remain undocked with its conversation, draft, and attachment intact.
		if got := len(dst.deck.Workspaces(nil)); got != 1 {
			t.Fatalf("dst workspaces = %d, want 1", got)
		}
		if got := len(dst.deck.Panes(wsC, nil)); got != 1 {
			t.Fatalf("dst panes = %d, want 1", got)
		}
		if dst.ai.conv != convC || dst.ai.input.String() != "draft-dst" {
			t.Fatalf("dst state = (conv=%d, draft=%q), want (conv=%d, draft=%q)", dst.ai.conv, dst.ai.input.String(), convC, "draft-dst")
		}
		if len(dst.ai.attachments) != 1 || dst.ai.attachments[0].path != dstAttach {
			t.Fatalf("dst attachments = %+v, want [%s]", dst.ai.attachments, dstAttach)
		}

		// Source must roll back tab A with its draft and attachment intact.
		if got := len(src.deck.Workspaces(nil)); got != 2 {
			t.Fatalf("src workspaces after rollback = %d, want 2", got)
		}
		if got := src.ai.input.String(); got != "draft-src" {
			t.Fatalf("src rolled-back draft = %q, want %q", got, "draft-src")
		}
		if len(src.ai.attachments) != 1 || src.ai.attachments[0].path != srcAttach {
			t.Fatalf("src rolled-back attachments = %+v, want [%s]", src.ai.attachments, srcAttach)
		}
		if src.status == "" {
			t.Fatal("expected source status explaining why cross-window dock rolled back")
		}
	})

	t.Run("cross-window dock stops when destination has conversation and source has draft", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		src := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-src"})
		dst := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-dst"})
		withModel(t, src)
		withModel(t, dst)

		wsA := src.deck.ActiveWorkspace()
		wsC := dst.deck.ActiveWorkspace()

		// Destination has a conversation only (no unsent draft).
		dst.activateWorkspace(wsC)
		dst.ai.input.Insert("dst conversation")
		if !dst.aiSend() {
			t.Fatalf("dst send failed: %s", dst.ai.notice)
		}
		pumpWindow(t, dst, func() bool { return dst.ai.run == nil })
		convC := dst.ai.conv

		// Source has an unsent draft and attachment only (no conversation).
		src.activateWorkspace(wsA)
		src.ai.input.Insert("only-src-draft")
		srcAttach := filepath.Join(t.TempDir(), "only-src.log")
		if err := os.WriteFile(srcAttach, []byte("keep source"), 0o600); err != nil {
			t.Fatal(err)
		}
		src.aiAttachPaths([]string{srcAttach})
		pumpWindow(t, src, func() bool { return src.ai.attaching == 0 })

		paneC := dst.deck.Panes(wsC, nil)[0].ID
		src.moveTabOut(tabDrag{
			workspace: wsA,
			outside:   true,
			peer:      dst,
			drop:      tabDrop{kind: dropDock, pane: paneC, edge: dockRight},
		})

		if got := len(dst.deck.Panes(wsC, nil)); got != 1 {
			t.Fatalf("dst panes = %d, want 1", got)
		}
		if dst.ai.conv != convC {
			t.Fatalf("dst conv = %d, want %d", dst.ai.conv, convC)
		}
		if got := src.ai.input.String(); got != "only-src-draft" {
			t.Fatalf("src draft after rollback = %q, want %q", got, "only-src-draft")
		}
		if len(src.ai.attachments) != 1 || src.ai.attachments[0].path != srcAttach {
			t.Fatalf("src attachments after rollback = %+v, want [%s]", src.ai.attachments, srcAttach)
		}
	})

	t.Run("same-window dock into empty destination adopts source draft and attachments", func(t *testing.T) {
		state, _ := panelState(t, quietModel{answer: "ok"})
		withModel(t, state)
		wsA := state.deck.ActiveWorkspace()
		wsB, _ := addSecondTabSession(t, state, 312, "prod-b", "10.0.0.2")

		state.activateWorkspace(wsB)
		state.ai.input.Insert("adopt-me")
		attachPath := filepath.Join(t.TempDir(), "adopt.log")
		if err := os.WriteFile(attachPath, []byte("adopt content"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.aiAttachPaths([]string{attachPath})
		pumpWindow(t, state, func() bool { return state.ai.attaching == 0 })

		state.activateWorkspace(wsA)
		state.ai.panel.history = true // non-substantive UI state only; no draft or conversation
		paneA := state.deck.Panes(wsA, nil)[0].ID
		if !state.dockWorkspace(wsB, paneA, dockRight) {
			t.Fatalf("dock into destination without draft/conversation failed: %s", state.status)
		}
		if got := len(state.deck.Panes(wsA, nil)); got != 2 {
			t.Fatalf("wsA panes = %d, want 2", got)
		}
		if got := state.ai.input.String(); got != "adopt-me" {
			t.Fatalf("adopted draft = %q, want %q", got, "adopt-me")
		}
		if len(state.ai.attachments) != 1 || state.ai.attachments[0].path != attachPath {
			t.Fatalf("adopted attachments = %+v, want [%s]", state.ai.attachments, attachPath)
		}
	})
}

func TestAITabSessionBackgroundHistoryWriteRoutesToOriginTab(t *testing.T) {
	_, opts := newWorld(t)
	posted := make(chan func(), 32)
	opts.Post = func(fn func()) { posted <- fn }
	state := newTestState(t, opts)
	t.Cleanup(state.Close)
	if _, err := state.aiStore(); err != nil {
		t.Fatal(err)
	}
	wsA, _, err := state.deck.Create("tab-a")
	if err != nil {
		t.Fatal(err)
	}
	wsB, _, err := state.deck.Create("tab-b")
	if err != nil {
		t.Fatal(err)
	}
	state.setActiveSection(sectionTerminal)
	state.activateWorkspace(wsA)
	state.ai.settings.keepHistory = true
	state.ai.historyStored = make([]int64, 2)
	state.aiPersist(&aiRun{}, []llm.Message{{Role: llm.RoleUser, Text: "from-a"}, {Role: llm.RoleAssistant, Text: "reply-a"}}, 0)
	if state.ai.historyWrite == nil {
		t.Fatal("expected async historyWrite on tab A")
	}

	// Switch to tab B before the background SQLite transaction settles.
	state.activateWorkspace(wsB)
	if state.ai.historyWrite != nil || state.ai.conv != 0 {
		t.Fatalf("tab B leaked tab A historyWrite=%v conv=%d", state.ai.historyWrite != nil, state.ai.conv)
	}

	select {
	case fn := <-posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for historyWrite completion callback")
	}

	// Tab B must remain completely clean.
	if state.ai.conv != 0 || len(state.ai.historyStored) != 0 {
		t.Fatalf("tab B corrupted by tab A historyWrite: conv=%d stored=%v", state.ai.conv, state.ai.historyStored)
	}
	// Switching back to tab A must show the persisted conversation ID and message IDs.
	state.activateWorkspace(wsA)
	if state.ai.historyWrite != nil {
		t.Fatal("tab A historyWrite did not settle")
	}
	if state.ai.conv == 0 {
		t.Fatal("tab A did not record persisted conversation ID")
	}
	if len(state.ai.historyStored) != 2 || state.ai.historyStored[0] == 0 || state.ai.historyStored[1] == 0 {
		t.Fatalf("tab A historyStored = %v, want two non-zero IDs", state.ai.historyStored)
	}
}

func TestAITabSessionCrossWindowOwnershipAndStaleSnapshotMove(t *testing.T) {
	t.Run("cross-window open coordinates sole owner and blocks while editing", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		winA := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-A"})
		winB := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-B"})
		withModel(t, winA)
		withModel(t, winB)

		winA.ai.input.Insert("turn 1 from A")
		if !winA.aiSend() {
			t.Fatalf("winA send failed: %s", winA.ai.notice)
		}
		pumpWindow(t, winA, func() bool { return winA.ai.run == nil })
		winA.settleAllAIHistory()
		convID := winA.ai.conv
		if convID == 0 {
			t.Fatal("expected saved conversation ID in winA")
		}

		// Enter edit mode on winA and modify the question.
		userRow := slices.IndexFunc(winA.ai.items, func(it aiItem) bool { return it.kind == aiUser })
		if userRow < 0 || !winA.aiEditMessage(userRow) {
			t.Fatalf("expected winA message to be editable")
		}
		winA.ai.input.Insert(" modified")

		// winB must be blocked while winA is editing.
		winB.aiOpenConversation(convID)
		if winB.ai.conv == convID {
			t.Fatal("winB should not take over conversation while winA is editing")
		}
		if winB.ai.notice == "" {
			t.Fatal("expected notice on winB when blocked by edit in winA")
		}
		if got := winA.ai.input.String(); got != "turn 1 from A modified" || winA.ai.panel.editRow == 0 {
			t.Fatalf("winA edit disturbed: editRow=%d input=%q", winA.ai.panel.editRow, got)
		}

		// Once winA cancels editing, winB takes sole live ownership and winA releases convID.
		if !winA.aiCancelEdit() {
			t.Fatal("expected winA aiCancelEdit to succeed")
		}
		winB.aiOpenConversation(convID)
		if winB.ai.conv != convID {
			t.Fatalf("winB conv = %d, want %d", winB.ai.conv, convID)
		}
		if winA.ai.conv != 0 || len(winA.ai.items) != 0 {
			t.Fatalf("winA retained stale ownership after winB opened conv %d: conv=%d items=%d", convID, winA.ai.conv, len(winA.ai.items))
		}

		// Append turn 2 on winB; DB has all 4 messages.
		winB.ai.input.Insert("turn 2 from B")
		if !winB.aiSend() {
			t.Fatalf("winB send failed: %s", winB.ai.notice)
		}
		pumpWindow(t, winB, func() bool { return winB.ai.run == nil })
		winB.settleAllAIHistory()
		db, err := winB.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := db.Messages(convID)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 4 {
			t.Fatalf("persisted messages = %d, want 4", len(msgs))
		}
	})

	t.Run("moving older snapshot into window with newer history preserves newer turns", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		// Create winA before joining group so winA and winB can hold an older
		// snapshot (2 messages) vs a newer conversation (4 messages) for the
		// same store, then join both windows into the same group for the move.
		winA := newGroupPanelWindow(t, nil, storePath, quietModel{answer: "reply-1"})
		winB := newGroupPanelWindow(t, group, storePath, quietModel{answer: "reply-2"})
		withModel(t, winA)
		withModel(t, winB)

		wsA := winA.deck.ActiveWorkspace()
		_, _ = addSecondTabSession(t, winA, 320, "src-b", "10.0.0.2")
		wsB := winB.deck.ActiveWorkspace()

		// Turn 1 created on winA (2 messages persisted).
		winA.activateWorkspace(wsA)
		winA.ai.input.Insert("turn 1")
		if !winA.aiSend() {
			t.Fatalf("winA send failed: %s", winA.ai.notice)
		}
		pumpWindow(t, winA, func() bool { return winA.ai.run == nil })
		winA.settleAllAIHistory()
		convID := winA.ai.conv
		if convID == 0 {
			t.Fatal("expected saved convID")
		}

		// winB opens convID and appends turn 2 (4 messages persisted).
		winB.activateWorkspace(wsB)
		winB.aiOpenConversation(convID)
		if winB.ai.conv != convID {
			t.Fatalf("winB conv = %d, want %d", winB.ai.conv, convID)
		}
		winB.ai.input.Insert("turn 2 newer")
		if !winB.aiSend() {
			t.Fatalf("winB send failed: %s", winB.ai.notice)
		}
		pumpWindow(t, winB, func() bool { return winB.ai.run == nil })
		winB.settleAllAIHistory()
		if len(winB.ai.history) != 4 {
			t.Fatalf("winB history len = %d, want 4", len(winB.ai.history))
		}

		// Now winA joins the shared group while still holding the older 2-message
		// snapshot plus an unsent draft and attachment, and moves wsA into winB.
		winA.options.Group = group
		group.join(winA)
		t.Cleanup(func() { group.leave(winA) })

		winA.ai.input.Insert("unsent-from-stale-tab")
		attachPath := filepath.Join(t.TempDir(), "stale-move.txt")
		if err := os.WriteFile(attachPath, []byte("keep draft"), 0o600); err != nil {
			t.Fatal(err)
		}
		winA.aiAttachPaths([]string{attachPath})
		pumpWindow(t, winA, func() bool { return winA.ai.attaching == 0 })

		winA.moveTabOut(tabDrag{
			workspace: wsA,
			outside:   true,
			peer:      winB,
			drop:      tabDrop{kind: dropReorder, boundary: len(winB.workspaceTabs)},
		})

		// Moved tab in winB must NOT hold the stale snapshot (cannot truncate
		// newer turns), while preserving its unsent draft and attachment.
		if winB.ai.conv != 0 || len(winB.ai.items) != 0 || winB.ai.panel.editRow != 0 {
			t.Fatalf("moved tab kept stale conversation snapshot: conv=%d items=%d editRow=%d", winB.ai.conv, len(winB.ai.items), winB.ai.panel.editRow)
		}
		if got := winB.ai.input.String(); got != "unsent-from-stale-tab" {
			t.Fatalf("moved tab draft = %q, want %q", got, "unsent-from-stale-tab")
		}
		if len(winB.ai.attachments) != 1 || winB.ai.attachments[0].path != attachPath {
			t.Fatalf("moved tab attachments = %+v, want [%s]", winB.ai.attachments, attachPath)
		}

		// winB's original tab wsB must STILL own convID with all 4 newer messages intact.
		winB.activateWorkspace(wsB)
		if winB.ai.conv != convID || len(winB.ai.history) != 4 {
			t.Fatalf("winB original tab lost newer history: conv=%d history=%d, want conv=%d history=4", winB.ai.conv, len(winB.ai.history), convID)
		}
		db, err := winB.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := db.Messages(convID)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 4 {
			t.Fatalf("persisted messages after stale move = %d, want 4", len(msgs))
		}
	})
}

func TestAITabSessionCannotDeleteBusyConversationInAnotherTabOrWindow(t *testing.T) {
	t.Run("same-window other tab cannot delete running conversation", func(t *testing.T) {
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var calls int
		model := &gatedTestModel{
			handler: func(ctx context.Context, _ llm.Request) (<-chan llm.Event, error) {
				calls++
				out := make(chan llm.Event, 2)
				if calls == 1 {
					out <- llm.Event{Kind: llm.EventText, Text: "initial"}
					out <- llm.Event{Kind: llm.EventDone}
					close(out)
					return out, nil
				}
				started <- struct{}{}
				go func() {
					defer close(out)
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
					out <- llm.Event{Kind: llm.EventText, Text: "finished-after-delete-attempt"}
					out <- llm.Event{Kind: llm.EventDone}
				}()
				return out, nil
			},
		}

		state, _ := panelState(t, model)
		withModel(t, state)
		wsA := state.deck.ActiveWorkspace()
		wsB, _ := addSecondTabSession(t, state, 321, "prod-b", "10.0.0.2")

		// Create saved conversation on tab A, then start turn 2 and park tab A.
		state.activateWorkspace(wsA)
		state.ai.input.Insert("first turn")
		if !state.aiSend() {
			t.Fatalf("tab A first send failed: %s", state.ai.notice)
		}
		pumpWindow(t, state, func() bool { return state.ai.run == nil })
		state.settleAllAIHistory()
		convID := state.ai.conv
		if convID == 0 {
			t.Fatal("expected saved convID")
		}

		state.ai.input.Insert("second turn running")
		if !state.aiSend() {
			t.Fatalf("tab A second send failed: %s", state.ai.notice)
		}
		<-started

		// Switch to tab B and try to delete tab A's running conversation.
		state.activateWorkspace(wsB)
		state.aiPanelLoadHistory()
		idx := slices.IndexFunc(state.ai.conversations, func(c store.Conversation) bool { return c.ID == convID })
		if idx < 0 {
			t.Fatalf("conv %d not found in history list", convID)
		}
		state.aiPanelDeleteConversation(idx)
		if state.ai.notice == "" {
			t.Fatal("expected notice blocking deletion of running conversation in another tab")
		}

		db, err := state.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Conversation(convID); err != nil {
			t.Fatalf("running conversation %d was deleted from store: %v", convID, err)
		}

		// Finish tab A's run: it must persist cleanly without any save error.
		close(release)
		pumpWindow(t, state, func() bool { return !state.aiAnyRunActive() })
		state.settleAllAIHistory()

		state.activateWorkspace(wsA)
		if state.ai.notice != "" {
			t.Fatalf("tab A save produced unexpected notice after blocked delete: %q", state.ai.notice)
		}
		msgs, err := db.Messages(convID)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 4 {
			t.Fatalf("persisted messages after run finished = %d, want 4", len(msgs))
		}

		// Once tab A is idle, tab B can delete convID and tab A's parked slot is cleared.
		state.activateWorkspace(wsB)
		state.ai.notice = ""
		state.aiPanelLoadHistory()
		idx = slices.IndexFunc(state.ai.conversations, func(c store.Conversation) bool { return c.ID == convID })
		if idx < 0 {
			t.Fatalf("conv %d missing before idle delete", convID)
		}
		state.aiPanelDeleteConversation(idx)
		if state.ai.notice != "" {
			t.Fatalf("idle delete failed: %q", state.ai.notice)
		}
		if _, err := db.Conversation(convID); err == nil {
			t.Fatalf("expected conversation %d to be deleted once idle", convID)
		}
		state.activateWorkspace(wsA)
		if state.ai.conv != 0 || len(state.ai.items) != 0 {
			t.Fatalf("tab A kept deleted conv %d: conv=%d items=%d", convID, state.ai.conv, len(state.ai.items))
		}
	})

	t.Run("other window sharing store cannot delete running conversation", func(t *testing.T) {
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var calls int
		model := &gatedTestModel{
			handler: func(ctx context.Context, _ llm.Request) (<-chan llm.Event, error) {
				calls++
				out := make(chan llm.Event, 2)
				if calls == 1 {
					out <- llm.Event{Kind: llm.EventText, Text: "initial"}
					out <- llm.Event{Kind: llm.EventDone}
					close(out)
					return out, nil
				}
				started <- struct{}{}
				go func() {
					defer close(out)
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
					out <- llm.Event{Kind: llm.EventText, Text: "window-a-done"}
					out <- llm.Event{Kind: llm.EventDone}
				}()
				return out, nil
			},
		}

		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		winA := newGroupPanelWindow(t, group, storePath, model)
		winB := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		withModel(t, winA)
		withModel(t, winB)

		winA.ai.input.Insert("first turn")
		if !winA.aiSend() {
			t.Fatalf("winA first send failed: %s", winA.ai.notice)
		}
		pumpWindow(t, winA, func() bool { return winA.ai.run == nil })
		winA.settleAllAIHistory()
		convID := winA.ai.conv

		winA.ai.input.Insert("second turn running")
		if !winA.aiSend() {
			t.Fatalf("winA second send failed: %s", winA.ai.notice)
		}
		<-started

		winB.aiPanelLoadHistory()
		idx := slices.IndexFunc(winB.ai.conversations, func(c store.Conversation) bool { return c.ID == convID })
		if idx < 0 {
			t.Fatalf("conv %d not found in winB history", convID)
		}
		winB.aiPanelDeleteConversation(idx)
		if winB.ai.notice == "" {
			t.Fatal("expected notice blocking deletion of conversation running in winA")
		}

		close(release)
		pumpWindow(t, winA, func() bool { return !winA.aiAnyRunActive() })
		winA.settleAllAIHistory()
		if winA.ai.notice != "" {
			t.Fatalf("winA save failed after blocked cross-window delete: %q", winA.ai.notice)
		}
		db, err := winA.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := db.Messages(convID)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 4 {
			t.Fatalf("persisted messages = %d, want 4", len(msgs))
		}
	})
}

func TestAITabSessionClearHistoryPreservesOtherWindowDraftAndBlocksPendingEditsOrReads(t *testing.T) {
	t.Run("detaches only saved history and preserves unrelated draft and attachment in second window", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		winA := newGroupPanelWindow(t, group, storePath, quietModel{answer: "saved-reply"})
		winB := newGroupPanelWindow(t, group, storePath, quietModel{answer: "saved-reply-b"})
		withModel(t, winA)
		withModel(t, winB)

		// Window A has a saved conversation.
		winA.ai.input.Insert("saved in win A")
		if !winA.aiSend() {
			t.Fatalf("winA send failed: %s", winA.ai.notice)
		}
		pumpWindow(t, winA, func() bool { return winA.ai.run == nil })
		winA.settleAllAIHistory()
		if winA.ai.conv == 0 {
			t.Fatal("expected saved conv in winA")
		}

		// Window B tab 1 has NO saved conversation, only an unrelated unsent draft + attachment.
		wsB1 := winB.deck.ActiveWorkspace()
		wsB2, _ := addSecondTabSession(t, winB, 330, "winb-tab2", "10.0.0.2")

		// Window B tab 2 has a saved conversation PLUS an unsent follow-up draft + attachment.
		winB.activateWorkspace(wsB2)
		winB.ai.input.Insert("saved in win B tab 2")
		if !winB.aiSend() {
			t.Fatalf("winB tab 2 send failed: %s", winB.ai.notice)
		}
		pumpWindow(t, winB, func() bool { return winB.ai.run == nil })
		winB.settleAllAIHistory()
		if winB.ai.conv == 0 {
			t.Fatal("expected saved conv in winB tab 2")
		}
		winB.ai.input.Insert("follow-up draft in winB tab 2")
		attachB2 := filepath.Join(t.TempDir(), "followup.txt")
		if err := os.WriteFile(attachB2, []byte("keep follow-up attachment"), 0o600); err != nil {
			t.Fatal(err)
		}
		winB.aiAttachPaths([]string{attachB2})
		pumpWindow(t, winB, func() bool { return winB.ai.attaching == 0 })

		// Switch Window B back to tab 1 (no saved conversation) and prepare an unrelated draft + attachment.
		winB.activateWorkspace(wsB1)
		winB.ai.input.Insert("unrelated draft in win B")
		attachB1 := filepath.Join(t.TempDir(), "unrelated.txt")
		if err := os.WriteFile(attachB1, []byte("keep unrelated attachment"), 0o600); err != nil {
			t.Fatal(err)
		}
		winB.aiAttachPaths([]string{attachB1})
		pumpWindow(t, winB, func() bool { return winB.ai.attaching == 0 })
		if winB.ai.conv != 0 || len(winB.ai.attachments) != 1 {
			t.Fatalf("winB tab 1 setup failed: conv=%d attachments=%d", winB.ai.conv, len(winB.ai.attachments))
		}

		// Clear history from Window A.
		winA.aiClearHistory()
		if !winA.ai.cfg.clearedDone {
			t.Fatalf("expected clear history to succeed, notice=%q", winA.ai.cfg.notice)
		}
		if winA.ai.conv != 0 || len(winA.ai.items) != 0 {
			t.Fatalf("winA saved conversation was not detached: conv=%d items=%d", winA.ai.conv, len(winA.ai.items))
		}

		// Window B tab 1 (no saved conversation) must keep its unrelated draft and attachment intact.
		if got := winB.ai.input.String(); got != "unrelated draft in win B" {
			t.Fatalf("winB tab 1 draft = %q, want %q", got, "unrelated draft in win B")
		}
		if len(winB.ai.attachments) != 1 || winB.ai.attachments[0].path != attachB1 {
			t.Fatalf("winB tab 1 attachments = %+v, want [%s]", winB.ai.attachments, attachB1)
		}

		// Window B tab 2 must detach its deleted saved conversation while preserving its unsent draft and attachment.
		winB.activateWorkspace(wsB2)
		if winB.ai.conv != 0 || len(winB.ai.items) != 0 {
			t.Fatalf("winB tab 2 saved conversation was not detached: conv=%d items=%d", winB.ai.conv, len(winB.ai.items))
		}
		if got := winB.ai.input.String(); got != "follow-up draft in winB tab 2" {
			t.Fatalf("winB tab 2 draft = %q, want %q", got, "follow-up draft in winB tab 2")
		}
		if len(winB.ai.attachments) != 1 || winB.ai.attachments[0].path != attachB2 {
			t.Fatalf("winB tab 2 attachments = %+v, want [%s]", winB.ai.attachments, attachB2)
		}
	})

	t.Run("blocks clear history while another window has a pending edit or attachment read", func(t *testing.T) {
		group := NewGroup()
		storePath := filepath.Join(t.TempDir(), "ai.db")
		winA := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		winB := newGroupPanelWindow(t, group, storePath, quietModel{answer: "ok"})
		withModel(t, winA)
		withModel(t, winB)

		winB.ai.input.Insert("question to edit")
		if !winB.aiSend() {
			t.Fatalf("winB send failed: %s", winB.ai.notice)
		}
		pumpWindow(t, winB, func() bool { return winB.ai.run == nil })
		winB.settleAllAIHistory()
		convID := winB.ai.conv
		if convID == 0 {
			t.Fatal("expected saved conv in winB")
		}

		// 1. Pending edit in Window B blocks clear history in Window A.
		userRow := slices.IndexFunc(winB.ai.items, func(it aiItem) bool { return it.kind == aiUser })
		if userRow < 0 || !winB.aiEditMessage(userRow) {
			t.Fatal("expected winB message to be editable")
		}
		winB.ai.input.Insert(" (modified)")

		winA.aiClearHistory()
		if winA.ai.cfg.clearedDone || winA.ai.cfg.notice == "" {
			t.Fatalf("clear history should be blocked by pending edit in winB: clearedDone=%v notice=%q", winA.ai.cfg.clearedDone, winA.ai.cfg.notice)
		}
		if winB.ai.panel.editRow == 0 || winB.ai.input.String() != "question to edit (modified)" {
			t.Fatalf("winB pending edit disturbed: editRow=%d input=%q", winB.ai.panel.editRow, winB.ai.input.String())
		}
		db, err := winA.aiStore()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Conversation(convID); err != nil {
			t.Fatalf("saved conversation was deleted despite pending edit: %v", err)
		}

		// Cancel edit so we can test pending attachment read next.
		if !winB.aiCancelEdit() {
			t.Fatal("expected winB aiCancelEdit to succeed")
		}

		// 2. Pending attachment read in Window B blocks clear history in Window A.
		winA.ai.cfg.notice = ""
		winB.ai.attaching = 1
		winA.aiClearHistory()
		if winA.ai.cfg.clearedDone || winA.ai.cfg.notice != winA.messages.AISettings.ClearHistoryBusy {
			t.Fatalf("clear history should be blocked by pending attachment read: clearedDone=%v notice=%q", winA.ai.cfg.clearedDone, winA.ai.cfg.notice)
		}
		if _, err := db.Conversation(convID); err != nil {
			t.Fatalf("saved conversation was deleted despite pending attachment read: %v", err)
		}

		// Once the attachment read finishes, clearing history succeeds.
		winB.ai.attaching = 0
		winA.ai.cfg.notice = ""
		winA.aiClearHistory()
		if !winA.ai.cfg.clearedDone {
			t.Fatalf("expected clear history to succeed once idle, notice=%q", winA.ai.cfg.notice)
		}
		if _, err := db.Conversation(convID); err == nil {
			t.Fatal("expected conversation to be deleted once idle")
		}
		if winB.ai.conv != 0 || len(winB.ai.items) != 0 {
			t.Fatalf("winB saved conversation was not detached after clear: conv=%d items=%d", winB.ai.conv, len(winB.ai.items))
		}
	})
}
