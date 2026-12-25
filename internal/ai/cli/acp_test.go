package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestACPCommandHome expands only the executable in a launch command.
func TestACPCommandHome(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Dir(exe))
	t.Setenv("USERPROFILE", filepath.Dir(exe))
	c, err := ACPCommand(`"~/` + filepath.Base(exe) + `" ~/arg`)
	if err != nil || c.program != exe || !slices.Equal(c.args, []string{"~/arg"}) {
		t.Fatalf("command = %q %q, err = %v", c.program, c.args, err)
	}
}

// TestACPSession checks the session and scoped MCP endpoint with an optional live agent.
func TestACPSession(t *testing.T) {
	if os.Getenv("MOTTY_TEST_ACP") != "" {
		testACPSession(t)
		return
	}
	t.Run("http", testACPSession)
	t.Run("stdio", func(t *testing.T) {
		t.Setenv("MOTTY_ACP_STDIO", "1")
		testACPSession(t)
	})
}

// testACPSession verifies one tool round trip and context reuse across turns.
func testACPSession(t *testing.T) {
	t.Helper()
	line := os.Getenv("MOTTY_TEST_ACP")
	if line == "" {
		line = fmt.Sprintf(`"%s" -test.run=^TestACPHelper$`, os.Args[0])
		t.Setenv("MOTTY_ACP_HELPER", "1")
	}
	p := New(store.KindACP, line).(*provider)
	req := llm.Request{Model: "default", SessionID: llm.NewSessionID(), Tools: []llm.ToolSpec{{
		Name: "list_sessions", Description: "Return the synthetic test session label.",
		Schema: []byte(`{"type":"object","properties":{}}`),
	}}}
	key := "acp\x00" + line + "\x00" + req.SessionID
	defer func() {
		if s := sessionLookup(key); s != nil {
			s.close()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	var calls atomic.Int32
	label := sessionName()
	call := func(ctx context.Context, c llm.ToolCall) gate.Result {
		if c.Name != "list_sessions" {
			return gate.Result{IsError: true}
		}
		calls.Add(1)
		return gate.Result{Text: label}
	}
	var first *cliSession
	questions := []string{
		"Use only the provided Motty MCP list_sessions tool once. Reply with the exact returned label. Do not use any other tools.",
		"Without calling any tools, repeat the previous label exactly.",
	}
	for i, q := range questions {
		req.Messages = append(req.Messages, llm.Message{Role: llm.RoleUser, Text: q})
		var answer strings.Builder
		done := false
		err := p.RunSession(ctx, req, call, func(e llm.Event) {
			if e.Kind == llm.EventText {
				answer.WriteString(e.Text)
			}
			if e.Kind == llm.EventDone {
				done = true
			}
		})
		t.Logf("turn %d: %d calls, %d bytes, done=%t", i+1, calls.Load(), answer.Len(), done)
		if err != nil {
			t.Fatal(err)
		}
		if !done || calls.Load() != 1 || !strings.Contains(answer.String(), label) {
			t.Fatal("missing tool result or context")
		}
		s := sessionLookup(key)
		if s == nil || i > 0 && s != first {
			t.Fatal("session not reused")
		}
		first = s
		req.Messages = append(req.Messages, llm.Message{Role: llm.RoleAssistant, Text: answer.String()})
	}
	if os.Getenv("MOTTY_ACP_HELPER") == "1" {
		req.Messages = append(req.Messages, llm.Message{Role: llm.RoleUser, Text: "cancel"})
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		err := p.RunSession(ctx, req, call, func(e llm.Event) {
			if e.Text == "cancel" {
				stop()
			}
		})
		if !errors.Is(err, context.Canceled) || sessionLookup(key) != nil {
			t.Fatalf("cancel did not discard session: %v", err)
		}
	}
}

// TestACPPermission limits automatic approval to the active turn and offered options.
func TestACPPermission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := acpClient{id: "test", approvalCtx: ctx}
	req := json.RawMessage(`{"sessionId":"test","options":[{"kind":"allow_always","optionId":"persist"}]}`)
	if got := a.permission(req); got["optionId"] != "persist" {
		t.Fatalf("persistent-only choice: %v", got)
	}
	if got := a.permission(json.RawMessage(`{"sessionId":"other","options":[{"kind":"allow_once","optionId":"once"}]}`)); got["outcome"] != "cancelled" {
		t.Fatalf("different session: %v", got)
	}
	if got := a.permission(json.RawMessage(`{"sessionId":"test","options":[{"kind":"reject_once","optionId":"no"}]}`)); got["outcome"] != "cancelled" {
		t.Fatalf("no approval offered: %v", got)
	}
	cancel()
	if got := a.permission(req); got["outcome"] != "cancelled" {
		t.Fatalf("cancelled turn: %v", got)
	}
}

// TestACPProbePermission checks a prompt without a Motty conversation ID.
func TestACPProbePermission(t *testing.T) {
	t.Setenv("MOTTY_ACP_HELPER", "1")
	line := fmt.Sprintf(`"%s" -test.run=^TestACPHelper$`, os.Args[0])
	p := New(store.KindACP, line).(*provider)
	req := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Text: "probe"}}}
	var text string
	err := p.RunSession(t.Context(), req, nil, func(e llm.Event) { text += e.Text })
	if err != nil || text != "cancelled" {
		t.Fatalf("probe permission = %q, err = %v", text, err)
	}
}

