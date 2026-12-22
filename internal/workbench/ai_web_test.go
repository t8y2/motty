package workbench

import (
	"strings"
	"testing"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

func TestAIWebToolLabelsAndDetails(t *testing.T) {
	for _, messages := range []i18n.AIPanelMessages{i18n.For(i18n.English).AIPanel, i18n.For(i18n.Chinese).AIPanel, i18n.For(i18n.TraditionalChinese).AIPanel} {
		if messages.ToolWebSearch == "" || messages.ToolWebFetch == "" || messages.WebApprovalReason == "" || messages.WebApprovalRequestNote == "" {
			t.Fatalf("missing localized web tool: %+v", messages)
		}
	}
	for _, call := range []struct{ name, args, want string }{
		{tools.NameWebSearch, `{"query":"Linux DNS"}`, "Linux DNS"},
		{tools.NameWebFetch, `{"url":"https://example.com/guide"}`, "https://example.com/guide"},
	} {
		item := &aiItem{call: llm.ToolCall{Name: call.name, Arguments: call.args}}
		if got := aiToolDetail(item); got != call.want || aiToolTitle(i18n.For(i18n.English).AIPanel, call.name) == call.name {
			t.Fatalf("%s: %s", call.name, got)
		}
		if aiToolIcon(call.name) == iconFile || !strings.Contains(call.args, call.want) {
			t.Fatalf("tool UI not wired: %s", call.name)
		}
	}
}

func TestAIWebApprovalPaintsLocalRequest(t *testing.T) {
	model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
		if index == 0 {
			return toolTurn(tools.NameWebSearch, `{"query":"Linux DNS"}`)
		}
		return textTurn("done")
	}}
	state, _ := assistantTestSession(t, model)
	state.setAIPanelVisibility(true)
	ask(state, "查资料", agent.ModeAgent)
	pumpUntil(t, state, "web approval", func() bool { return len(state.ai.approvals) > 0 })
	approval := state.ai.approvals[0]
	if approval.request.Tool != tools.NameWebSearch || approval.request.Summary != "search: Linux DNS" || approval.request.Session != "" {
		t.Fatalf("wrong local request: %+v", approval.request)
	}
	_, texts := paintAt(state, panelWide)
	if !hasText(texts, "Linux DNS") || !hasText(texts, "SSH") || len(approval.request.Assessment.Reasons) == 0 || !strings.Contains(approval.request.Assessment.Reasons[0], "SSH") {
		t.Fatalf("approval did not show the query and its privacy consequence: %v", texts)
	}
	state.aiAnswerApproval(false)
	pumpUntil(t, state, "declined web call", func() bool { return state.ai.run == nil })
	for _, item := range state.ai.items {
		if item.call.Name == tools.NameWebSearch && item.status == aiToolDenied && item.result != "" {
			return
		}
	}
	t.Fatalf("tool result missing: %+v", state.ai.items)
}

func TestAIWebConsentIsFreshForEachRequest(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return nil }})
	first := state.aiGate(gate.ModeAsk)
	second := state.aiGate(gate.ModeAsk)
	if first.Consent == nil || second.Consent == nil {
		t.Fatal("assistant gate has no consent store for web access")
	}
	if first.Consent == second.Consent {
		t.Fatal("consecutive requests share one web consent store")
	}
}
