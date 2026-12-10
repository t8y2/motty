package cli

import (
	"encoding/json"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Cursor streams timestamped assistant partials and then one un-timestamped
// buffered copy of the whole response; only the partials are deltas. The tool
// call lifecycle is not surfaced here (Motty runs tools through its own gate),
// and the result carries usage and marks the turn done.
func TestCursorStreamParsingEmitsTextOnceAndUsage(t *testing.T) {
	p := newParser("cursor-cli")
	var text, reasoning strings.Builder
	lines := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Hel"}]},"timestamp_ms":1}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"lo"}]},"timestamp_ms":2}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Hello"}]}}`,
		`{"type":"thinking","subtype":"delta","text":"pondering"}`,
		`{"type":"tool_call","subtype":"started","call_id":"c1","tool_call":{"mcpToolCall":{"args":{"toolName":"terminal_exec","args":{}}}}}`,
	}
	for _, line := range lines {
		events, err := p.line([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			switch event.Kind {
			case llm.EventText:
				text.WriteString(event.Text)
			case llm.EventReasoning:
				reasoning.WriteString(event.Text)
			}
		}
	}
	if text.String() != "Hello" {
		t.Fatalf("text = %q, want the partials once", text.String())
	}
	if reasoning.String() != "pondering" {
		t.Fatalf("reasoning = %q", reasoning.String())
	}
	if p.done {
		t.Fatal("done before the result event")
	}
	if _, err := p.line([]byte(`{"type":"result","subtype":"success","is_error":false,"usage":{"inputTokens":10,"outputTokens":4}}`)); err != nil {
		t.Fatal(err)
	}
	if !p.done || p.usage.InputTokens != 10 || p.usage.OutputTokens != 4 {
		t.Fatalf("usage/done = %+v %v", p.usage, p.done)
	}
}

// Cursor gets the same scoped runtime as the other CLI adapters but through
// files: a project .cursor/mcp.json pointing only at Motty's MCP server, a
// project .cursor/cli.json allowing only those MCP tools, and private config
// directories so the user's global MCP servers and plugins never load.
func TestCursorBuildCommandWritesScopedRuntime(t *testing.T) {
	dir := t.TempDir()
	req := llm.Request{Tools: []llm.ToolSpec{{Name: "terminal_exec"}, {Name: "terminal_read"}}}
	c, err := buildCommand(store.KindCursorCLI, command{program: "cursor-agent"}, req, dir, "http://127.0.0.1:9/mcp", "tok", nil, "motty_test")
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"-p", "--output-format", "stream-json", "--stream-partial-output",
		"--approve-mcps", "--trust", "--workspace", dir}
	if !slices.Equal(c.args, wantArgs) {
		t.Fatalf("args = %v, want %v", c.args, wantArgs)
	}
	env := strings.Join(c.env, "\n")
	if !strings.Contains(env, "CURSOR_CONFIG_DIR="+filepath.Join(dir, "config")) ||
		!strings.Contains(env, "CURSOR_DATA_DIR="+filepath.Join(dir, "data")) {
		t.Fatalf("env = %v", c.env)
	}

	var mcp map[string]any
	raw, err := os.ReadFile(filepath.Join(dir, ".cursor", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &mcp); err != nil {
		t.Fatal(err)
	}
	server := mcp["mcpServers"].(map[string]any)["motty_test"].(map[string]any)
	if server["url"] != "http://127.0.0.1:9/mcp" {
		t.Fatalf("mcp server = %v", server)
	}

	var permission map[string]any
	raw, err = os.ReadFile(filepath.Join(dir, ".cursor", "cli.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &permission); err != nil {
		t.Fatal(err)
	}
	perms := permission["permissions"].(map[string]any)
	allow := perms["allow"].([]any)
	if !slices.Equal(allow, []any{"Mcp(motty_test:terminal_exec)", "Mcp(motty_test:terminal_read)"}) {
		t.Fatalf("allow = %v", allow)
	}
	deny := perms["deny"].([]any)
	if !slices.Equal(deny, []any{"Shell(*)", "Read(*)", "Write(*)", "WebFetch(*)"}) {
		t.Fatalf("deny = %v", deny)
	}
}
