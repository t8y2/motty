package probe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

// TestProbeOpenAIReasoningModelSendsTheAcceptedCap reproduces the answer OpenAI
// gives when a probe caps output with max_tokens: a 400 that names
// max_completion_tokens as the replacement.
func TestProbeOpenAIReasoningModelSendsTheAcceptedCap(t *testing.T) {
	var sawNewCap atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, legacy := body["max_tokens"]; legacy {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.","param":"max_tokens","code":"unsupported_parameter"}}`)
			return
		}
		if _, current := body["max_completion_tokens"]; current {
			sawNewCap.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer ts.Close()

	client := llm.NewOpenAI(llm.Config{BaseURL: ts.URL, APIKey: "test-key"})
	res := ProbeModel(context.Background(), store.Provider{BaseURL: ts.URL}, "gpt-5", client, 2*time.Second)
	if res.Status != StatusSuccess {
		t.Fatalf("probe = %v: %s", res.Status, res.Error)
	}
	if !sawNewCap.Load() {
		t.Fatal("the probe did not send max_completion_tokens")
	}
}

func TestProbeEmbeddingUsesTheProviderProxy(t *testing.T) {
	var seen atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "llm.invalid" {
			t.Errorf("probe request host = %q", r.URL.Host)
		}
		seen.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1]}]}`))
	}))
	defer proxy.Close()

	provider := store.Provider{BaseURL: "http://llm.invalid/v1", ProxyURL: proxy.URL}
	if _, err := probeEmbedding(context.Background(), provider, "text-embedding-3-small", time.Second); err != nil {
		t.Fatal(err)
	}
	if !seen.Load() {
		t.Fatal("the probe did not use the provider proxy")
	}
}

func TestClassifyModel(t *testing.T) {
	cases := []struct {
		name     string
		expected Category
	}{
		{"gpt-4o", CategoryChat},
		{"deepseek-chat", CategoryChat},
		{"claude-3-5-sonnet-20241022", CategoryChat},
		{"deepseek-ai/DeepSeek-V3", CategoryChat},
		{"llama-3.3-70b-instruct", CategoryChat},

		// Reasoning
		{"deepseek-reasoner", CategoryReasoning},
		{"deepseek-ai/DeepSeek-R1", CategoryReasoning},
		{"o1-preview", CategoryReasoning},
		{"o1-mini", CategoryReasoning},
		{"o3-mini", CategoryReasoning},
		{"qwq-32b-preview", CategoryReasoning},

		// Embedding
		{"text-embedding-3-small", CategoryEmbedding},
		{"BAAI/bge-large-zh-v1.5", CategoryEmbedding},
		{"thenlper/gte-large-zh", CategoryEmbedding},
		{"intfloat/e5-large-v2", CategoryEmbedding},

		// Rerank
		{"BAAI/bge-rerank-v2-m3", CategoryRerank},
		{"rerank-multilingual-v3.0", CategoryRerank},

		// Media
		{"dall-e-3", CategoryMedia},
		{"stabilityai/stable-diffusion-3-medium", CategoryMedia},
		{"black-forest-labs/FLUX.1-schnell", CategoryMedia},

		// Audio
		{"whisper-large-v3", CategoryAudio},
		{"tts-1", CategoryAudio},
		{"FunAudioLLM/CosyVoice2-0.5B", CategoryAudio},
	}

	for _, tc := range cases {
		actual := ClassifyModel(tc.name)
		if actual != tc.expected {
			t.Errorf("ClassifyModel(%q) = %v; want %v", tc.name, actual, tc.expected)
		}
	}
}

type mockLLMClient struct {
	events []llm.Event
	err    error
}

func (m *mockLLMClient) Stream(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
	if m.err != nil {
		return nil, m.err
	}
	ch := make(chan llm.Event, len(m.events))
	go func() {
		defer close(ch)
		for _, ev := range m.events {
			select {
			case <-ctx.Done():
				return
			case ch <- ev:
			}
		}
	}()
	return ch, nil
}

// Models returns an empty model list for this test provider.
func (m *mockLLMClient) Models(ctx context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

func TestProbeModelChatStreamFirstToken(t *testing.T) {
	mockClient := &mockLLMClient{
		events: []llm.Event{
			{Kind: llm.EventReasoning, Text: "thinking..."},
			{Kind: llm.EventText, Text: "Hello"},
			{Kind: llm.EventDone},
		},
	}

	res := ProbeModel(context.Background(), store.Provider{}, "deepseek-ai/DeepSeek-R1", mockClient, 0)
	if res.Status != StatusSuccess {
		t.Fatalf("expected StatusSuccess, got %v (err: %s)", res.Status, res.Error)
	}
	// An immediate mock response can arrive within the same clock tick.
	if res.Latency < 0 {
		t.Errorf("expected non-negative latency, got %v", res.Latency)
	}
}

type mockCodexSession struct {
	mockLLMClient
	run func(context.Context, llm.Request, func(llm.Event)) error
}

// RunSession captures the native request and replays the test's outcome.
func (s mockCodexSession) RunSession(ctx context.Context, req llm.Request, _ func(context.Context, llm.ToolCall) gate.Result, emit func(llm.Event)) error {
	return s.run(ctx, req, emit)
}

// TestProbeCodexModel checks that a native request needs a reply.
func TestProbeCodexModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		err   error
		want  Status
	}{
		{name: "reply", reply: "OK", want: StatusSuccess},
		{name: "no reply", want: StatusFailed},
		{name: "timeout", err: context.DeadlineExceeded, want: StatusFailed},
		{name: "failed after reply", reply: "OK", err: errors.New("CLI failed"), want: StatusSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &mockCodexSession{run: func(_ context.Context, req llm.Request, emit func(llm.Event)) error {
				if req.Model != "selected-model" || len(req.Tools) != 0 || len(req.Messages) != 1 {
					t.Fatalf("unexpected Codex probe request: %+v", req)
				}
				emit(llm.Event{Kind: llm.EventReasoning, Text: "thinking"})
				emit(llm.Event{Kind: llm.EventText, Text: tc.reply})
				return tc.err
			}}
			res := ProbeModel(context.Background(), store.Provider{Kind: store.KindCodexCLI}, "selected-model", client, 0)
			if res.TimedOut != (tc.err == context.DeadlineExceeded) {
				t.Fatalf("unexpected timeout flag: %+v", res)
			}
			if res.Status != tc.want {
				t.Fatalf("got %+v, want status %v", res, tc.want)
			}
		})
	}
}

// TestProbeCodexModelCancelsAfterReply checks that a reply ends the session promptly.
func TestProbeCodexModelCancelsAfterReply(t *testing.T) {
	client := &mockCodexSession{run: func(ctx context.Context, _ llm.Request, emit func(llm.Event)) error {
		emit(llm.Event{Kind: llm.EventText, Text: "OK"})
		if ctx.Err() != context.Canceled {
			t.Error("session was not canceled after the reply")
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	res := ProbeModel(context.Background(), store.Provider{Kind: store.KindCodexCLI}, "model", client, time.Second)
	if res.Status != StatusSuccess {
		t.Fatalf("probe = %+v, want success before timeout", res)
	}
}

func TestProbeModelMediaSkipped(t *testing.T) {
	res := ProbeModel(context.Background(), store.Provider{}, "dall-e-3", nil, 0)
	if res.Status != StatusSkipped {
		t.Fatalf("expected StatusSkipped, got %v", res.Status)
	}
	if res.Reason != "generation_cost" {
		t.Errorf("expected reason 'generation_cost', got %q", res.Reason)
	}
}

func TestProbeOllama(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/show" {
			http.NotFound(w, r)
			return
		}
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["name"] == "llama3:latest" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"modelfile": "#..."}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error": "model not found"}`))
	}))
	defer ts.Close()

	provider := store.Provider{
		Name:    "Ollama",
		BaseURL: ts.URL,
	}

	// Success case
	res := ProbeModel(context.Background(), provider, "llama3:latest", nil, 0)
	if res.Status != StatusSuccess {
		t.Errorf("expected StatusSuccess for llama3, got %v (err: %s)", res.Status, res.Error)
	}

	// Failed case
	resFail := ProbeModel(context.Background(), provider, "not-exist:latest", nil, 0)
	if resFail.Status != StatusFailed {
		t.Errorf("expected StatusFailed for not-exist, got %v", resFail.Status)
	}

	// The preset names the OpenAI-compatible path, which the native API does
	// not live under: the probe still reaches the server root.
	preset := store.Provider{Name: "Ollama", BaseURL: ts.URL + "/v1"}
	if res := ProbeModel(context.Background(), preset, "llama3:latest", nil, 0); res.Status != StatusSuccess {
		t.Errorf("the preset address probed %v (err: %s), want success", res.Status, res.Error)
	}
}

