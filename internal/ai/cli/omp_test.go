package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func TestOmpArgsSwitchOffEverythingButTheSessionsServers(t *testing.T) {
	got := ompArgs("p/chat-one", "/run/sessions", "motty_abc")
	for _, flag := range []string{"--no-tools", "--no-extensions", "--no-skills", "--no-rules", "--no-context-files", "--no-lsp", "--no-title", "--offline"} {
		if !slices.Contains(got, flag) {
			t.Fatal("missing", flag, got)
		}
	}
	if i := slices.Index(got, "--only-mcp"); i < 0 || got[i+1] != "motty_abc" {
		t.Fatal(got)
	}
	if i := slices.Index(got, "--session-dir"); i < 0 || got[i+1] != "/run/sessions" {
		t.Fatal(got)
	}
	if i := slices.Index(got, "--approval-mode"); i < 0 || got[i+1] != "write" {
		t.Fatal(got)
	}
	if i := slices.Index(got, "--model"); i < 0 || got[i+1] != "p/chat-one" || got[len(got)-1] != "acp" {
		t.Fatal(got)
	}
	if slices.Contains(ompArgs("default", "/s", "motty_abc"), "--model") || slices.Contains(ompArgs("", "/s", "motty_abc"), "--model") {
		t.Fatal("default model passed")
	}
	for _, flag := range adapters[store.KindOmpCLI].required {
		if !slices.Contains(got, flag) {
			t.Fatal("required but unused:", flag)
		}
	}
}

func TestParseOmpModels(t *testing.T) {
	got, err := parseOmpModels([]byte(`{"models":[{"provider":"p","kind":"chat","id":"chat-one","selector":"p/chat-one","name":"Chat One"},` +
		`{"provider":"p","kind":"chat","id":"chat-two","selector":"p/chat-two","name":"p/chat-two"},` +
		`{"provider":"p","kind":"embedding","id":"embed","selector":"p/embed","name":"Embed"},` +
		`{"provider":"p","kind":"chat","id":"chat-one","selector":"p/chat-one","name":"Again"}]}`))
	if err != nil || len(got) != 2 || got[0] != (llm.ModelInfo{ID: "p/chat-one", DisplayName: "Chat One"}) || got[1] != (llm.ModelInfo{ID: "p/chat-two"}) {
		t.Fatal(got, err)
	}
	if _, err := parseOmpModels([]byte(`{"models":[]}`)); err == nil || err.Error() != "cli: login_required" {
		t.Fatal("no credentials", err)
	}
	if _, err := parseOmpModels([]byte(`oops`)); !errors.Is(err, errModelDiscovery) {
		t.Fatal(err)
	}
}

func TestValidateOmpACP(t *testing.T) {
	if validateOmpACP([]byte("Run omp as an ACP (Agent Client Protocol) server over stdio\n")).reason != "" {
		t.Fatal("acp rejected")
	}
	if validateOmpACP([]byte("Usage: omp [COMMAND]\n")).reason == "" {
		t.Fatal("missing acp accepted")
	}
}

func runOmpHelper(t *testing.T, mode string) ([]llm.Event, string, string, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	record := t.TempDir()
	dir := t.TempDir()
	base := command{program: exe, args: []string{"-test.run=^TestOmpACPHelper$", "--"}, env: []string{"MOTTY_OMP_HELPER=" + mode, "MOTTY_OMP_RECORD=" + record, "GORACE=atexit_sleep_ms=0"}}
	listed := make(chan struct{})
	close(listed)
	var events []llm.Event
	err = runOmpACP(t.Context(), base, dir, "p/chat-one", "hello?", "motty_abc", "http://127.0.0.1:1/mcp", "TOKEN123", listed, nil, func(e llm.Event) { events = append(events, e) })
	return events, record, dir, err
}

