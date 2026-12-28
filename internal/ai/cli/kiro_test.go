package cli

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
)

func TestKiroAgentOffersOnlyMottysServer(t *testing.T) {
	dir := t.TempDir()
	if err := writeKiroAgent(dir, "motty_agent1", "motty_abc", "http://127.0.0.1:1234/mcp"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".kiro", "agents", "motty_agent1.json"))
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
	if agent.Name != "motty_agent1" || !slices.Equal(agent.Tools, []string{"@motty_abc"}) || !slices.Equal(agent.AllowedTools, []string{"@motty_abc"}) {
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
	if got := kiroArgs("motty_agent1", "default"); !slices.Equal(got, []string{"acp", "--agent", "motty_agent1"}) {
		t.Fatal(got)
	}
	if got := kiroArgs("motty_agent1", "claude-sonnet-5.5"); !slices.Equal(got, []string{"acp", "--agent", "motty_agent1", "--model", "claude-sonnet-5.5"}) {
		t.Fatal(got)
	}
}

func TestKiroAgentNameIsFreshPerRun(t *testing.T) {
	first, second := kiroAgentName(), kiroAgentName()
	if first == second || first == "motty" || !strings.HasPrefix(first, "motty_") || len(first) <= len("motty_") {
		t.Fatalf("agent names = %q, %q", first, second)
	}
}