func TestProbeEmbedding(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1, 0.2]}]}`))
	}))
	defer ts.Close()

	provider := store.Provider{
		BaseURL: ts.URL,
	}

	res := ProbeModel(context.Background(), provider, "text-embedding-3-small", nil, 0)
	if res.Status != StatusSuccess {
		t.Errorf("expected StatusSuccess for embedding, got %v (err: %s)", res.Status, res.Error)
	}
}

func TestDirectProviderProbesSendAndScrubHeaders(t *testing.T) {
	const credential = "custom-gateway-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, r.Header.Get("X-Gateway-Key"))
	}))
	defer server.Close()
	for _, test := range []struct {
		name  string
		probe func(context.Context, store.Provider, string, time.Duration) (time.Duration, error)
	}{
		{"ollama", probeOllama},
		{"embedding", probeEmbedding},
		{"rerank", probeRerank},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := store.Provider{BaseURL: server.URL,
				Headers: []store.ProviderHeader{{Name: "X-Gateway-Key", Value: credential}},
			}
			_, err := test.probe(context.Background(), provider, "model", time.Second)
			if err == nil || !strings.Contains(err.Error(), "***") || strings.Contains(err.Error(), credential) {
				t.Fatalf("expected the diagnostic to contain the redacted header, got %v", err)
			}
		})
	}
}
