package llm

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const (
	xmlMinimaxCall = "<minimax:tool_call>\n" +
		"<invoke name=\"terminal_exec\">\n" +
		"<parameter name=\"command\">uptime</parameter>\n" +
		"<parameter name=\"timeout_seconds\">30</parameter>\n" +
		"</invoke>\n" +
		"</minimax:tool_call>"

	xmlAnthropicCalls = "<function_calls>\n" +
		"<invoke name=\"terminal_exec\">\n" +
		"<parameter name=\"command\">uptime</parameter>\n" +
		"<parameter name=\"timeout_seconds\">30</parameter>\n" +
		"</invoke>\n" +
		"</function_calls>"

	xmlAntmlCalls = "<antml:function_calls>\n" +
		"<antml:invoke name=\"terminal_exec\">\n" +
		"<antml:parameter name=\"command\">uptime</antml:parameter>\n" +
		"<antml:parameter name=\"timeout_seconds\">30</antml:parameter>\n" +
		"</antml:invoke>\n" +
		"</antml:function_calls>"

	xmlQwenJSONCall = "<tool_call>\n" +
		`{"name": "terminal_exec", "arguments": {"command": "uptime", "timeout_seconds": 30}}` + "\n" +
		"</tool_call>"

	xmlQwen3CoderCall = "<tool_call>\n" +
		"<function=terminal_exec>\n" +
		"<parameter=command>\nuptime\n</parameter>\n" +
		"<parameter=timeout_seconds>\n30\n</parameter>\n" +
		"</function>\n" +
		"</tool_call>"

	xmlGLM4Call = "<tool_call>terminal_exec\n" +
		"<arg_key>command</arg_key>\n" +
		"<arg_value>uptime</arg_value>\n" +
		"<arg_key>timeout_seconds</arg_key>\n" +
		"<arg_value>30</arg_value>\n" +
		"</tool_call>"
)

