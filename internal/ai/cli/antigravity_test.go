package cli

import (
	"encoding/json"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func antigravityTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAntigravityBuilderCreatesPrivateScopedRuntime(t *testing.T) {
	real := antigravityTestHome(t)
	if err := os.WriteFile(filepath.Join(real, "antigravity-oauth-token"), []byte(`{"token":"PRIVATE_TOKEN"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "settings.json"), []byte(`{"model":"gemini-4-neon-low","permissions":{"allow":["command(*)"]},"trustedWorkspaces":["/"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	req := llm.Request{Model: "gemini-4-neon-low", Tools: []llm.ToolSpec{{Name: "list_sessions"}, {Name: "terminal_exec"}}}
	cmd, err := buildCommand(store.KindAntigravityCLI, command{program: "agy"}, req, dir,
		"http://127.0.0.1:1234/mcp", "PRIVATE_TOKEN_123456789012345678901234", []string{"foreign.server"}, "motty_session")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.dir != dir {
		t.Fatalf("unisolated cwd %q", cmd.dir)
	}
	if strings.Contains(strings.Join(cmd.args, " "), "PRIVATE_TOKEN") {
		t.Fatalf("token in arguments: %q", cmd.args)
	}
	args := strings.Join(cmd.args, " ")
	for _, want := range []string{"--no-server", "--disable-slash-commands", "--input-format stream-json",
		"--output-format stream-json", "--agent motty", "--model gemini-4-neon-low"} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %q in %q", want, args)
		}
	}
	if !strings.Contains(strings.Join(cmd.env, " "), "AGY_CLI_DISABLE_AUTO_UPDATE=1") {
		t.Fatalf("auto-update not disabled: %v", cmd.env)
	}
	gemini := ""
	settingsJSON := ""
	for index, arg := range cmd.args {
		if value, ok := strings.CutPrefix(arg, "--gemini_dir="); ok {
			gemini = value
		}
		if arg == "--settings" && index+1 < len(cmd.args) {
			settingsJSON = cmd.args[index+1]
		}
	}
	if gemini == "" || !strings.HasPrefix(gemini, dir) {
		t.Fatalf("private gemini dir missing: %q in %v", gemini, cmd.args)
	}
	if settingsJSON == "" {
		t.Fatalf("settings missing: %v", cmd.args)
	}
	var settings struct {
		ToolPermission string `json:"toolPermission"`
		Permissions    struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(settingsJSON), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.ToolPermission != "request-review" || len(settings.Permissions.Allow) != 1 ||
		settings.Permissions.Allow[0] != "mcp(motty_session/*)" ||
		!strings.Contains(strings.Join(settings.Permissions.Deny, " "), "command(*)") ||
		!strings.Contains(strings.Join(settings.Permissions.Deny, " "), "read_file(*)") {
		t.Fatalf("scoped settings = %+v", settings)
	}
	agentRaw, err := os.ReadFile(filepath.Join(gemini, "config", "agents", "motty.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name: motty", "mainAgent: true", "subagent: false",
		"inheritMcp: true", "inheritCustomizations: false", "excludeDefaultComponents: true", "tools: []"} {
		if !strings.Contains(string(agentRaw), want) {
			t.Fatalf("agent missing %q: %s", want, agentRaw)
		}
	}
	var mcp struct {
		Servers map[string]struct {
			Disabled       bool              `json:"disabled"`
			ServerURL      string            `json:"serverUrl"`
			Headers        map[string]string `json:"headers"`
			TimeoutSeconds int               `json:"timeoutSeconds"`
			Tools          map[string]struct {
				Eager bool `json:"eager"`
			} `json:"tools"`
		} `json:"mcpServers"`
	}
	mcpRaw, err := os.ReadFile(filepath.Join(gemini, "config", "mcp_config.json"))
	if err != nil || json.Unmarshal(mcpRaw, &mcp) != nil {
		t.Fatalf("mcp config = %s: %v", mcpRaw, err)
	}
	if len(mcp.Servers) != 1 {
		t.Fatalf("foreign servers configured: %+v", mcp.Servers)
	}
	server, ok := mcp.Servers["motty_session"]
	if !ok || server.Disabled || server.ServerURL != "http://127.0.0.1:1234/mcp" ||
		server.Headers["Authorization"] != "Bearer PRIVATE_TOKEN_123456789012345678901234" ||
		server.TimeoutSeconds != 900 || !server.Tools["list_sessions"].Eager || !server.Tools["terminal_exec"].Eager {
		t.Fatalf("scoped MCP server = %+v", server)
	}
	tokenRaw, err := os.ReadFile(filepath.Join(gemini, "antigravity-cli", "antigravity-oauth-token"))
	if err != nil || string(tokenRaw) != `{"token":"PRIVATE_TOKEN"}` {
		t.Fatalf("shared login = %s: %v", tokenRaw, err)
	}
	var privateSettings map[string]json.RawMessage
	raw, err := os.ReadFile(filepath.Join(gemini, "antigravity-cli", "settings.json"))
	if err != nil || json.Unmarshal(raw, &privateSettings) != nil {
		t.Fatalf("private settings = %s: %v", raw, err)
	}
	if string(privateSettings["model"]) != `"gemini-4-neon-low"` {
		t.Fatalf("model setting not kept: %s", raw)
	}
	if _, ok := privateSettings["permissions"]; ok {
		t.Fatalf("user permissions copied: %s", raw)
	}
	if _, ok := privateSettings["trustedWorkspaces"]; ok {
		t.Fatalf("user trusted workspaces copied: %s", raw)
	}
	defaultModel, err := buildCommand(store.KindAntigravityCLI, command{program: "agy"},
		llm.Request{Model: "default", Tools: []llm.ToolSpec{{Name: "list_sessions"}}}, t.TempDir(),
		"http://127.0.0.1:1234/mcp", "PRIVATE_TOKEN_123456789012345678901234", nil, "motty_session")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(defaultModel.args, " "), "--model") {
		t.Fatalf("default model passed explicitly: %v", defaultModel.args)
	}
}

func TestAntigravityRejectsPictures(t *testing.T) {
	antigravityTestHome(t)
	_, err := buildCommand(store.KindAntigravityCLI, command{program: "agy"}, imageConversation(), t.TempDir(),
		"http://127.0.0.1:1/mcp", "token", nil, "motty_session")
	if err == nil || err.Error() != "cli: images_unsupported" {
		t.Fatalf("pictures = %v", err)
	}
}

func TestAntigravityInputIsOneStreamJSONUserEvent(t *testing.T) {
	line, err := antigravityInput("first\nsecond")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("not one JSON line: %q", line)
	}
	var message struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &message); err != nil || message.Event != "user" || message.Message.Content != "first\nsecond" {
		t.Fatalf("message = %+v: %v", message, err)
	}
}

func TestAntigravityParserStreamsTextThinkingAndUsage(t *testing.T) {
	p := newParser(store.KindAntigravityCLI)
	var text, reasoning string
	for _, line := range []string{
		`{"event":"init","conversation_id":"c1","init":{"tools":["call_mcp_tool"]}}`,
		`{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","thinking_delta":"think","text_delta":"hel"}}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"lo","usage":{"input_tokens":11,"output_tokens":2}}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"hello","usage":{"input_tokens":11,"output_tokens":2}}}`,
	} {
		events, err := p.line([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			switch event.Kind {
			case llm.EventText:
				text += event.Text
			case llm.EventReasoning:
				reasoning += event.Text
			}
		}
	}
	if text != "hello" || reasoning != "think" || !p.done || p.usage.InputTokens != 11 || p.usage.OutputTokens != 2 {
		t.Fatalf("stream = %q reasoning=%q done=%t usage=%+v", text, reasoning, p.done, p.usage)
	}
	fallback := newParser(store.KindAntigravityCLI)
	events, err := fallback.line([]byte(`{"event":"result","result":{"status":"SUCCESS","response":"whole answer","usage":{"input_tokens":3,"output_tokens":4}}}`))
	if err != nil || len(events) != 1 || events[0].Kind != llm.EventText || events[0].Text != "whole answer" || !fallback.done {
		t.Fatalf("result fallback = %+v, %v", events, err)
	}
}

func TestAntigravityParserClassifiesErrorsAndCompletion(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{`{"event":"result","result":{"status":"ERROR","error":"authentication failed or timed out"}}`, "cli: login_required"},
		{`{"event":"result","result":{"status":"ERROR","error":"invalid model selection PRIVATE_TOKEN"}}`, "cli: provider_failed"},
		{`{"event":"result","result":{"status":"CANCELED","error":"interrupted"}}`, "cli: provider_failed"},
	} {
		_, err := newParser(store.KindAntigravityCLI).line([]byte(tc.line))
		if err == nil || err.Error() != tc.want {
			t.Fatalf("error = %v, want %q", err, tc.want)
		}
		if strings.Contains(err.Error(), "PRIVATE_TOKEN") {
			t.Fatalf("raw provider text exposed: %v", err)
		}
	}
	p := newParser(store.KindAntigravityCLI)
	if events, err := p.line([]byte(`{"event":"init","init":{}}`)); err != nil || len(events) != 0 {
		t.Fatal(events, err)
	}
	if events, err := p.line([]byte(`{"event":"step_update","step_update":{"step_type":"tool","state":"ERROR"}}`)); err != nil || len(events) != 0 {
		t.Fatal("tool error failed the turn", events, err)
	}
	if _, err := p.line([]byte(`{"event":"result","result":{"status":"SUCCESS","response":"ok"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.line([]byte(`{"event":"result","result":{"status":"SUCCESS"}}`)); err == nil || err.Error() != "cli: output_after_completion" {
		t.Fatalf("event after completion = %v", err)
	}
	if _, err := newParser(store.KindAntigravityCLI).line([]byte(`not json`)); err == nil || err.Error() != "cli: invalid_output" {
		t.Fatalf("invalid line = %v", err)
	}
}

func TestParseAntigravityModels(t *testing.T) {
	raw := "Fetching available models...\n" +
		`{"conversation_id":"","status":"SUCCESS","response":"chat-one\tChat One\nchat-two\tChat Two\n","command":{"name":"models","data":{"models":[{"id":"chat-one","label":"Chat One"},{"id":"chat-two","label":"Chat Two"},{"id":"","label":"Empty"}]}}}`
	models, err := parseAntigravityModels([]byte(raw))
	if err != nil || len(models) != 2 || models[0].ID != "chat-one" || models[0].DisplayName != "Chat One" ||
		models[1].ID != "chat-two" || models[1].DisplayName != "Chat Two" {
		t.Fatalf("models = %+v, %v", models, err)
	}
	fallback, err := parseAntigravityModels([]byte(`{"status":"SUCCESS","response":"chat-one    Chat One\nchat-two\tChat Two\nchat-three\n"}`))
	if err != nil || len(fallback) != 3 || fallback[0].DisplayName != "Chat One" ||
		fallback[1].DisplayName != "Chat Two" || fallback[2].ID != "chat-three" || fallback[2].DisplayName != "" {
		t.Fatalf("fallback = %+v, %v", fallback, err)
	}
	for _, bad := range []string{`not json`, `{"status":"ERROR","error":"PRIVATE_TOKEN"}`, `{"status":"ERROR","error":"please sign in"}`, `{}`} {
		got, err := parseAntigravityModels([]byte(bad))
		if err == nil || strings.Contains(err.Error(), "PRIVATE_TOKEN") || len(got) != 0 {
			t.Fatalf("parse(%q) = %+v, %v", bad, got, err)
		}
		if strings.Contains(bad, "please sign in") && err.Error() != "cli: login_required" {
			t.Fatalf("login error = %v", err)
		}
	}
}
