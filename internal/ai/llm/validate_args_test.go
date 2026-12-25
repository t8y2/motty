package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateArgsRepairAndReject(t *testing.T) {
	repaired := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "  ", "{}"},
		{"valid", `{"command":"ls -la"}`, `{"command":"ls -la"}`},
		{"unescaped_newline_tab_cr", "{\"command\":\"echo a\r\n\techo b\"}", `{"command":"echo a\r\n\techo b"}`},
		{"trailing_comma_object", `{"command":"ls", }`, `{"command":"ls" }`},
		{"trailing_comma_array", `{"args":["a","b",]}`, `{"args":["a","b"]}`},
		{"comma_inside_string_preserved", `{"command":"echo ,}"}`, `{"command":"echo ,}"}`},
		{"double_encoded_object", `"{\"command\":\"ls\"}"`, `{"command":"ls"}`},
		{"double_encoded_with_newline", "\"{\\\"command\\\":\\\"echo a\necho b\\\"}\"", `{"command":"echo a\necho b"}`},
		{"double_encoded_empty", `""`, `{}`},
	}
	for _, tc := range repaired {
		t.Run("repair/"+tc.name, func(t *testing.T) {
			got, err := validateArgs(tc.in)
			if err != nil {
				t.Fatalf("validateArgs(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("validateArgs(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	rejected := []struct {
		name string
		in   string
		want string
	}{
		{"truncated", `{"command":"SECRET_TOKEN`, "unexpected end of JSON input"},
		{"non_object_array", `[1,2,3]`, "does not start with '{'"},
		{"plain_text", `SECRET_TOKEN not json`, "does not start with '{'"},
		{"double_double_encoded", `"\"{\\\"command\\\":\\\"ls\\\"}\""`, "does not start with '{'"},
		{"broken_syntax", `{"command": SECRET_TOKEN}`, "syntax error at byte"},
	}
	for _, tc := range rejected {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			_, err := validateArgs(tc.in)
			if err == nil {
				t.Fatalf("validateArgs(%q) expected error", tc.in)
			}
			if !errors.Is(err, ErrInvalidToolArgs) {
				t.Fatalf("err %v does not wrap ErrInvalidToolArgs", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %q missing %q", err.Error(), tc.want)
			}
			if strings.Contains(err.Error(), "SECRET_TOKEN") {
				t.Fatalf("err %q leaked raw input", err.Error())
			}
		})
	}
}

func TestResponsesIncompleteSkipsTruncatedToolCall(t *testing.T) {
	body := rsEv("response.output_item.added", `"output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"terminal_exec","arguments":""}`) +
		rsEv("response.function_call_arguments.delta", `"item_id":"fc_1","output_index":0,"delta":"{\"command\":\"echo hell"`) +
		rsEv("response.incomplete", `"response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":100,"output_tokens":4096}}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	p := NewOpenAIResponses(Config{BaseURL: srv.URL, APIKey: "test"})
	ch, err := p.Stream(context.Background(), Request{
		Model:    "deepseek-v4.1-flash",
		Messages: []Message{{Role: RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var gotCalls int
	var done Event
	for ev := range ch {
		switch ev.Kind {
		case EventToolCall:
			gotCalls++
		case EventError:
			t.Fatalf("unexpected EventError: %v", ev.Err)
		case EventDone:
			done = ev
		}
	}
	if gotCalls != 0 {
		t.Fatalf("got %d tool calls, want 0 for truncated call", gotCalls)
	}
	if done.Kind != EventDone || done.StopReason != "length" {
		t.Fatalf("got done=%+v, want StopReason=length", done)
	}
}

func TestResponsesRepairsToolCallArgs(t *testing.T) {
	body := rsToolItem(0, "c1", "terminal_exec", "{\"command\":\"echo a\necho b\",}", 100) + rsCompleted()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	p := NewOpenAIResponses(Config{BaseURL: srv.URL, APIKey: "test"})
	ch, err := p.Stream(context.Background(), Request{
		Model:    "deepseek-v4.1-flash",
		Messages: []Message{{Role: RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var calls []ToolCall
	var done Event
	for ev := range ch {
		switch ev.Kind {
		case EventToolCall:
			calls = append(calls, *ev.ToolCall)
		case EventError:
			t.Fatalf("unexpected EventError: %v", ev.Err)
		case EventDone:
			done = ev
		}
	}
	if len(calls) != 1 || calls[0].Arguments != `{"command":"echo a\necho b"}` {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
	if done.Kind != EventDone || done.StopReason != "tool_calls" {
		t.Fatalf("unexpected done: %+v", done)
	}
}

func TestOpenAILengthSkipsTruncatedToolCall(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"terminal_exec\",\"arguments\":\"{\\\"command\\\":\\\"echo\"}}]},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20}}\n\n" +
		"data: [DONE]\n\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	p := NewOpenAI(Config{BaseURL: srv.URL, APIKey: "test"})
	ch, err := p.Stream(context.Background(), Request{
		Model:    "gpt-test",
		Messages: []Message{{Role: RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var gotCalls int
	var done Event
	for ev := range ch {
		switch ev.Kind {
		case EventToolCall:
			gotCalls++
		case EventError:
			t.Fatalf("unexpected EventError: %v", ev.Err)
		case EventDone:
			done = ev
		}
	}
	if gotCalls != 0 {
		t.Fatalf("got %d tool calls, want 0", gotCalls)
	}
	if done.Kind != EventDone || done.StopReason != "length" {
		t.Fatalf("got done=%+v, want StopReason=length", done)
	}
}
