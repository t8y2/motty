package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

const lifecycleTestToken = "fixture-token-for-session-lifecycle"

func initLifecycleClient(t *testing.T, address string) string {
	t.Helper()
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	req, err := http.NewRequest(http.MethodPost, address, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+lifecycleTestToken)
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	id := res.Header.Get("Mcp-Session-Id")
	if res.StatusCode != http.StatusOK || id == "" {
		t.Fatalf("initialize: %s, missing session header", res.Status)
	}
	return id
}

func lifecycleTestHub(t *testing.T) (*State, *world, *AIHub, Host, int) {
	t.Helper()
	w, options := newWorld(t)
	options.Invalidate = func() {}
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.connectionReconnect = reconnectOff
	host := state.hosts[0]
	state.agentHosts = map[string]bool{host.CatalogID: true}
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.start(lifecycleTestToken, gate.ModeAllowAll, 0, 0); err != nil {
		t.Fatal(err)
	}
	return state, w, hub, host, hub.windows[0].id
}

func callLifecycle(t *testing.T, state *State, hub *AIHub, owner, name, args string, wantError bool, answer ...bool) map[string]string {
	t.Helper()
	result := mcpHTTPToolCallOwned(t, state, hub.Address(), lifecycleTestToken, owner, name, args, answer...)
	body := result.Content[0].Text
	if result.IsError != wantError {
		t.Fatalf("%s: error=%v, response=%s", name, result.IsError, body)
	}
	if wantError {
		return nil
	}
	var data map[string]string
	if err := json.Unmarshal([]byte(body), &data); err != nil {
		t.Fatalf("%s: invalid result: %s", name, body)
	}
	return data
}

func TestMCPHTTPReconnectKeepsAuthorizedOriginalTab(t *testing.T) {
	state, world, hub, host, window := lifecycleTestHub(t)
	manual := state.newHostSession(host)
	id := manual.ID
	original := manual.term
	handle := hubHandle(window, sessionHandle(id))
	args := fmt.Sprintf(`{"session_id":%q}`, handle)
	conn := world.conns[0]
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	conn.shell(t).say("existing scrollback\r\n")
	state.Wake()
	owner := initLifecycleClient(t, hub.Address())

	data := callLifecycle(t, state, hub, owner, "session_reconnect", args, false)
	if data["status"] != "ready" || len(world.configs) != 1 {
		t.Fatal("a connected terminal was not reported ready or was dialed again")
	}
	callLifecycle(t, state, hub, owner, "session_reconnect", `{"session_id":""}`, true)
	callLifecycle(t, state, hub, owner, "session_reconnect", `{"session_id":"w999:1"}`, true)
	conn.set(func(status *sshconn.Status) {
		status.Phase, status.Err = sshconn.PhaseClosed, sshconn.ErrDisconnected
	})
	state.Wake()
	if err := hub.setLevel(gate.ModeObserve); err != nil {
		t.Fatal(err)
	}
	callLifecycle(t, state, hub, owner, "session_reconnect", args, true)
	if err := hub.setLevel(gate.ModeAsk); err != nil {
		t.Fatal(err)
	}
	callLifecycle(t, state, hub, owner, "session_reconnect", args, true, false)
	if len(world.configs) != 1 {
		t.Fatal("an unapproved reconnect started a connection")
	}
	data = callLifecycle(t, state, hub, owner, "session_reconnect", args, false, true)
	if data["session_id"] != handle || data["status"] != "connecting" || len(world.configs) != 2 {
		t.Fatalf("reconnect=%v, dials=%d", data, len(world.configs))
	}
	if len(state.sessions) != 1 || state.sessions[0].ID != id || state.sessions[0].term != original ||
		!strings.Contains(screenText(state, 0), "existing scrollback") {
		t.Fatal("reconnect replaced the original tab or screen")
	}
	data = callLifecycle(t, state, hub, owner, "session_reconnect", args, false)
	if data["status"] != "connecting" || len(world.configs) != 2 {
		t.Fatal("a repeated call interrupted the in-progress dial")
	}
	world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhasePasswordPrompt })
	state.Wake()
	data = callLifecycle(t, state, hub, owner, "session_reconnect", args, false)
	if data["status"] != "needs_attention" || len(world.configs) != 2 {
		t.Fatal("reconnect did not preserve the current desktop password prompt")
	}
	delete(state.agentHosts, host.CatalogID)
	callLifecycle(t, state, hub, owner, "session_reconnect", args, true)
}

func TestMCPHTTPCloseOnlySessionsOpenedByTheSameClient(t *testing.T) {
	state, _, hub, host, window := lifecycleTestHub(t)
	manualID := state.newHostSession(host).ID
	one, two := initLifecycleClient(t, hub.Address()), initLifecycleClient(t, hub.Address())
	open := fmt.Sprintf(`{"host_id":%q}`, host.CatalogID)
	opened := callLifecycle(t, state, hub, one, "terminal_open", open, false)
	args := fmt.Sprintf(`{"session_id":%q}`, opened["session_id"])
	manual := fmt.Sprintf(`{"session_id":%q}`, hubHandle(window, sessionHandle(manualID)))
	callLifecycle(t, state, hub, one, "session_close", manual, true)
	callLifecycle(t, state, hub, two, "session_close", args, true)
	callLifecycle(t, state, hub, "", "session_close", args, true)
	tab, _, ok := state.deck.PaneForSession(layoutcore.SessionID(state.sessions[1].ID))
	if !ok || state.deck.SetLocked(tab, true) != nil {
		t.Fatal("could not lock the terminal workspace")
	}
	callLifecycle(t, state, hub, one, "session_close", args, true)
	if err := state.deck.SetLocked(tab, false); err != nil {
		t.Fatal(err)
	}
	if err := hub.setLevel(gate.ModeObserve); err != nil {
		t.Fatal(err)
	}
	callLifecycle(t, state, hub, one, "session_close", args, true)
	if err := hub.setLevel(gate.ModeAsk); err != nil {
		t.Fatal(err)
	}
	callLifecycle(t, state, hub, one, "session_close", args, true, false)
	if len(state.sessions) != 2 {
		t.Fatal("an unauthorized or unapproved call closed a tab")
	}
	data := callLifecycle(t, state, hub, one, "session_close", args, false, true)
	if data["status"] != "closed" || data["session_id"] != opened["session_id"] ||
		len(state.sessions) != 1 || state.sessions[0].ID != manualID {
		t.Fatalf("close=%v, sessions=%d", data, len(state.sessions))
	}
	callLifecycle(t, state, hub, one, "session_close", args, true)
}
