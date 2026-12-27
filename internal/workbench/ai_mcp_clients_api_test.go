package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
)

func TestHTTPClientIssueListRevokeAndReplace(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.token", mcp.GenerateToken()); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := IssueHTTPClient(w.options, "disabled", HTTPClientGrant{AllHosts: true}); err == nil {
		db.Close()
		t.Fatal("issued a named client while desktop HTTP MCP was disabled")
	}
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	grant := HTTPClientGrant{HostIDs: []string{"host_web"}, Access: AgentModeReadOnly, AllowedTools: []string{"list_hosts"}}
	first, err := IssueHTTPClient(w.options, "remote", grant)
	if err != nil {
		t.Fatal(err)
	}
	if first.Token == "" || !strings.HasPrefix(first.Token, "remote.") {
		t.Fatalf("unexpected token: %q", first.Token)
	}
	recordDB, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	record, _, err := recordDB.Setting(httpClientPrefix + "remote")
	if err != nil {
		recordDB.Close()
		t.Fatal(err)
	}
	if strings.Contains(record, first.Token) {
		recordDB.Close()
		t.Fatal("stored client grant contains the plaintext token")
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(record), &stored); err != nil {
		recordDB.Close()
		t.Fatal(err)
	}
	if _, ok := stored["verifier"]; !ok {
		recordDB.Close()
		t.Fatal("stored grant has no verifier")
	}
	if err := recordDB.Close(); err != nil {
		t.Fatal(err)
	}

	clients, err := ListHTTPClients(w.options)
	if err != nil || len(clients) != 1 || clients[0].Name != "remote" {
		t.Fatalf("ListHTTPClients() = %#v, %v", clients, err)
	}
	if clients[0].Access != AgentModeReadOnly || len(clients[0].HostIDs) != 1 || clients[0].HostIDs[0] != "host_web" {
		t.Fatalf("unexpected client metadata: %#v", clients[0])
	}
	serialized, err := json.Marshal(clients)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), first.Token) || strings.Contains(string(serialized), "verifier") {
		t.Fatalf("client metadata exposed credential material: %s", serialized)
	}

	replacement, err := IssueHTTPClient(w.options, "remote", grant)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Token == first.Token {
		t.Fatal("reissuing a client reused its token")
	}
	if err := RevokeHTTPClient(w.options, "remote"); err != nil {
		t.Fatal(err)
	}
	clients, err = ListHTTPClients(w.options)
	if err != nil {
		t.Fatal(err)
	}
	if len(clients) != 0 {
		t.Fatalf("clients after revoke = %#v", clients)
	}
}

func TestHTTPClientReissueAndRevokeInvalidateToken(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	hub := NewAIHub(w.options.AIDatabasePath)
	defer hub.Close()
	state := newTestState(t, Options{
		StatePath: w.options.StatePath, KnownHostsPath: w.options.KnownHostsPath,
		AIStorePath: w.options.AIDatabasePath, Keystore: w.keys,
	})
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	grant := HTTPClientGrant{HostIDs: []string{"host_web"}, Access: AgentModeReadOnly}
	first, err := hub.IssueHTTPClient("rotate", grant)
	if err != nil {
		t.Fatal(err)
	}
	request := func(token string) int {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
		req := httptest.NewRequest(http.MethodPost, hub.Address(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		hub.server.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := request(first.Token); code != http.StatusOK {
		t.Fatalf("first token returned %d", code)
	}
	if hub.clients.active["rotate"] == nil {
		t.Fatal("successful request did not create a named-client server")
	}
	second, err := IssueHTTPClient(w.options, "rotate", grant)
	if err != nil {
		t.Fatal(err)
	}
	if code := request(first.Token); code != http.StatusUnauthorized {
		t.Fatalf("replaced token returned %d, want 401", code)
	}
	if hub.clients.active["rotate"] != nil {
		t.Fatal("request with the replaced token left the old client server active")
	}
	if code := request(second.Token); code != http.StatusOK {
		t.Fatalf("replacement token returned %d, want 200", code)
	}
	if err := RevokeHTTPClient(w.options, "rotate"); err != nil {
		t.Fatal(err)
	}
	if code := request(second.Token); code != http.StatusUnauthorized {
		t.Fatalf("revoked token returned %d, want 401", code)
	}
	if hub.clients.active["rotate"] != nil {
		t.Fatal("revoked token left its old client server active")
	}

}
