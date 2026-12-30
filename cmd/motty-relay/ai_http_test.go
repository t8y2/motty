package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAIHTTPProxyPerformsAndStreamsTheProviderRequest keeps the browser's
// provider traffic on the relay: the request headers reach the provider, the
// answer's status and body come back unchanged, and a non-HTTP address never
// leaves the process.
func TestAIHTTPProxyPerformsAndStreamsTheProviderRequest(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("provider saw Authorization %q", got)
		}
		if body, _ := io.ReadAll(r.Body); string(body) != `{"stream":true}` {
			t.Errorf("provider saw body %q", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "data: two\n\n")
	}))
	t.Cleanup(provider.Close)

	proxy := newAIHTTPProxy()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.serveOne(w, r, "token")
	}))
	t.Cleanup(server.Close)

	payload, err := json.Marshal(aiHTTPRequest{
		Method:  http.MethodPost,
		URL:     provider.URL + "/v1/chat/completions",
		Headers: map[string][]string{"Authorization": {"Bearer secret"}},
		Body:    base64.StdEncoding.EncodeToString([]byte(`{"stream":true}`)),
	})
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post(server.URL+"?token=token", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if got := response.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q", got)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "data: one\n\ndata: two\n\n" {
		t.Fatalf("body = %q", body)
	}
}

func TestAIHTTPProxyRefusesWhatIsNotAnHTTPAddress(t *testing.T) {
	proxy := newAIHTTPProxy()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.serveOne(w, r, "token")
	}))
	t.Cleanup(server.Close)

	for _, target := range []string{"file:///etc/passwd", "ftp://example.com/x", "/relative"} {
		payload, err := json.Marshal(aiHTTPRequest{Method: http.MethodGet, URL: target})
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Post(server.URL+"?token=token", "application/json", strings.NewReader(string(payload)))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d", target, response.StatusCode)
		}
	}

	payload, err := json.Marshal(aiHTTPRequest{Method: http.MethodGet, URL: "http://127.0.0.1:1/"})
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post(server.URL+"?token=wrong", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong token: status = %d", response.StatusCode)
	}
}

func TestAIHTTPRecoveryUsesProviderProxy(t *testing.T) {
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("probe bypassed provider proxy")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer direct.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.URL.String() != direct.URL+"/v1/chat/completions" {
			t.Errorf("unexpected proxy request %s", r.URL)
		}
		if r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("tester:secret")) {
			t.Error("missing proxy authentication")
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("provider authorization changed")
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer upstream.Close()
	relay := newAIHTTPProxy()
	for _, tc := range []struct {
		name, address string
		want          int
	}{
		{"authenticated", strings.Replace(upstream.URL, "http://", "http://tester@", 1), http.StatusAccepted},
		{"invalid proxy must not connect directly", "invalid", http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(map[string]any{
				"method": "POST", "url": direct.URL + "/v1/chat/completions",
				"headers":  map[string][]string{"Authorization": {"Bearer test-key"}},
				"proxyUrl": tc.address, "proxyPassword": "secret",
			})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/ai/http?token=token", strings.NewReader(string(data)))
			out := httptest.NewRecorder()
			relay.serveOne(out, req, "token")
			if out.Code != tc.want || strings.Contains(out.Body.String(), "secret") {
				t.Fatalf("unexpected response, status %d", out.Code)
			}
		})
	}
}

func TestAIHTTPProxyRejectsCrossOriginRedirectWithCustomHeaders(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("relay followed a cross-origin redirect with custom credentials")
	}))
	defer other.Close()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "gateway-token" {
			t.Error("relay dropped the header on the original request")
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer provider.Close()
	payload, err := json.Marshal(aiHTTPRequest{
		URL: provider.URL, CustomHeaders: true,
		Headers: map[string][]string{"X-API-Key": {"gateway-token"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/ai/http?token=token", strings.NewReader(string(payload)))
	w := httptest.NewRecorder()
	newAIHTTPProxy().serveOne(w, req, "token")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("redirect returned %d", w.Code)
	}
}
