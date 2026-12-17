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
