package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
)

func TestRelayMCPAuthenticationBoundary(t *testing.T) {
	t.Setenv("MOTTY_PUBLIC_HOST", "relay.example")
	a, err := newAuth(":8090", "password", "")
	if err != nil {
		t.Fatal(err)
	}
	fail := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("reached browser mux") })
	agents := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, tc := range []struct {
		url, origin string
		want        int
	}{
		{"https://relay.example/mcp", "", 204},
		{"https://relay.example/mcp/approvals", "", 401},
		{"https://relay.example/mcp/", "", 401},
		{"https://relay.example/state", "", 401},
		{"https://elsewhere.example/mcp", "", 403},
		{"https://relay.example/mcp", "https://relay.example", 403},
	} {
		req := httptest.NewRequest("POST", tc.url, nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		a.routes(fail, agents).ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.url, w.Code, tc.want)
		}
	}
}

func TestRelayMCPApprovalRequiresLiveLogin(t *testing.T) {
	t.Setenv("MOTTY_PUBLIC_HOST", "")
	t.Setenv("MOTTY_SECURE_COOKIES", "0")
	a, err := newAuth("127.0.0.1:0", "password", "")
	if err != nil {
		t.Fatal(err)
	}
	p := &webApprovals{auth: a}
	if ok, _, err := p.ask(t.Context(), gate.Request{}); ok || err == nil {
		t.Fatal("approved offline")
	}
	a.sessions["valid"] = time.Now().Add(time.Hour)
	server := httptest.NewServer(a.wrap(p))
	defer server.Close()
	address := "ws" + strings.TrimPrefix(server.URL, "http") + "/mcp/approvals"
	header := http.Header{"Origin": {server.URL}}
	checkUpgrade(t, address, header, 401)
	header.Set("Cookie", sessionCookie+"=valid")
	socket, _, err := websocket.DefaultDialer.Dial(address, header)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	deadline := time.Now().Add(5 * time.Second)
	socket.SetReadDeadline(deadline)
	// A successful handshake may precede registration on the server goroutine.
	for {
		p.mu.Lock()
		ready := len(p.pages) > 0
		p.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval page not registered")
		}
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 2; i++ {
		result := make(chan bool, 1)
		go func() { ok, _, _ := p.ask(t.Context(), gate.Request{Summary: "command"}); result <- ok }()
		var prompt mcp.Approval
		if err := socket.ReadJSON(&prompt); err != nil {
			t.Fatal(err)
		}
		if prompt.Request == nil || prompt.Request.Summary != "command" || prompt.ID == "" {
			t.Fatal("bad prompt")
		}
		if i == 1 {
			a.mu.Lock()
			delete(a.sessions, "valid")
			a.mu.Unlock()
		}
		if err := socket.WriteJSON(mcp.Answer{ID: prompt.ID, Approved: true}); err != nil {
			t.Fatal(err)
		}
		select {
		case ok := <-result:
			if ok != (i == 0) {
				t.Fatalf("approval %d = %v", i, ok)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("approval stalled")
		}
	}
}
