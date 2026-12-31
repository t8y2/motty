package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"motty/internal/ai/llm"
)

// aiHTTPRequest is one provider request the page asks the relay to perform.
// The page cannot reach provider hosts itself: a browser request would be
// subject to CORS, and the page has no socket to speak HTTP over.
type aiHTTPRequest struct {
	ProxyURL      string              `json:"proxyUrl,omitempty"`
	ProxyPassword string              `json:"proxyPassword,omitempty"`
	CustomHeaders bool                `json:"customHeaders,omitempty"`
	Method        string              `json:"method"`
	URL           string              `json:"url"`
	Headers       map[string][]string `json:"headers"`
	Body          string              `json:"body"`
}

// aiHTTPProxy performs provider requests on behalf of the page and streams the
// answer back. It is the network half of the assistant: the model, tools and
// conversation still live in the page.
type aiHTTPProxy struct {
	client *http.Client
}

func newAIHTTPProxy() *aiHTTPProxy {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return &aiHTTPProxy{client: &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}}}
}

// maxAIHTTPBody bounds the request a page may send, after base64 decoding.
const maxAIHTTPBody = 64 << 20

// hopHeaders are connection-scoped and must not be forwarded either way.
var hopHeaders = map[string]bool{
	"connection":          true,
	"keep-alive":          true,
	"proxy-authenticate":  true,
	"proxy-authorization": true,
	"te":                  true,
	"trailer":             true,
	"transfer-encoding":   true,
	"upgrade":             true,
}

func (proxy *aiHTTPProxy) serveOne(w http.ResponseWriter, r *http.Request, token string) {
	if !authorize(w, r, token) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxAIHTTPBody*4/3+1024)
	var request aiHTTPRequest
	if err := json.NewDecoder(body).Decode(&request); err != nil {
		http.Error(w, "bad provider request", http.StatusBadRequest)
		return
	}
	target, err := url.Parse(request.URL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		http.Error(w, "bad provider address", http.StatusBadRequest)
		return
	}
	payload, err := base64.StdEncoding.DecodeString(request.Body)
	if err != nil {
		http.Error(w, "bad provider body", http.StatusBadRequest)
		return
	}
	method := request.Method
	if method == "" {
		method = http.MethodGet
	}
	upstream, err := http.NewRequestWithContext(r.Context(), method, target.String(), strings.NewReader(string(payload)))
	if err != nil {
		http.Error(w, "bad provider request", http.StatusBadRequest)
		return
	}
	for name, values := range request.Headers {
		if hopHeaders[strings.ToLower(name)] {
			continue
		}
		for _, value := range values {
			upstream.Header.Add(name, value)
		}
	}
	client := proxy.client
	if request.ProxyURL != "" {
		// Match /ai/run without sharing credentials or connections across providers.
		client = llm.NewHTTPClient(llm.Config{ProxyURL: request.ProxyURL, ProxyPassword: request.ProxyPassword})
		defer client.CloseIdleConnections()
	}
	if request.CustomHeaders {
		client = llm.SameOriginHTTPClient(client)
	}
	response, err := client.Do(upstream)
	if err != nil {
		if r.Context().Err() != nil {
			return // the page went away; nothing to report
		}
		if request.ProxyURL == "" && !request.CustomHeaders {
			log.Printf("ai http: %s %s: %v", method, target.Redacted(), err)
		} else {
			log.Printf("ai http: %s %s: provider request failed", method, target.Redacted())
		}
		http.Error(w, "the provider could not be reached", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	for name, values := range response.Header {
		if hopHeaders[strings.ToLower(name)] || strings.EqualFold(name, "Content-Length") {
			continue
		}
		w.Header()[name] = values
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	buffer := make([]byte, 32<<10)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && r.Context().Err() == nil {
				log.Printf("ai http: %s %s: reading the answer: %v", method, target.Redacted(), readErr)
			}
			return
		}
	}
}
