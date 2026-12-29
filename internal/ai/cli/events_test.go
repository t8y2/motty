package cli

import (
	"motty/internal/ai/llm"
	"strings"
	"testing"
)

func TestClaudeMixedContentSnapshotsEmitEachTextBlockOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"text then tool", []string{
			`{"type":"stream_event","event":{"type":"message_start"}}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Before tool."}}}`,
			`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"mcp__motty__list_sessions","input":{}}}}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"Before tool."},{"type":"tool_use","id":"call_1","name":"mcp__motty__list_sessions","input":{}}]}}`,
		}, "Before tool."},
		{"streamed and snapshot only blocks", []string{
			`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"First."}}}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"First."},{"type":"text","text":"Second."}]}}`,
		}, "First.Second."},
		{"multiple text blocks", []string{
			`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"First."}}}`,
			`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Second."}}}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"First."},{"type":"text","text":"Second."}]}}`,
			`{"type":"stream_event","event":{"type":"message_start"}}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"Next message."}]}}`,
		}, "First.Second.Next message."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newParser("claude-code-cli")
			var text strings.Builder
			for _, line := range tc.lines {
				events, err := p.line([]byte(line))
				if err != nil {
					t.Fatal(err)
				}
				for _, event := range events {
					if event.Kind == llm.EventText {
						text.WriteString(event.Text)
					}
				}
			}
			if text.String() != tc.want {
				t.Fatalf("rendered/history text = %q, want %q", text.String(), tc.want)
			}
		})
	}
}

// Claude Code emits one assistant snapshot per finished block, so the text
// block's position in the snapshot is not its stream index.
func TestClaudeSnapshotAfterThinkingBlockDoesNotRepeatStreamedText(t *testing.T) {
	p := newParser("claude-code-cli")
	var text strings.Builder
	for _, line := range []string{
		`{"type":"stream_event","event":{"type":"message_start"}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"}]}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Answer."}}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Answer."}]}}`,
	} {
		events, err := p.line([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Kind == llm.EventText {
				text.WriteString(event.Text)
			}
		}
	}
	if text.String() != "Answer." {
		t.Fatalf("text = %q, want %q", text.String(), "Answer.")
	}
}

func TestClaudeInitialTextStreamsBeforeSnapshot(t *testing.T) {
	p := newParser("claude-code-cli")
	events, err := p.line([]byte(`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Initial text."}}}`))
	if err != nil || len(events) != 1 || events[0].Kind != llm.EventText || events[0].Text != "Initial text." {
		t.Fatalf("initial content did not stream: %+v, %v", events, err)
	}
	events, err = p.line([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"Initial text."}]}}`))
	if err != nil || len(events) != 0 {
		t.Fatalf("initial content repeated in snapshot: %+v, %v", events, err)
	}
}

func TestCursorPartialStreamDeduplicatesFlushedSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{
			name: "tool call flush with model_call_id",
			lines: []string{
				`{"type":"assistant","timestamp_ms":1,"message":{"role":"assistant","content":[{"type":"text","text":"Checking "}]}}`,
				`{"type":"assistant","timestamp_ms":2,"message":{"role":"assistant","content":[{"type":"text","text":"session."}]}}`,
				`{"type":"assistant","timestamp_ms":3,"model_call_id":"mc1","message":{"role":"assistant","content":[{"type":"text","text":"Checking session."}]}}`,
				`{"type":"tool_call","subtype":"started","call_id":"c1","tool_call":{}}`,
				`{"type":"assistant","timestamp_ms":4,"message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}`,
				`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Checking session.Done."}]}}`,
			},
			want: "Checking session.Done.",
		},
		{
			name: "single delta flushed with model_call_id",
			lines: []string{
				`{"type":"assistant","timestamp_ms":1,"message":{"role":"assistant","content":[{"type":"text","text":"OK."}]}}`,
				`{"type":"assistant","timestamp_ms":2,"model_call_id":"mc1","message":{"role":"assistant","content":[{"type":"text","text":"OK."}]}}`,
			},
			want: "OK.",
		},
		{
			name: "identical consecutive short deltas stay intact",
			lines: []string{
				`{"type":"assistant","timestamp_ms":1,"message":{"role":"assistant","content":[{"type":"text","text":"ha"}]}}`,
				`{"type":"assistant","timestamp_ms":2,"message":{"role":"assistant","content":[{"type":"text","text":"ha"}]}}`,
			},
			want: "haha",
		},
		{
			name: "multi-delta flush without model_call_id deduplicated",
			lines: []string{
				`{"type":"assistant","timestamp_ms":1,"message":{"role":"assistant","content":[{"type":"text","text":"First "}]}}`,
				`{"type":"assistant","timestamp_ms":2,"message":{"role":"assistant","content":[{"type":"text","text":"part."}]}}`,
				`{"type":"assistant","timestamp_ms":3,"message":{"role":"assistant","content":[{"type":"text","text":"First part."}]}}`,
			},
			want: "First part.",
		},
		{
			name: "same sentence repeated in next turn after tool_call stays intact",
			lines: []string{
				`{"type":"assistant","timestamp_ms":1,"message":{"role":"assistant","content":[{"type":"text","text":"Retry."}]}}`,
				`{"type":"tool_call","subtype":"started","call_id":"c1","tool_call":{}}`,
				`{"type":"assistant","timestamp_ms":2,"message":{"role":"assistant","content":[{"type":"text","text":"Retry."}]}}`,
			},
			want: "Retry.Retry.",
		},
		{
			name: "un-timestamped snapshot alone still emits",
			lines: []string{
				`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Only snapshot."}]}}`,
			},
			want: "Only snapshot.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newSessionParser("cursor-cli", "motty_test")
			var text strings.Builder
			for _, line := range tc.lines {
				events, err := p.line([]byte(line))
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range events {
					if e.Kind == llm.EventText {
						text.WriteString(e.Text)
					}
				}
			}
			if text.String() != tc.want {
				t.Fatalf("text = %q, want %q", text.String(), tc.want)
			}
		})
	}
}