func TestOmpACPRunsATurnWithMottysServer(t *testing.T) {
	events, record, dir, err := runOmpHelper(t, "ok")
	if err != nil {
		t.Fatal(err)
	}
	var text, thought strings.Builder
	for _, e := range events {
		switch e.Kind {
		case llm.EventText:
			text.WriteString(e.Text)
		case llm.EventReasoning:
			thought.WriteString(e.Text)
		}
	}
	if text.String() != "hello" || thought.String() != "think" || events[len(events)-1].Kind != llm.EventDone {
		t.Fatalf("events = %+v", events)
	}
	if sessions, _ := os.ReadFile(filepath.Join(record, "sessions")); string(sessions) != filepath.Join(dir, "omp-sessions") {
		t.Fatalf("sessions in %q", sessions)
	}
	if info, err := os.Stat(filepath.Join(dir, "omp-sessions")); err != nil || !info.IsDir() {
		t.Fatal("no private session directory", err)
	}
	if permission, _ := os.ReadFile(filepath.Join(record, "permission")); !strings.Contains(string(permission), `"no"`) {
		t.Fatalf("permission answer = %s", permission)
	}
}

func TestOmpACPReportsMissingCredentialsAsALogin(t *testing.T) {
	if _, _, _, err := runOmpHelper(t, "no-model"); err == nil || err.Error() != "cli: login_required" {
		t.Fatal(err)
	}
}

// TestOmpACPHelper is a fake omp ACP agent.
func TestOmpACPHelper(t *testing.T) {
	mode := os.Getenv("MOTTY_OMP_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)
	record := os.Getenv("MOTTY_OMP_RECORD")
	args := os.Args[slices.Index(os.Args, "--")+1:]
	if len(args) == 0 || args[len(args)-1] != "acp" || !slices.Contains(args, "--no-tools") {
		os.Exit(3)
	}
	if i := slices.Index(args, "--only-mcp"); i < 0 || i+1 >= len(args) || args[i+1] != "motty_abc" {
		os.Exit(9)
	}
	if i := slices.Index(args, "--session-dir"); i >= 0 {
		_ = os.WriteFile(filepath.Join(record, "sessions"), []byte(args[i+1]), 0o600)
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
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil {
			os.Exit(6)
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
				"mcpCapabilities": map[string]any{"http": true}, "promptCapabilities": map[string]any{"image": true}}}})
		case "session/new":
			var params struct {
				Servers []struct {
					Type    string `json:"type"`
					Name    string `json:"name"`
					URL     string `json:"url"`
					Headers []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"headers"`
				} `json:"mcpServers"`
			}
			if json.Unmarshal(msg.Params, &params) != nil || len(params.Servers) != 1 || params.Servers[0].Type != "http" || params.Servers[0].Name != "motty_abc" ||
				params.Servers[0].URL != "http://127.0.0.1:1/mcp" || len(params.Servers[0].Headers) != 1 || params.Servers[0].Headers[0].Value != "Bearer TOKEN123" {
				os.Exit(7)
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "01a2a79c-2990-7552-a6ec-150627400f0b"}})
		case "session/prompt":
			if mode == "no-model" {
				send(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32603, "message": "Internal error", "data": map[string]any{
					"details": "No model selected.\n\nUse /login, set an API key environment variable, or create agent.db"}}})
				continue
			}
			update := func(kind, text string) {
				send(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": "01a2a79c-2990-7552-a6ec-150627400f0b", "update": map[string]any{
					"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}}})
			}
			update("agent_thought_chunk", "think")
			update("agent_message_chunk", "hel")
			send(map[string]any{"id": "perm", "method": "session/request_permission", "params": map[string]any{
				"toolCall": map[string]any{"title": "bash", "kind": "execute"},
				"options":  []map[string]any{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}}}})
			if !in.Scan() {
				os.Exit(8)
			}
			var answer struct {
				Result json.RawMessage `json:"result"`
			}
			_ = json.Unmarshal(in.Bytes(), &answer)
			_ = os.WriteFile(filepath.Join(record, "permission"), answer.Result, 0o600)
			update("agent_message_chunk", "lo")
			send(map[string]any{"id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}