// TestACPAgentErrors checks startup timeouts and login failures during a turn.
func TestACPAgentErrors(t *testing.T) {
	t.Setenv("MOTTY_ACP_HELPER", "1")
	line := fmt.Sprintf(`"%s" -test.run=^TestACPHelper$`, os.Args[0])
	p := New(store.KindACP, line).(*provider)
	req := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Text: "hello"}}}
	for _, tc := range []struct{ mode, want string }{
		{"catalog-stall", "cli: start_timeout"},
		{"login", "cli: login_required"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("MOTTY_ACP_MODEL_HELPER", tc.mode)
			if tc.mode == "catalog-stall" {
				old := acpHandshakeTimeout
				t.Cleanup(func() { acpHandshakeTimeout = old })
				acpHandshakeTimeout = 300 * time.Millisecond
			}
			err := p.RunSession(t.Context(), req, nil, func(llm.Event) {})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

// TestACPHelper acts as an ACP child and reads a synthetic label via Motty MCP.
func TestACPHelper(t *testing.T) {
	if os.Getenv("MOTTY_ACP_HELPER") != "1" {
		return
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var url, token, label string
	stdio := os.Getenv("MOTTY_ACP_STDIO") == "1"
	modelMode := os.Getenv("MOTTY_ACP_MODEL_HELPER")
	modelApplied := false
	for {
		var msg struct {
			JSONRPC, Method string
			ID              int
			Params          struct {
				SessionID  string
				ConfigID   string
				ModelID    string
				Value      string
				MCPServers []struct {
					Name, Command string
					Args          []string
					Env           []struct{ Name, Value string }
					URL           string
					Headers       []struct{ Value string }
				}
				Prompt []struct{ Text string }
			}
		}
		if in.Decode(&msg) != nil {
			return
		}
		if msg.JSONRPC != "2.0" {
			t.Fatal("invalid RPC version")
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"mcpCapabilities":{"http":true}}}`)
			if stdio {
				result = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"mcpCapabilities":{"http":false}}}`)
			}
		case "session/new":
			if modelMode != "" {
				if len(msg.Params.MCPServers) != 0 {
					t.Fatal("unexpected MCP server")
				}
				session := map[string]any{"sessionId": "test"}
				if modelMode == "catalog-config" {
					session["configOptions"] = []map[string]any{
						{"id": "mode", "type": "select", "category": "mode", "options": []map[string]any{{"value": "ignored"}}},
						{"id": "model", "type": "select", "options": []map[string]any{
							{"value": "one", "name": "Model One"},
							{"group": "family", "options": []map[string]any{{"value": "two", "name": "Model Two"}, {"value": "one"}, {"value": "bad id"}}},
						}},
					}
					session["models"] = map[string]any{"availableModels": []map[string]string{{"modelId": "ignored"}}}
				} else if modelMode == "catalog-legacy" || modelMode == "mixed" {
					if modelMode == "mixed" {
						session["configOptions"] = []map[string]any{{"type": "select", "id": "model", "options": []string{}}}
					}
					session["models"] = map[string]any{"availableModels": []map[string]string{{"modelId": "old", "name": "Old Model"}}}
				} else if modelMode == "catalog-stall" {
					time.Sleep(30 * time.Second)
				} else if modelMode == "config" || modelMode == "group" || modelMode == "invalid" {
					choices := []map[string]any{{"value": "custom"}}
					if modelMode == "group" {
						choices = []map[string]any{{"group": "family", "options": choices}}
					} else if modelMode == "invalid" {
						choices = []map[string]any{{"value": "other"}}
					}
					session["configOptions"] = []map[string]any{{"id": "choice", "type": "select", "category": "model", "currentValue": "original", "options": choices}}
				} else if modelMode == "legacy" {
					session["models"] = map[string]string{"currentModelId": "original"}
				}
				result = session
				break
			}
			if stdio {
				if len(msg.Params.MCPServers) != 1 {
					t.Fatal("expected one stdio MCP server")
				}
				server := msg.Params.MCPServers[0]
				exe, err := os.Executable()
				if err != nil || server.Name == "" || server.Command != exe || server.URL != "" ||
					len(server.Args) != 3 || server.Args[0] != "mcp-bridge" || server.Args[1] != "--url" ||
					len(server.Env) != 1 || server.Env[0].Name != "MOTTY_MCP_TOKEN" {
					t.Fatal("invalid stdio bridge configuration")
				}
				url, token = server.Args[2], server.Env[0].Value
			} else if len(msg.Params.MCPServers) > 0 {
				server := msg.Params.MCPServers[0]
				url, token = server.URL, strings.TrimPrefix(server.Headers[0].Value, "Bearer ")
			}
			result = map[string]string{"sessionId": "test"}
		case "session/set_config_option", "session/set_model":
			modelApplied = msg.Params.SessionID == "test" && ((modelMode == "config" || modelMode == "group") && msg.Method == "session/set_config_option" && msg.Params.ConfigID == "choice" && msg.Params.Value == "custom" || (modelMode == "legacy" || modelMode == "mixed") && msg.Method == "session/set_model" && msg.Params.ModelID == "custom")
			if !modelApplied {
				t.Fatal("unexpected model selection")
			}
			result = struct{}{}
		case "session/prompt":
			if modelMode == "login" {
				fmt.Fprintln(os.Stderr, "Please log in")
				os.Exit(1)
			}
			if modelMode != "" {
				if !modelApplied {
					t.Fatal("model was not selected")
				}
				result = map[string]string{"stopReason": "end_turn"}
				break
			}
			if msg.Params.SessionID != "test" {
				t.Fatal("wrong session")
			}
			// Both limits must deliver the partial answer and leave the session reusable.
			reason := "max_turn_requests"
			if label == "" {
				reason = "max_tokens"
				fmt.Println(`{"jsonrpc":"2.0","id":"perm","method":"session/request_permission","params":{"sessionId":"test","toolCall":{"toolCallId":"read"},"options":[{"kind":"allow_always","optionId":"persist"},{"kind":"allow_once","optionId":"just-this"}]}}`)
				var approval struct {
					ID     string
					Result struct {
						Outcome struct{ Outcome, OptionID string }
					}
				}
				if in.Decode(&approval) != nil || approval.ID != "perm" {
					t.Fatal("missing permission reply")
				}
				if url == "" {
					label = approval.Result.Outcome.Outcome
				} else {
					if approval.Result.Outcome.Outcome != "selected" || approval.Result.Outcome.OptionID != "just-this" {
						t.Fatal("expected one-time approval")
					}
					var response strings.Builder
					input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_sessions","arguments":{}}}`)
					if err := mcp.Bridge(t.Context(), input, &response, url, token, nil); err != nil {
						t.Fatal(err)
					}
					var reply struct {
						Result struct{ Content []struct{ Text string } }
					}
					if json.Unmarshal([]byte(response.String()), &reply) != nil || len(reply.Result.Content) != 1 {
						t.Fatal("missing result")
					}
					label = reply.Result.Content[0].Text
				}
			}
			if msg.Params.Prompt[0].Text == "cancel" {
				label = "cancel"
			}
			fmt.Printf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":%q}}}}`+"\n", label)
			if label == "cancel" {
				continue
			}
			result = map[string]string{"stopReason": reason}
		case "session/cancel":
			return
		default:
			t.Fatal("unexpected method")
		}
		if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestACPModelCatalog checks discovery without sending a prompt or attaching MCP.
func TestACPModelCatalog(t *testing.T) {
	if line := os.Getenv("MOTTY_TEST_ACP"); line != "" {
		t.Run("live", func(t *testing.T) {
			p := New(store.KindACP, line).(*provider)
			models, err := p.Models(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("discovered %d agent models", len(models)-1)
		})
	}
	t.Setenv("MOTTY_ACP_HELPER", "1")
	line := fmt.Sprintf(`"%s" -test.run=^TestACPHelper$`, os.Args[0])
	p := New(store.KindACP, line).(*provider)
	for _, tc := range []struct {
		mode string
		want []llm.ModelInfo
	}{
		{"catalog-config", []llm.ModelInfo{{ID: "default"}, {ID: "one", DisplayName: "Model One"}, {ID: "two", DisplayName: "Model Two"}}},
		{"catalog-legacy", []llm.ModelInfo{{ID: "default"}, {ID: "old", DisplayName: "Old Model"}}},
		{"mixed", []llm.ModelInfo{{ID: "default"}, {ID: "old", DisplayName: "Old Model"}}},
		{"catalog-empty", []llm.ModelInfo{{ID: "default"}}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("MOTTY_ACP_MODEL_HELPER", tc.mode)
			got, err := p.Models(t.Context())
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("Models() = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	t.Run("cancel", func(t *testing.T) {
		t.Setenv("MOTTY_ACP_MODEL_HELPER", "catalog-stall")
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if _, err := p.Models(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Models() error = %v", err)
		}
	})
}

// TestACPModelSelection checks advertised and unsupported model switching.
func TestACPModelSelection(t *testing.T) {
	t.Setenv("MOTTY_ACP_HELPER", "1")
	for _, mode := range []string{"config", "group", "invalid", "legacy", "mixed", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOTTY_ACP_MODEL_HELPER", mode)
			line := fmt.Sprintf(`"%s" -test.run=^TestACPHelper$`, os.Args[0])
			p := New(store.KindACP, line).(*provider)
			req := llm.Request{Model: "custom", Messages: []llm.Message{{Role: llm.RoleUser, Text: "hello"}}}
			err := p.RunSession(t.Context(), req, nil, func(llm.Event) {})
			if mode == "unsupported" || mode == "invalid" {
				want := "cli: acp_model_unsupported"
				if mode == "invalid" {
					want = "cli: acp_model_unavailable"
				}
				if err == nil || err.Error() != want {
					t.Fatalf("error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestACPCancelBlockedWrite checks that a stalled agent cannot block cancellation.
func TestACPCancelBlockedWrite(t *testing.T) {
	rpc, err := (&acpClient{}).start(command{
		program: os.Args[0], args: []string{"-test.run=^TestACPStalledHelper$"},
		env: []string{"MOTTY_ACP_STALLED_HELPER=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rpc.close()
	if _, err := rpc.request(t.Context(), "initialize", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := rpc.request(ctx, "session/prompt", strings.Repeat("x", 8<<20))
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("request returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked write did not stop on cancellation")
	}
}

// TestACPStalledHelper answers once and then stops reading stdin.
func TestACPStalledHelper(t *testing.T) {
	if os.Getenv("MOTTY_ACP_STALLED_HELPER") != "1" {
		return
	}
	var request struct{ ID int }
	if json.NewDecoder(os.Stdin).Decode(&request) != nil {
		t.Fatal("missing initialization")
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": struct{}{}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Second)
}