func TestXMLToolCallRecoversEveryDialect(t *testing.T) {
	cases := []struct {
		name   string
		markup string
		want   []ToolCall
	}{
		{"minimax-tool-call", xmlMinimaxCall, dsmlWant},
		{"anthropic-function-calls", xmlAnthropicCalls, dsmlWant},
		{"antml-function-calls", xmlAntmlCalls, dsmlWant},
		{"standalone-invoke", "<invoke name=\"terminal_exec\">" +
			"<parameter name=\"command\" string=\"true\">uptime</parameter>" +
			"<parameter name=\"timeout_seconds\">30</parameter>" +
			"</invoke>", dsmlWant},
		{"standalone-antml-invoke", "<antml:invoke name=\"terminal_exec\">" +
			"<antml:parameter name=\"command\">uptime</antml:parameter>" +
			"<antml:parameter name=\"timeout_seconds\">30</antml:parameter>" +
			"</antml:invoke>", dsmlWant},
		{"qwen-json", xmlQwenJSONCall, dsmlWant},
		{"qwen-json-stringified-args", `<tool_call>{"name":"terminal_exec","arguments":"{\"command\":\"uptime\",\"timeout_seconds\":30}"}</tool_call>`, dsmlWant},
		{"qwen-json-parameters-key", `<function_call>{"name":"terminal_exec","parameters":{"command":"uptime","timeout_seconds":30}}</function_call>`, dsmlWant},
		{"qwen-json-fenced", "<tool_call>\n```json\n" + `{"name":"terminal_exec","arguments":{"command":"uptime","timeout_seconds":30}}` + "\n```\n</tool_call>", dsmlWant},
		{"qwen-json-array", `<tool_calls>[{"name":"a","arguments":{"x":"1"}},{"name":"b","arguments":{"y":"2"}}]</tool_calls>`,
			[]ToolCall{{Name: "a", Arguments: `{"x":"1"}`}, {Name: "b", Arguments: `{"y":"2"}`}}},
		{"qwen3-coder-wrapped", xmlQwen3CoderCall, dsmlWant},
		{"qwen3-coder-standalone", "<function=terminal_exec>\n" +
			"<parameter=command>\nuptime\n</parameter>\n" +
			"<parameter=timeout_seconds>\n30\n</parameter>\n" +
			"</function>", dsmlWant},
		{"glm4-arg-key", xmlGLM4Call, dsmlWant},
		{"parallel-invokes-in-minimax", "<minimax:tool_call>" +
			"<invoke name=\"a\"><parameter name=\"x\" string=\"true\">1</parameter></invoke>" +
			"<invoke name=\"b\"><parameter name=\"y\" string=\"true\">2</parameter></invoke>" +
			"</minimax:tool_call>",
			[]ToolCall{{Name: "a", Arguments: `{"x":"1"}`}, {Name: "b", Arguments: `{"y":"2"}`}}},
		{"multiple-tool-call-blocks", `<tool_call>{"name":"a","arguments":{"x":"1"}}</tool_call>` + "\n" +
			`<tool_call>{"name":"b","arguments":{"y":"2"}}</tool_call>`,
			[]ToolCall{{Name: "a", Arguments: `{"x":"1"}`}, {Name: "b", Arguments: `{"y":"2"}`}}},
		{"dropped-param-closer-invoke", strings.Replace(xmlMinimaxCall, "</parameter>", "", 1), dsmlWant},
		{"dropped-param-closer-function", strings.Replace(xmlQwen3CoderCall, "</parameter>", "", 1), dsmlWant},
		{"truncated-wrapper-with-complete-invoke", "<minimax:tool_call>\n" +
			"<invoke name=\"terminal_exec\">\n" +
			"<parameter name=\"command\">uptime</parameter>\n" +
			"<parameter name=\"timeout_seconds\">30</parameter>\n" +
			"</invoke>\n", dsmlWant},
		{"prose-around-xml", "Checking server.\n" + xmlMinimaxCall + "\nNext I will read the output.", dsmlWant},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, calls, err := feedDSML(t, true, c.markup)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(calls, c.want) {
				t.Fatalf("calls = %#v, want %#v", calls, c.want)
			}
			for _, leak := range []string{"<minimax:tool_call>", "<function_calls>", "<antml:function_calls>", "<tool_call>", "<function_call>", "<invoke ", "<function=", "<arg_key>"} {
				if strings.Contains(text, leak) {
					t.Fatalf("markup %q reached the text channel: %q", leak, text)
				}
			}
			if c.name == "prose-around-xml" && (!strings.HasPrefix(text, "Checking server.") || !strings.Contains(text, "Next I will read")) {
				t.Fatalf("prose lost: %q", text)
			}
		})
	}
}

func TestXMLToolCallRecoversAcrossAnyDeltaBoundary(t *testing.T) {
	dialects := map[string]string{
		"minimax":     xmlMinimaxCall,
		"anthropic":   xmlAnthropicCalls,
		"antml":       xmlAntmlCalls,
		"qwen-json":   xmlQwenJSONCall,
		"qwen3-coder": xmlQwen3CoderCall,
		"glm4":        xmlGLM4Call,
	}
	for name, markup := range dialects {
		t.Run(name, func(t *testing.T) {
			wantText, wantCalls, err := feedDSML(t, true, markup)
			if err != nil {
				t.Fatal(err)
			}
			for cut := 1; cut < len(markup); cut++ {
				text, calls, err := feedDSML(t, true, markup[:cut], markup[cut:])
				if err != nil {
					t.Fatalf("cut %d: %v", cut, err)
				}
				if !reflect.DeepEqual(calls, wantCalls) || text != wantText {
					t.Fatalf("cut %d: text %q calls %#v", cut, text, calls)
				}
			}
			chunks := make([]string, 0, len(markup))
			for _, r := range markup {
				chunks = append(chunks, string(r))
			}
			text, calls, err := feedDSML(t, true, chunks...)
			if err != nil {
				t.Fatalf("runewise: %v", err)
			}
			if !reflect.DeepEqual(calls, wantCalls) || text != wantText {
				t.Fatalf("runewise: text %q calls %#v", text, calls)
			}
		})
	}
}

