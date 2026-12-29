package llm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestCustomHeaderSentWithEveryRequest keeps the configured provider header on
// both the stream and the model listing, for both protocols.
func TestCustomHeaderSentWithEveryRequest(t *testing.T) {
	var hdr http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		// A minimal OpenAI-compatible stream; the models route answers one page.
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[{"id":"m1"}]}`))
			return
		}
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	cfg := Config{BaseURL: srv.URL + "/v1", APIKey: testKey, Headers: []ProviderHeader{
		{Name: "X-Custom-Header", Value: "tenant-1"},
		{Name: "X-Second", Value: "route-b"},
	}}
	p := NewOpenAI(cfg)
	ch, err := p.Stream(bg, simpleReq)
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	if hdr.Get("X-Custom-Header") != "tenant-1" || hdr.Get("X-Second") != "route-b" {
		t.Fatalf("stream headers %v", hdr)
	}
	if _, err := p.Models(bg); err != nil {
		t.Fatal(err)
	}
	if hdr.Get("X-Custom-Header") != "tenant-1" {
		t.Fatalf("models header %v", hdr)
	}
}

// TestCustomHeaderOverridesBuiltinHeader lets the user's header win over one
// this client would set itself.
func TestCustomHeaderOverridesBuiltinHeader(t *testing.T) {
	var hdr http.Header
	srv := sseServer(t, anStart()+anEnd("end_turn"), false, func(r *http.Request, _ []byte) { hdr = r.Header.Clone() })
	defer srv.Close()
	cfg := Config{BaseURL: srv.URL, APIKey: testKey, Headers: []ProviderHeader{{Name: "anthropic-version", Value: "9999-custom"}}}
	ch, err := NewAnthropic(cfg).Stream(bg, simpleReq)
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	if hdr.Get("anthropic-version") != "9999-custom" {
		t.Fatalf("version header %q, want the custom value", hdr.Get("anthropic-version"))
	}
}
