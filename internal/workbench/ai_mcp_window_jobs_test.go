package workbench

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/tools"
)

// A terminal_start job from the HTTP main token belongs to the window: its
// w<window>: job id must route terminal_poll and terminal_stop back to that
// window, not to the private SSH host backend.
func TestDesktopMCPWindowJobsRouteByID(t *testing.T) {
	w := newIntegratedExecWorld(t, "ops$ ")
	state := w.state
	session := &state.sessions[0]
	hostID := session.savedCatalogID()
	state.agentHosts = map[string]bool{hostID: true}
	setDesktopMCPMode(t, state.options.AIStorePath, "allow-all")
	hub := NewAIHub(state.options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	post := desktopHTTPPost(t, state, hub.Address(), state.ai.mcpToken)
	init := post("", "initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"window-jobs","version":"1"}}`)
	if init.sid == "" {
		t.Fatal("no MCP session")
	}
	call := func(name, args string) desktopHTTPResult {
		t.Helper()
		return post(init.sid, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args))
	}

	handle := hubHandle(1, sessionHandle(session.ID))
	start := call(tools.NameTerminalStart, fmt.Sprintf(`{"session":%q,"command":"echo window-job"}`, handle))
	if start.isError {
		t.Fatalf("terminal_start: %s", start.text)
	}
	label := strings.LastIndex(start.text, "[job ")
	if label < 0 {
		t.Fatalf("terminal_start result has no job label: %q", start.text)
	}
	id, _, ok := strings.Cut(start.text[label+len("[job "):], ": ")
	if !ok || !strings.HasPrefix(id, "w1:") {
		t.Fatalf("window job id %q has no w<window>: prefix", id)
	}
	jobArgs := fmt.Sprintf(`{"job_id":%q}`, id)
	if poll := call(tools.NameTerminalPoll, jobArgs); poll.isError || !strings.Contains(poll.text, "[job "+id) {
		t.Fatalf("terminal_poll did not reach the window job: %s", poll.text)
	}
	if stop := call(tools.NameTerminalStop, jobArgs); stop.isError || !strings.Contains(stop.text, "[job "+id) {
		t.Fatalf("terminal_stop did not reach the window job: %s", stop.text)
	}
}

type desktopHTTPResult struct {
	sid     string
	text    string
	isError bool
	err     error
}

func desktopHTTPPost(t *testing.T, state *State, address, token string) func(string, string, string) desktopHTTPResult {
	t.Helper()
	client := &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	return func(sid, method, params string) desktopHTTPResult {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)
		done := make(chan desktopHTTPResult, 1)
		go func() {
			request, err := http.NewRequest(http.MethodPost, address, strings.NewReader(body))
			if err != nil {
				done <- desktopHTTPResult{err: err}
				return
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer "+token)
			if sid != "" {
				request.Header.Set("Mcp-Session-Id", sid)
			}
			response, err := client.Do(request)
			if err != nil {
				done <- desktopHTTPResult{err: err}
				return
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err != nil {
				done <- desktopHTTPResult{err: err}
				return
			}
			var out struct {
				Result struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
					IsError bool `json:"isError"`
				} `json:"result"`
				Error json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal(data, &out); err != nil {
				done <- desktopHTTPResult{err: fmt.Errorf("HTTP %d: %s", response.StatusCode, data)}
				return
			}
			result := desktopHTTPResult{sid: response.Header.Get("Mcp-Session-Id"), isError: out.Result.IsError || len(out.Error) != 0 || response.StatusCode != http.StatusOK}
			if len(out.Result.Content) > 0 {
				result.text = out.Result.Content[0].Text
			}
			if len(out.Error) != 0 {
				result.text = string(out.Error)
			}
			done <- result
		}()
		deadline := time.NewTimer(6 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case response := <-done:
				if response.err != nil {
					t.Fatal(response.err)
				}
				return response
			case <-ticker.C:
				state.Wake()
			case <-deadline.C:
				t.Fatal("HTTP MCP call did not finish")
			}
		}
	}
}