func TestXMLToolCallPassesOrdinaryXMLAndProseThrough(t *testing.T) {
	samples := []string{
		"<div>hello</div>",
		"<invoke>no name attr</invoke>",
		"<function>not qwen syntax</function>",
		"<configuration><property name=\"port\">8080</property></configuration>",
		"Check if the API returns <tool_call> tags in the log.",
		"The log showed <tool_call>example</tool_call> earlier.",
		"Use </tool_call> or </function_calls> to close.",
		"if a < b && c > d { return <nil> }",
	}
	for _, sample := range samples {
		got, calls, err := feedDSML(t, true, sample)
		if err != nil || got != sample || calls != nil {
			t.Fatalf("%q: got %q calls=%#v err=%v", sample, got, calls, err)
		}
		for cut := 1; cut < len(sample); cut++ {
			got, calls, err := feedDSML(t, true, sample[:cut], sample[cut:])
			if err != nil || got != sample || calls != nil {
				t.Fatalf("%q cut %d: got %q calls=%#v err=%v", sample, cut, got, calls, err)
			}
		}
	}
}

func TestXMLToolCallWithoutToolsStripsMarkup(t *testing.T) {
	got, calls, err := feedDSML(t, false, "Let me check.\n"+xmlMinimaxCall)
	if err != nil {
		t.Fatalf("stripping must not fail: %v", err)
	}
	if calls != nil || strings.Contains(got, "minimax:tool_call") || strings.Contains(got, "<invoke") {
		t.Fatalf("request without tools leaked markup or fabricated calls: %q %#v", got, calls)
	}
	if !strings.Contains(got, "Let me check.") {
		t.Fatalf("prose lost: %q", got)
	}
}

