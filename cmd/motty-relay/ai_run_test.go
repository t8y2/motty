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
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
)

func TestRelayToolsReconstructOnlyKnownInAppSpecs(t *testing.T) {
	out := relayTools([]string{tools.NameWebSearch, tools.NameNoteQuery, "invented"})
	if len(out) != 2 || out[0].Name != tools.NameNoteQuery || out[1].Name != tools.NameWebSearch || len(out[1].Schema) == 0 {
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
