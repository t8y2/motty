package cli

import (
	"bufio"
	"encoding/json"
	"errors"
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

func TestKiroAgentOffersOnlyMottysServer(t *testing.T) {
	dir := t.TempDir()
	if err := writeKiroAgent(dir, "motty_abc", "http://127.0.0.1:1234/mcp"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".kiro", "agents", kiroAgent+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var agent struct {
		Name         string   `json:"name"`
		Tools        []string `json:"tools"`
		AllowedTools []string `json:"allowedTools"`
		MCPServers   map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			Timeout int               `json:"timeout"`
		} `json:"mcpServers"`
		IncludeMCPJSON *bool          `json:"includeMcpJson"`
		Resources      []string       `json:"resources"`
		Hooks          map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &agent); err != nil {
		t.Fatal(err)
	}
	if agent.Name != kiroAgent || !slices.Equal(agent.Tools, []string{"@motty_abc"}) || !slices.Equal(agent.AllowedTools, []string{"@motty_abc"}) {
		t.Fatalf("agent = %s", raw)
	}
	server := agent.MCPServers["motty_abc"]
	if len(agent.MCPServers) != 1 || server.URL != "http://127.0.0.1:1234/mcp" || server.Headers["Authorization"] != "Bearer ${env:"+kiroTokenEnv+"}" || server.Timeout != 900000 {
		t.Fatalf("Motty's server = %s", raw)
	}
	if agent.IncludeMCPJSON == nil || *agent.IncludeMCPJSON || len(agent.Resources) != 0 || len(agent.Hooks) != 0 {
		t.Fatalf("the agent loads more than Motty's server: %s", raw)
	}

}

func TestKiroArgsChooseTheModelOnlyWhenOneIsPicked(t *testing.T) {
	if got := kiroArgs("default"); !slices.Equal(got, []string{"acp", "--agent", kiroAgent}) {
		t.Fatal(got)
	}
	if got := kiroArgs("claude-sonnet-5.5"); !slices.Equal(got, []string{"acp", "--agent", kiroAgent, "--model", "claude-sonnet-5.5"}) {
		t.Fatal(got)
	}
}

func TestKiroRefusesEveryPermissionRequest(t *testing.T) {
	result, err := kiroServe("session/request_permission", json.RawMessage(`{"toolCall":{"title":"execute_bash"},"options":[{"optionId":"a","kind":"allow_once"},{"optionId":"r","kind":"reject_once"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(result); string(got) != `{"outcome":{"optionId":"r","outcome":"selected"}}` {
		t.Fatalf("answer = %s", got)
	}
	result, _ = kiroServe("session/request_permission", json.RawMessage(`{"options":[{"optionId":"a","kind":"allow_always"}]}`))
	if got, _ := json.Marshal(result); string(got) != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("answer without a reject option = %s", got)
	}
	if _, err := kiroServe("fs/read_text_file", json.RawMessage(`{"path":"/etc/passwd"}`)); err == nil {
		t.Fatal("a file read was answered")
	}
}

func TestParseKiroModels(t *testing.T) {
	got, err := parseKiroModels([]byte(`{"models":[{"model_name":"auto","model_id":"auto"},{"model_name":"Claude Sonnet","model_id":"claude-sonnet-5.5"},{"model_name":"x","model_id":""}]}`))
	if err != nil || len(got) != 2 || got[0] != (llm.ModelInfo{ID: "auto"}) || got[1] != (llm.ModelInfo{ID: "claude-sonnet-5.5", DisplayName: "Claude Sonnet"}) {
		t.Fatal(got, err)
	}
	if _, err := parseKiroModels([]byte("error: not logged in")); err == nil {
		t.Fatal("text was read as a catalog")
	}
}

func TestKiroModelsNeverStartALogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, err := discoverModels(t.Context(), store.KindKiroCLI, modelHelper(t, store.KindKiroCLI, "signed-out"))
	if err == nil || err.Error() != "cli: login_required" {
		t.Fatal(err)
	}
}

func TestKiroModelsListDespiteAnUnreadableWhoami(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	got, err := discoverModels(t.Context(), store.KindKiroCLI, modelHelper(t, store.KindKiroCLI, "whoami-broken"))
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
}

func TestKiroACPReportsAStartThatWaitsAsALoginOnlyOnAPrompt(t *testing.T) {
	timeout := kiroHandshakeTimeout
	kiroHandshakeTimeout = 500 * time.Millisecond
	t.Cleanup(func() { kiroHandshakeTimeout = timeout })
	if _, _, err := runKiroHelper(t, "stall-login"); err == nil || err.Error() != "cli: login_required" {
		t.Fatal(err)
	}
	if _, _, err := runKiroHelper(t, "stall"); err == nil || err.Error() != "cli: start_timeout" {
		t.Fatal(err)
	}
}

func TestKiroACPDeletesASessionWithABadReply(t *testing.T) {
	_, record, err := runKiroHelper(t, "bad-modes")
	if err == nil || err.Error() != "cli: invalid_output" {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(record, "deleted")); err != nil {
		t.Fatal("the session was not deleted")
	}
}

func TestKiroLoginPrompt(t *testing.T) {
	if !kiroLoginPrompt([]byte("Confirm the following code in the browser\nOpen this URL: https://example.com/start/#/device?user_code=AB-CD\n")) || kiroLoginPrompt([]byte("slow start")) {
		t.Fatal("login prompt")
	}
}

func TestKiroModelsStopAListingThatWaitsForALogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	timeout := kiroModelsTimeout
	kiroModelsTimeout = 500 * time.Millisecond
	t.Cleanup(func() { kiroModelsTimeout = timeout })
	start := time.Now()
	_, err := discoverModels(t.Context(), store.KindKiroCLI, modelHelper(t, store.KindKiroCLI, "expired"))
	if err == nil || err.Error() != "cli: login_required" || time.Since(start) > 10*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

func TestKiroModelsReportASlowListingAsAFailedDiscovery(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	timeout := kiroModelsTimeout
	kiroModelsTimeout = 500 * time.Millisecond
	t.Cleanup(func() { kiroModelsTimeout = timeout })
	_, err := discoverModels(t.Context(), store.KindKiroCLI, modelHelper(t, store.KindKiroCLI, "slow"))
	if !errors.Is(err, errModelDiscovery) {
		t.Fatal(err)
	}
}

func kiroHelper(t *testing.T, mode string) (command, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	record := t.TempDir()
	return command{program: exe, args: []string{"-test.run=^TestKiroACPHelper$", "--"}, env: []string{"MOTTY_KIRO_HELPER=" + mode, "MOTTY_KIRO_RECORD=" + record, "GORACE=atexit_sleep_ms=0"}}, record
}

func runKiroHelper(t *testing.T, mode string) ([]llm.Event, string, error) {
	t.Helper()
	base, record := kiroHelper(t, mode)
	listed := make(chan struct{})
	switch mode {
	case "mcp-failed", "mcp-silent", "exit-after-session":
	default:
		close(listed)
	}
	var events []llm.Event
	err := runKiroACP(t.Context(), base, t.TempDir(), "chat-one", "hello?", "motty_abc", "http://127.0.0.1:1/mcp", "TOKEN123", listed, nil, func(e llm.Event) { events = append(events, e) })
	return events, record, err
}

func TestKiroACPRunsATurnInThePrivateAgent(t *testing.T) {
	events, record, err := runKiroHelper(t, "ok")
	if err != nil {
		t.Fatal(err)
	}
	var text, thought strings.Builder
	done := false
	for _, e := range events {
		switch e.Kind {
		case llm.EventText:
			text.WriteString(e.Text)
		case llm.EventReasoning:
			thought.WriteString(e.Text)
		case llm.EventDone:
			done = true
		}
	}
	if text.String() != "hello" || thought.String() != "think" || !done {
		t.Fatalf("events = %+v", events)
	}
	if answer, _ := os.ReadFile(filepath.Join(record, "permission")); string(answer) != `{"outcome":{"optionId":"no","outcome":"selected"}}` {
		t.Fatalf("permission answer = %s", answer)
	}
	if deleted, _ := os.ReadFile(filepath.Join(record, "deleted")); string(deleted) != "s1" {
		t.Fatalf("deleted session = %q", deleted)
	}
}

func TestKiroACPStopsWhenThePrivateAgentIsNotInEffect(t *testing.T) {
	events, record, err := runKiroHelper(t, "default-agent")
	if err == nil || err.Error() != "cli: unsafe_config_unverifiable" || len(events) != 0 {
		t.Fatal(events, err)
	}
	if _, err := os.Stat(filepath.Join(record, "prompted")); err == nil {
		t.Fatal("a prompt was sent to Kiro's default agent")
	}
	if deleted, _ := os.ReadFile(filepath.Join(record, "deleted")); string(deleted) != "s1" {
		t.Fatalf("deleted session = %q", deleted)
	}
}

func TestKiroACPReportsASignedOutCLI(t *testing.T) {
	if _, _, err := runKiroHelper(t, "signed-out"); err == nil || err.Error() != "cli: login_required" {
		t.Fatal(err)
	}
}

func TestKiroACPStopsWhenMottysServerIsNotReached(t *testing.T) {
	timeout := kiroHandshakeTimeout
	kiroHandshakeTimeout = 2 * time.Second
	t.Cleanup(func() { kiroHandshakeTimeout = timeout })
	for _, mode := range []string{"mcp-failed", "mcp-silent", "exit-after-session"} {
		start := time.Now()
		_, record, err := runKiroHelper(t, mode)
		want := "cli: mcp_start_failed"
		if mode == "exit-after-session" {
			want = "cli: execution_failed"
			if time.Since(start) > time.Second+500*time.Millisecond {
				t.Fatal("an exited Kiro was waited for", time.Since(start))
			}
		}
		if err == nil || err.Error() != want {
			t.Fatal(mode, err)
		}
		if _, err := os.Stat(filepath.Join(record, "prompted")); err == nil {
			t.Fatal(mode, "a prompt was sent without Motty's tools")
		}
	}
}

func TestKiroACPReportsARefusal(t *testing.T) {
	if _, _, err := runKiroHelper(t, "refusal"); err == nil || err.Error() != "cli: refused" {
		t.Fatal(err)
	}
}

// TestKiroACPHelper stands in for `kiro-cli acp` and `kiro-cli chat
// --delete-session` when the tests above start the test binary.
func TestKiroACPHelper(t *testing.T) {
	mode := os.Getenv("MOTTY_KIRO_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)
	record := os.Getenv("MOTTY_KIRO_RECORD")
	args := os.Args[slices.Index(os.Args, "--")+1:]
	if i := slices.Index(args, "--delete-session"); i >= 0 {
		_ = os.WriteFile(filepath.Join(record, "deleted"), []byte(args[i+1]), 0o600)
		return
	}
	if mode == "signed-out" {
		os.Stderr.WriteString("error: You are not logged in, please log in with kiro-cli login\n")
		os.Exit(1)
	}
	if !slices.Equal(args, []string{"acp", "--agent", kiroAgent, "--model", "chat-one"}) {
		os.Exit(3)
	}
	if raw, err := os.ReadFile(filepath.Join(".kiro", "agents", kiroAgent+".json")); err != nil || !strings.Contains(string(raw), `"@motty_abc"`) || strings.Contains(string(raw), "TOKEN123") {
		os.Exit(4)
	}
	if os.Getenv(kiroTokenEnv) != "TOKEN123" {
		os.Exit(5)
	}
	out := json.NewEncoder(os.Stdout)
	send := func(v map[string]any) {
		v["jsonrpc"] = "2.0"
		_ = out.Encode(v)
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 4<<20)
	for in.Scan() {
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
			Result  json.RawMessage `json:"result"`
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || msg.JSONRPC != "2.0" {
			os.Exit(6)
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
				"mcpCapabilities": map[string]any{"http": true}, "promptCapabilities": map[string]any{"image": true}}}})
		case "session/new":
			if mode == "stall-login" {
				fmt.Println("Open this URL: https://example.com/start/#/device?user_code=AB-CD")
			}
			if mode == "stall" || mode == "stall-login" {
				continue
			}
			if mode == "bad-modes" {
				send(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "s1", "modes": "x"}})
				continue
			}
			var params struct {
				Servers []any `json:"mcpServers"`
			}
			if json.Unmarshal(msg.Params, &params) != nil || params.Servers == nil || len(params.Servers) != 0 {
				os.Exit(7)
			}
			agent := kiroAgent
			if mode == "default-agent" {
				agent = "kiro_default"
			}
			if mode == "mcp-failed" {
				send(map[string]any{"method": "_kiro.dev/mcp/server_init_failure", "params": map[string]any{"sessionId": "s1", "serverName": "other", "error": "401"}})
				send(map[string]any{"method": "_kiro.dev/mcp/server_init_failure", "params": map[string]any{"sessionId": "s1", "serverName": "motty_abc", "error": "401"}})
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "s1", "modes": map[string]any{"currentModeId": agent}}})
			if mode == "exit-after-session" {
				os.Exit(1)
			}
		case "session/prompt":
			_ = os.WriteFile(filepath.Join(record, "prompted"), nil, 0o600)
			update := func(session, kind, text string) {
				send(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": session, "update": map[string]any{
					"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}}})
			}
			update("s1", "agent_thought_chunk", "think")
			update("s1", "agent_message_chunk", "hel")
			update("other", "agent_message_chunk", "LEAK")
			send(map[string]any{"id": "perm", "method": "session/request_permission", "params": map[string]any{
				"toolCall": map[string]any{"title": "execute_bash"},
				"options":  []map[string]any{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}}}})
			if !in.Scan() {
				os.Exit(8)
			}
			var answer struct {
				Result json.RawMessage `json:"result"`
			}
			_ = json.Unmarshal(in.Bytes(), &answer)
			_ = os.WriteFile(filepath.Join(record, "permission"), answer.Result, 0o600)
			update("s1", "agent_message_chunk", "lo")
			stop := "end_turn"
			if mode == "refusal" {
				stop = "refusal"
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"stopReason": stop}})
		}
	}
}