func TestXMLToolCallThroughOpenAIAndResponsesStreams(t *testing.T) {
	req := Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Text: "check"}},
		Tools:    []ToolSpec{{Name: "terminal_exec"}},
	}
	t.Run("openai-chat", func(t *testing.T) {
		body := oaText("Let me check.\n", xmlQwen3CoderCall[:24], xmlQwen3CoderCall[24:]) + oaFinish("stop")
		srv := sseServer(t, body, true, nil)
		ch, err := NewOpenAI(Config{BaseURL: srv.URL, APIKey: testKey}).Stream(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		evs := collect(t, ch)
		stop := terminal(t, evs)
		if stop.Kind != EventDone || stop.StopReason != "tool_calls" {
			t.Fatalf("terminal event = %+v", stop)
		}
		if got := toolCalls(evs); !reflect.DeepEqual(got, dsmlWant) {
			t.Fatalf("calls = %#v, want %#v", got, dsmlWant)
		}
		if got := text(evs, EventText); strings.Contains(got, "<tool_call>") || !strings.Contains(got, "Let me check.") {
			t.Fatalf("text = %q", got)
		}
	})
	t.Run("openai-responses", func(t *testing.T) {
		body := rsText("Let me check.\n", xmlMinimaxCall[:20], xmlMinimaxCall[20:]) + rsCompleted()
		srv := sseServer(t, body, true, nil)
		ch, err := NewOpenAIResponses(Config{BaseURL: srv.URL, APIKey: testKey}).Stream(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		evs := collect(t, ch)
		stop := terminal(t, evs)
		if stop.Kind != EventDone || stop.StopReason != "tool_calls" {
			t.Fatalf("terminal event = %+v", stop)
		}
		if got := toolCalls(evs); !reflect.DeepEqual(got, dsmlWant) {
			t.Fatalf("calls = %#v, want %#v", got, dsmlWant)
		}
		if got := text(evs, EventText); strings.Contains(got, "minimax:tool_call") || !strings.Contains(got, "Let me check.") {
			t.Fatalf("text = %q", got)
		}
	})
}

func anThinkingBlock(idx int, chunks []string, sig string) string {
	var b strings.Builder
	b.WriteString(anEv("content_block_start", `{"type":"content_block_start","index":`+string(rune('0'+idx))+`,"content_block":{"type":"thinking","thinking":""}}`))
	for _, c := range chunks {
		q, _ := json.Marshal(c)
		b.WriteString(anEv("content_block_delta", `{"type":"content_block_delta","index":`+string(rune('0'+idx))+`,"delta":{"type":"thinking_delta","thinking":`+string(q)+`}}`))
	}
	if sig != "" {
		q, _ := json.Marshal(sig)
		b.WriteString(anEv("content_block_delta", `{"type":"content_block_delta","index":`+string(rune('0'+idx))+`,"delta":{"type":"signature_delta","signature":`+string(q)+`}}`))
	}
	b.WriteString(anEv("content_block_stop", `{"type":"content_block_stop","index":`+string(rune('0'+idx))+`}`))
	return b.String()
}

func TestToolCallMarkupThroughAnthropicStream(t *testing.T) {
	req := Request{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Text: "check"}},
		Tools:    []ToolSpec{{Name: "terminal_exec"}},
	}

	for name, markup := range map[string]string{
		"dsml":      dsmlCalls,
		"minimax":   xmlMinimaxCall,
		"anthropic": xmlAnthropicCalls,
		"qwen-json": xmlQwenJSONCall,
	} {
		t.Run("text-"+name, func(t *testing.T) {
			body := anStart() + anTextBlock(0, "Checking.\n", markup[:18], markup[18:]) + anEnd("end_turn")
			srv := sseServer(t, body, true, nil)
			ch, err := NewAnthropic(Config{BaseURL: srv.URL, APIKey: testKey}).Stream(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			evs := collect(t, ch)
			stop := terminal(t, evs)
			if stop.Kind != EventDone || stop.StopReason != "tool_use" {
				t.Fatalf("terminal event = %+v", stop)
			}
			if got := toolCalls(evs); !reflect.DeepEqual(got, dsmlWant) {
				t.Fatalf("calls = %#v, want %#v", got, dsmlWant)
			}
			if got := text(evs, EventText); !strings.Contains(got, "Checking.") || strings.Contains(got, "<invoke") || strings.Contains(got, "DSML") || strings.Contains(got, "<tool_call>") {
				t.Fatalf("text = %q", got)
			}
		})
	}

	t.Run("reasoning-recovery-preserves-signed-thinking", func(t *testing.T) {
		rawThinking := "Let me check.\n" + xmlMinimaxCall
		body := anStart() + anThinkingBlock(0, []string{"Let me check.\n", xmlMinimaxCall[:15], xmlMinimaxCall[15:]}, "sig_abc") + anEnd("end_turn")
		srv := sseServer(t, body, false, nil)
		ch, err := NewAnthropic(Config{BaseURL: srv.URL, APIKey: testKey}).Stream(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		evs := collect(t, ch)
		stop := terminal(t, evs)
		if stop.Kind != EventDone || stop.StopReason != "tool_use" {
			t.Fatalf("terminal event = %+v", stop)
		}
		if got := toolCalls(evs); !reflect.DeepEqual(got, dsmlWant) {
			t.Fatalf("calls = %#v, want %#v", got, dsmlWant)
		}
		if got := text(evs, EventReasoning); strings.Contains(got, "minimax:tool_call") || !strings.Contains(got, "Let me check.") {
			t.Fatalf("reasoning display text = %q", got)
		}
		var signed *ThinkingBlock
		for _, e := range evs {
			if e.Kind == EventThinking && e.Thinking != nil {
				signed = e.Thinking
			}
		}
		if signed == nil || signed.Signature != "sig_abc" || signed.Text != rawThinking {
			t.Fatalf("signed thinking block must stay verbatim for replay: %+v", signed)
		}
	})

	t.Run("truncated-at-max-tokens-reports-limit", func(t *testing.T) {
		body := anStart() + anTextBlock(0, "Checking.\n<minimax:tool_call>\n<invoke name=\"terminal_exec\">\n<parameter name=\"command\">uptime") + anEnd("max_tokens")
		srv := sseServer(t, body, false, nil)
		ch, err := NewAnthropic(Config{BaseURL: srv.URL, APIKey: testKey}).Stream(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		evs := collect(t, ch)
		stop := terminal(t, evs)
		if stop.Kind != EventDone || stop.StopReason != "max_tokens" {
			t.Fatalf("terminal event = %+v", stop)
		}
		if got := toolCalls(evs); got != nil {
			t.Fatalf("unexpected calls: %#v", got)
		}
	})

	t.Run("without-tools-strips-markup", func(t *testing.T) {
		body := anStart() + anTextBlock(0, "Summary.\n", xmlMinimaxCall) + anEnd("end_turn")
		srv := sseServer(t, body, false, nil)
		ch, err := NewAnthropic(Config{BaseURL: srv.URL, APIKey: testKey}).Stream(context.Background(), simpleReq)
		if err != nil {
			t.Fatal(err)
		}
		evs := collect(t, ch)
		stop := terminal(t, evs)
		if stop.Kind != EventDone || stop.StopReason != "end_turn" {
			t.Fatalf("terminal event = %+v", stop)
		}
		if got := toolCalls(evs); got != nil {
			t.Fatalf("unexpected calls: %#v", got)
		}
		if got := text(evs, EventText); !strings.Contains(got, "Summary.") || strings.Contains(got, "minimax:tool_call") {
			t.Fatalf("text = %q", got)
		}
	})
}

func TestXMLToolCallIgnoredInFencedAndInlineCode(t *testing.T) {
	noCallCases := []struct {
		name string
		text string
	}{
		{
			name: "backtick-fence-hermes",
			text: "Here is the Hermes format:\n```xml\n" + xmlQwenJSONCall + "\n```\nThat is just an example.",
		},
		{
			name: "tilde-fence-minimax",
			text: "MiniMax example:\n~~~\n" + xmlMinimaxCall + "\n~~~\nEnd.",
		},
		{
			name: "inline-code-hermes",
			text: "The wire format is `" + `<tool_call>{"name":"terminal_exec","arguments":{"command":"uptime"}}</tool_call>` + "` in text.",
		},
		{
			name: "double-backtick-inline-code",
			text: "Example: ``" + `<function=terminal_exec><parameter=command>echo ` + "`hi`" + `</parameter></function>` + "`` done.",
		},
		{
			name: "backtick-fence-dsml",
			text: "DeepSeek DSML looks like:\n```\n" + dsmlCalls + "\n```\nNever run this.",
		},
	}
	for _, tc := range noCallCases {
		t.Run(tc.name, func(t *testing.T) {
			got, calls, err := feedDSML(t, true, tc.text)
			if err != nil || got != tc.text || calls != nil {
				t.Fatalf("whole: got=%q calls=%#v err=%v", got, calls, err)
			}
			for cut := 1; cut < len(tc.text); cut++ {
				got, calls, err := feedDSML(t, true, tc.text[:cut], tc.text[cut:])
				if err != nil || got != tc.text || calls != nil {
					t.Fatalf("cut %d: got=%q calls=%#v err=%v", cut, got, calls, err)
				}
			}
		})
	}

	t.Run("real-call-after-fenced-example", func(t *testing.T) {
		sample := "Example:\n```xml\n" + xmlQwenJSONCall + "\n```\nNow running:\n" + xmlMinimaxCall
		wantText := "Example:\n```xml\n" + xmlQwenJSONCall + "\n```\nNow running:\n"
		got, calls, err := feedDSML(t, true, sample)
		if err != nil {
			t.Fatal(err)
		}
		if got != wantText {
			t.Fatalf("text = %q, want %q", got, wantText)
		}
		if !reflect.DeepEqual(calls, dsmlWant) {
			t.Fatalf("calls = %#v, want %#v", calls, dsmlWant)
		}
		for cut := 1; cut < len(sample); cut++ {
			got2, calls2, err2 := feedDSML(t, true, sample[:cut], sample[cut:])
			if err2 != nil || got2 != wantText || !reflect.DeepEqual(calls2, dsmlWant) {
				t.Fatalf("cut %d: text=%q calls=%#v err=%v", cut, got2, calls2, err2)
			}
		}
	})

	t.Run("real-call-immediately-after-inline-code", func(t *testing.T) {
		sample := "Use `uptime`" + xmlQwenJSONCall
		got, calls, err := feedDSML(t, true, sample)
		if err != nil {
			t.Fatal(err)
		}
		if got != "Use `uptime`" || !reflect.DeepEqual(calls, dsmlWant) {
			t.Fatalf("got=%q calls=%#v", got, calls)
		}
		for cut := 1; cut < len(sample); cut++ {
			got2, calls2, err2 := feedDSML(t, true, sample[:cut], sample[cut:])
			if err2 != nil || got2 != "Use `uptime`" || !reflect.DeepEqual(calls2, dsmlWant) {
				t.Fatalf("cut %d: got=%q calls=%#v err=%v", cut, got2, calls2, err2)
			}
		}
	})
}

func TestXMLToolCallUnclosedTagReleasedAsProse(t *testing.T) {
	samples := []string{
		"The template writes <function=foo> followed by the rest of the answer.",
		"Mentioning <minimax:tool_call> without closing it must keep the rest of the answer.",
		"Mentioning <invoke name=\"foo\"> without closing it must keep the rest of the answer.",
		"Mentioning <antml:function_calls> without closing it must keep the rest of the answer.",
	}
	for _, sample := range samples {
		got, calls, err := feedDSML(t, true, sample)
		if err != nil || got != sample || calls != nil {
			t.Fatalf("%q: got=%q calls=%#v err=%v", sample, got, calls, err)
		}
		for cut := 1; cut < len(sample); cut++ {
			got, calls, err := feedDSML(t, true, sample[:cut], sample[cut:])
			if err != nil || got != sample || calls != nil {
				t.Fatalf("%q cut %d: got=%q calls=%#v err=%v", sample, cut, got, calls, err)
			}
		}
	}

	t.Run("unclosed-overflow-releases-buffer", func(t *testing.T) {
		long := "Prefix <function=foo> " + strings.Repeat("a", dsmlRegionLimit+64) + " suffix."
		got, calls, err := feedDSML(t, true, long[:1024], long[1024:])
		if err != nil || got != long || calls != nil {
			t.Fatalf("overflow: len(got)=%d want=%d calls=%#v err=%v", len(got), len(long), calls, err)
		}
	})
}

// FuzzDSMLFilterChunking verifies that splitting any byte sequence across
// arbitrary delta boundaries produces the exact same published text, recovered
// tool calls, and error status as feeding the whole input at once.
func FuzzDSMLFilterChunking(f *testing.F) {
	seeds := []string{
		dsmlCalls,
		xmlMinimaxCall,
		xmlAnthropicCalls,
		xmlAntmlCalls,
		xmlQwenJSONCall,
		xmlQwen3CoderCall,
		xmlGLM4Call,
		"Here is ```xml\n" + xmlQwenJSONCall + "\n```\n" + xmlMinimaxCall,
		"Inline `" + xmlQwenJSONCall + "` then " + xmlQwen3CoderCall,
		"Unclosed <function=foo> followed by normal prose and `<tool_call>`.",
		"Use `foo`<tool_call>{\"name\":\"a\",\"arguments\":{}}</tool_call>",
		"<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"x\">\n</｜DSML｜ calls>",
	}
	for _, s := range seeds {
		f.Add(s, uint8(3))
		f.Add(s, uint8(1))
	}
	f.Fuzz(func(t *testing.T, data string, n uint8) {
		wholeText, wholeCalls, wholeErr := feedDSML(t, true, data)

		var chunks []string
		steps := [3]int{int(n%7) + 1, int(n%5) + 1, int(n%3) + 1}
		for off, idx := 0, 0; off < len(data); idx++ {
			step := steps[idx%len(steps)]
			end := off + step
			if end > len(data) {
				end = len(data)
			}
			chunks = append(chunks, data[off:end])
			off = end
		}
		splitText, splitCalls, splitErr := feedDSML(t, true, chunks...)
		if (wholeErr == nil) != (splitErr == nil) {
			t.Fatalf("error mismatch for %q: whole=%v split=%v", data, wholeErr, splitErr)
		}
		if wholeErr == nil {
			if wholeText != splitText {
				t.Fatalf("text mismatch for %q:\nwhole=%q\nsplit=%q", data, wholeText, splitText)
			}
			if !reflect.DeepEqual(wholeCalls, splitCalls) {
				t.Fatalf("calls mismatch for %q:\nwhole=%#v\nsplit=%#v", data, wholeCalls, splitCalls)
			}
		}
	})
}
