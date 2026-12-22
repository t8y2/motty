package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"motty/internal/ai/agent"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/tools"
)

func TestRelayToolsReconstructOnlyKnownInAppSpecs(t *testing.T) {
	out := relayTools([]string{tools.NameWebSearch, tools.NameNoteQuery, tools.NameToolOutputRead, "invented"})
	if len(out) != 3 || out[0].Name != tools.NameNoteQuery || out[1].Name != tools.NameWebSearch || out[2].Name != tools.NameToolOutputRead || len(out[1].Schema) == 0 {
		t.Fatalf("wrong catalog: %+v", out)
	}
	if relayTools(nil) != nil || len(relayTools([]string{})) != 0 {
		t.Fatal("nil/empty semantics changed")
	}
}

func TestAIRunHostsAgentLoopOnRelay(t *testing.T) {
	var requests atomic.Int32
	var auth atomic.Value
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Tools []json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Tools) != 1 {
			t.Errorf("provider received %d tools, error %v", len(body.Tools), err)
		}
		auth.Store(r.Header.Get("Authorization"))
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"terminal_exec\",\"arguments\":\"{\\\"command\\\":\\\"ls\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done from the relay\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":5}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()

	upgrader := &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(&aiRunServer{Upgrader: upgrader}).ServeHTTP(w, r)
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	start := agent.RemoteStart{
		Limits:     modelcatalog.Limits{Context: 32768, Output: 2048},
		Projection: contextmgr.Projection{Provider: "p1"},
		AutoPrune:  true, Tools: []string{tools.NameTerminalExec},
		Provider: agent.RemoteProvider{
			ID: "p1", Kind: "openai", BaseURL: provider.URL + "/v1", APIKey: "relay-test-key",
		},
		Model:  "test-model",
		System: "You are a test.",
		Mode:   agent.ModeAgent,
		History: []agent.RemoteMessage{
			{Role: llm.RoleUser, Text: "hi"},
			{Role: llm.RoleAssistant, Text: "hello"},
		},
		UserText:      "run ls",
		StepTimeoutMS: int64(10 * time.Second / time.Millisecond),
	}
	data, _ := json.Marshal(agent.RemoteClientMessage{Type: "start", Start: &start})
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		t.Fatal(err)
	}

	var toolStarted, toolDone bool
	requestsMeasured := 0
	var finalText string
	var toolResult string
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read /ai/run: %v", err)
		}
		var message agent.RemoteServerMessage
		if err := json.Unmarshal(payload, &message); err != nil {
			t.Fatal(err)
		}
		switch message.Type {
		case "request":
			if message.Snapshot == nil || message.Snapshot.Window != 32768 || message.Usage == nil {
				t.Fatalf("missing request accounting: %+v", message)
			}
			requestsMeasured++
		case "event":
			if message.Event == nil {
				continue
			}
			switch message.Event.Kind {
			case agent.EventToolStart:
				if message.Event.Call.Name == "terminal_exec" {
					toolStarted = true
				}
			case agent.EventToolDone:
				if message.Event.Call.Name == "terminal_exec" {
					toolDone = true
					toolResult = message.Event.Result.Text
				}
			case agent.EventText:
				finalText += message.Event.Text
			}
		case "tool":
			if message.Name != "terminal_exec" || !strings.Contains(message.Args, `"command":"ls"`) {
				t.Fatalf("tool request = %+v", message)
			}
			reply, _ := json.Marshal(agent.RemoteToolResult(message.ID, gate.Result{Text: "file1\nfile2"}))
			if err := conn.WriteMessage(websocket.TextMessage, reply); err != nil {
				t.Fatal(err)
			}
		case "done":
			if requestsMeasured != 2 {
				t.Fatalf("measured %d requests, want 2", requestsMeasured)
			}
			if message.Error != "" || message.Canceled {
				t.Fatalf("done = %+v", message)
			}
			if requests.Load() != 2 {
				t.Fatalf("provider requests = %d, want 2 (tool round then final answer)", requests.Load())
			}
			if got, _ := auth.Load().(string); got != "Bearer relay-test-key" {
				t.Fatalf("provider Authorization = %q, want the relay's bearer key", got)
			}
			if !toolStarted || !toolDone || toolResult != "file1\nfile2" {
				t.Fatalf("tool events: started=%v done=%v result=%q", toolStarted, toolDone, toolResult)
			}
			if finalText != "done from the relay" {
				t.Fatalf("streamed text = %q", finalText)
			}
			decoded := agent.DecodeMessages(message.Messages)
			if len(decoded) < 4 {
				t.Fatalf("returned messages = %+v", decoded)
			}
			foundFinal := false
			foundTool := false
			for _, msg := range decoded {
				if msg.Role == llm.RoleTool && msg.Text == "file1\nfile2" {
					foundTool = true
				}
				if msg.Role == llm.RoleAssistant && msg.Text == "done from the relay" {
					foundFinal = true
				}
			}
			if !foundTool || !foundFinal {
				t.Fatalf("returned messages missing tool or final: %+v", decoded)
			}
			return
		}
	}
}

