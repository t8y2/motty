package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/store"
	"motty/internal/portforward"
)

func setDesktopMCPMode(t *testing.T, path, mode string) {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", mode); err != nil {
		t.Fatal(err)
	}
}

// TestDesktopMCPForwardListAndUpdate guards the desktop MCP path: only forwards
// on hosts open to agents are listed, changing the destination is gated by the
// HTTP access level and approval, a running tunnel is stopped, and the new
// destination replaces the old forward record instead of leaving a stale one.
func TestDesktopMCPForwardListAndUpdate(t *testing.T) {
	_, options := newWorld(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	host := state.hosts[0]
	unauthorized := state.hosts[1]
	if host.CatalogID == "" {
		t.Fatal("sample host has no catalog id")
	}
	state.agentHosts = map[string]bool{host.CatalogID: true}
	runner, err := portforward.Start(portforward.Config{
		ListenAddress: "127.0.0.1:0", Destination: "127.0.0.1:1", Mode: portforward.ModeLocal,
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("unused") },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	state.forwards = append(state.forwards,
		forwardRecord{ID: 1, Label: "Database", Mode: portforward.ModeLocal, HostLabel: host.Label, HostAddress: host.Address, HostUser: host.User, HostPort: host.Port, LocalPort: freePort(t), DestinationHost: "10.0.0.5", DestinationPort: 5432, runner: runner, sessionID: 41},
		forwardRecord{ID: 2, Label: "Private", Mode: portforward.ModeLocal, HostLabel: unauthorized.Label, HostAddress: unauthorized.Address, HostUser: unauthorized.User, HostPort: unauthorized.Port, LocalPort: freePort(t), DestinationHost: "10.0.0.6", DestinationPort: 80},
		forwardRecord{ID: 3, Label: "Proxy", Mode: portforward.ModeSOCKS5, HostLabel: host.Label, HostAddress: host.Address, HostUser: host.User, HostPort: host.Port, LocalPort: freePort(t)},
	)
	for index := range state.forwards {
		state.forwards[index].refresh(state.messages, state.forwardHostAvailable(state.forwards[index]))
	}
	if state.forwards[0].status != forwardRunning {
		t.Fatalf("fixture forward status = %v", state.forwards[0].status)
	}
	state.save()

	setDesktopMCPMode(t, options.AIStorePath, "observe")
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	call := func(name, args string, answer ...bool) mcpHTTPTestResult {
		t.Helper()
		return mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, name, args, answer...)
	}
	parseList := func(result mcpHTTPTestResult) forwardListReply {
		t.Helper()
		if result.IsError {
			t.Fatalf("forward_list returned %s", result.Content[0].Text)
		}
		var reply forwardListReply
		if err := json.Unmarshal([]byte(result.Content[0].Text), &reply); err != nil {
			t.Fatalf("forward_list reply %q: %v", result.Content[0].Text, err)
		}
		return reply
	}

	list := parseList(call("forward_list", `{}`))
	if list.Status != "ok" || len(list.Forwards) != 2 {
		t.Fatalf("authorized forwards = %+v", list)
	}
	if list.Forwards[0].ID != 1 || list.Forwards[0].Status != "running" || list.Forwards[0].DestinationHost != "10.0.0.5" {
		t.Fatalf("running forward view = %+v", list.Forwards[0])
	}
	for _, view := range list.Forwards {
		if view.Label == "Private" {
			t.Fatal("a forward on a host not open to agents was listed")
		}
	}

	if result := call("forward_update", `{"forward_id":1,"destination_host":"10.0.0.9"}`); !result.IsError || !strings.Contains(result.Content[0].Text, "read-only") {
		t.Fatalf("Observe update result = %+v", result)
	}
	if state.forwards[0].DestinationHost != "10.0.0.5" || state.forwards[0].runner != runner {
		t.Fatal("Observe changed or stopped the forward")
	}

	setDesktopMCPMode(t, options.AIStorePath, "ask")
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	if result := call("forward_update", `{"forward_id":1,"destination_host":"10.0.0.9"}`, false); !result.IsError || !strings.Contains(strings.ToLower(result.Content[0].Text), "declined") {
		t.Fatalf("Ask decline result = %+v", result)
	}
	if state.forwards[0].DestinationHost != "10.0.0.5" || state.forwards[0].runner != runner || state.forwards[0].sessionID != 41 {
		t.Fatal("a declined update changed or stopped the forward")
	}
	result := call("forward_update", `{"forward_id":1,"destination_host":"10.0.0.9","destination_port":5433}`, true)
	if result.IsError {
		t.Fatalf("approved update returned %s", result.Content[0].Text)
	}
	var updated forwardUpdateReply
	if err := json.Unmarshal([]byte(result.Content[0].Text), &updated); err != nil {
		t.Fatalf("update reply %q: %v", result.Content[0].Text, err)
	}
	if updated.Status != "saved" || updated.Forward.DestinationHost != "10.0.0.9" || updated.Forward.DestinationPort != 5433 || updated.Forward.Status != "stopped" {
		t.Fatalf("updated forward = %+v", updated)
	}
	forward := state.forwards[0]
	if forward.DestinationHost != "10.0.0.9" || forward.DestinationPort != 5433 {
		t.Fatalf("in-memory forward = %+v", forward)
	}
	if forward.runner != nil || forward.sessionID != 0 || forward.status != forwardStopped || runner.Status().Listening {
		t.Fatalf("running forward was not stopped: runner=%v session=%d status=%v listening=%v", forward.runner != nil, forward.sessionID, forward.status, runner.Status().Listening)
	}
	saved, entries := loadSavedForwards(t, options.StatePath)
	if forwardCount(entries) != 3 {
		t.Fatalf("forward records after destination change = %d, want 3", forwardCount(entries))
	}
	for _, entry := range saved.Forwards {
		if entry.ID == 1 && (entry.DestinationHost != "10.0.0.9" || entry.DestinationPort != 5433) {
			t.Fatalf("persisted forward = %+v", entry)
		}
	}

	setDesktopMCPMode(t, options.AIStorePath, "allow-all")
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	result = call("forward_update", `{"forward_id":1,"destination_port":5434}`)
	if result.IsError {
		t.Fatalf("full-access update returned %s", result.Content[0].Text)
	}
	if state.forwards[0].DestinationHost != "10.0.0.9" || state.forwards[0].DestinationPort != 5434 {
		t.Fatalf("port-only update changed more than the port: %+v", state.forwards[0])
	}
	if result := call("forward_update", `{"forward_id":2,"destination_host":"10.0.0.8"}`); !result.IsError || !strings.Contains(result.Content[0].Text, "not open to agents") {
		t.Fatalf("unauthorized forward update result = %+v", result)
	}
	if result := call("forward_update", `{"forward_id":3,"destination_host":"10.0.0.8"}`); !result.IsError || !strings.Contains(result.Content[0].Text, "destination host and port") {
		t.Fatalf("proxy forward update result = %+v", result)
	}
	if len(parseList(call("forward_list", `{}`)).Forwards) != 2 {
		t.Fatal("full access listed a forward on a host not open to agents")
	}
}