func TestKiroRefusesEveryPermissionRequest(t *testing.T) {
	result, err := acpServe("session/request_permission", json.RawMessage(`{"toolCall":{"title":"execute_bash"},"options":[{"optionId":"a","kind":"allow_once"},{"optionId":"r","kind":"reject_once"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(result); string(got) != `{"outcome":{"optionId":"r","outcome":"selected"}}` {
		t.Fatalf("answer = %s", got)
	}
	result, _ = acpServe("session/request_permission", json.RawMessage(`{"options":[{"optionId":"a","kind":"allow_always"}]}`))
	if got, _ := json.Marshal(result); string(got) != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("answer without a reject option = %s", got)
	}
	if _, err := acpServe("fs/read_text_file", json.RawMessage(`{"path":"/etc/passwd"}`)); err == nil {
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
	timeout := acpHandshakeTimeout
	acpHandshakeTimeout = 500 * time.Millisecond
	t.Cleanup(func() { acpHandshakeTimeout = timeout })
	if _, _, err := runKiroHelper(t, "stall-login"); err == nil || err.Error() != "cli: login_required" {
		t.Fatal(err)
	}
	if _, _, err := runKiroHelper(t, "stall"); err == nil || err.Error() != "cli: start_timeout" {
		t.Fatal(err)
	}
}

func TestKiroACPDeletesASessionWithABadReply(t *testing.T) {
	_, record, err := runKiroHelper(t, "bad-modes")
	if err == nil || err.Error() != "cli: unsafe_config_unverifiable" {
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

func TestKiroModelsReportAnExpiredLoginWithoutStartingOne(t *testing.T) {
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

func TestKiroModelsBoundAListingThatStillPrompts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	timeout := kiroModelsTimeout
	kiroModelsTimeout = 500 * time.Millisecond
	t.Cleanup(func() { kiroModelsTimeout = timeout })
	start := time.Now()
	_, err := discoverModels(t.Context(), store.KindKiroCLI, modelHelper(t, store.KindKiroCLI, "prompting"))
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

func kiroUsesMCP(mode string) bool {
	switch mode {
	case "ok", "refusal", "cancel", "image":
		return true
	}
	return false
}

func newKiroMCP(t *testing.T) (endpoint, token string, listed <-chan struct{}) {
	t.Helper()
	token = mcp.GenerateToken()
	signal := make(chan struct{}, 1)
	server, err := mcp.New(mcp.Config{
		Token: token,
		Gate:  func() gate.Gate { return gate.Gate{} },
		OnToolsList: func() {
			select {
			case signal <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := mcp.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
		<-served
	})
	return "http://" + listener.Addr().String() + mcp.Path, token, signal
}

func runKiroHelperContext(ctx context.Context, t *testing.T, mode, input string, images []llm.Image) ([]llm.Event, string, error) {
	t.Helper()
	base, record := kiroHelper(t, mode)
	endpoint, token := "http://127.0.0.1:1/mcp", mcp.GenerateToken()
	var listed <-chan struct{} = make(chan struct{})
	if kiroUsesMCP(mode) {
		endpoint, token, listed = newKiroMCP(t)
	}
	var events []llm.Event
	err := runKiroACP(ctx, base, t.TempDir(), "chat-one", input, sessionName(), endpoint, token, listed, images, func(e llm.Event) { events = append(events, e) })
	return events, record, err
}

func runKiroHelper(t *testing.T, mode string) ([]llm.Event, string, error) {
	t.Helper()
	return runKiroHelperContext(t.Context(), t, mode, "hello?", nil)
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
	timeout := acpHandshakeTimeout
	acpHandshakeTimeout = 2 * time.Second
	t.Cleanup(func() { acpHandshakeTimeout = timeout })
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

func TestKiroACPSendsImagesInThePrompt(t *testing.T) {
	data := []byte("GIF89a-test-image")
	events, record, err := runKiroHelperContext(t.Context(), t, "image", "describe", []llm.Image{{MediaType: llm.ImageGIF, Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	done := false
	for _, event := range events {
		done = done || event.Kind == llm.EventDone
	}
	if !done {
		t.Fatalf("events = %+v", events)
	}
	raw, err := os.ReadFile(filepath.Join(record, "prompt"))
	if err != nil {
		t.Fatal(err)
	}
	var params struct {
		Prompt []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MimeType string `json:"mimeType"`
			Data     string `json:"data"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatal(err)
	}
	if len(params.Prompt) != 2 || params.Prompt[0].Type != "text" || params.Prompt[0].Text != "describe" ||
		params.Prompt[1].Type != "image" || params.Prompt[1].MimeType != llm.ImageGIF ||
		params.Prompt[1].Data != base64.StdEncoding.EncodeToString(data) {
		t.Fatalf("prompt = %s", raw)
	}
	if _, err := acpPromptBlocks("x", []llm.Image{{MediaType: llm.ImagePNG, Data: data}}); err == nil || err.Error() != "cli: invalid_image" {
		t.Fatalf("mismatched image media type: %v", err)
	}
}

func waitKiroFile(t *testing.T, path string) []byte {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			return data
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was not written", filepath.Base(path))
	return nil
}

func TestKiroACPCancellationStopsTheSessionAndDeletesIt(t *testing.T) {
	base, record := kiroHelper(t, "cancel")
	endpoint, token, listed := newKiroMCP(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	dir := t.TempDir()
	go func() {
		done <- runKiroACP(ctx, base, dir, "chat-one", "hello?", sessionName(), endpoint, token, listed, nil, func(llm.Event) {})
	}()
	waitKiroFile(t, filepath.Join(record, "prompted"))
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("run error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop after cancellation")
	}
	if deleted := string(waitKiroFile(t, filepath.Join(record, "deleted"))); deleted != "s1" {
		t.Fatalf("deleted session = %q", deleted)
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
		if i+1 >= len(args) {
			os.Exit(2)
		}
		_ = os.WriteFile(filepath.Join(record, "deleted"), []byte(args[i+1]), 0o600)
		return
	}
	if mode == "signed-out" {
		os.Stderr.WriteString("error: You are not logged in, please log in with kiro-cli login\n")
		os.Exit(1)
	}
	if len(args) != 5 || args[0] != "acp" || args[1] != "--agent" || args[3] != "--model" || args[4] != "chat-one" {
		os.Exit(3)
	}
	agent := args[2]
	if !strings.HasPrefix(agent, "motty_") || agent == "motty" || len(agent) <= len("motty_") {
		os.Exit(3)
	}
	raw, err := os.ReadFile(filepath.Join(".kiro", "agents", agent+".json"))
	if err != nil {
		os.Exit(4)
	}
	var config struct {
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
	if json.Unmarshal(raw, &config) != nil || config.Name != agent || config.IncludeMCPJSON == nil || *config.IncludeMCPJSON ||
		len(config.Resources) != 0 || len(config.Hooks) != 0 || len(config.MCPServers) != 1 {
		os.Exit(4)
	}
	var serverName, serverURL string
	for name, server := range config.MCPServers {
		serverName, serverURL = name, server.URL
		if server.Headers["Authorization"] != "Bearer ${env:"+kiroTokenEnv+"}" || server.Timeout != kiroToolTimeout {
			os.Exit(4)
		}
	}
	if !slices.Equal(config.Tools, []string{"@" + serverName}) || !slices.Equal(config.AllowedTools, []string{"@" + serverName}) {
		os.Exit(4)
	}
	token := os.Getenv(kiroTokenEnv)
	if token == "" || strings.Contains(string(raw), token) {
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
			if mode == "mcp-failed" {
				send(map[string]any{"method": "_kiro.dev/mcp/server_init_failure", "params": map[string]any{"sessionId": "s1", "serverName": "other", "error": "401"}})
				send(map[string]any{"method": "_kiro.dev/mcp/server_init_failure", "params": map[string]any{"sessionId": "s1", "serverName": serverName, "error": "401"}})
			}
			current := agent
			if mode == "default-agent" {
				current = "kiro_default"
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "s1", "modes": map[string]any{"currentModeId": current}}})
			if mode == "exit-after-session" {
				os.Exit(1)
			}
			if kiroUsesMCP(mode) {
				if err := kiroListTools(serverURL, token); err != nil {
					fmt.Fprintln(os.Stderr, "kiro helper tools/list failed:", err)
					os.Exit(10)
				}
			}
		case "session/prompt":
			_ = os.WriteFile(filepath.Join(record, "prompted"), nil, 0o600)
			_ = os.WriteFile(filepath.Join(record, "prompt"), msg.Params, 0o600)
			if mode == "cancel" {
				continue
			}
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

func kiroListTools(endpoint, token string) error {
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"tools"`) {
		return fmt.Errorf("status %d: %s", resp.StatusCode, body)
	}
	return nil
}