func TestAIRunCompactionCallbacks(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("reject=%v", reject), func(t *testing.T) {
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch requests.Add(1) {
				case 1:
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"message":"context_length_exceeded"}}`)
				case 2:
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"goal\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n")
				default:
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"finished\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":3}}\n\ndata: [DONE]\n\n")
				}
			}))
			defer provider.Close()
			upgrader := &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				(&aiRunServer{Upgrader: upgrader}).ServeHTTP(w, r)
			}))
			defer server.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			start := agent.RemoteStart{
				Provider: agent.RemoteProvider{Kind: "openai", BaseURL: provider.URL + "/v1"},
				Model:    "m", Mode: agent.ModeAgent, NoTools: true, AutoCompact: true, AutoPrune: true,
				Tools:  []string{tools.NameNoteQuery},
				Limits: modelcatalog.Limits{Context: 8192, Output: 1024}, MaxTokens: 1024,
				History: agent.EncodeMessages([]llm.Message{
					{Role: llm.RoleUser, Text: strings.Repeat("old ", 500)},
					{Role: llm.RoleAssistant, Text: "one"},
					{Role: llm.RoleUser, Text: "second"}, {Role: llm.RoleAssistant, Text: "two"},
					{Role: llm.RoleUser, Text: "third"}, {Role: llm.RoleAssistant, Text: "three"},
				}), UserText: "next",
			}
			send := func(message agent.RemoteClientMessage) {
				t.Helper()
				data, err := json.Marshal(message)
				if err != nil {
					t.Fatal(err)
				}
				if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
					t.Fatal(err)
				}
			}
			send(agent.RemoteClientMessage{Type: "start", Start: &start})
			var before, checkpoint, compactUsage, active, inactive, measured bool
			for {
				_, data, err := conn.ReadMessage()
				if err != nil {
					t.Fatal(err)
				}
				var message agent.RemoteServerMessage
				if err := json.Unmarshal(data, &message); err != nil {
					t.Fatal(err)
				}
				switch message.Type {
				case "before_compact":
					before = message.Count > 0
					send(agent.RemoteClientMessage{Type: "callback_result", ID: message.ID})
				case "compacting":
					if message.Active {
						active = true
					} else {
						inactive = true
					}
				case "compact_usage":
					compactUsage = message.Usage != nil && message.Usage.InputTokens == 100
				case "checkpoint":
					checkpoint = message.Checkpoint != nil && message.Checkpoint.Count > 0 && len(message.Checkpoint.Events) == 1
					reply := agent.RemoteClientMessage{Type: "callback_result", ID: message.ID}
					if reject {
						reply.Error = "stale checkpoint"
					}
					send(reply)
				case "request":
					measured = message.Snapshot != nil && message.Usage != nil && message.Usage.InputTokens == 50
				case "done":
					if !before || !checkpoint || !compactUsage || !active || !inactive {
						t.Fatalf("callbacks missing: before=%v checkpoint=%v usage=%v active=%v inactive=%v requests=%d", before, checkpoint, compactUsage, active, inactive, requests.Load())
					}
					if reject && (message.Error == "" || requests.Load() != 2 || measured) {
						t.Fatalf("rejected checkpoint continued: %+v requests=%d", message, requests.Load())
					}
					if !reject && (message.Error != "" || requests.Load() != 3 || !measured) {
						t.Fatalf("compaction did not finish: %+v requests=%d measured=%v", message, requests.Load(), measured)
					}
					return
				}
			}
		})
	}
}
