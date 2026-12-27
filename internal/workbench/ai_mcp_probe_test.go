package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbeMCPClientReportsToolsAndHosts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer remote.secret" {
			t.Errorf("Authorization = %q", got)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var request struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if request.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "probe-session")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
			return
		}
		if request.Method == "tools/list" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"list_hosts"},{"name":"terminal_exec"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"host_web: web 192.0.2.1 group=\"\"\nhost_db: db 192.0.2.2 group=\"\""}]}}`))
	}))
	defer server.Close()

	result, err := probeMCPClient(t.Context(), server.URL, "remote.secret")
	if err != nil {
		t.Fatal(err)
	}
	if result.ToolCount != 2 || !result.HostsListed || result.HostCount != 2 {
		t.Fatalf("probe result = %#v; want two tools and two hosts", result)
	}
}

func TestProbeMCPClientDistinguishesEmptyScopeAndAuthFailure(t *testing.T) {
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`))
		default:
			t.Errorf("unexpected probe method %q", request.Method)
		}
	}))
	defer empty.Close()
	result, err := probeMCPClient(t.Context(), empty.URL, "remote.secret")
	if err != nil || result.ToolCount != 0 || result.HostsListed {
		t.Fatalf("empty-scope result = %#v, %v", result, err)
	}

	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	if _, err := probeMCPClient(t.Context(), unauthorized.URL, "remote.secret"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("unauthorized probe error = %v, want HTTP 401 diagnostic", err)
	}
}
