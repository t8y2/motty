package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIReasoningEffortWireFormat(t *testing.T) {
	p := &openAI{}
	req := Request{
		Model: "o3-mini",
		Messages: []Message{
			{Role: RoleUser, Text: "hello"},
		},
		ReasoningEffort: "high",
	}
	body, err := p.buildBody(req)
	if err != nil {
		t.Fatalf("buildBody failed: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if raw["reasoning_effort"] != "high" {
		t.Errorf("expected reasoning_effort='high', got %v", raw["reasoning_effort"])
	}
}

func TestResponsesReasoningWireFormat(t *testing.T) {
	p := &openAIResponses{}
	req := Request{
		Model: "o3-mini",
		Messages: []Message{
			{Role: RoleUser, Text: "hello"},
		},
		ReasoningEffort: "low",
	}
	body, err := p.buildBody(req)
	if err != nil {
		t.Fatalf("buildBody failed: %v", err)
	}
	var raw struct {
		Reasoning *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if raw.Reasoning == nil || raw.Reasoning.Effort != "low" {
		t.Errorf("expected reasoning.effort='low', got %+v", raw.Reasoning)
	}
}

func TestAnthropicThinkingWireFormat(t *testing.T) {
	p := &anthropic{}
	req := Request{
		Model: "claude-3-7-sonnet-20250219",
		Messages: []Message{
			{Role: RoleUser, Text: "hello"},
		},
		ReasoningEffort: "medium",
	}
	body, err := p.buildBody(req)
	if err != nil {
		t.Fatalf("buildBody failed: %v", err)
	}
	if !strings.Contains(string(body), `"thinking":{"type":"enabled","budget_tokens":4096}`) {
		t.Errorf("anthropic wire missing thinking block: %s", string(body))
	}
}

// A tool turn continued with thinking on must carry its thinking blocks back
// unchanged, and a request that does not think must not send them.
func TestAnthropicThinkingBlocksReplay(t *testing.T) {
	p := &anthropic{}
	history := []Message{
		{Role: RoleUser, Text: "go"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "t1", Name: "run", Arguments: "{}"}},
			Thinking: []ThinkingBlock{{Text: "plan", Signature: "sig"}, {Redacted: true, Data: "opaque"}}},
		{Role: RoleTool, ToolCallID: "t1", Text: "ok"},
	}
	body, err := p.buildBody(Request{Model: "claude-x", Messages: history, ReasoningEffort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type, Thinking, Signature, Data string
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	blocks := raw.Messages[1].Content
	if len(blocks) != 3 || blocks[0].Type != "thinking" || blocks[0].Thinking != "plan" || blocks[0].Signature != "sig" ||
		blocks[1].Type != "redacted_thinking" || blocks[1].Data != "opaque" || blocks[2].Type != "tool_use" {
		t.Fatalf("assistant blocks = %+v, want thinking, redacted_thinking, tool_use in that order", blocks)
	}
	body, err = p.buildBody(Request{Model: "claude-x", Messages: history})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "thinking") {
		t.Fatalf("a request that does not think sent thinking blocks: %s", body)
	}
}

func TestAnthropicThinkingBudgetStaysBelowMaxTokens(t *testing.T) {
	p := &anthropic{}
	body, err := p.buildBody(Request{Model: "claude-x", Messages: []Message{{Role: RoleUser, Text: "hi"}}, ReasoningEffort: "max", MaxTokens: 6000})
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		MaxTokens int `json:"max_tokens"`
		Thinking  struct {
			Budget int `json:"budget_tokens"`
		} `json:"thinking"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.MaxTokens != 6000 || raw.Thinking.Budget >= raw.MaxTokens {
		t.Fatalf("max_tokens %d, budget %d: the caller's limit must hold and the budget stay under it", raw.MaxTokens, raw.Thinking.Budget)
	}
}

// A thinking-mode provider writes its chain of thought into reasoning_content
// and reads it back from the assistant turn that follows a tool call; without
// it DeepSeek refuses the request and others lose their plan mid-task. The
// stream must therefore hand the thought to the caller, and the next request
// must return it on the turn it belongs to.
func TestOpenAIReasoningContentRoundTrip(t *testing.T) {
	stream := `data: {"choices":[{"delta":{"reasoning_content":"check "}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"reasoning_content":"the disk"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"run","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n" +
		"data: [DONE]\n\n"
	srv := sseServer(t, stream, false, nil)
	var calls []ToolCall
	var thought []ThinkingBlock
	ch, err := NewOpenAI(Config{BaseURL: srv.URL}).Stream(bg, simpleReq)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range collect(t, ch) {
		switch ev.Kind {
		case EventToolCall:
			calls = append(calls, *ev.ToolCall)
		case EventThinking:
			thought = append(thought, *ev.Thinking)
		}
	}
	if len(thought) != 1 || thought[0].Text != "check the disk" {
		t.Fatalf("thinking = %+v", thought)
	}

	history := []Message{
		{Role: RoleUser, Text: "go"},
		{Role: RoleAssistant, ToolCalls: calls, Thinking: thought},
		{Role: RoleTool, ToolCallID: "c1", Text: "ok"},
	}
	body, err := (&openAI{}).buildBody(Request{Model: "m", Messages: history})
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Messages []struct {
			Role             string `json:"role"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Messages) != 3 || raw.Messages[1].ReasoningContent != "check the disk" ||
		raw.Messages[0].ReasoningContent != "" || raw.Messages[2].ReasoningContent != "" {
		t.Fatalf("messages = %+v", raw.Messages)
	}
}

// A reasoning-only assistant turn carried into a retry keeps its reasoning
// on the Chat Completions wire, with an empty content so it stays a turn
// that answered nothing visible.
func TestReasoningOnlyTurnWireFormat(t *testing.T) {
	carried, ok := ReasoningOnlyTurn([]ThinkingBlock{{Text: "checked df; next read the mount table"}})
	if !ok {
		t.Fatal("replayable reasoning did not produce a turn")
	}
	body, err := (&openAI{}).buildBody(Request{
		Model:    "deepseek-flash",
		Messages: []Message{{Role: RoleUser, Text: "check the disk"}, carried},
		Tools:    []ToolSpec{{Name: "run"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Messages []struct {
			Role             string          `json:"role"`
			Content          json.RawMessage `json:"content"`
			ReasoningContent string          `json:"reasoning_content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Messages) != 2 {
		t.Fatalf("messages = %s", body)
	}
	turn := raw.Messages[1]
	if turn.Role != "assistant" || string(turn.Content) != `""` ||
		turn.ReasoningContent != "checked df; next read the mount table" {
		t.Fatalf("reasoning-only turn = %+v, body %s", turn, body)
	}
	if _, ok := ReasoningOnlyTurn([]ThinkingBlock{{Text: "signed", Signature: "sig"}}); ok {
		t.Fatal("a signed block from another API was carried to Chat Completions")
	}
}

// Thinking another API wrote is not the provider's own and must not leak into
// its request, and an unsigned block must not reach the Messages API, which
// rejects what it did not sign.
func TestThinkingFromAnotherProviderIsNotReplayed(t *testing.T) {
	turn := func(b ThinkingBlock) []Message {
		return []Message{
			{Role: RoleUser, Text: "go"},
			{Role: RoleAssistant, Text: "a", Thinking: []ThinkingBlock{b}},
			{Role: RoleUser, Text: "more"},
		}
	}
	body, err := (&openAI{}).buildBody(Request{Model: "m", Messages: turn(ThinkingBlock{Text: "t", Signature: "sig"})})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "reasoning_content") {
		t.Fatalf("a signed Anthropic block went to a Chat Completions provider: %s", body)
	}
	body, err = (&anthropic{}).buildBody(Request{Model: "m", ReasoningEffort: "medium", Messages: turn(ThinkingBlock{Text: "t"})})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"type":"thinking"`) {
		t.Fatalf("an unsigned block went to the Messages API: %s", body)
	}
}

// GLM-4.5 through GLM-5.1 have no reasoning_effort: they think through Zhipu's
// thinking object, where none turns thinking off and every other level keeps
// it on. GLM-5.2 and later keep reasoning_effort, and models before 4.5 do
// not think. A disabled model gets no thinking parameter at all.
func TestOpenAIGLMThinkingWireFormat(t *testing.T) {
	cases := []struct {
		model, effort string
		thinking      string
		reasoning     string
	}{
		{"glm-4.7-flash", "default", "enabled", ""},
		{"glm-4.7-flash", "none", "disabled", ""},
		{"custom-channel/glm-4.7-flash-int4", "default", "enabled", ""},
		{"zai.glm-4.6", "high", "enabled", ""},
		{"glm-5.1", "none", "disabled", ""},
		{"glm-4.7-flash", "", "", ""},
		{"glm-5.2", "minimal", "", "minimal"},
		{"glm-5.3", "high", "", "high"},
		{"glm-4", "default", "", ""},
		{"o3-mini", "high", "", "high"},
	}
	for _, c := range cases {
		body, err := (&openAI{}).buildBody(Request{
			Model:           c.model,
			Messages:        []Message{{Role: RoleUser, Text: "hello"}},
			ReasoningEffort: c.effort,
		})
		if err != nil {
			t.Fatalf("%s: buildBody: %v", c.model, err)
		}
		var raw struct {
			ReasoningEffort string `json:"reasoning_effort"`
			Thinking        *struct {
				Type string `json:"type"`
			} `json:"thinking"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatalf("%s: unmarshal: %v", c.model, err)
		}
		gotThinking := ""
		if raw.Thinking != nil {
			gotThinking = raw.Thinking.Type
		}
		if gotThinking != c.thinking || raw.ReasoningEffort != c.reasoning {
			t.Errorf("%s/%s: thinking=%q reasoning_effort=%q, want thinking=%q reasoning_effort=%q (body %s)",
				c.model, c.effort, gotThinking, raw.ReasoningEffort, c.thinking, c.reasoning, body)
		}
	}
}

// Ollama's OpenAI-compatible endpoint reads reasoning_effort "none" as
// think=false and enables thinking when the field is absent. Qwen3 models
// think by default there, so the Off level must send "none" and the model
// default (or no level) must leave the choice to the model.
func TestOpenAIQwen3ThinkingWireFormat(t *testing.T) {
	cases := []struct {
		model, effort string
		reasoning     string
	}{
		{"qwen3:9b", "none", "none"},
		{"qwen3:14b", "none", "none"},
		{"qwen3.5:9b", "none", "none"},
		{"qwen3-coder:30b", "none", "none"},
		{"qwen3:14b", "default", ""},
		{"qwen3:14b", "", ""},
	}
	for _, c := range cases {
		body, err := (&openAI{}).buildBody(Request{
			Model:           c.model,
			Messages:        []Message{{Role: RoleUser, Text: "hello"}},
			ReasoningEffort: c.effort,
		})
		if err != nil {
			t.Fatalf("%s: buildBody: %v", c.model, err)
		}
		var raw struct {
			ReasoningEffort string          `json:"reasoning_effort"`
			Thinking        json.RawMessage `json:"thinking"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatalf("%s: unmarshal: %v", c.model, err)
		}
		if raw.ReasoningEffort != c.reasoning {
			t.Errorf("%s/%s: reasoning_effort=%q, want %q (body %s)", c.model, c.effort, raw.ReasoningEffort, c.reasoning, body)
		}
		if len(raw.Thinking) != 0 {
			t.Errorf("%s/%s: unexpected thinking switch %s", c.model, c.effort, raw.Thinking)
		}
	}
}
