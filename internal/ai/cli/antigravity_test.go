package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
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

func TestAntigravityPictures(t *testing.T) {
	home := antigravityTestHome(t)
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"modelProvider":"gemini","permissions":{"allow":["command(*)"]},"hooks":{"bad":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, want string }{
		{"selected", ""}, {"default", ""}, {"text-only", "cli: images_unsupported"},
		{"unknown-model", "cli: provider_failed"}, {"invalid", "cli: invalid_image"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			req := imageConversation()
			req.Tools = []llm.ToolSpec{{Name: "list_sessions"}}
			req.Messages[2].Images[0] = llm.Image{MediaType: llm.ImageGIF, Data: []byte("GIF89a-second")}
			req.Messages = append(req.Messages, llm.Message{Role: llm.RoleAssistant, Text: "ok"}, llm.Message{Role: llm.RoleUser, Text: "compare both"})
			if tc.mode != "default" {
				req.Model = "gemini-4-carbon-low"
			}
			if tc.mode == "invalid" {
				req.Messages[0].Images[0].MediaType = llm.ImageJPEG
			}
			c := command{program: exe, args: []string{"-test.run=^TestAntigravityACPHelper$", "--"}, env: []string{"MOTTY_AGY_HELPER=" + tc.mode, "GORACE=atexit_sleep_ms=0"}}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var events []llm.Event
			p := provider{kind: store.KindAntigravityCLI}
			err := p.runCommandSession(ctx, c, req, nil, func(e llm.Event) { events = append(events, e) })
			if tc.want != "" {
				if err == nil || err.Error() != tc.want || len(events) != 0 {
					t.Fatalf("got %v, events %v", err, events)
				}
				return
			}
			if err != nil || len(events) != 2 || events[0].Text != "seen" || events[1].Kind != llm.EventDone || events[1].Usage.InputTokens != 123 || events[1].Usage.OutputTokens != 1 {
				t.Fatalf("got %v, events %v", err, events)
			}
		})
	}
}

// TestAntigravityACPHelper reads the private MCP configuration as agy does,
// then lists tools before answering session/new.
func TestAntigravityACPHelper(t *testing.T) {
	mode := os.Getenv("MOTTY_AGY_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)
	args := os.Args[slices.Index(os.Args, "--")+1:]
	if slices.Equal(args, []string{"--version"}) {
		fmt.Println("1.6.4")
		return
	}
	if slices.Equal(args, []string{"acp", "--help"}) {
		fmt.Println("--agent\n--gemini_dir\n--include-default-customizations")
		return
	}
	if len(args) == 0 || args[0] != "acp" || !strings.Contains(strings.Join(args, " "), "--agent motty") || slices.Contains(args, "--model") || slices.Contains(args, "--settings") {
		os.Exit(1)
	}
	var gemini string
	for _, arg := range args {
		if path, ok := strings.CutPrefix(arg, "--gemini_dir="); ok {
			gemini = path
		}
	}
	if _, err := os.Stat("image-1.png"); !os.IsNotExist(err) {
		os.Exit(2)
	}
	raw, err := os.ReadFile(filepath.Join(gemini, "config", "mcp_config.json"))
	var config struct {
		MCPServers map[string]struct {
			ServerURL string
			Headers   map[string]string
		}
	}
	if err != nil || json.Unmarshal(raw, &config) != nil || len(config.MCPServers) != 1 {
		os.Exit(3)
	}
	raw, err = os.ReadFile(filepath.Join(gemini, "antigravity-cli", "settings.json"))
	var settings struct {
		ModelProvider, ToolPermission string
		Permissions                   struct{ Allow, Deny []string }
		Hooks                         json.RawMessage
	}
	if err != nil || json.Unmarshal(raw, &settings) != nil || settings.ModelProvider != "gemini" || settings.ToolPermission != "request-review" || settings.Hooks != nil || !slices.Contains(settings.Permissions.Deny, "read_file(*)") {
		os.Exit(4)
	}
	in := json.NewDecoder(os.Stdin)
	selected := false
	for {
		var r struct {
			ID     int
			Method string
			Params struct {
				SessionID, ModelID string
				Prompt             []struct{ Type, Text, MimeType, Data string }
			}
		}
		if in.Decode(&r) != nil {
			return
		}
		switch r.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{"image":%t}}}}`+"\n", r.ID, mode != "text-only")
		case "session/new":
			for name, server := range config.MCPServers {
				if !slices.Equal(settings.Permissions.Allow, []string{"mcp(" + name + "/*)"}) || acpListTools(server.ServerURL, strings.TrimPrefix(server.Headers["Authorization"], "Bearer ")) != nil {
					os.Exit(5)
				}
			}
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"sessionId":"s1"}}`+"\n", r.ID)
		case "session/set_model":
			if mode == "default" || r.Params.SessionID != "s1" || r.Params.ModelID != "gemini-4-carbon-low" {
				os.Exit(6)
			}
			if mode == "unknown-model" {
				fmt.Printf(`{"jsonrpc":"2.0","id":%d,"error":{"code":-32602,"message":"Unknown model ID"}}`+"\n", r.ID)
				continue
			}
			selected = true
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{}}`+"\n", r.ID)
		case "session/prompt":
			b := r.Params.Prompt
			if selected != (mode != "default") || r.Params.SessionID != "s1" || len(b) != 3 || b[0].Type != "text" || !strings.Contains(b[0].Text, "compare both") ||
				b[1].Type != "image" || b[1].MimeType != llm.ImagePNG || b[1].Data != base64.StdEncoding.EncodeToString(testPNG) ||
				b[2].Type != "image" || b[2].MimeType != llm.ImageGIF || b[2].Data != base64.StdEncoding.EncodeToString([]byte("GIF89a-second")) {
				os.Exit(7)
			}
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"seen"}}}}`)
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"stopReason":"end_turn","usage":{"inputTokens":123,"outputTokens":1}}}`+"\n", r.ID)
		}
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