func TestCursorBlockedMCPToolCallEmitsSanitizedDiagnostic(t *testing.T) {
	p := newSessionParser("cursor-cli", "motty_expected")
	lines := []string{
		// Normal successful MCP call (already handled by Motty MCP server): no EventToolBlocked.
		`{"type":"tool_call","subtype":"completed","call_id":"c0","tool_call":{"mcpToolCall":{"args":{"name":"motty_expected-list_sessions","toolName":"list_sessions","providerIdentifier":"motty_expected","args":{"secret":"do-not-leak"}},"result":{"success":{"content":[]}}}}}`,
		// Built-in Cursor tool (not MCP): ignored.
		`{"type":"tool_call","subtype":"completed","call_id":"c1","tool_call":{"readToolCall":{"result":{"rejected":{"reason":"denied"}}}}}`,
		// MCP rejected with matching server, containing raw args that must not appear.
		`{"type":"tool_call","subtype":"completed","call_id":"c2","tool_call":{"mcpToolCall":{"args":{"name":"motty_expected-list_sessions","toolName":"list_sessions","providerIdentifier":"motty_expected","args":{"secret":"SUPER_SECRET_ARG"}},"result":{"rejected":{"reason":"User rejected MCP: motty_expected-list_sessions"}}}}}`,
		// MCP permissionDenied with mismatched server and Bearer token in error text.
		`{"type":"tool_call","subtype":"completed","call_id":"c3","tool_call":{"mcp_tool_call":{"args":{"tool_name":"note_query","provider_identifier":"motty_other"},"result":{"permission_denied":{"error":"MCP tool execution blocked with Bearer tok_123456"}}}}}`,
		// Proto-case wrapper format for serverNotFound.
		`{"type":"tool_call","subtype":"completed","call_id":"c4","tool_call":{"mcpToolCall":{"args":{"toolName":"terminal_read","providerIdentifier":"motty_stale"},"result":{"case":"serverNotFound","value":{"name":"motty_stale"}}}}}`,
	}
	var blocked []llm.Event
	for _, line := range lines {
		events, err := p.line([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if e.Kind == llm.EventToolBlocked {
				blocked = append(blocked, e)
			}
		}
	}
	if len(blocked) != 3 {
		t.Fatalf("got %d blocked events, want 3: %+v", len(blocked), blocked)
	}
	if blocked[0].ToolCall == nil || blocked[0].ToolCall.Name != "list_sessions" ||
		blocked[0].ToolCall.Arguments != "{}" ||
		!strings.Contains(blocked[0].Text, "rejected") ||
		!strings.Contains(blocked[0].Text, "server=matched") ||
		strings.Contains(blocked[0].Text, "SUPER_SECRET_ARG") {
		t.Fatalf("unexpected first blocked event: %+v", blocked[0])
	}
	if blocked[1].ToolCall == nil || blocked[1].ToolCall.Name != "note_query" ||
		!strings.Contains(blocked[1].Text, "permission_denied") ||
		!strings.Contains(blocked[1].Text, "server_mismatch(got=motty_other, expected=motty_expected)") ||
		strings.Contains(blocked[1].Text, "tok_123456") {
		t.Fatalf("unexpected second blocked event: %+v", blocked[1])
	}
	if blocked[2].ToolCall == nil || blocked[2].ToolCall.Name != "terminal_read" ||
		!strings.Contains(blocked[2].Text, "server_not_found") ||
		!strings.Contains(blocked[2].Text, "server_mismatch(got=motty_stale, expected=motty_expected)") {
		t.Fatalf("unexpected third blocked event: %+v", blocked[2])
	}
}
