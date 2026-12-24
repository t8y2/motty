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

func TestRelayModelRetry(t *testing.T) {
	for _, mode := range []string{"switch", "decline", "cancel", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			var attempts, backups atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 && mode == "switch" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"terminal_exec","arguments":"{\"command\":\"ls\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
					return
				}
				status := 503
				if mode == "switch" {
					status = 429
				}
				http.Error(w, `{"error":{"code":"quota"}}`, status)
			}))
			defer primary.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				backups.Add(1)
				var req struct {
					Model    string
					Messages []struct{ Role, Content string }
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "fallback" || r.Header.Get("Authorization") != "Bearer backup-key" || len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Content != "saved-result" {
					t.Error("missing backup credentials, model or tool checkpoint")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"success"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}))
			defer backup.Close()
			server := httptest.NewServer(&aiRunServer{Upgrader: &websocket.Upgrader{}})
			defer server.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			send := func(m agent.RemoteClientMessage) {
				t.Helper()
				if err := conn.WriteJSON(m); err != nil {
					t.Fatal(err)
				}
			}
			send(agent.RemoteClientMessage{Type: "start", Start: &agent.RemoteStart{RetryModel: mode != "legacy", Provider: agent.RemoteProvider{Kind: "openai", BaseURL: primary.URL + "/v1", APIKey: "fake"}, Model: "primary", UserText: "run ls", Mode: agent.ModeAgent}})
			tools, retries := 0, 0
			for {
				var msg agent.RemoteServerMessage
				if err := conn.ReadJSON(&msg); err != nil {
					t.Fatal(err)
				}
				switch msg.Type {
				case "tool":
					tools++
					send(agent.RemoteToolResult(msg.ID, gate.Result{Text: "saved-result"}))
				case "retry":
					retries++
					if retries > 1 || mode == "legacy" || msg.Failure == nil || msg.Failure.Code != "quota" || msg.Partial {
						t.Fatalf("unexpected decision: %+v", msg)
					}
					reply := agent.RemoteClientMessage{Type: "retry_result", ID: msg.ID}
					if mode == "switch" {
						if msg.Failure.HTTP != 429 {
							t.Fatal(msg.Failure)
						}
						reply.Retry = &agent.RemoteRetry{Provider: agent.RemoteProvider{Kind: "openai", BaseURL: backup.URL + "/v1", APIKey: "backup-key"}, Model: "fallback"}
					} else if msg.Failure.HTTP != 503 {
						t.Fatal(msg.Failure)
					}
					if mode == "cancel" {
						reply = agent.RemoteCancel()
					}
					send(reply)
				case "done":
					if mode != "legacy" && retries != 1 {
						t.Fatal("missing retry request")
					}
					if mode == "switch" {
						if msg.Error != "" || tools != 1 || attempts.Load() != 2 || backups.Load() != 1 || len(msg.Messages) == 0 || msg.Messages[len(msg.Messages)-1].Text != "success" {
							t.Fatalf("retry lost checkpoint: %+v", msg)
						}
					} else if backups.Load() != 0 || (mode == "cancel" && !msg.Canceled) || (mode != "cancel" && !strings.Contains(msg.Error, "503")) {
						t.Fatalf("unexpected completion: %+v", msg)
					}
					return
				}
			}
		})
	}
}
