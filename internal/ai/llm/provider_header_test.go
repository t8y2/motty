package llm

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func TestProviderHeaderCredentialsAreScrubbed(t *testing.T) {
	const secret = `gateway-secret-"quoted"`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, r.Header.Get("X-Gateway-Key"), http.StatusUnauthorized)
	}))
	defer server.Close()
	for _, proto := range protos {
		t.Run(proto.name, func(t *testing.T) {
			cfg := Config{BaseURL: server.URL, Headers: []ProviderHeader{{Name: "X-Gateway-Key", Value: secret}}}
			client := proto.new(cfg)
			_, streamErr := client.Stream(bg, simpleReq)
			_, modelsErr := client.Models(bg)
			for _, err := range []error{streamErr, modelsErr} {
				if err == nil || strings.Contains(err.Error(), "gateway-secret") || !strings.Contains(err.Error(), "***") {
					t.Fatalf("expected a redacted HTTP error, got %v", err)
				}
			}
			b := newBase(cfg, server.URL)
			escaped, err := json.Marshal(secret)
			if err != nil {
				t.Fatal(err)
			}
			if err := b.scrubErr(errors.New(string(escaped[1 : len(escaped)-1]))); err.Error() != "***" {
				t.Fatalf("expected an escaped transport error to be redacted, got %v", err)
			}
		})
	}
}

func TestProviderHeaderStaysOnItsOrigin(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("provider followed a cross-origin redirect")
	}))
	defer other.Close()
	var withinOrigin atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Gateway-Key") != "gateway-token" {
			t.Error("gateway header was lost on the original origin")
		}
		if r.URL.Path == "/v1/models" {
			http.Redirect(w, r, "/latest/models", http.StatusFound)
			return
		}
		withinOrigin.Store(true)
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer server.Close()
	provider := NewOpenAI(Config{BaseURL: server.URL + "/v1",
		Headers: []ProviderHeader{{Name: "X-Gateway-Key", Value: "gateway-token"}},
	})
	if _, err := provider.Models(bg); err == nil || !withinOrigin.Load() {
		t.Fatalf("expected a same-origin redirect followed by a rejected cross-origin redirect, got %v", err)
	}
}
