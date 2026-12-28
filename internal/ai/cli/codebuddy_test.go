package cli

import (
	"encoding/json"
	"motty/internal/ai/llm"
	"os"
	"strings"
	"testing"
)

func TestCodeBuddyBuilderKeepsOnlyDeferredMCPTools(t *testing.T) {
	dir := t.TempDir()
	req := llm.Request{Model: "default-model", Tools: []llm.ToolSpec{{Name: "list_sessions"}, {Name: "terminal_exec"}}}
	cmd, err := buildCommand("codebuddy-cli", command{program: "agent"}, req, dir,
		"http://127.0.0.1:1234/mcp", "PRIVATE_TOKEN_123456789012345678901234", []string{"acme@market"}, "motty_session")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.args, " ")
	for _, want := range []string{"--print", "--output-format stream-json", "--verbose", "--include-partial-messages",
		"--no-session-persistence", "--setting-sources user", "--strict-mcp-config",
		"--tools ToolSearch,DeferExecuteTool", "--allowedTools DeferExecuteTool", "--permission-mode dontAsk",
		"--model default-model"} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %q in %q", want, args)
		}
	}
	if strings.Contains(args, "--disable-slash-commands") {
		t.Fatalf("unsupported flag passed: %q", args)
	}
	if strings.Contains(args, "PRIVATE_TOKEN") {
		t.Fatalf("token in arguments: %q", args)
	}
	if cmd.dir != dir {
		t.Fatalf("unisolated cwd %q", cmd.dir)
	}
	var settingsPath, mcpPath string
	for index, arg := range cmd.args {
		switch arg {
		case "--settings":
			settingsPath = cmd.args[index+1]
		case "--mcp-config":
			mcpPath = cmd.args[index+1]
		}
	}
	if settingsPath == "" || mcpPath == "" {
		t.Fatalf("private config paths missing: %q", cmd.args)
	}
	var settings struct {
		DisableAllHooks bool            `json:"disableAllHooks"`
		EnabledPlugins  map[string]bool `json:"enabledPlugins"`
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil || json.Unmarshal(raw, &settings) != nil {
		t.Fatalf("settings = %s: %v", raw, err)
	}
	if !settings.DisableAllHooks || settings.EnabledPlugins["acme@market"] {
		t.Fatalf("isolating settings = %+v", settings)
	}
	var mcp struct {
		Servers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	raw, err = os.ReadFile(mcpPath)
	if err != nil || json.Unmarshal(raw, &mcp) != nil {
		t.Fatalf("mcp config = %s: %v", raw, err)
	}
	server, ok := mcp.Servers["motty_session"]
	if !ok || server.Type != "http" || server.URL != "http://127.0.0.1:1234/mcp" ||
		server.Headers["Authorization"] != "Bearer PRIVATE_TOKEN_123456789012345678901234" {
		t.Fatalf("scoped MCP server = %+v", server)
	}
}

func TestCodeBuddyAuthenticationRequiredClassifiesAsLogin(t *testing.T) {
	_, err := newParser("codebuddy-cli").line([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["Authentication required. Please use /login command to sign in to your account"]}`))
	if err == nil || err.Error() != "cli: login_required" {
		t.Fatalf("authentication error = %v", err)
	}
}
